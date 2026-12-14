package server

// La fabrique : ce que Sillage fait sans qu'on le lui demande (voir
// docs/SPEC-FABRIQUE.md). Cinq réglages par projet, tous éteints par défaut,
// qui visent un seul goulot : la relecture humaine. Produire est devenu
// élastique, relire est resté le débit d'une personne, donc ajouter des agents
// n'accélère rien, ça allonge la file. La fabrique n'ajoute pas de production,
// elle fait varier le coût de relecture selon le risque.
//
// La ligne qu'elle ne franchit pas : accepter une tâche est une fusion locale,
// réversible et confinée à la machine ; livrer est la seule action sortante du
// produit et reste un geste humain confirmé (invariant 2 de CONTRIBUTING.md).
// La fabrique produit, corrige, mesure et accepte. Elle ne livre jamais.
//
// Ce fichier porte les réglages, l'encours, les motifs de refus, la fournée
// nocturne et l'acceptation par exception. La reprise automatique et la porte
// du budget de lecture sont dans check.go, où tourne la mesure.

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// factoryMaxRepair borne le réglage lui-même : au-delà de trois reprises,
	// un agent qui n'a pas réparé son travail ne le réparera pas, et chaque
	// tour coûte une exécution complète.
	factoryMaxRepair = 3

	// factoryMaxWip borne le réglage d'encours. Cent tâches à relire dans un
	// projet, c'est déjà une limite qui ne limite rien.
	factoryMaxWip = 100

	// nightDefaultMax : tâches démarrées par relève quand le projet n'a rien
	// choisi. Trois agents à la fois sur un portable, pas trente.
	nightDefaultMax = 3

	// nightInterval : la fenêtre de la fournée se mesure en heures, une relève
	// toutes les cinq minutes la sert largement. Ne fait rien, pas même une
	// lecture de l'état, tant qu'aucun projet n'a de fournée.
	nightInterval = 5 * time.Minute

	// factoryLessonsMax : motifs de refus transmis aux agents. Au-delà, ce
	// n'est plus une leçon, c'est au contexte du projet d'être écrit.
	factoryLessonsMax = 5

	// factoryLessonMax borne un motif : une ligne, pas un compte rendu.
	factoryLessonMax = 300
)

// factoryState porte ce qui tourne pour le compte de la fabrique : la fournée
// et le garde-fou de l'acceptation automatique.
type factoryState struct {
	mu   sync.Mutex
	stop chan struct{}
	// accepting marque les tâches dont l'acceptation automatique est en vol :
	// la fin de la vérification et celle du relecteur peuvent compléter les
	// conditions au même instant, et une tâche ne s'accepte qu'une fois.
	accepting map[string]bool
}

func newFactoryState() *factoryState {
	return &factoryState{accepting: map[string]bool{}}
}

// --- Réglages ---

// NormalizeFactory borne et nettoie les réglages reçus du client. Une valeur
// hors bornes est ramenée dans les bornes plutôt que refusée : ce sont des
// réglages de confort, pas un contrat d'API, et refuser un 99 laisserait
// l'utilisateur devant une erreur sans lui dire quoi écrire. Seules les deux
// durées, qui ont une syntaxe, sont rejetées quand elles n'en ont pas.
func NormalizeFactory(f Factory) (Factory, error) {
	f.Repair = clampInt(f.Repair, 0, factoryMaxRepair)
	f.Wip = clampInt(f.Wip, 0, factoryMaxWip)
	f.ReadBudget = strings.TrimSpace(f.ReadBudget)
	if f.ReadBudget != "" {
		if _, err := time.ParseDuration(f.ReadBudget); err != nil {
			return Factory{}, fmt.Errorf("readBudget must be a duration like 20m")
		}
	}
	night, err := normalizeNight(f.Night)
	if err != nil {
		return Factory{}, err
	}
	f.Night = night
	return f, nil
}

func normalizeNight(n Night) (Night, error) {
	n.From, n.To = strings.TrimSpace(n.From), strings.TrimSpace(n.To)
	n.Max = clampInt(n.Max, 0, 20)
	if n.From == "" && n.To == "" {
		return Night{Max: n.Max}, nil
	}
	if _, err := parseClock(n.From); err != nil {
		return Night{}, fmt.Errorf("night.from must be a time like 23:00")
	}
	if _, err := parseClock(n.To); err != nil {
		return Night{}, fmt.Errorf("night.to must be a time like 07:00")
	}
	return n, nil
}

