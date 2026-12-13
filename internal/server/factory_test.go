package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain éteint le plan de relecture pour toute la suite : cribelo est un
// binaire tiers, il peut être installé sur la machine du développeur et absent
// de la CI, et une porte qui apparaît selon le PATH rendrait les tests des
// autres fichiers non reproductibles. Les tests du plan posent leur propre
// script (voir stubCribelo).
func TestMain(m *testing.M) {
	cribeloBin = ""
	os.Exit(m.Run())
}

func TestNormalizeFactoryClampsAndValidates(t *testing.T) {
	got, err := NormalizeFactory(Factory{Repair: 99, Wip: -4, ReadBudget: " 20m ", Night: Night{From: "23:00", To: "7:00", Max: 50}})
	if err != nil {
		t.Fatalf("NormalizeFactory: %v", err)
	}
	if got.Repair != factoryMaxRepair {
		t.Errorf("Repair devrait être ramené à %d, reçu %d", factoryMaxRepair, got.Repair)
	}
	if got.Wip != 0 {
		t.Errorf("Wip négatif devrait valoir 0, reçu %d", got.Wip)
	}
	if got.ReadBudget != "20m" {
		t.Errorf("ReadBudget devrait être nettoyé, reçu %q", got.ReadBudget)
	}
	if got.Night.Max != 20 {
		t.Errorf("Night.Max devrait être plafonné à 20, reçu %d", got.Night.Max)
	}

	if _, err := NormalizeFactory(Factory{ReadBudget: "vingt minutes"}); err == nil {
		t.Error("un budget de lecture qui n'est pas une durée doit être refusé")
	}
	if _, err := NormalizeFactory(Factory{Night: Night{From: "minuit", To: "07:00"}}); err == nil {
		t.Error("une heure de fournée illisible doit être refusée")
	}
	// Une fenêtre vide n'est pas une erreur : c'est une fournée éteinte.
	if got, err := NormalizeFactory(Factory{}); err != nil || got.Night.From != "" {
		t.Errorf("une fabrique vide doit passer telle quelle, reçu %+v (%v)", got, err)
	}
}

// TestProjectPatchSavesFactory : les réglages arrivent par le PATCH du projet,
// normalisés puis persistés. Une heure illisible refuse tout le PATCH plutôt
// que d'enregistrer la moitié des réglages.
func TestProjectPatchSavesFactory(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	factory := map[string]any{
		"repair": 9, "wip": 4, "readBudget": " 20m ", "autoAccept": true,
		"night": map[string]any{"from": "23:00", "to": "07:00", "max": 2},
	}
	rec := f.patchProject(t, map[string]any{"factory": factory})
	if rec.Code != http.StatusOK {
		t.Fatalf("200 attendu, reçu %d : %s", rec.Code, rec.Body.String())
	}
	got, _ := f.srv.store.GetProject(f.project.ID)
	want := Factory{Repair: factoryMaxRepair, Wip: 4, ReadBudget: "20m", AutoAccept: true,
		Night: Night{From: "23:00", To: "07:00", Max: 2}}
	if got.Factory != want {
		t.Fatalf("réglages enregistrés = %+v, attendu %+v", got.Factory, want)
	}

	factory["night"] = map[string]any{"from": "minuit", "to": "07:00"}
	if rec := f.patchProject(t, map[string]any{"factory": factory}); rec.Code != http.StatusBadRequest {
		t.Fatalf("400 attendu sur une heure illisible, reçu %d : %s", rec.Code, rec.Body.String())
	}
	if again, _ := f.srv.store.GetProject(f.project.ID); again.Factory != want {
		t.Errorf("un PATCH refusé ne doit rien changer, reçu %+v", again.Factory)
	}
}

