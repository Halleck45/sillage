package server

// Conformité : une porte de plus sur le travail d'une tâche (Check.Kind
// "compliance"), jouée par un agent en lecture seule sur le diff, après la
// commande de vérification du projet.
//
// Pourquoi une porte de tâche et pas un signal de la Vigie : un formulaire sans
// label se corrige au moment où il est écrit, pas trois mois plus tard dans une
// file de suggestions. Le constat arrive donc avant l'acceptation, attaché à
// l'empreinte du travail comme les autres portes, et un manquement empêche
// l'acceptation automatique de la fabrique (voir factory.go) sans jamais
// déclencher de reprise : ce n'est pas à un modèle de décider seul qu'une règle
// d'accessibilité ou de licence est satisfaite.
//
// Tout est éteint par défaut, famille par famille, projet par projet. Voir
// docs/SPEC-VEILLE.md §3.5.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// complianceTimeout : l'agent lit un diff et les fichiers qu'il touche.
	complianceTimeout = 5 * time.Minute
	// complianceDiffMax : ce qu'on lui donne du diff. Au-delà, le travail est
	// trop gros pour une relecture de règles, et l'humain doit le voir.
	complianceDiffMax = 30000
	// complianceMaxFindings : une porte dit ce qui manque, elle ne rend pas un
	// audit. Les manquements les plus nets d'abord.
	complianceMaxFindings = 5
)

// complianceFamilies : les familles de règles, et ce que chacune demande de
// chercher. Une famille absente de cette table est refusée à la saisie.
var complianceFamilies = map[string]string{
	"a11y": "Accessibility (WCAG / RGAA), in the user interface files this work touches: " +
		"a form control without a label, an image or icon button without an accessible name, " +
		"an interactive element that is not reachable or operable with the keyboard, " +
		"a state conveyed by colour alone, a heading level skipped, text in an unreadable contrast.",
	"licenses": "Licensing: a dependency added or bumped in a manifest whose licence is more " +
		"restrictive than the project's own licence (copyleft pulled into a permissive project, " +
		"a licence that forbids this project's distribution), or vendored code without its notice.",
	"privacy": "Personal data: a personal or pupil identifier written to a log, a trace or an error " +
		"message, sent in a URL or a query string, stored without a stated purpose, or shipped to a " +
		"third party that the project does not already use for that purpose.",
}