func clampInt(v, min, max int) int {
	switch {
	case v < min:
		return min
	case v > max:
		return max
	}
	return v
}

// parseClock lit une heure locale "HH:MM" en minutes depuis minuit.
func parseClock(s string) (int, error) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, fmt.Errorf("invalid time")
	}
	hours, err := strconv.Atoi(strings.TrimSpace(h))
	if err != nil || hours < 0 || hours > 23 {
		return 0, fmt.Errorf("invalid hour")
	}
	minutes, err := strconv.Atoi(strings.TrimSpace(m))
	if err != nil || minutes < 0 || minutes > 59 {
		return 0, fmt.Errorf("invalid minute")
	}
	return hours*60 + minutes, nil
}

// Open dit si now (heure locale) est dans la fenêtre de la fournée. Une fenêtre
// dont le début est après la fin traverse minuit, qui est le cas ordinaire :
// 23:00 → 07:00.
func (n Night) Open(now time.Time) bool {
	from, err := parseClock(n.From)
	if err != nil {
		return false
	}
	to, err := parseClock(n.To)
	if err != nil {
		return false
	}
	if from == to {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if from < to {
		return cur >= from && cur < to
	}
	return cur >= from || cur < to
}

// batch rend le nombre de tâches démarrées par relève.
func (n Night) batch() int {
	if n.Max <= 0 {
		return nightDefaultMax
	}
	return n.Max
}

// SetProjectFactory enregistre les réglages de fabrique d'un projet.
func (s *Store) SetProjectFactory(id string, f Factory) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[id]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	p.Factory = f
	s.Projects[id] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// --- Encours ---

// ReviewLoad compte les tâches d'un projet qui attendent un humain : à relire,
// ou en train d'être travaillées (elles arriveront). Une tâche dont le binôme
// est en train de relire compte comme les autres : elle finira devant l'humain.
func (s *Store) ReviewLoad(projectID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.Tasks {
		if t.ProjectID != projectID {
			continue
		}
		if t.Status == "review" || t.Status == "running" {
			n++
		}
	}
	return n
}

// WipExceeded dit si le projet a atteint sa limite d'encours, et avec combien
// de tâches. Un projet sans limite n'est jamais saturé.
func (s *Store) WipExceeded(projectID string) (int, bool) {
	p, ok := s.GetProject(projectID)
	if !ok || p.Factory.Wip <= 0 {
		return 0, false
	}
	load := s.ReviewLoad(projectID)
	return load, load >= p.Factory.Wip
}

// wipError : le message rendu au client quand l'encours est saturé. En anglais
// et court, comme toutes les erreurs de l'API ; le frontend le remplace par sa
// propre phrase.
func wipError(load, limit int) string {
	return fmt.Sprintf("work in progress limit reached (%d of %d waiting for review)", load, limit)
}

// --- Motifs de refus ---

// ProjectLessons rend les derniers motifs de refus du projet, du plus récent au
// plus ancien, prêts à accompagner le contexte transmis aux agents. Vide si
// personne n'a jamais écrit de motif.
//
// C'est la boucle de rétroaction la plus courte possible : pas d'agent de
// synthèse, pas de proposition à valider. L'humain écrit la leçon au moment où
// il refuse, donc au moment où il est le plus précis, et elle part telle quelle.
func (s *Store) ProjectLessons(projectID string) string {
	s.mu.Lock()
	tasks := make([]Task, 0, len(s.Tasks))
	for _, t := range s.Tasks {
		if t.ProjectID == projectID && t.Status == "cancelled" && strings.TrimSpace(t.CancelReason) != "" {
			tasks = append(tasks, t)
		}
	}
	s.mu.Unlock()
	if len(tasks) == 0 {
		return ""
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt) })
	if len(tasks) > factoryLessonsMax {
		tasks = tasks[:factoryLessonsMax]
	}
	var b strings.Builder
	b.WriteString("Work rejected on this project, and why. These are the human's own words, most recent first: read them as constraints, not as history.\n")
	for _, t := range tasks {
		fmt.Fprintf(&b, "- %s: %s\n", t.Title, truncate(strings.TrimSpace(t.CancelReason), factoryLessonMax))
	}
	return strings.TrimRight(b.String(), "\n")
}