// TestNightWindowCrossesMidnight : le cas ordinaire d'une fournée est une
// fenêtre qui traverse minuit (23:00 → 07:00).
func TestNightWindowCrossesMidnight(t *testing.T) {
	night := Night{From: "23:00", To: "07:00"}
	at := func(h, m int) time.Time { return time.Date(2026, 3, 4, h, m, 0, 0, time.Local) }
	cases := []struct {
		h, m int
		open bool
	}{
		{23, 0, true}, {23, 30, true}, {0, 15, true}, {6, 59, true},
		{7, 0, false}, {12, 0, false}, {22, 59, false},
	}
	for _, c := range cases {
		if got := night.Open(at(c.h, c.m)); got != c.open {
			t.Errorf("%02d:%02d : ouvert=%v, attendu %v", c.h, c.m, got, c.open)
		}
	}
	// Une fenêtre dans la journée reste une fenêtre.
	if day := (Night{From: "09:00", To: "18:00"}); !day.Open(at(10, 0)) || day.Open(at(20, 0)) {
		t.Error("une fenêtre de jour doit s'ouvrir le jour seulement")
	}
	// Sans fenêtre, jamais.
	if (Night{}).Open(at(3, 0)) {
		t.Error("une fournée sans fenêtre ne s'ouvre jamais")
	}
	// Début et fin confondus : une fenêtre de durée nulle, pas une fenêtre de
	// vingt-quatre heures.
	if (Night{From: "08:00", To: "08:00"}).Open(at(8, 0)) {
		t.Error("une fenêtre de durée nulle ne s'ouvre pas")
	}
}

func TestFactoryBatchDefaults(t *testing.T) {
	if got := (Night{}).batch(); got != nightDefaultMax {
		t.Errorf("une fournée sans plafond doit valoir %d, reçu %d", nightDefaultMax, got)
	}
	if got := (Night{Max: 1}).batch(); got != 1 {
		t.Errorf("le plafond du projet doit primer, reçu %d", got)
	}
}

