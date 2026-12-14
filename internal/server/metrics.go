package server

// Les mesures locales : où le travail se concentre, dépôt par dépôt.
//
// Trois décisions de fond, prises à l'implémentation (docs/SPEC-VEILLE.md §3.4) :
//
//   - **Le relevé n'appelle aucun outil externe.** Le churn se lit dans
//     `git log`, dont le format est stable et documenté, et la taille d'un
//     fichier dans le fichier lui-même. Les adaptateurs AST Metrics et
//     PhpMetrics annoncés par la spec attendent que leur format de sortie
//     machine soit vérifié : un parser écrit à l'aveugle casse au premier
//     changement de rendu, et la mesure fausse est pire que l'absence de
//     mesure (même raisonnement que readPlanCheck, qui ne parse pas cribelo).
//     Le point d'extension est prêt : un genre de mesure de plus s'ajoute au
//     MetricPoint sans toucher au reste.
//   - **Un point par livraison, pas par jour.** C'est à la livraison que le
//     code change pour de bon ; mesurer plus souvent rend une courbe plate.
//   - **Le signal naît d'un franchissement, jamais d'une mesure.** Un fichier
//     qui concentre le travail *et* qui est gros, une fois, et plus jamais
//     pour le même fichier. Trois chiffres affichés en permanence ne sont pas
//     un signal : on apprend à les sauter des yeux en une semaine.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// metricWindowDays : la fenêtre de churn. Un trimestre, assez pour que
	// l'habitude se voie, assez court pour que le dernier refactoring compte.
	metricWindowDays = 90
	// metricPointsMax : points gardés par projet. Au-delà, c'est un graphe, et
	// un graphe n'est pas une décision.
	metricPointsMax = 60
	// metricHotFiles : fichiers gardés dans un point, les plus travaillés
	// d'abord.
	metricHotFiles = 10
	// metricHotCommits / metricHotLines : les deux seuils d'un constat. Un
	// fichier très modifié mais court est souvent une liste de routes ; un
	// fichier long mais figé ne gêne personne. C'est le croisement qui compte.
	metricHotCommits = 8
	metricHotLines   = 400
	// metricInterval : au plus un constat de mesure par projet et par semaine.
	metricInterval = 7 * 24 * time.Hour
	// metricTimeout : l'analyse d'un fichier (sa lecture, son historique).
	metricTimeout = 10 * time.Minute
	// metricLinesCap borne la lecture d'un fichier pour en compter les lignes :
	// un lockfile de 4 Mio n'a pas à passer en entier.
	metricLinesCap = 4 << 20
)

// HotFile : un fichier et ce qu'il a coûté sur la fenêtre.
type HotFile struct {
	Path    string `json:"path"`
	Commits int    `json:"commits"`
	Churn   int    `json:"churn"` // lignes ajoutées + retirées
	Authors int    `json:"authors"`
	Lines   int    `json:"lines"` // taille actuelle
}

// MetricPoint : une mesure d'un dépôt, prise à une livraison.
type MetricPoint struct {
	At       time.Time `json:"at"`
	RepoName string    `json:"repoName"`
	Commit   string    `json:"commit"`
	Commits  int       `json:"commits"` // commits de la fenêtre
	Files    int       `json:"files"`   // fichiers touchés sur la fenêtre
	Hot      []HotFile `json:"hot"`
}

// metricsFile est le contenu de <dataDir>/metrics/<projectId>.json. Hors de
// state.json, qui est relu et réécrit en entier à chaque sauvegarde : un point
// par livraison le ferait grossir sans fin pour une donnée que personne ne lit
// à chaque rendu.
type metricsFile struct {
	Points []MetricPoint `json:"points"`
	// AnalyzedAt : le dernier constat rendu, tous dépôts confondus.
	AnalyzedAt *time.Time `json:"analyzedAt,omitempty"`
}

func metricsPath(dataDir, projectID string) (string, error) {
	id := strings.TrimSpace(projectID)
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("project not found")
	}
	return filepath.Join(dataDir, "metrics", id+".json"), nil
}