// --- Acceptation par exception ---

// factoryAcceptable énonce la règle, et elle tient dans une phrase : une tâche
// s'accepte sans l'humain si le projet l'a demandé, si son relecteur a approuvé
// le travail courant, et si toutes ses portes sont vertes sur ce même travail.
//
// Pas de score composite, pas de périmètre de fichiers : exiger un second
// regard est une garantie plus solide qu'une liste de chemins, qui se contourne
// au premier refactoring. L'exigence d'empreinte est ce qui empêche une
// approbation d'hier de valider le code d'aujourd'hui.
func factoryAcceptable(task Task, project Project) bool {
	if !project.Factory.AutoAccept || task.Status != "review" {
		return false
	}
	if task.Rebasing || task.Checking || task.WorkSha == "" {
		return false
	}
	if task.FilesCount == 0 && task.CommitsCount == 0 {
		return false // rien à fusionner
	}
	if task.ReviewerID == "" || task.Peer == nil || task.Peer.Running {
		return false
	}
	if task.Peer.Verdict != "approve" || task.Peer.Sha != task.WorkSha {
		return false
	}
	if len(task.Checks) == 0 {
		return false // aucune porte n'a mesuré ce travail
	}
	for _, c := range task.Checks {
		if !c.Ok || c.Sha != task.WorkSha {
			return false
		}
	}
	return true
}

// factoryAutoAccept fusionne la tâche dans la branche de son chantier si les
// conditions tiennent. Appelée par le Runner (hook posé par NewServer) à la fin
// d'une vérification et à la fin d'une relecture de binôme, les deux moments où
// la dernière condition peut tomber.
//
// Toujours depuis une goroutine à soi : l'acceptation annule la vérification et
// le relecteur de la tâche, et les attend.
func (s *Server) factoryAutoAccept(taskID string) {
	task, ok := s.store.GetTask(taskID)
	if !ok {
		return
	}
	project, ok := s.store.GetProject(task.ProjectID)
	if !ok || !factoryAcceptable(task, project) {
		return
	}
	cardBranch, ok := s.store.GetCardBranch(task.CardID, task.RepoName)
	if !ok {
		return // chantier sans branche sur ce dépôt : l'humain tranchera
	}

	s.factory.mu.Lock()
	if s.factory.accepting[taskID] {
		s.factory.mu.Unlock()
		return
	}
	s.factory.accepting[taskID] = true
	s.factory.mu.Unlock()
	defer func() {
		s.factory.mu.Lock()
		delete(s.factory.accepting, taskID)
		s.factory.mu.Unlock()
	}()

	// Relu sous le garde : la tâche a pu être acceptée, refusée ou relancée
	// pendant que l'on prenait le verrou.
	if task, ok = s.store.GetTask(taskID); !ok || !factoryAcceptable(task, project) {
		return
	}
	w := &silentWriter{}
	s.acceptTaskInto(w, task, cardBranch, true)
	if w.status >= 300 {
		// Conflit de fusion, worktree sale : acceptTaskInto a déjà écrit ce
		// qu'il fallait dans le fil (marqueur, demande de rebase à l'agent).
		// La tâche reste à relire, et l'humain la verra.
		s.runner.handBack(taskID)
	}
}

// silentWriter est un http.ResponseWriter jetable : il permet d'appeler le
// chemin d'acceptation ordinaire (commit, rebase, fast-forward, marqueurs,
// rebase des tâches sœurs, démarrage des dépendantes) sans en dupliquer une
// ligne. Seul le code de statut est retenu.
type silentWriter struct {
	status int
	header http.Header
}

func (w *silentWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *silentWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(b), nil
}

