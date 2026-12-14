package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newDecisionsFixture(t *testing.T) (*Store, Project) {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.AddProject("widget", "", "", []Repo{{Name: "widget", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return store, p
}

// TestAppendDecisionKeepsTheHumanOnTop : les ajouts se posent sous l'en-tête et
// au-dessus des lignes existantes, et ne se répètent pas.
func TestAppendDecisionKeepsTheHumanOnTop(t *testing.T) {
	store, p := newDecisionsFixture(t)

	store.AppendDecision(p.ID, "Passer à Tailwind", "on reste sur du CSS écrit à la main")
	first, err := store.ReadDecisions(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, "# Decisions") {
		t.Fatalf("un journal neuf doit s'ouvrir sur son en-tête :\n%s", first)
	}
	if !strings.Contains(first, "on reste sur du CSS écrit à la main") {
		t.Fatalf("le motif doit être écrit tel quel :\n%s", first)
	}

	// L'humain réécrit le haut du fichier : ce qu'il y met doit y rester.
	edited := "# Decisions, and what we ruled out\n\nNever add a build step.\n\n" +
		"- 2026-01-01 — Passer à Tailwind: on reste sur du CSS écrit à la main"
	if err := store.WriteDecisions(p.ID, edited); err != nil {
		t.Fatal(err)
	}
	store.AppendDecision(p.ID, "Ajouter webpack", "aucun build, c'est le point du produit")
	got, _ := store.ReadDecisions(p.ID)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	var items []string
	for _, l := range lines {
		if strings.HasPrefix(l, "- ") {
			items = append(items, l)
		}
	}
	if len(items) != 2 || !strings.Contains(items[0], "webpack") {
		t.Fatalf("la ligne neuve doit passer devant les anciennes :\n%s", got)
	}
	if !strings.Contains(got, "Never add a build step.") {
		t.Fatalf("le texte écrit par l'humain doit survivre à un ajout :\n%s", got)
	}

	// Deux refus identiques le même jour n'écrivent qu'une ligne.
	store.AppendDecision(p.ID, "Ajouter webpack", "aucun build, c'est le point du produit")
	after, _ := store.ReadDecisions(p.ID)
	if strings.Count(after, "webpack") != 1 {
		t.Fatalf("une ligne identique ne doit pas se répéter :\n%s", after)
	}

	// Un motif vide n'écrit rien.
	before := after
	store.AppendDecision(p.ID, "Sans motif", "   ")
	if now, _ := store.ReadDecisions(p.ID); now != before {
		t.Fatal("un refus sans motif ne doit rien ajouter")
	}
}

func TestWriteDecisionsValidates(t *testing.T) {
	store, p := newDecisionsFixture(t)
	if err := store.WriteDecisions("p-inconnu", "x"); err == nil {
		t.Fatal("un projet inconnu doit être refusé")
	}
	// Un identifiant qui remonterait l'arborescence n'ouvre aucun fichier.
	if err := store.WriteDecisions("../../etc/passwd", "x"); err == nil {
		t.Fatal("un identifiant avec un séparateur doit être refusé")
	}
	if err := store.WriteDecisions(p.ID, strings.Repeat("a", decisionsMax+1)); err == nil {
		t.Fatal("un journal trop long doit être refusé")
	}
	if err := store.WriteDecisions(p.ID, "- une décision"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.DataDir(), "decisions", p.ID+".md")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("le journal doit être sur disque : %v", err)
	}
	// Vider efface le fichier : un journal vide et un fichier absent disent la
	// même chose.
	if err := store.WriteDecisions(p.ID, "  \n "); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("un journal vidé doit effacer son fichier")
	}
	if text, err := store.ReadDecisions(p.ID); err != nil || text != "" {
		t.Fatalf("un journal absent se lit vide, reçu %q (%v)", text, err)
	}
}

// TestDecisionsContextIsBounded : ce qui part dans le contexte des agents est
// borné et garde le haut du fichier, là où sont les règles durables.
func TestDecisionsContextIsBounded(t *testing.T) {
	store, p := newDecisionsFixture(t)
	if store.decisionsContext(p.ID) != "" {
		t.Fatal("sans journal, aucun contexte")
	}
	var b strings.Builder
	b.WriteString("# Decisions\n\nNo build step.\n")
	for i := 0; b.Len() < decisionsContextMax+500; i++ {
		b.WriteString("- une décision de plus, assez longue pour remplir le fichier vite\n")
	}
	if err := store.WriteDecisions(p.ID, b.String()); err != nil {
		t.Fatal(err)
	}
	ctx := store.decisionsContext(p.ID)
	if len(ctx) > decisionsContextMax+8 {
		t.Fatalf("le contexte doit être borné, %d caractères", len(ctx))
	}
	if !strings.HasPrefix(ctx, "# Decisions") || !strings.Contains(ctx, "No build step.") {
		t.Fatalf("le haut du fichier doit survivre à la coupe :\n%s", ctx[:120])
	}
	if !strings.HasSuffix(ctx, "[…]") {
		t.Fatal("une coupe doit se voir")
	}
}

// TestRefusingATaskWritesTheDecision : le motif tapé au refus arrive dans le
// journal, et le journal part ensuite dans le contexte des agents du projet.
func TestRefusingATaskWritesTheDecision(t *testing.T) {
	srv := newTestServer(t)
	project, err := srv.store.AddProject("widget", "", "", []Repo{{Name: "widget", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	card, err := srv.store.AddCard(project.ID, "Refonte", "", "")
	if err != nil {
		t.Fatal(err)
	}
	task, err := srv.store.CreateTask("t1", 1, card.ID, project.ID, "Ajouter un thème sombre", "echo", "b", "main", "", "widget")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.runner.Cancel(task.ID, "le thème sombre vient plus tard, pas maintenant"); err != nil {
		t.Fatal(err)
	}
	got, _ := srv.store.ReadDecisions(project.ID)
	if !strings.Contains(got, "le thème sombre vient plus tard") || !strings.Contains(got, "Ajouter un thème sombre") {
		t.Fatalf("le refus doit laisser une ligne dans le journal :\n%s", got)
	}
	if !strings.Contains(srv.runner.factoryContext(project.ID), "le thème sombre vient plus tard") {
		t.Fatal("le journal doit partir dans le contexte des agents")
	}
}

// TestDecisionsAreVersionedWithTheWorkspace : le journal part avec state.json
// dans l'espace de travail, parce qu'il vaut autant que lui.
func TestDecisionsAreVersionedWithTheWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := workspaceTrackedFiles(dir); len(got) != 1 {
		t.Fatalf("sans dossier de décisions, un seul fichier suivi : %v", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "decisions"), 0o755); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range workspaceTrackedFiles(dir) {
		if f == "decisions" {
			found = true
		}
	}
	if !found {
		t.Fatalf("le dossier des décisions doit être suivi : %v", workspaceTrackedFiles(dir))
	}
}
