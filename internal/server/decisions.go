package server

// La mémoire des décisions : ce qu'on a essayé, écarté, et pourquoi.
//
// Un markdown par projet, `<dataDir>/decisions/<projectId>.md`, versionné par
// l'espace de travail comme state.json. Trois raisons de ne pas en faire un
// champ de l'état :
//
//   - il se relit et se corrige à la main, dans un éditeur de texte, sans
//     passer par l'interface ;
//   - un fichier se cite dans un prompt comme le fait Project.ContextPrompt ;
//   - un refus de tâche ne doit pas obliger à rouvrir state.json pour effacer
//     une ligne mal tournée.
//
// Un écart assumé à docs/SPEC-VEILLE.md §3.3 : **pas d'agrégateur**. La spec
// proposait qu'un agent rédige la ligne et que l'humain la garde ou la jette.
// Mais la ligne existe déjà, écrite par l'humain lui-même au moment du refus,
// donc au moment où il est le plus précis (voir ProjectLessons, même
// raisonnement). La faire reformuler par un modèle ajoute un appel, un délai, et
// une déformation à une phrase qui n'en a pas besoin. Le journal s'écrit donc
// seul, et se corrige dans les réglages du projet ou dans un éditeur.

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// decisionsMax borne ce que l'humain peut enregistrer : un journal de
	// décisions, pas une documentation de projet.
	decisionsMax = 20000
	// decisionsContextMax borne ce qui part dans le contexte des agents. Le
	// début du fichier : l'en-tête, les règles durables que l'humain a posées
	// en haut, puis les refus récents (les ajouts se font en tête).
	decisionsContextMax = 6000
	// decisionsHeader ouvre un journal neuf. En anglais, comme tout ce qui part
	// dans le contexte d'un agent.
	decisionsHeader = "# Decisions, and what we ruled out\n\n" +
		"Read this as constraints for this project, not as history. Sillage adds a line\n" +
		"each time a task is rejected with a reason; everything here can be edited by hand.\n"
)

// decisionsDir : le dossier des journaux, sous le dossier de données.
func decisionsDir(dataDir string) string { return filepath.Join(dataDir, "decisions") }

// decisionsPath : le journal d'un projet. L'identifiant vient du store (p1, p2),
// jamais d'une saisie, mais un chemin se vérifie quand même avant de s'ouvrir.
func decisionsPath(dataDir, projectID string) (string, error) {
	id := strings.TrimSpace(projectID)
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("project not found")
	}
	return filepath.Join(decisionsDir(dataDir), id+".md"), nil
}

// ReadDecisions rend le journal du projet, vide s'il n'existe pas encore.
func (s *Store) ReadDecisions(projectID string) (string, error) {
	path, err := decisionsPath(s.DataDir(), projectID)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("could not read the decisions log")
	}
	return string(raw), nil
}

// WriteDecisions remplace le journal. Un texte vide efface le fichier : un
// journal vide et un fichier absent disent la même chose.
func (s *Store) WriteDecisions(projectID, text string) error {
	path, err := decisionsPath(s.DataDir(), projectID)
	if err != nil {
		return err
	}
	if _, ok := s.GetProject(projectID); !ok {
		return fmt.Errorf("project not found")
	}
	text = strings.TrimSpace(text)
	if len(text) > decisionsMax {
		return fmt.Errorf("the decisions log is too long")
	}
	if text == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("could not write the decisions log")
		}
		return nil
	}
	if err := os.MkdirAll(decisionsDir(s.DataDir()), 0o755); err != nil {
		return fmt.Errorf("could not write the decisions log")
	}
	if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
		return fmt.Errorf("could not write the decisions log")
	}
	return nil
}

// AppendDecision ajoute une ligne en tête du journal, après l'en-tête : les plus
// récentes d'abord, comme ProjectLessons, pour que la troncature du contexte
// coupe les vieilles et pas les neuves. Une ligne identique n'est pas répétée.
// L'échec n'est jamais remonté à l'appelant : refuser une tâche ne doit pas
// échouer parce qu'un fichier ne s'est pas écrit.
func (s *Store) AppendDecision(projectID, subject, reason string) {
	subject, reason = strings.TrimSpace(subject), strings.TrimSpace(reason)
	if reason == "" {
		return
	}
	line := fmt.Sprintf("- %s — %s: %s", time.Now().UTC().Format("2006-01-02"),
		truncate(subject, 120), truncate(reason, factoryLessonMax))
	current, err := s.ReadDecisions(projectID)
	if err != nil {
		return
	}
	if strings.Contains(current, line) {
		return
	}
	if strings.TrimSpace(current) == "" {
		current = decisionsHeader
	}
	_ = s.WriteDecisions(projectID, insertAfterHeader(current, line))
}

// insertAfterHeader pose la ligne juste après le bloc d'en-tête, c'est-à-dire
// avant la première ligne de liste existante, ou à la fin si le fichier n'en a
// pas encore. L'humain garde ainsi la main sur le haut du fichier : ce qu'il y
// écrit reste au-dessus des ajouts automatiques.
func insertAfterHeader(current, line string) string {
	lines := strings.Split(strings.TrimRight(current, "\n"), "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "- ") {
			out := append([]string{}, lines[:i]...)
			out = append(out, line)
			return strings.Join(append(out, lines[i:]...), "\n")
		}
	}
	return strings.Join(append(lines, "", line), "\n")
}

// decisionsContext : le journal tel qu'il part dans le contexte des agents du
// projet, borné. Vide quand le fichier n'existe pas : un en-tête seul
// n'apprendrait rien à personne.
func (s *Store) decisionsContext(projectID string) string {
	text, err := s.ReadDecisions(projectID)
	if err != nil || strings.TrimSpace(text) == "" {
		return ""
	}
	if len(text) > decisionsContextMax {
		cut := strings.LastIndex(text[:decisionsContextMax], "\n")
		if cut < 0 {
			cut = decisionsContextMax
		}
		text = text[:cut] + "\n[…]"
	}
	return strings.TrimRight(text, "\n")
}

// --- Routes ---

func (s *Server) handleGetDecisions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetProject(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	text, err := s.store.ReadDecisions(id)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}

// handleSetDecisions remplace le journal : l'humain est seul maître du fichier,
// et un texte vide l'efface. Pas de confirmation : c'est une note locale, rien
// ne sort de la machine.
func (s *Server) handleSetDecisions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	id := r.PathValue("id")
	if err := s.store.WriteDecisions(id, body.Text); err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	text, err := s.store.ReadDecisions(id)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}
