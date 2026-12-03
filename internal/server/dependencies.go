package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Reprise des dépendances installées (Project.ReuseDependencies) : les vendor
// et node_modules du dépôt d'origine sont copiés dans le worktree avant que
// l'agent démarre. Une copie et non un overlayfs : un montage sans root vit
// dans l'espace de noms d'un seul process (ni la vérification, ni la recette,
// ni Docker ne le verraient), bwrap y interdit le sandbox de codex, et rien de
// tel n'existe sur macOS. Ni des liens physiques : modifier un fichier sur
// place modifierait le dépôt de l'humain. Sur btrfs, XFS et APFS la copie
// partage les blocs.
const (
	// Sous worktrees/ : même système de fichiers que les worktrees (pose par
	// renommage), hors de portée des agents, déjà ignoré par l'espace de travail.
	depsDir           = ".deps"
	depsStagingPrefix = ".staging-"
	depsTrashPrefix   = ".trash-"
)

// dependencyDirNames : .venv n'y est pas, ses scripts portent le chemin absolu
// du dépôt d'origine, pip agirait donc sur l'environnement de l'humain.
var dependencyDirNames = map[string]bool{"node_modules": true, "vendor": true, "bower_components": true}

// dependencyCacheNames : caches d'outils posés à la racine de node_modules,
// liés au chemin d'origine et souvent plus lourds que les dépendances.
var dependencyCacheNames = map[string]bool{".cache": true, ".vite": true, ".vite-temp": true}

const dependencyNote = "Dependencies: these directories were copied from the main checkout and are ready to use: %s. Do not reinstall them. If the lockfile differs or changes, install incrementally (`npm install`, `composer install`) rather than from scratch (`npm ci`, deleting the directory)."

var (
	errCopyStopped = errors.New("copy stopped")
	depsLocks      sync.Map // worktree -> *sync.Mutex
)

func depsRoot(dataDir string) string { return filepath.Join(dataDir, "worktrees", depsDir) }

func depsMarker(dataDir, worktree string) string {
	return filepath.Join(depsRoot(dataDir), filepath.Base(worktree)+".json")
}

func lockDeps(worktree string) func() {
	v, _ := depsLocks.LoadOrStore(worktree, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func readDepsMarker(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var dirs []string
	_ = json.Unmarshal(data, &dirs)
	return dirs
}

// findDependencyDirs liste les répertoires de dépendances que git ignore dans
// le dépôt, à toute profondeur (monorepos compris), en chemins relatifs.
func findDependencyDirs(repoPath string) []string {
	out, err := runGit(repoPath, gitDefaultTimeout, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil
	}
	var dirs []string
	for _, p := range strings.Split(out, "\x00") {
		rel := strings.TrimSuffix(p, "/")
		if rel != p && filepath.IsLocal(rel) && dependencyDirNames[filepath.Base(rel)] {
			dirs = append(dirs, rel)
		}
	}
	return dirs
}

// insideWorktree dit si le parent de rel est un vrai répertoire du worktree :
// un lien symbolique posé par un agent ne doit faire ni écrire ni effacer
// ailleurs.
func insideWorktree(worktree, rel string) bool {
	if !filepath.IsLocal(rel) {
		return false
	}
	root, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Join(worktree, filepath.Dir(rel)))
	return err == nil && parent == filepath.Join(root, filepath.Dir(rel))
}

// seedDependencies pose dans le worktree les dépendances qui lui manquent, une
// seule fois par worktree : un répertoire que l'agent efface ensuite ne revient
// pas. Best-effort : sans copie, l'agent installe comme avant. Rend les
// répertoires posés.
func seedDependencies(dataDir string, project Project, repo Repo, worktree string, stop func() bool) []string {
	if !project.ReuseDependencies || worktree == "" || repo.Path == "" {
		return nil
	}
	defer lockDeps(worktree)()
	marker := depsMarker(dataDir, worktree)
	if _, err := os.Stat(marker); err == nil {
		return readDepsMarker(marker)
	}
	if _, err := os.Stat(worktree); err != nil {
		return nil
	}
	if err := os.MkdirAll(depsRoot(dataDir), 0o700); err != nil {
		return nil
	}
	var seeded []string
	for _, rel := range findDependencyDirs(repo.Path) {
		if stop() {
			break
		}
		dst := filepath.Join(worktree, rel)
		if _, err := os.Lstat(dst); err == nil || !insideWorktree(worktree, rel) {
			continue
		}
		// La branche peut ne pas ignorer ce répertoire : il entrerait au diff.
		if _, err := runGit(worktree, gitDefaultTimeout, "check-ignore", "-q", "--", rel+"/"); err != nil {
			continue
		}
		if err := placeDependencyDir(dataDir, repo.Path, worktree, rel, stop); err != nil {
			if !errors.Is(err, errCopyStopped) {
				log.Printf("dependencies %s not copied to %s: %v", rel, worktree, err)
			}
			continue
		}
		seeded = append(seeded, rel)
	}
	// Sans rien de posé, pas de marqueur : le tour suivant réessaiera.
	if len(seeded) > 0 {
		data, _ := json.Marshal(seeded)
		if err := os.WriteFile(marker, data, 0o600); err != nil {
			log.Printf("dependencies marker not written: %v", err)
		}
	}
	return seeded
}

// placeDependencyDir copie à côté puis renomme : une copie interrompue ne
// laisse jamais un node_modules à moitié rempli.
func placeDependencyDir(dataDir, repoPath, worktree, rel string, stop func() bool) error {
	staging, err := os.MkdirTemp(depsRoot(dataDir), depsStagingPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = removeAllWritable(staging) }()
	copied := filepath.Join(staging, "d")
	if err := copyDependencyTree(filepath.Join(repoPath, rel), copied, repoPath, worktree, stop); err != nil {
		return err
	}
	if stop() {
		return errCopyStopped
	}
	return os.Rename(copied, filepath.Join(worktree, rel))
}

// copyDependencyTree copie src vers dst (qui n'existe pas) : répertoires et
// liens au fil du parcours, fichiers en parallèle. Un lien absolu vers le
// dépôt d'origine est ramené au worktree.
func copyDependencyTree(src, dst, repoPath, worktree string, stop func() bool) error {
	type job struct {
		src, dst string
		info     fs.FileInfo
	}
	jobs := make(chan job, 256)
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
	)
	failed := make(chan struct{})
	fail := func(err error) { once.Do(func() { firstErr = err; close(failed) }) }
	for i := 0; i < min(16, 2*runtime.NumCPU()); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				select {
				case <-failed:
					continue // vide la file
				default:
				}
				if err := copyFile(j.src, j.dst, j.info); err != nil {
					fail(err)
				}
			}
		}()
	}
	walkErr := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if stop() {
			return errCopyStopped
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			if dependencyCacheNames[rel] {
				return filepath.SkipDir
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			return os.Mkdir(target, info.Mode().Perm()|0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if filepath.IsAbs(link) {
				if inRepo, err := filepath.Rel(repoPath, link); err == nil && filepath.IsLocal(inRepo) {
					link = filepath.Join(worktree, inRepo)
				}
			}
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			select {
			case jobs <- job{p, target, info}:
				return nil
			case <-failed:
				return fs.SkipAll
			}
		}
		return nil // socket, fifo : rien à reprendre
	})
	close(jobs)
	wg.Wait()
	if walkErr != nil {
		return walkErr
	}
	return firstErr
}

