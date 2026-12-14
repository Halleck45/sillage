package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCleanPulseTextKeepsOnlyProse(t *testing.T) {
	reply := "# État du portefeuille\n\n" +
		"Deux chantiers ont avancé hier.\n" +
		"- un chantier livré\n" +
		"* une idée\n" +
		"```json\n{}\n```\n" +
		"Rien ne dérive. Tranchez la relecture de Muse aujourd'hui."
	got := cleanPulseText(reply)
	if strings.Contains(got, "#") || strings.Contains(got, "- un chantier") || strings.Contains(got, "```") {
		t.Fatalf("titres, puces et blocs de code doivent tomber : %q", got)
	}
	if !strings.HasPrefix(got, "Deux chantiers ont avancé hier.") || !strings.Contains(got, "Tranchez la relecture") {
		t.Fatalf("la prose doit survivre : %q", got)
	}
	if len(cleanPulseText(strings.Repeat("une phrase. ", 200))) > pulseTextMax+8 {
		t.Fatal("le texte doit être borné")
	}
}

func TestLivePulsesHidesStaleText(t *testing.T) {
	dir := t.TempDir()
	if got := livePulses(dir); len(got) != 0 {
		t.Fatal("sans fichier, aucun texte")
	}
	old := time.Now().UTC().Add(-2 * pulseMaxAge)
	now := time.Now().UTC()
	f := pulseFile{Spaces: map[string]SpacePulse{
		"Boulot": {Space: "Boulot", Text: "frais", At: now},
		"Perso":  {Space: "Perso", Text: "vieux", At: old},
		"Vide":   {Space: "Vide", Text: "   ", At: now},
	}}
	if err := writePulse(dir, f); err != nil {
		t.Fatal(err)
	}
	got := livePulses(dir)
	if len(got) != 1 || got[0].Space != "Boulot" {
		t.Fatalf("seul le texte frais et non vide doit sortir : %+v", got)
	}
}

// TestPulseFactsSaysWhatDoesNotMove : le relevé distingue ce qui attend depuis
// quelques heures de ce qui attend depuis des jours, qui est l'information.
func TestPulseFactsSaysWhatDoesNotMove(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	if _, err := srv.store.SetProjectSpace(project.ID, "Boulot"); err != nil {
		t.Fatal(err)
	}
	card, err := srv.store.AddCard(project.ID, "Refonte auth", "", "")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := srv.store.CreateTask("t1", 1, card.ID, project.ID, "Relire vite", "echo", "b1", "main", "", "widget")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := srv.store.CreateTask("t2", 2, card.ID, project.ID, "Oubliée", "echo", "b2", "main", "", "widget")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{fresh.ID, stale.ID} {
		if _, err := srv.store.UpdateTask(id, func(tk *Task) { tk.Status = "review" }); err != nil {
			t.Fatal(err)
		}
	}
	// La tâche oubliée n'a pas bougé depuis une semaine.
	if _, err := srv.store.PatchTask(stale.ID, func(tk *Task) {
		tk.UpdatedAt = time.Now().UTC().Add(-7 * 24 * time.Hour)
	}); err != nil {
		t.Fatal(err)
	}

	facts, dir := srv.pulseFacts("Boulot")
	if dir == "" {
		t.Fatal("le relevé doit désigner un dépôt où lancer l'agent")
	}
	if !strings.Contains(facts, "Relire vite") || !strings.Contains(facts, "waiting for review") {
		t.Fatalf("la tâche fraîche doit figurer :\n%s", facts)
	}
	if !strings.Contains(facts, "Oubliée (7 days)") || !strings.Contains(facts, "untouched for days") {
		t.Fatalf("la tâche immobile doit être annoncée comme telle :\n%s", facts)
	}
	if f, _ := srv.pulseFacts("Un espace qui n'existe pas"); f != "" {
		t.Fatal("un espace sans projet n'a rien à dire")
	}
}

// TestPulseWritesOncePerDay : un texte par espace, écrasé, et pas deux fois dans
// la journée.
func TestPulseWritesOncePerDay(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	if _, err := srv.store.SetProjectSpace(project.ID, "Boulot"); err != nil {
		t.Fatal(err)
	}
	card, err := srv.store.AddCard(project.ID, "Refonte auth", "", "")
	if err != nil {
		t.Fatal(err)
	}
	task, err := srv.store.CreateTask("t1", 1, card.ID, project.ID, "Relire", "echo", "b1", "main", "", "widget")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.UpdateTask(task.ID, func(tk *Task) { tk.Status = "review" }); err != nil {
		t.Fatal(err)
	}

	srv.pulseDue(context.Background())
	got := livePulses(srv.store.DataDir())
	if len(got) != 1 || got[0].Space != "Boulot" || got[0].Text == "" {
		t.Fatalf("un texte attendu pour l'espace : %+v", got)
	}
	first := got[0].At

	srv.pulseDue(context.Background())
	again := livePulses(srv.store.DataDir())
	if len(again) != 1 || !again[0].At.Equal(first) {
		t.Fatalf("un seul texte par jour : %+v", again)
	}

	// Passé le délai, il est réécrit, pas empilé.
	f := readPulse(srv.store.DataDir())
	p := f.Spaces["Boulot"]
	p.At = time.Now().UTC().Add(-2 * pulseInterval)
	f.Spaces["Boulot"] = p
	if err := writePulse(srv.store.DataDir(), f); err != nil {
		t.Fatal(err)
	}
	srv.pulseDue(context.Background())
	after := livePulses(srv.store.DataDir())
	if len(after) != 1 {
		t.Fatalf("toujours un seul texte vivant par espace : %+v", after)
	}
	if !after[0].At.After(first.Add(-time.Second)) {
		t.Fatal("le texte doit avoir été réécrit")
	}
}