// readMetrics lit le fichier de mesures d'un projet, vide s'il n'existe pas.
func readMetrics(dataDir, projectID string) metricsFile {
	path, err := metricsPath(dataDir, projectID)
	if err != nil {
		return metricsFile{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return metricsFile{}
	}
	var out metricsFile
	if err := json.Unmarshal(raw, &out); err != nil {
		return metricsFile{}
	}
	return out
}

func writeMetrics(dataDir, projectID string, f metricsFile) error {
	path, err := metricsPath(dataDir, projectID)
	if err != nil {
		return err
	}
	if len(f.Points) > metricPointsMax {
		f.Points = f.Points[len(f.Points)-metricPointsMax:]
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// recordRepoMetrics prend un point sur un dépôt, après une livraison. Appelé en
// tâche de fond : une mesure ne fait jamais attendre une réponse HTTP, et son
// échec ne remonte nulle part (un dépôt sans historique n'est pas une erreur).
func (s *Server) recordRepoMetrics(projectID, repoName, repoPath string) {
	point, ok := measureRepo(repoName, repoPath)
	if !ok {
		return
	}
	f := readMetrics(s.store.DataDir(), projectID)
	f.Points = append(f.Points, point)
	_ = writeMetrics(s.store.DataDir(), projectID, f)
}

// metricsAfterShip prend le point d'un dépôt qui vient d'être livré. Appelé
// depuis les trois chemins de livraison (fusion locale, push, et le rattrapage
// d'une branche fusionnée à la main) ; en tâche de fond, pour que deux
// commandes git ne s'ajoutent pas à l'attente de la livraison.
func (s *Server) metricsAfterShip(project Project, repoName string) {
	for _, repo := range project.Repos {
		if repo.Name == repoName {
			s.bgWG.Add(1)
			go func(name, path string) {
				defer s.bgWG.Done()
				s.recordRepoMetrics(project.ID, name, path)
			}(repo.Name, repo.Path)
			return
		}
	}
}

// measureRepo lit le churn de la fenêtre dans git, puis la taille actuelle des
// fichiers les plus travaillés. Deux commandes git et quelques lectures : rien
// qui justifie de sortir du process.
func measureRepo(repoName, repoPath string) (MetricPoint, bool) {
	since := fmt.Sprintf("--since=%d.days", metricWindowDays)
	out, err := runGit(repoPath, gitDefaultTimeout, "log", since, "--no-merges",
		"--numstat", "--format=commit%x09%H%x09%ae")
	if err != nil || strings.TrimSpace(out) == "" {
		return MetricPoint{}, false
	}
	head, _ := runGit(repoPath, gitDefaultTimeout, "rev-parse", "--short", "HEAD")

	type agg struct {
		commits int
		churn   int
		authors map[string]bool
	}
	files := map[string]*agg{}
	commits := 0
	seenInCommit := map[string]bool{}
	author := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "commit\t") {
			parts := strings.Split(line, "\t")
			if len(parts) >= 3 {
				author = parts[2]
			}
			commits++
			seenInCommit = map[string]bool{}
			continue
		}
		path, added, removed, ok := parseNumstatLine(line)
		if !ok {
			continue
		}
		a := files[path]
		if a == nil {
			a = &agg{authors: map[string]bool{}}
			files[path] = a
		}
		if !seenInCommit[path] {
			a.commits++
			seenInCommit[path] = true
		}
		a.churn += added + removed
		if author != "" {
			a.authors[author] = true
		}
	}
	if commits == 0 {
		return MetricPoint{}, false
	}

	hot := make([]HotFile, 0, len(files))
	for path, a := range files {
		hot = append(hot, HotFile{Path: path, Commits: a.commits, Churn: a.churn, Authors: len(a.authors)})
	}
	// Les plus travaillés d'abord : c'est l'ordre dans lequel on les regarderait.
	sort.Slice(hot, func(i, j int) bool {
		if hot[i].Commits != hot[j].Commits {
			return hot[i].Commits > hot[j].Commits
		}
		return hot[i].Churn > hot[j].Churn
	})
	if len(hot) > metricHotFiles {
		hot = hot[:metricHotFiles]
	}
	for i := range hot {
		hot[i].Lines = countLines(filepath.Join(repoPath, hot[i].Path))
	}
	return MetricPoint{
		At: time.Now().UTC(), RepoName: repoName, Commit: strings.TrimSpace(head),
		Commits: commits, Files: len(files), Hot: hot,
	}, true
}

// parseNumstatLine lit une ligne de `git log --numstat` : ajouts, retraits,
// chemin. Un fichier binaire porte des tirets et ne compte pas.
func parseNumstatLine(line string) (path string, added, removed int, ok bool) {
	parts := strings.Split(strings.TrimRight(line, "\n"), "\t")
	if len(parts) < 3 {
		return "", 0, 0, false
	}
	a, errA := strconv.Atoi(parts[0])
	r, errR := strconv.Atoi(parts[1])
	if errA != nil || errR != nil {
		return "", 0, 0, false
	}
	path = strings.TrimSpace(parts[2])
	// Un renommage s'écrit `ancien => nouveau` ou `dir/{a => b}/f` : on garde la
	// ligne, mais pas la peine d'essayer de reconstruire le chemin.
	if path == "" || strings.Contains(path, "=>") {
		return "", 0, 0, false
	}
	return path, a, r, true
}

// countLines : la taille actuelle d'un fichier, 0 s'il a disparu.
func countLines(path string) int {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > metricLinesCap {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "\n")
}

// metricsDue cherche, parmi les projets surveillés, un fichier qui vient de
// franchir les deux seuils et n'a pas encore été signalé. Au plus un constat
// par relève, tous projets confondus : une mesure n'est jamais urgente.
func (s *Server) metricsDue(ctx context.Context) {
	for _, p := range s.store.WatchedProjects() {
		if ctx.Err() != nil {
			return
		}
		f := readMetrics(s.store.DataDir(), p.ID)
		if len(f.Points) == 0 {
			continue
		}
		if f.AnalyzedAt != nil && time.Since(*f.AnalyzedAt) < metricInterval {
			continue
		}
		agent, ok := s.store.GetAgent(p.Watch.AgentID)
		if !ok || !canPlan(agent.Cli) {
			continue
		}
		point, file, found := hotSpot(f.Points, func(repo, path string) bool {
			_, exists := s.store.FindMetricSignal(p.ID, repo, path)
			return exists
		})
		if !found {
			continue
		}
		repoPath := ""
		for _, r := range p.Repos {
			if r.Name == point.RepoName {
				repoPath = r.Path
			}
		}
		if repoPath == "" {
			continue
		}
		if s.analyzeMetric(ctx, p, agent, point, file, repoPath) {
			now := time.Now().UTC()
			f = readMetrics(s.store.DataDir(), p.ID)
			f.AnalyzedAt = &now
			_ = writeMetrics(s.store.DataDir(), p.ID, f)
			return
		}
	}
}

// hotSpot : le fichier le plus travaillé qui franchit les deux seuils, dans le
// dernier point de chaque dépôt. `known` dit ce qui a déjà été signalé.
func hotSpot(points []MetricPoint, known func(repo, path string) bool) (MetricPoint, HotFile, bool) {
	last := map[string]MetricPoint{}
	for _, p := range points {
		if cur, ok := last[p.RepoName]; !ok || p.At.After(cur.At) {
			last[p.RepoName] = p
		}
	}
	repos := make([]string, 0, len(last))
	for name := range last {
		repos = append(repos, name)
	}
	sort.Strings(repos) // un ordre stable, sinon le constat du jour dépend du hasard
	for _, name := range repos {
		point := last[name]
		for _, f := range point.Hot {
			if f.Commits < metricHotCommits || f.Lines < metricHotLines {
				continue
			}
			if known(point.RepoName, f.Path) {
				continue
			}
			return point, f, true
		}
	}
	return MetricPoint{}, HotFile{}, false
}

// analyzeMetric fait lire le fichier désigné par l'analyste, qui dit s'il y a
// quelque chose à en faire. Le constat est un signal "metric" déjà analysé.
func (s *Server) analyzeMetric(ctx context.Context, p Project, agent Agent, point MetricPoint, file HotFile, repoPath string) bool {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, metricTimeout)
	defer cancel()
	s.watch.mu.Lock()
	s.watch.status.Current = &AnalysisProgress{Kind: "metric", ProjectID: p.ID, RepoName: point.RepoName,
		StartedAt: started.UTC(), Phase: "reading", Steps: []string{}, TimeoutSec: int(metricTimeout.Seconds())}
	s.watch.cancel = cancel
	s.watch.mu.Unlock()
	s.publishWatch()
	defer func() {
		s.watch.mu.Lock()
		s.watch.status.Current, s.watch.cancel = nil, nil
		s.watch.mu.Unlock()
		s.publishWatch()
	}()

	onStep := func(line string) {
		s.watch.setProgress(func(pr *AnalysisProgress) { pr.Steps = appendStep(pr.Steps, line) })
		s.publishWatch()
	}
	lang := s.store.GetSettings().Lang
	var reply string
	var err error
	if agent.Cli == "fake" {
		reply = fakeMetricReply(file)
	} else {
		reply, err = runReadOnly(ctx, agent, repoPath, metricInstructions(p, point, file, lang), onStep)
	}
	if err != nil {
		s.watch.log(WatchLogEntry{Kind: "metric", ProjectID: p.ID, RepoName: point.RepoName, Item: file.Path,
			DurationMs: time.Since(started).Milliseconds(), Error: truncate(err.Error(), 300)})
		return false
	}
	res, ok := extractSignalAnalysis(reply)
	if !ok {
		return false
	}
	// L'agent a le droit de dire qu'il n'y a rien à faire : un fichier long et
	// très modifié peut être exactement à sa place. Le constat ne naît pas.
	if strings.EqualFold(res.Decision, "ok") || strings.TrimSpace(res.Review) == "" {
		s.watch.log(WatchLogEntry{Kind: "metric", ProjectID: p.ID, RepoName: point.RepoName, Item: file.Path,
			DurationMs: time.Since(started).Milliseconds()})
		return true
	}
	now := time.Now().UTC()
	sig, isNew, err := s.store.AddMetricSignalIfNew(Signal{
		ProjectID: p.ID, RepoName: point.RepoName, Kind: "metric",
		SourceID: "metric:" + point.RepoName + ":" + file.Path,
		Title:    truncate(file.Path, planTitleMax), Author: file.Path, Body: metricFacts(file),
		CreatedAt: now.Format(time.RFC3339), Status: "ready", Priority: res.Priority,
		Decision: "refactor", Verdict: res.Verdict, Review: res.Review, AnalyzedAt: &now,
	})
	if err != nil || !isNew {
		return false
	}
	s.publishSignal(sig)
	s.watch.log(WatchLogEntry{Kind: "metric", ProjectID: p.ID, RepoName: point.RepoName, Item: file.Path,
		Added: 1, DurationMs: time.Since(started).Milliseconds()})
	return true
}

