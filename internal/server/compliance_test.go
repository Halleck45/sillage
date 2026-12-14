package server

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeComplianceKeepsKnownFamilies(t *testing.T) {
	got := strings.Join(NormalizeCompliance([]string{"PRIVACY", " a11y ", "a11y", "telepathy", ""}), ",")
	if got != "a11y,privacy" {
		t.Fatalf("attendu a11y,privacy, reçu %q", got)
	}
	if out := NormalizeCompliance(nil); out == nil || len(out) != 0 {
		t.Fatal("une liste vide non nulle veut dire « porte éteinte »")
	}
}

func TestExtractComplianceFindings(t *testing.T) {
	f, ok := extractComplianceFindings(`Exemple {"findings":[{"family":"a11y","what":"..."}]} puis ` +
		`{"findings":[{"family":"A11Y","file":"web/app.js:12","what":"Le champ n'a pas de label."},` +
		`{"family":"telepathy","file":"x","what":"inventée"}]}`)
	if !ok || len(f) != 1 {
		t.Fatalf("un seul constat attendu, reçu %+v", f)
	}
	if f[0].Family != "a11y" || f[0].File != "web/app.js:12" {
		t.Fatalf("constat mal lu : %+v", f[0])
	}
	if f, ok := extractComplianceFindings(`{"findings":[]}`); !ok || len(f) != 0 {
		t.Fatal("une liste vide est la réponse attendue d'un changement conforme")
	}
	if _, ok := extractComplianceFindings("rien du tout"); ok {
		t.Fatal("sans objet JSON, il n'y a pas de verdict")
	}
}

// TestComplianceGateBlocksAutoAccept : la porte de conformité est une porte
// comme les autres pour la fabrique, donc un manquement empêche l'acceptation
// automatique, et elle ne déclenche jamais de reprise.
func TestComplianceGateBlocksAutoAccept(t *testing.T) {
	task := Task{
		Status: "review", WorkSha: "abc", FilesCount: 1, ReviewerID: "echo",
		Peer:   &PeerReview{Verdict: "approve", Sha: "abc"},
		Checks: []Check{{Label: "go build", Ok: true, Sha: "abc"}, {Kind: "compliance", Label: "compliance · a11y", Ok: false, Sha: "abc"}},
	}
	project := Project{Factory: Factory{AutoAccept: true}}
	if factoryAcceptable(task, project) {
		t.Fatal("un manquement de conformité doit empêcher l'acceptation automatique")
	}
	task.Checks[1].Ok = true
	if !factoryAcceptable(task, project) {
		t.Fatal("toutes les portes vertes : l'acceptation automatique doit passer")
	}
	r := &Runner{}
	if r.maybeRepair(task, Project{Factory: Factory{Repair: 2}}, []Check{{Kind: "compliance", Ok: false}}) {
		t.Fatal("la conformité ne déclenche pas de reprise : ce n'est pas à un modèle de trancher")
	}
}

// TestComplianceCheckRunsOnTheWorkDiff : sans règle réglée, pas de porte ;
// avec, l'agent simulé rend un manquement attaché à l'empreinte du travail.
func TestComplianceCheckRunsOnTheWorkDiff(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "pr", Target: "main"})
	id, _ := f.addTask(t, "Formulaire", "form.html", "<input type=\"text\">\n")
	task, ok := f.srv.store.GetTask(id)
	if !ok {
		t.Fatalf("tâche %s introuvable", id)
	}
	agent := Agent{ID: "echo", Name: "Écho", Cli: "fake"}

	if _, got := complianceCheck(context.Background(), agent, task, f.project, "fr", "sha1"); got {
		t.Fatal("sans famille réglée, il n'y a pas de porte")
	}
	project := f.project
	project.Compliance = []string{"a11y"}
	c, got := complianceCheck(context.Background(), agent, task, project, "fr", "sha1")
	if !got {
		t.Fatal("avec une famille réglée et un diff, la porte doit exister")
	}
	if c.Kind != "compliance" || c.Ok || c.Sha != "sha1" || !strings.Contains(c.Output, "a11y") {
		t.Fatalf("porte inattendue : %+v", c)
	}
	if !strings.Contains(c.Label, "a11y") {
		t.Fatalf("l'étiquette doit nommer les familles actives : %q", c.Label)
	}
}

func TestComplianceInstructionsStayInScope(t *testing.T) {
	p := Project{ContextPrompt: "Projet EdTech"}
	got := complianceInstructions(p, []string{"a11y", "privacy"}, "diff --git a/x b/x", "fr")
	for _, want := range []string{"Accessibility", "Personal data", "Projet EdTech", "diff --git", "do not modify"} {
		if !strings.Contains(got, want) {
			t.Fatalf("le prompt doit contenir %q :\n%s", want, got)
		}
	}
	if strings.Contains(got, "Licensing") {
		t.Fatal("une famille éteinte ne doit pas entrer dans le prompt")
	}
	if !strings.Contains(got, "Write what in French") {
		t.Fatal("la langue de l'UI décide de celle du constat")
	}
}