// copyFile : sur Linux, io.Copy passe par copy_file_range, qui partage les
// blocs quand le système de fichiers le sait. Sur macOS, cp -c (clonefile)
// coûterait un process par fichier : la copie ordinaire reste plus rapide.
func copyFile(src, dst string, info fs.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, time.Time{}, info.ModTime())
}

// releaseDependencies efface du worktree ce que seedDependencies y a posé, et
// rend les chemins écartés (renommés, à effacer en tâche de fond).
func releaseDependencies(dataDir, worktree string) []string {
	if worktree == "" {
		return nil
	}
	defer lockDeps(worktree)()
	marker := depsMarker(dataDir, worktree)
	var trash []string
	for _, rel := range readDepsMarker(marker) {
		if !insideWorktree(worktree, rel) || !dependencyDirNames[filepath.Base(rel)] {
			continue
		}
		// Un répertoire que le travail a fini par suivre n'est plus à nous.
		if out, err := runGit(worktree, gitDefaultTimeout, "ls-files", "--", rel); err != nil || out != "" {
			continue
		}
		holder, err := os.MkdirTemp(depsRoot(dataDir), depsTrashPrefix)
		if err != nil {
			continue
		}
		_ = os.Rename(filepath.Join(worktree, rel), filepath.Join(holder, "d"))
		trash = append(trash, holder)
	}
	_ = os.Remove(marker)
	return trash
}

// seedTaskDependencies prépare le worktree d'une tâche avant son agent et rend
// la note à joindre au contexte (vide si rien n'a été posé).
func (r *Runner) seedTaskDependencies(task Task, project Project, stop func() bool) string {
	repo, ok := repoByName(project, task.RepoName)
	if !ok {
		return ""
	}
	dirs := seedDependencies(r.store.DataDir(), project, repo, task.WorktreeDir, stop)
	if len(dirs) == 0 {
		return ""
	}
	return strings.Replace(dependencyNote, "%s", strings.Join(dirs, ", "), 1)
}

// releaseTaskDependencies : une recette en cours lit encore ces fichiers, le
// prochain démarrage s'en chargera.
func (r *Runner) releaseTaskDependencies(task Task) {
	if r.worktreeBusy != nil && r.worktreeBusy(task.WorktreeDir) {
		return
	}
	for _, path := range releaseDependencies(r.store.DataDir(), task.WorktreeDir) {
		r.removeInBackground(path)
	}
}

// sweepDependencies rattrape au démarrage les copies interrompues et les
// dépendances de tâches tranchées.
func (r *Runner) sweepDependencies() {
	root := depsRoot(r.store.DataDir())
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, depsStagingPrefix) || strings.HasPrefix(name, depsTrashPrefix) {
			r.removeInBackground(filepath.Join(root, name))
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if task, ok := r.store.GetTask(id); ok && r.cacheIsDisposable(id) {
			r.releaseTaskDependencies(task)
		}
	}
}