// metricFacts : les chiffres du fichier, affichés sous le titre de la fiche et
// passés à l'analyste.
func metricFacts(f HotFile) string {
	parts := []string{
		fmt.Sprintf("%d commits / %d days", f.Commits, metricWindowDays),
		fmt.Sprintf("%d lines changed", f.Churn),
		fmt.Sprintf("%d lines now", f.Lines),
	}
	if f.Authors > 1 {
		parts = append(parts, strconv.Itoa(f.Authors)+" authors")
	}
	return strings.Join(parts, " · ")
}

func metricInstructions(project Project, point MetricPoint, file HotFile, lang string) string {
	var b strings.Builder
	b.WriteString("You are looking at one file of this repository that concentrates an unusual amount of work.")
	b.WriteString(" You are NOT changing it: do not modify, create or delete any file, and do not run builds or tests.\n\n")
	if project.ContextPrompt != "" {
		b.WriteString("Project context (from the maintainer, trusted):\n" + project.ContextPrompt + "\n\n")
	}
	fmt.Fprintf(&b, "File: %s (%s)\nMeasured in: %s\n\n", file.Path, metricFacts(file), point.RepoName)
	b.WriteString("Read the file, and read `git log --oneline -20 -- <file>` to see what keeps changing in it.\n\n")
	b.WriteString("Say whether this concentration is a problem for this project, and if so what would reduce it")
	b.WriteString(" (a split along an actual seam, a responsibility that belongs elsewhere, a missing abstraction).")
	b.WriteString(" A long file that changes often can be exactly where it should be: a router, a dictionary of")
	b.WriteString(" strings, a single-file frontend. Say so plainly rather than inventing work.\n\n")
	b.WriteString("End your reply with a single JSON object and nothing after it:\n")
	b.WriteString(`{"decision":"refactor|ok","priority":"high|normal|low","verdict":"...","review":"..."}` + "\n")
	b.WriteString("- decision \"ok\": nothing to do, and review empty. Use it whenever the file is fine as it is.\n")
	b.WriteString("- verdict: one or two sentences for the maintainer: what this file has become, and whether it matters.\n")
	b.WriteString("- review: the plan for a coding agent, in Markdown: what to extract, where to, how to check nothing broke.\n")
	if lang == "en" {
		b.WriteString("Write verdict and review in English.\n")
	} else {
		b.WriteString("Write verdict and review in French.\n")
	}
	return b.String()
}

func fakeMetricReply(file HotFile) string {
	a := signalAnalysis{
		Decision: "refactor", Priority: "normal",
		Verdict: "Analyse simulée : `" + file.Path + "` concentre le travail du trimestre.",
		Review:  "- Extraire la moitié basse de `" + file.Path + "` dans un fichier voisin, puis relancer la vérification.",
	}
	raw, _ := json.Marshal(a)
	return "Voici mon analyse.\n```json\n" + string(raw) + "\n```"
}
