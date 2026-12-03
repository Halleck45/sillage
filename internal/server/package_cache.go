package server

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	packageCacheDir = "package-cache"
	// Un cache écarté porte ce préfixe le temps d'être effacé : aucun
	// identifiant de tâche ne commence par un point.
	discardedCachePrefix = ".trash-"
	// Téléchargements partagés d'un projet (Project.SharedCache).
	sharedCachePrefix = ".shared-"
)

// removeAllWritable est os.RemoveAll pour une arborescence qui contient des
// répertoires en lecture seule : Go pose son cache de modules en 0555, et
// os.RemoveAll y échoue dès le premier fichier. WalkDir ne suit pas les liens
// symboliques, donc rien n'est modifié hors de path.
func removeAllWritable(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700) // appelé avant la lecture du répertoire
		}
		return nil
	})
	return os.RemoveAll(path)
}

// cacheIsDisposable : la tâche n'existe plus, ou elle est tranchée. Un cache
// se retélécharge si elle est rouverte.
func (r *Runner) cacheIsDisposable(taskID string) bool {
	task, ok := r.store.GetTask(taskID)
	return !ok || task.Status == "accepted" || task.Status == "cancelled"
}

// releaseTaskCache efface le cache de paquets d'une tâche tranchée ou
// supprimée. Si un agent finit de s'arrêter, on attend qu'il soit mort : il
// recréerait des fichiers pendant l'effacement.
func (r *Runner) releaseTaskCache(taskID string) {
	if taskID == "" {
		return
	}
	r.mu.Lock()
	handle := r.procs[taskID]
	r.mu.Unlock()
	if handle == nil {
		r.discardTaskCache(taskID)
		return
	}
	r.cacheWG.Add(1)
	go func() {
		defer r.cacheWG.Done()
		<-handle.done
		r.discardTaskCache(taskID)
	}()
}

// discardTaskCache écarte le cache par un renommage (immédiat), puis l'efface
// en tâche de fond : plusieurs Go de petits fichiers ne font attendre
// personne, et une tâche rouverte aussitôt repart d'un cache neuf.
func (r *Runner) discardTaskCache(taskID string) {
	if r.IsRunning(taskID) || !r.cacheIsDisposable(taskID) {
		return
	}
	if task, ok := r.store.GetTask(taskID); ok {
		r.releaseTaskDependencies(task)
	}
	root := filepath.Join(r.store.DataDir(), packageCacheDir)
	trash := filepath.Join(root, fmt.Sprintf("%s%s-%d", discardedCachePrefix, taskID, time.Now().UnixNano()))
	if err := os.Rename(filepath.Join(root, taskID), trash); err != nil {
		if !os.IsNotExist(err) {
			log.Printf("package cache of task %s not removed: %v", taskID, err)
		}
		return
	}
	r.removeInBackground(trash)
}

func (r *Runner) removeInBackground(path string) {
	r.cacheWG.Add(1)
	go func() {
		defer r.cacheWG.Done()
		if err := removeAllWritable(path); err != nil {
			log.Printf("package cache not removed: %v", err)
		}
	}()
}

// sweepPackageCaches rattrape au démarrage ce qui est resté sur le disque :
// caches de tâches tranchées ou disparues, effacements interrompus.
func (r *Runner) sweepPackageCaches() {
	root := filepath.Join(r.store.DataDir(), packageCacheDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), discardedCachePrefix) {
			r.removeInBackground(filepath.Join(root, e.Name()))
		} else if id, ok := strings.CutPrefix(e.Name(), sharedCachePrefix); ok {
			if project, exists := r.store.GetProject(id); !exists || !project.SharedCache {
				r.removeInBackground(filepath.Join(root, e.Name()))
			}
		} else if e.IsDir() {
			r.discardTaskCache(e.Name())
		}
	}
}