func (w *silentWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

// --- La fournée ---

// startFactory arme la fournée nocturne. Ne lit l'état que toutes les cinq
// minutes, et ne fait rien tant qu'aucun projet n'a de fenêtre.
func (s *Server) startFactory() {
	s.factory.mu.Lock()
	if s.factory.stop != nil {
		s.factory.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.factory.stop = stop
	s.factory.mu.Unlock()

	go func() {
		ticker := time.NewTicker(nightInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			s.nightShift(time.Now())
		}
	}()
}

func (s *Server) stopFactory() {
	s.factory.mu.Lock()
	defer s.factory.mu.Unlock()
	if s.factory.stop == nil {
		return
	}
	close(s.factory.stop)
	s.factory.stop = nil
}

// nightShift démarre les tâches armées pour la nuit des projets dont la fenêtre
// est ouverte. L'humain a validé ces tâches en les créant ; il en a seulement
// différé l'exécution, et la règle « jamais d'agent sur une tâche que personne
// n'a validée » (plan.go) reste entière.
//
// Deux plafonds : la fournée du projet (Night.Max) et son encours (Factory.Wip),
// parce qu'une nuit qui remplit la file de relecture n'a rien résolu.
func (s *Server) nightShift(now time.Time) int {
	started := 0
	for _, project := range s.store.NightProjects() {
		night := project.Factory.Night
		if !night.Open(now) {
			continue
		}
		budget := night.batch()
		for _, task := range s.store.NightQueue(project.ID) {
			if budget <= 0 {
				break
			}
			if _, full := s.store.WipExceeded(project.ID); full {
				break
			}
			// startWaitingTask désarme l'attente, rejoue le worktree sur la
			// pointe du chantier et lance l'agent avec le prompt mémorisé.
			if err := s.startWaitingTask(task); err != nil {
				continue
			}
			budget--
			started++
		}
	}
	return started
}

// NightProjects rend les projets dont la fournée est réglée.
func (s *Store) NightProjects() []Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Project
	for _, p := range s.Projects {
		if p.Factory.Night.From != "" {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) < idNum(out[j].ID) })
	return out
}

// NightQueue rend les tâches d'un projet armées pour la nuit, les plus
// anciennes d'abord : une tâche qui attend depuis deux nuits passe devant.
// Une tâche qui attend aussi une autre tâche n'en fait pas partie : sa
// dépendance décide de son tour, pas l'heure.
func (s *Store) NightQueue(projectID string) []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	var queue []Task
	for _, t := range s.Tasks {
		if t.ProjectID == projectID && t.Status == "waiting" && t.WaitsForNight && t.WaitsForTaskID == "" {
			queue = append(queue, t)
		}
	}
	sort.Slice(queue, func(i, j int) bool { return queue[i].UpdatedAt.Before(queue[j].UpdatedAt) })
	return queue
}

// handleFactoryNightRun déclenche une relève de fournée à la main, sans
// attendre l'heure : le seul moyen d'éprouver un réglage de nuit sans veiller.
func (s *Server) handleFactoryNightRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	id := r.PathValue("id")
	project, ok := s.store.GetProject(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	started := 0
	budget := project.Factory.Night.batch()
	for _, task := range s.store.NightQueue(id) {
		if budget <= 0 {
			break
		}
		load, full := s.store.WipExceeded(id)
		if full {
			// Ce qui a démarré a démarré : on s'arrête là, et on ne le dit en
			// erreur que si la relève n'a rien pu lancer du tout.
			if started == 0 {
				writeError(w, http.StatusConflict, wipError(load, project.Factory.Wip))
				return
			}
			break
		}
		if err := s.startWaitingTask(task); err != nil {
			continue
		}
		budget--
		started++
	}
	writeJSON(w, http.StatusOK, map[string]int{"started": started})
}

// factoryContext assemble ce que la fabrique ajoute au contexte d'un projet :
// les motifs des refus récents, puis le journal des décisions. Les deux se
// recoupent sur les refus récents, et c'est voulu : les motifs sont les mots
// exacts des cinq derniers, le journal porte ce que l'humain a gardé et réécrit.
// Appelé à chaque exécution d'agent (runner.go).
func (r *Runner) factoryContext(projectID string) string {
	return joinNonEmpty(r.store.ProjectLessons(projectID), r.store.decisionsContext(projectID))
}