// TestReviewLoadAndWipLimit : l'encours compte ce qui arrivera devant l'humain,
// et un projet sans limite n'est jamais saturé.
func TestReviewLoadAndWipLimit(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	project, err := store.AddProject("demo", "", "", []Repo{{Name: "demo", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	card, err := store.AddCard(project.ID, "chantier", "", "")
	if err != nil {
		t.Fatalf("AddCard: %v", err)
	}
	mkTask := func(status string) {
		id, ref := store.ReserveTaskID()
		if _, err := store.CreateTask(id, ref, card.ID, project.ID, "t", "echo", "b", "main", "", "demo"); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		if _, err := store.UpdateTask(id, func(tk *Task) { tk.Status = status }); err != nil {
			t.Fatalf("UpdateTask: %v", err)
		}
	}
	mkTask("review")
	mkTask("running")
	mkTask("accepted")
	mkTask("cancelled")

	if load := store.ReviewLoad(project.ID); load != 2 {
		t.Errorf("l'encours devrait être 2 (review + running), reçu %d", load)
	}
	if _, full := store.WipExceeded(project.ID); full {
		t.Error("un projet sans limite n'est jamais saturé")
	}
	if _, err := store.SetProjectFactory(project.ID, Factory{Wip: 2}); err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	load, full := store.WipExceeded(project.ID)
	if !full || load != 2 {
		t.Errorf("limite atteinte attendue à 2/2, reçu load=%d full=%v", load, full)
	}
}

// TestProjectLessonsKeepsRecentReasons : les motifs de refus partent dans le
// contexte des agents, les plus récents d'abord et plafonnés.
func TestProjectLessonsKeepsRecentReasons(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	project, err := store.AddProject("demo", "", "", []Repo{{Name: "demo", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	card, err := store.AddCard(project.ID, "chantier", "", "")
	if err != nil {
		t.Fatalf("AddCard: %v", err)
	}
	refuse := func(title, reason string) {
		id, ref := store.ReserveTaskID()
		if _, err := store.CreateTask(id, ref, card.ID, project.ID, title, "echo", "b", "main", "", "demo"); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		if _, err := store.UpdateTask(id, func(tk *Task) {
			tk.Status = "cancelled"
			tk.CancelReason = reason
		}); err != nil {
			t.Fatalf("UpdateTask: %v", err)
		}
		// UpdatedAt a la précision du nanoseconde, mais deux écritures dans la
		// même boucle peuvent tomber sur la même valeur selon l'horloge.
		time.Sleep(time.Millisecond)
	}
	if got := store.ProjectLessons(project.ID); got != "" {
		t.Errorf("sans refus motivé, aucune leçon : reçu %q", got)
	}
	for i := 0; i < factoryLessonsMax+2; i++ {
		refuse("tâche", "motif "+string(rune('a'+i)))
	}
	// Un refus sans motif n'apprend rien et ne doit pas prendre une place.
	refuse("muette", "")

	lessons := store.ProjectLessons(project.ID)
	if n := strings.Count(lessons, "\n- "); n != factoryLessonsMax {
		t.Errorf("%d motifs attendus, reçu %d dans %q", factoryLessonsMax, n, lessons)
	}
	if !strings.Contains(lessons, "motif g") || strings.Contains(lessons, "motif a") {
		t.Errorf("les motifs les plus récents doivent être gardés : %q", lessons)
	}
	if strings.Contains(lessons, "muette") {
		t.Errorf("un refus sans motif ne doit pas apparaître : %q", lessons)
	}
}

// TestFactoryAcceptableRule énonce la règle en cas de test : le projet le
// demande, le relecteur a approuvé le travail courant, toutes les portes sont
// vertes sur ce même travail.
func TestFactoryAcceptableRule(t *testing.T) {
	const sha = "abc123"
	green := []Check{{Label: "go test", Ok: true, Sha: sha}}
	base := Task{
		Status: "review", WorkSha: sha, FilesCount: 1,
		ReviewerID: "muse", Peer: &PeerReview{Verdict: "approve", Sha: sha},
		Checks: green,
	}
	on := Project{Factory: Factory{AutoAccept: true}}

	if !factoryAcceptable(base, on) {
		t.Fatal("les quatre conditions tiennent, la tâche devrait s'accepter")
	}
	if factoryAcceptable(base, Project{}) {
		t.Error("un projet qui n'a rien demandé n'accepte rien tout seul")
	}

	reject := func(name string, mutate func(tk *Task)) {
		t.Helper()
		task := base
		task.Checks = append([]Check{}, green...)
		mutate(&task)
		if factoryAcceptable(task, on) {
			t.Errorf("%s : la tâche ne devrait pas s'accepter toute seule", name)
		}
	}
	reject("tâche pas en revue", func(tk *Task) { tk.Status = "running" })
	reject("rebase en cours", func(tk *Task) { tk.Rebasing = true })
	reject("vérification en cours", func(tk *Task) { tk.Checking = true })
	reject("travail sans empreinte", func(tk *Task) { tk.WorkSha = "" })
	reject("rien à fusionner", func(tk *Task) { tk.FilesCount, tk.CommitsCount = 0, 0 })
	reject("sans relecteur", func(tk *Task) { tk.ReviewerID = "" })
	reject("relecteur au travail", func(tk *Task) { tk.Peer = &PeerReview{Verdict: "approve", Sha: sha, Running: true} })
	reject("relecteur sans verdict", func(tk *Task) { tk.Peer = nil })
	reject("relecteur qui refuse", func(tk *Task) { tk.Peer = &PeerReview{Verdict: "changes", Sha: sha} })
	reject("verdict sur un code périmé", func(tk *Task) { tk.Peer = &PeerReview{Verdict: "approve", Sha: "vieux"} })
	reject("aucune porte", func(tk *Task) { tk.Checks = nil })
	reject("porte rouge", func(tk *Task) { tk.Checks = []Check{{Ok: false, Sha: sha}} })
	reject("porte périmée", func(tk *Task) { tk.Checks = []Check{{Ok: true, Sha: "vieux"}} })
	reject("une porte sur deux", func(tk *Task) { tk.Checks = append(tk.Checks, Check{Kind: "read", Ok: false, Sha: sha}) })
}

// TestFactoryAutoAcceptMergesIntoWorkstream : bout en bout, une tâche verte et
// approuvée entre dans la branche du chantier sans que personne ne clique, et
// le fil le dit.
func TestFactoryAutoAcceptMergesIntoWorkstream(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	if _, err := f.srv.store.SetProjectFactory(f.project.ID, Factory{AutoAccept: true}); err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	id, cb := f.addTask(t, "Ajoute un garde", "garde.go", "package main\n")
	sha := WorkFingerprint(mustTask(t, f, id).WorktreeDir, mustTask(t, f, id).Base)
	if sha == "" {
		t.Fatal("empreinte de travail vide")
	}
	if _, err := f.srv.store.UpdateTask(id, func(tk *Task) {
		tk.WorkSha = sha
		tk.ReviewerID = "muse"
		tk.Peer = &PeerReview{Verdict: "approve", Sha: sha}
		tk.Checks = []Check{{Label: "go test ./...", Ok: true, Sha: sha}}
	}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	f.srv.factoryAutoAccept(id)

	task := mustTask(t, f, id)
	if task.Status != "accepted" {
		t.Fatalf("la tâche devrait être acceptée, statut %q", task.Status)
	}
	msgs := f.srv.store.GetMessages(id)
	if len(msgs) == 0 || msgs[len(msgs)-1].Text != "[factory-accepted:"+cb.Branch+"]" {
		t.Fatalf("le fil doit porter le marqueur de la fabrique, reçu %+v", msgs)
	}
	if !IsBranchMergedInto(cb.WorktreeDir, task.Branch, cb.Branch) {
		t.Error("la branche de la tâche devrait être contenue dans celle du chantier")
	}
	// Livrer reste humain : le dépôt distant n'a pas vu passer une référence.
	if out, err := runGit(f.bare, gitDefaultTimeout, "for-each-ref", "--format=%(refname)"); err != nil {
		t.Fatalf("for-each-ref: %v", err)
	} else if strings.TrimSpace(out) != "" {
		t.Errorf("la fabrique ne doit jamais rien envoyer sur le dépôt distant, refs trouvées : %q", out)
	}
}

// TestFactoryAutoAcceptRefusesWithoutReviewer : sans second regard, la tâche
// reste à relire par un humain, même toutes portes vertes.
func TestFactoryAutoAcceptRefusesWithoutReviewer(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	if _, err := f.srv.store.SetProjectFactory(f.project.ID, Factory{AutoAccept: true}); err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	id, _ := f.addTask(t, "Sans binôme", "seul.go", "package main\n")
	task := mustTask(t, f, id)
	sha := WorkFingerprint(task.WorktreeDir, task.Base)
	if _, err := f.srv.store.UpdateTask(id, func(tk *Task) {
		tk.WorkSha = sha
		tk.Checks = []Check{{Label: "go test ./...", Ok: true, Sha: sha}}
	}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	f.srv.factoryAutoAccept(id)

	if got := mustTask(t, f, id).Status; got != "review" {
		t.Fatalf("la tâche devrait rester à relire, statut %q", got)
	}
}

// TestWipLimitRefusesNewTask : un projet saturé refuse de lancer, et le dit.
func TestWipLimitRefusesNewTask(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	if _, err := f.srv.store.SetProjectFactory(f.project.ID, Factory{Wip: 1}); err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	f.addTask(t, "Première", "un.go", "package main\n")

	body := map[string]any{"cardId": f.card.ID, "title": "Deuxième", "agentId": "echo"}
	rec := f.post(t, "/api/tasks", body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("409 attendu sur un projet saturé, reçu %d : %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "work in progress limit") {
		t.Errorf("le message doit nommer la limite, reçu %s", rec.Body.String())
	}

	// La même tâche armée pour la nuit passe : elle ne lance rien maintenant.
	body["night"] = true
	if rec := f.post(t, "/api/tasks", body); rec.Code != http.StatusOK {
		t.Fatalf("une tâche de nuit ne doit pas être refusée, reçu %d : %s", rec.Code, rec.Body.String())
	}
}

// TestNightShiftStartsArmedTasksInWindow : la fournée démarre ce qui l'attend,
// seulement dans sa fenêtre, et dans la limite de son plafond.
func TestNightShiftStartsArmedTasksInWindow(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	if _, err := f.srv.store.SetProjectFactory(f.project.ID, Factory{Night: Night{From: "23:00", To: "07:00", Max: 1}}); err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	first := f.armNightTask(t, "Nuit 1")
	f.armNightTask(t, "Nuit 2")

	noon := time.Date(2026, 3, 4, 12, 0, 0, 0, time.Local)
	if started := f.srv.nightShift(noon); started != 0 {
		t.Fatalf("hors fenêtre, rien ne démarre, reçu %d", started)
	}
	if got := mustTask(t, f, first).Status; got != "waiting" {
		t.Fatalf("la tâche devrait encore attendre, statut %q", got)
	}

	night := time.Date(2026, 3, 4, 23, 30, 0, 0, time.Local)
	if started := f.srv.nightShift(night); started != 1 {
		t.Fatalf("le plafond de la fournée est 1, reçu %d démarrage(s)", started)
	}
	task := mustTask(t, f, first)
	if task.WaitsForNight {
		t.Error("une tâche démarrée n'attend plus la nuit")
	}
	if task.Status == "waiting" {
		t.Errorf("la tâche la plus ancienne devrait avoir démarré, statut %q", task.Status)
	}
	if _, err := f.srv.runner.Interrupt(first); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	f.srv.runner.waitTasks()
}

// TestNightAndTaskDependencyAreExclusive : les deux attentes ne se combinent
// pas, sinon personne ne sait qui décide du départ.
func TestNightAndTaskDependencyAreExclusive(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	id, _ := f.addTask(t, "Première", "un.go", "package main\n")
	rec := f.post(t, "/api/tasks", map[string]any{
		"cardId": f.card.ID, "title": "Deuxième", "agentId": "echo",
		"night": true, "waitsForTaskId": id,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("400 attendu, reçu %d : %s", rec.Code, rec.Body.String())
	}
}

// TestCancelKeepsReason : refuser avec un motif le garde sur la tâche, d'où il
// repart vers les agents du projet.
func TestCancelKeepsReason(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	id, _ := f.addTask(t, "À refuser", "non.go", "package main\n")

	rec := f.post(t, "/api/tasks/"+id+"/cancel", map[string]any{"reason": "ne lit pas le contexte du projet"})
	if rec.Code != http.StatusOK {
		t.Fatalf("200 attendu, reçu %d : %s", rec.Code, rec.Body.String())
	}
	task := mustTask(t, f, id)
	if task.Status != "cancelled" {
		t.Fatalf("statut attendu cancelled, reçu %q", task.Status)
	}
	if task.CancelReason != "ne lit pas le contexte du projet" {
		t.Fatalf("motif attendu, reçu %q", task.CancelReason)
	}
	if lessons := f.srv.store.ProjectLessons(f.project.ID); !strings.Contains(lessons, "ne lit pas le contexte") {
		t.Errorf("le motif devrait partir dans le contexte des agents, reçu %q", lessons)
	}
}

// TestFactoryRepairRelaunchesAgent : une porte d'exécution rouge renvoie
// l'agent au travail sans déranger personne, et le fil le dit.
func TestFactoryRepairRelaunchesAgent(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	project, err := f.srv.store.SetProjectFactory(f.project.ID, Factory{Repair: 1})
	if err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	id, _ := f.addTask(t, "Casse les tests", "casse.go", "package main\n")
	red := []Check{{Label: "go test ./...", Ok: false, Reason: "exit 1", Output: "FAIL ./internal/server", Sha: "sha1"}}

	if !f.srv.runner.maybeRepair(mustTask(t, f, id), project, red) {
		t.Fatal("la première reprise devrait partir")
	}
	// startQueued part dans sa propre goroutine : attendre que l'agent soit
	// réellement lancé, puis l'arrêter (ce test ne juge pas son travail).
	waitUntil(t, "l'agent repart", func() bool { return f.srv.runner.IsRunning(id) })
	if _, err := f.srv.runner.Interrupt(id); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	f.srv.runner.waitTasks()

	task := mustTask(t, f, id)
	if task.Repairs != 1 {
		t.Errorf("une reprise comptée attendue, reçu %d", task.Repairs)
	}
	var markers []string
	for _, m := range f.srv.store.GetMessages(id) {
		if isMarkerMessage(m.Text) {
			markers = append(markers, m.Text)
		}
	}
	if len(markers) == 0 || markers[0] != "[repair:1]" {
		t.Errorf("le fil devrait porter [repair:1], reçu %v", markers)
	}

	// Deuxième tour : le crédit est épuisé, la main revient à l'humain.
	if f.srv.runner.maybeRepair(mustTask(t, f, id), project, red) {
		t.Fatal("la reprise ne devrait pas repartir au-delà de la limite")
	}
	msgs := f.srv.store.GetMessages(id)
	if last := msgs[len(msgs)-1]; last.Text != "[repair-limit:1]" {
		t.Errorf("marqueur de limite attendu, reçu %q", last.Text)
	}
	// Le marqueur ne se répète pas à chaque vérification relancée.
	before := len(f.srv.store.GetMessages(id))
	f.srv.runner.maybeRepair(mustTask(t, f, id), project, red)
	if after := len(f.srv.store.GetMessages(id)); after != before {
		t.Errorf("le marqueur de limite ne doit pas se répéter (%d puis %d)", before, after)
	}
}

// TestFactoryRepairLeavesOtherCasesAlone : la reprise ne se déclenche pas sans
// réglage, ni sur une porte verte, ni sur le budget de lecture, ni sur une
// mesure annulée.
func TestFactoryRepairLeavesOtherCasesAlone(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	id, _ := f.addTask(t, "Rien à réparer", "ok.go", "package main\n")
	task := mustTask(t, f, id)
	off, _ := f.srv.store.GetProject(f.project.ID)
	on, err := f.srv.store.SetProjectFactory(f.project.ID, Factory{Repair: 2})
	if err != nil {
		t.Fatalf("SetProjectFactory: %v", err)
	}
	red := []Check{{Label: "go test", Ok: false, Reason: "exit 1"}}

	cases := []struct {
		name    string
		project Project
		gates   []Check
	}{
		{"sans réglage", off, red},
		{"porte verte", on, []Check{{Label: "go test", Ok: true}}},
		{"budget de lecture dépassé", on, []Check{{Kind: "read", Label: "cribelo", Ok: false, Reason: "over 20m"}}},
		{"mesure annulée", on, []Check{{Label: "go test", Ok: false, Reason: "cancelled"}}},
		{"aucune porte", on, nil},
	}
	for _, c := range cases {
		if f.srv.runner.maybeRepair(task, c.project, c.gates) {
			t.Errorf("%s : aucune reprise ne devrait partir", c.name)
		}
	}
	if got := mustTask(t, f, id).Repairs; got != 0 {
		t.Errorf("aucune reprise comptée attendue, reçu %d", got)
	}
}

// TestReadPlanCheckIsAGateAndAPlan : la sortie de cribelo est gardée telle
// quelle (le plan), et son code de retour est la porte. Un faux binaire tient
// le rôle : le vrai n'est pas une dépendance de la suite de tests.
func TestReadPlanCheckIsAGateAndAPlan(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge", Target: "main"})
	id, _ := f.addTask(t, "Plan", "plan.go", "package main\n")
	task := mustTask(t, f, id)

	t.Run("budget tenu", func(t *testing.T) {
		stubCribelo(t, "echo 'cribelo · 4 min of reading'\nexit 0\n")
		c, ok := readPlanCheck(t.Context(), task, "20m", "sha1")
		if !ok {
			t.Fatal("un plan produit doit remonter")
		}
		if c.Kind != "read" || !c.Ok {
			t.Fatalf("porte verte attendue, reçu %+v", c)
		}
		if !strings.Contains(c.Output, "4 min of reading") {
			t.Errorf("le plan doit être gardé tel quel, reçu %q", c.Output)
		}
		if !strings.Contains(c.Label, "--fail-over 20m") {
			t.Errorf("le libellé doit porter le budget, reçu %q", c.Label)
		}
	})

	t.Run("budget dépassé", func(t *testing.T) {
		stubCribelo(t, "echo 'Gate: failed'\nexit 1\n")
		c, ok := readPlanCheck(t.Context(), task, "20m", "sha1")
		if !ok {
			t.Fatal("un plan produit doit remonter")
		}
		if c.Ok {
			t.Error("exit 1 est la porte : elle doit être rouge")
		}
		if c.Reason != "over 20m" {
			t.Errorf("raison attendue « over 20m », reçu %q", c.Reason)
		}
	})

	t.Run("sans budget, pas de porte", func(t *testing.T) {
		// Même si cribelo sort en erreur pour ses propres raisons
		// (.cribelo.yaml porte ses règles), sans budget Sillage ne rend aucun
		// verdict : le texte reste un plan.
		stubCribelo(t, "echo 'cribelo · 4 min of reading'\nexit 1\n")
		c, ok := readPlanCheck(t.Context(), task, "", "sha1")
		if !ok || !c.Ok {
			t.Errorf("sans budget la porte reste verte, reçu %+v", c)
		}
		if strings.Contains(c.Label, "fail-over") {
			t.Errorf("sans budget, aucun --fail-over, reçu %q", c.Label)
		}
	})

	t.Run("rien à dire", func(t *testing.T) {
		stubCribelo(t, "exit 0\n")
		if _, ok := readPlanCheck(t.Context(), task, "20m", "sha1"); ok {
			t.Error("sans texte, il n'y a pas de plan et donc pas de porte")
		}
	})

	t.Run("cribelo en panne", func(t *testing.T) {
		stubCribelo(t, "echo 'unknown flag'\nexit 2\n")
		c, ok := readPlanCheck(t.Context(), task, "20m", "sha1")
		if !ok {
			t.Fatal("le texte reste un plan")
		}
		if !c.Ok {
			t.Error("un code de sortie inattendu n'est pas un verdict sur le travail")
		}
	})
}

// stubCribelo remplace le binaire du plan de relecture par un script, le temps
// d'un test.
func stubCribelo(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "cribelo-stub")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatalf("écriture du script : %v", err)
	}
	previous := cribeloBin
	cribeloBin = path
	t.Cleanup(func() { cribeloBin = previous })
}

// --- Aides locales ---

// waitUntil attend qu'une condition devienne vraie, pour les effets qui
// partent dans leur propre goroutine (startQueued, fournée).
func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("délai dépassé en attendant : %s", what)
}

func mustTask(t *testing.T, f *deliveryFixture, id string) Task {
	t.Helper()
	task, ok := f.srv.store.GetTask(id)
	if !ok {
		t.Fatalf("tâche %s introuvable", id)
	}
	return task
}

// post joue une requête sur le routage complet du serveur du fixture, qui n'a
// pas de mot de passe : pas de session à ouvrir, mais le Content-Type est
// obligatoire comme en vrai (voir withMiddleware).
func (f *deliveryFixture) post(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return f.do(t, http.MethodPost, path, body)
}

func (f *deliveryFixture) patchProject(t *testing.T, body any) *httptest.ResponseRecorder {
	t.Helper()
	return f.do(t, http.MethodPatch, "/api/projects/"+f.project.ID, body)
}

func (f *deliveryFixture) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, req)
	return rec
}

// armNightTask crée une tâche armée pour la fournée et rend son identifiant.
func (f *deliveryFixture) armNightTask(t *testing.T, title string) string {
	t.Helper()
	rec := f.post(t, "/api/tasks", map[string]any{
		"cardId": f.card.ID, "title": title, "agentId": "echo", "night": true,
		"prompt": "travaille cette nuit",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("création de la tâche de nuit : %d %s", rec.Code, rec.Body.String())
	}
	var task Task
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatalf("réponse illisible : %v", err)
	}
	if !task.WaitsForNight || task.Status != "waiting" {
		t.Fatalf("la tâche devrait attendre la nuit, reçu %+v", task)
	}
	time.Sleep(time.Millisecond) // UpdatedAt distinct : la file est ordonnée
	return task.ID
}