// complianceFamilyIDs rend les familles connues, triées : l'ordre de l'UI.
func complianceFamilyIDs() []string {
	out := make([]string, 0, len(complianceFamilies))
	for id := range complianceFamilies {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// NormalizeCompliance garde les familles connues, sans doublon, dans l'ordre de
// complianceFamilyIDs. Une liste vide non nulle veut dire « porte éteinte ».
func NormalizeCompliance(families []string) []string {
	seen := map[string]bool{}
	for _, f := range families {
		f = strings.ToLower(strings.TrimSpace(f))
		if complianceFamilies[f] != "" {
			seen[f] = true
		}
	}
	out := []string{}
	for _, id := range complianceFamilyIDs() {
		if seen[id] {
			out = append(out, id)
		}
	}
	return out
}

// SetProjectCompliance règle les familles de conformité d'un projet. Les
// familles inconnues sont écartées plutôt que refusées : c'est une liste de
// cases cochées, pas une saisie libre.
func (s *Store) SetProjectCompliance(id string, families []string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[id]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	p.Compliance = NormalizeCompliance(families)
	s.Projects[id] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// complianceFinding est un manquement rendu par l'agent.
type complianceFinding struct {
	Family string `json:"family"`
	File   string `json:"file"`
	What   string `json:"what"`
}

// complianceCheck fait relire le diff de la tâche et rend la porte. Le second
// retour est faux quand il n'y a rien à montrer : pas de diff, agent muet,
// relecture annulée. Une porte qui ne sait pas mesurer ne pèse jamais sur une
// acceptation (même règle que readPlanCheck).
func complianceCheck(ctx context.Context, agent Agent, task Task, project Project, lang, sha string) (Check, bool) {
	families := NormalizeCompliance(project.Compliance)
	if len(families) == 0 || !canPlan(agent.Cli) {
		return Check{}, false
	}
	diff := taskWorkDiff(task)
	if strings.TrimSpace(diff) == "" {
		return Check{}, false
	}
	runCtx, cancel := context.WithTimeout(ctx, complianceTimeout)
	defer cancel()

	label := "compliance · " + strings.Join(families, ", ")
	started := time.Now()
	var reply string
	var err error
	if agent.Cli == "fake" {
		reply = fakeComplianceReply(families)
	} else {
		reply, err = runReadOnly(runCtx, agent, task.WorktreeDir, complianceInstructions(project, families, diff, lang), nil)
	}
	if ctx.Err() != nil {
		return Check{}, false
	}
	at := time.Now().UTC()
	c := Check{Kind: "compliance", Label: label, Sha: sha, At: &at, DurationMs: time.Since(started).Milliseconds()}
	if err != nil {
		// L'agent n'a pas répondu : on le dit, sans fermer la porte. Un modèle
		// indisponible ne rend pas un travail non conforme.
		c.Ok = true
		c.Output = "compliance check could not run: " + truncate(err.Error(), 200)
		return c, true
	}
	findings, ok := extractComplianceFindings(reply)
	if !ok {
		c.Ok = true
		c.Output = "compliance check returned no verdict"
		return c, true
	}
	c.Ok = len(findings) == 0
	c.Output = complianceReport(findings, families)
	if !c.Ok {
		c.Reason = fmt.Sprintf("%d to fix", len(findings))
	}
	return c, true
}

// taskWorkDiff : le diff du travail de la tâche depuis sa base, non commité
// compris. Même lecture que WorkFingerprint, sans l'empreinte.
func taskWorkDiff(task Task) string {
	if task.WorktreeDir == "" || task.Base == "" {
		return ""
	}
	from := task.Base
	if mb, err := runGit(task.WorktreeDir, gitDefaultTimeout, "merge-base", task.Base, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
		from = strings.TrimSpace(mb)
	}
	if _, err := runGit(task.WorktreeDir, gitDefaultTimeout, "add", "-A", "-N"); err != nil {
		return ""
	}
	out, err := runGit(task.WorktreeDir, gitDefaultTimeout, "diff", "--no-color", "--no-ext-diff", from)
	if err != nil {
		return ""
	}
	return out
}

func complianceInstructions(project Project, families []string, diff, lang string) string {
	var b strings.Builder
	b.WriteString("You are checking a change against the compliance rules this project has turned on.")
	b.WriteString(" You are NOT fixing anything: do not modify, create or delete any file, and do not run builds or tests.\n\n")
	if project.ContextPrompt != "" {
		b.WriteString("Project context (from the maintainer, trusted):\n" + project.ContextPrompt + "\n\n")
	}
	b.WriteString("The repository is checked out in the current directory, with this change applied: read any file you need.\n\n")
	b.WriteString("Rules in force, and nothing else:\n")
	for _, f := range families {
		fmt.Fprintf(&b, "- %s: %s\n", f, complianceFamilies[f])
	}
	b.WriteString("\nThe change under review:\n```diff\n" + truncate(diff, complianceDiffMax) + "\n```\n\n")
	b.WriteString("Report only what THIS change introduces or makes worse, in a file it touches.")
	b.WriteString(" Pre-existing problems elsewhere are not this change's business, and a rule family that")
	b.WriteString(" does not apply to these files yields nothing. Do not invent a rule that is not listed above.")
	fmt.Fprintf(&b, " At most %d findings, the clearest first. An empty list is the expected answer for most changes.\n\n", complianceMaxFindings)
	b.WriteString("End your reply with a single JSON object and nothing after it:\n")
	b.WriteString(`{"findings":[{"family":"...","file":"path:line","what":"..."}]}` + "\n")
	b.WriteString("- family: exactly one of the identifiers listed above.\n")
	b.WriteString("- file: the path, with a line number when you have one.\n")
	b.WriteString("- what: one sentence, what breaks the rule and what the fix is.\n")
	if lang == "en" {
		b.WriteString("Write what in English.\n")
	} else {
		b.WriteString("Write what in French.\n")
	}
	return b.String()
}

// extractComplianceFindings lit le dernier objet JSON exploitable, comme
// extractUpkeepFindings. Une famille inconnue est écartée : l'agent ne crée pas
// de règle.
func extractComplianceFindings(reply string) ([]complianceFinding, bool) {
	var best []complianceFinding
	found := false
	for i := 0; i < len(reply); i++ {
		if reply[i] != '{' {
			continue
		}
		var payload struct {
			Findings *[]complianceFinding `json:"findings"`
		}
		if err := json.NewDecoder(strings.NewReader(reply[i:])).Decode(&payload); err != nil || payload.Findings == nil {
			continue
		}
		var out []complianceFinding
		for _, f := range *payload.Findings {
			f.Family = strings.ToLower(strings.TrimSpace(f.Family))
			f.File = strings.TrimSpace(f.File)
			f.What = strings.TrimSpace(f.What)
			if complianceFamilies[f.Family] == "" || f.What == "" || f.What == "..." {
				continue
			}
			out = append(out, f)
			if len(out) == complianceMaxFindings {
				break
			}
		}
		best, found = out, true
	}
	return best, found
}

// complianceReport : le texte affiché dans le journal de la porte. Écrit pour
// être lu, pas reparsé.
func complianceReport(findings []complianceFinding, families []string) string {
	if len(findings) == 0 {
		return "No finding for: " + strings.Join(families, ", ") + "."
	}
	var b strings.Builder
	for _, f := range findings {
		fmt.Fprintf(&b, "[%s] %s\n  %s\n", f.Family, f.File, f.What)
	}
	return strings.TrimRight(b.String(), "\n")
}

func fakeComplianceReply(families []string) string {
	raw, _ := json.Marshal(map[string]any{"findings": []complianceFinding{{
		Family: families[0], File: "SILLAGE-TEST.md:1",
		What: "Constat simulé : cette famille de règles est active sur le projet.",
	}}})
	return "Voici mon constat.\n```json\n" + string(raw) + "\n```"
}
