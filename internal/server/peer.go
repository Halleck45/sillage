package server

// Binôme : un second agent relit le travail du premier et lui fait ses retours
// sans passer par l'humain. Le relecteur tourne en lecture seule dans le
// worktree de la tâche (runReadOnly : ni écriture, ni push), après la
// vérification projet, et rend un verdict. « changes » renvoie son commentaire
// à l'agent qui code, qui corrige ou argumente, et la boucle reprend, bornée à
// peerMaxRounds. Un feu vert ne vaut jamais relecture humaine : il rend la main.
//
// L'humain peut aussi parler au relecteur (champ « to » d'un message) : il
// répond dans le même fil, et l'agent qui code apprend l'échange à son prochain
// tour (sideTalk).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	// peerMaxRounds borne les relectures d'affilée sans message humain : deux
	// agents en désaccord n'ont pas à dépenser sans fin.
	peerMaxRounds = 3
	peerTimeout   = 15 * time.Minute
)

type peerHandle struct {
	cancel    context.CancelFunc
	cancelled bool // protégé par Runner.mu
	done      chan struct{}
}

type peerVerdict struct {
	Verdict string `json:"verdict"`
	Comment string `json:"comment"`
}

// canReview : seuls les CLI dont Sillage garantit la lecture seule.
func canReview(cli string) bool { return canPlan(cli) }

// checkReviewer valide le choix d'un relecteur pour un agent qui code.
func (s *Store) checkReviewer(reviewerID, agentID string) error {
	if reviewerID == "" {
		return nil
	}
	a, ok := s.GetAgent(reviewerID)
	if !ok {
		return errors.New("reviewer not found")
	}
	if reviewerID == agentID {
		return errors.New("an agent cannot review its own work")
	}
	if !canReview(a.Cli) {
		return errors.New("this agent cannot review (no read-only mode)")
	}
	return nil
}

// StartPeerReview lance la relecture du travail courant par le relecteur de la
// tâche. Sans effet s'il n'y en a pas, si rien n'est à relire, si ce travail a
// déjà son feu vert ou si la boucle a atteint sa borne.
func (r *Runner) StartPeerReview(taskID string) bool {
	task, ok := r.store.GetTask(taskID)
	if !ok || task.ReviewerID == "" || task.Status != "review" || task.WorktreeDir == "" {
		return false
	}
	if task.FilesCount == 0 && task.CommitsCount == 0 {
		return false
	}
	if p := task.Peer; p != nil {
		if p.Verdict == "approve" && p.Sha != "" && p.Sha == task.WorkSha {
			return false
		}
		if p.Rounds >= peerMaxRounds {
			return false
		}
	}
	return r.launchPeer(task, "review")
}

// AskReviewer transmet un message humain au relecteur ; sa réponse arrive dans
// le fil. Un seul travail de relecteur à la fois par tâche.
func (r *Runner) AskReviewer(taskID, text string) error {
	task, ok := r.store.GetTask(taskID)
	if !ok {
		return errors.New("task not found")
	}
	if task.ReviewerID == "" {
		return errors.New("this task has no reviewer")
	}
	if r.peerRunning(taskID) {
		return errors.New("the reviewer is already working")
	}
	msg, updated, err := r.store.AddThreadMessage(taskID, Message{Author: "user", AuthorName: r.store.GetSettings().DisplayName, Text: text, To: task.ReviewerID})
	if err != nil {
		return err
	}
	r.publishMessage(msg)
	if !r.launchPeer(updated, "ask") {
		return errors.New("the reviewer is already working")
	}
	return nil
}

func (r *Runner) peerRunning(taskID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.peers[taskID] != nil
}

func (r *Runner) launchPeer(task Task, kind string) bool {
	agent, ok := r.store.GetAgent(task.ReviewerID)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), peerTimeout)
	handle := &peerHandle{cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	if r.peers[task.ID] != nil {
		r.mu.Unlock()
		cancel()
		return false
	}
	r.peers[task.ID] = handle
	check := r.checks[task.ID]
	r.mu.Unlock()

	now := time.Now().UTC()
	if updated, err := r.store.PatchTask(task.ID, func(t *Task) {
		p := PeerReview{}
		if t.Peer != nil {
			p = *t.Peer
		}
		p.Running, p.Kind, p.StartedAt = true, kind, &now
		t.Peer = &p
	}); err == nil {
		r.publishTask(updated)
		r.publishCards(updated.ProjectID)
		r.publishAgents()
	}
	r.peerWG.Add(1)
	go r.runPeer(ctx, handle, task.ID, agent, kind, check)
	return true
}

func (r *Runner) runPeer(ctx context.Context, handle *peerHandle, taskID string, agent Agent, kind string, check *checkHandle) {
	defer r.peerWG.Done()
	defer handle.cancel()

	// La relecture attend la vérification : son résultat fait partie de ce que
	// le relecteur doit savoir.
	if kind == "review" && check != nil {
		select {
		case <-check.done:
		case <-ctx.Done():
		}
	}

	var reply string
	var verdict peerVerdict
	var runErr error
	var sha string
	if runErr = ctx.Err(); runErr == nil {
		task, _ := r.store.GetTask(taskID)
		sha = WorkFingerprint(task.WorktreeDir, task.Base)
		onStep := func(line string) { r.publishActivity(taskID, &line) }
		if agent.Cli == "fake" {
			reply, runErr = fakePeerReply(ctx, task, kind, onStep)
		} else {
			reply, runErr = runReadOnly(ctx, agent, task.WorktreeDir, r.peerPrompt(task, agent, kind), onStep)
		}
		if runErr == nil && kind == "review" {
			var ok bool
			if verdict, ok = extractPeerVerdict(reply); !ok {
				runErr = fmt.Errorf("%s gave no verdict", agent.Name)
			}
		}
	}

	r.mu.Lock()
	cancelled := handle.cancelled
	if r.peers[taskID] == handle {
		delete(r.peers, taskID)
	}
	r.mu.Unlock()

	rounds := 0
	updated, err := r.store.PatchTask(taskID, func(t *Task) {
		p := PeerReview{}
		if t.Peer != nil {
			p = *t.Peer
		}
		p.Running, p.StartedAt = false, nil
		if !cancelled && kind == "review" {
			p.Rounds++
			if runErr != nil {
				p.Verdict = "error"
			} else {
				p.Verdict, p.Sha = verdict.Verdict, sha
			}
		}
		rounds = p.Rounds
		t.Peer = &p
	})
	defer close(handle.done)
	if err != nil {
		return // tâche supprimée entre-temps
	}
	r.publishActivity(taskID, nil)
	defer func() {
		if t, ok := r.store.GetTask(taskID); ok {
			r.publishTask(t)
			r.publishCards(t.ProjectID)
			r.publishAgents()
		}
	}()
	if cancelled {
		return
	}

	m := Message{Author: "agent", AuthorName: agent.Name, AgentID: agent.ID}
	switch {
	case runErr != nil:
		m.Text = "⚠️ " + runErr.Error()
	case kind == "ask":
		m.Text = strings.TrimSpace(reply)
	default:
		m.Text, m.Verdict = verdict.Comment, verdict.Verdict
	}
	if msg, _, err := r.store.AddThreadMessage(taskID, m); err == nil {
		r.publishMessage(msg)
	}

	if kind == "review" && runErr == nil && verdict.Verdict == "changes" && rounds < peerMaxRounds && updated.Status == "review" {
		r.startQueued(taskID, peerFeedback(agent, verdict.Comment))
		return
	}
	// Un feu vert peut compléter les conditions de l'acceptation automatique :
	// la fabrique en décide (factory.go), et ne fait rien si le projet ne l'a
	// pas demandé. Un verdict posé, c'est aussi une relecture de moins.
	if kind == "review" && runErr == nil && verdict.Verdict == "approve" {
		r.requestAutoAccept(taskID)
	}
	// La main revient à l'humain.
	if kind == "review" && runErr == nil && verdict.Verdict == "changes" {
		if msg, _, err := r.store.AddMessage(taskID, "agent", "", fmt.Sprintf("[peer-limit:%d]", peerMaxRounds)); err == nil {
			r.publishMessage(msg)
		}
	}
	r.handBack(taskID)
}

// handBack rend la main à l'humain : la tâche redevient non lue.
func (r *Runner) handBack(taskID string) {
	task, ok := r.store.GetTask(taskID)
	if !ok || task.Unread || task.Status != "review" || task.ReviewerID == "" {
		return
	}
	if task, err := r.store.UpdateTask(taskID, func(t *Task) { t.Unread = t.Status == "review" }); err == nil {
		r.publishTask(task)
		r.publishCards(task.ProjectID)
		r.publishAgents()
	}
}

// cancelPeer arrête le relecteur d'une tâche et attend qu'il ait rendu la main.
func (r *Runner) cancelPeer(taskID string) bool {
	r.mu.Lock()
	handle := r.peers[taskID]
	if handle != nil {
		handle.cancelled = true
		delete(r.peers, taskID)
	}
	r.mu.Unlock()
	if handle == nil {
		return false
	}
	handle.cancel()
	<-handle.done
	return true
}

// waitPeers attend la fin des relecteurs. Réservé aux tests.
func (r *Runner) waitPeers() { r.peerWG.Wait() }

// resetPeerRounds : un message humain remet la boucle à zéro.
func (r *Runner) resetPeerRounds(taskID string) {
	_, _ = r.store.PatchTask(taskID, func(t *Task) {
		if t.Peer != nil && t.Peer.Rounds > 0 {
			p := *t.Peer
			p.Rounds = 0
			t.Peer = &p
		}
	})
}

func peerFeedback(reviewer Agent, comment string) string {
	return fmt.Sprintf("%s, the agent reviewing your work on this task, asks for changes:\n\n%s\n\n"+
		"Fix what is right. Where you disagree, change nothing and say why in one or two sentences: %s will read your answer.",
		reviewer.Name, comment, reviewer.Name)
}

// sideTalk rend les échanges entre l'humain et le relecteur que l'agent qui
// code n'a pas vus : tout ce qui suit sa dernière prise de parole.
func sideTalk(msgs []Message) string {
	start := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Author == "agent" && msgs[i].AgentID == "" && !isMarkerMessage(msgs[i].Text) {
			start = i + 1
			break
		}
	}
	var lines []string
	for _, m := range msgs[start:] {
		if m.To == "" && m.AgentID == "" || strings.HasPrefix(m.Text, "⚠️ ") {
			continue
		}
		who := m.AuthorName
		if who == "" {
			who = "user"
		}
		lines = append(lines, "["+who+"] "+truncate(strings.TrimSpace(m.Text), 1500))
	}
	return strings.Join(lines, "\n")
}

func (r *Runner) peerPrompt(task Task, agent Agent, kind string) string {
	coder, _ := r.store.GetAgent(task.AgentID)
	project, _ := r.store.GetProject(task.ProjectID)
	card, _ := r.store.GetCard(task.CardID)
	settings := r.store.GetSettings()
	lang := "English"
	if settings.Lang == "fr" {
		lang = "French"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s. You pair with %s, the agent writing the code of this task, under a human who decides in the end. "+
		"You are read-only: never edit, commit or push anything.\n\n", agent.Name, coder.Name)
	if c := strings.TrimSpace(agent.ContextPrompt); c != "" {
		fmt.Fprintf(&b, "Your own instructions:\n%s\n\n", c)
	}
	if c := strings.TrimSpace(project.ContextPrompt); c != "" {
		fmt.Fprintf(&b, "Project context:\n%s\n\n", c)
	}
	if c := strings.TrimSpace(card.ContextPrompt); c != "" {
		fmt.Fprintf(&b, "Workstream context:\n%s\n\n", c)
	}
	fmt.Fprintf(&b, "Task: %s\n", task.Title)
	if task.Prompt != "" {
		fmt.Fprintf(&b, "\n%s\n", task.Prompt)
	}
	from := task.Base
	if mb, err := runGit(task.WorktreeDir, gitDefaultTimeout, "merge-base", task.Base, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
		from = strings.TrimSpace(mb)
	}
	fmt.Fprintf(&b, "\nYou are in the worktree. The work to judge is `git diff %s` (uncommitted files included: check `git status`). Read the surrounding code before judging.\n", from)
	if transcript := buildTranscript(r.store.GetMessages(task.ID)); transcript != "" {
		fmt.Fprintf(&b, "\nConversation so far:\n%s\n", transcript)
	}
	// Toutes les portes, pas seulement la vérification projet : le plan de
	// relecture dit en combien de temps ce travail se lit, ce qui est une
	// information de revue (voir readPlanCheck).
	for _, c := range task.Checks {
		switch {
		case c.Kind == "read":
			fmt.Fprintf(&b, "\nReading plan for this work:\n%s\n", lastChars(c.Output, 2000))
		case c.Ok:
			fmt.Fprintf(&b, "\nThe project check `%s` passed.\n", c.Label)
		default:
			fmt.Fprintf(&b, "\nThe project check `%s` FAILED (%s). End of its output:\n%s\n", c.Label, c.Reason, lastChars(c.Output, 3000))
		}
	}
	if kind == "ask" {
		fmt.Fprintf(&b, "\nThe human just spoke to you (last message above, from %s). Answer them, briefly, in the language they used.\n", settings.DisplayName)
		return b.String()
	}
	fmt.Fprintf(&b, `
Review this work. Ask for changes only for what must be fixed: a bug, a missing part of the request, a regression, a failing check, missing tests where the project has them. No style preferences, no praise. If %s argued against an earlier remark, judge the argument on its merits. Five points at most, most serious first, each with file and line and the fix you expect.

Answer with this JSON object and nothing else:
{"verdict":"approve" or "changes","comment":"markdown, in %s: the points to fix, or one sentence saying why it is good"}
`, coder.Name, lang)
	return b.String()
}

func lastChars(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// extractPeerVerdict lit le dernier objet JSON valable de la réponse.
func extractPeerVerdict(reply string) (peerVerdict, bool) {
	var found peerVerdict
	ok := false
	for i := 0; i < len(reply); i++ {
		if reply[i] != '{' {
			continue
		}
		var v peerVerdict
		dec := json.NewDecoder(strings.NewReader(reply[i:]))
		if dec.Decode(&v) != nil {
			continue
		}
		i += int(dec.InputOffset()) - 1
		v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
		v.Comment = strings.TrimSpace(v.Comment)
		if v.Verdict != "approve" && v.Verdict != "changes" || v.Comment == "" {
			continue
		}
		found, ok = v, true
	}
	return found, ok
}

// fakePeerReply : un premier tour qui demande un changement, puis un feu vert.
func fakePeerReply(ctx context.Context, task Task, kind string, onStep func(string)) (string, error) {
	onStep("Bash · git diff")
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(fakePeerDelay):
	}
	if kind == "ask" {
		return "Réponse simulée du relecteur.", nil
	}
	if task.Peer == nil || task.Peer.Rounds == 0 {
		return `{"verdict":"changes","comment":"` + "`SILLAGE-TEST.md:1` : le titre ne dit pas de quelle tâche il s'agit." + `"}`, nil
	}
	return `{"verdict":"approve","comment":"La remarque est traitée, rien d'autre à signaler."}`, nil
}

// fakePeerDelay : variable pour les tests.
var fakePeerDelay = 2 * time.Second

// askReviewer traite un message adressé au relecteur.
func (s *Server) askReviewer(w http.ResponseWriter, id, to, text string, hasImages bool) {
	task, _ := s.store.GetTask(id)
	if task.ReviewerID == "" || task.ReviewerID != to {
		writeError(w, http.StatusBadRequest, "to must be the reviewer of the task")
		return
	}
	if hasImages || strings.TrimSpace(text) == "" {
		writeError(w, http.StatusBadRequest, "a message to the reviewer is text only")
		return
	}
	if err := s.runner.AskReviewer(id, text); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"queued": false})
}

// handleSetReviewer choisit, change ou retire le relecteur d'une tâche. Sur une
// tâche à relire, la relecture part aussitôt.
func (s *Server) handleSetReviewer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	var body struct {
		AgentID string `json:"agentId"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "agentId is required")
		return
	}
	if task.Status == "accepted" || task.Status == "cancelled" {
		writeError(w, http.StatusConflict, "task is already finished")
		return
	}
	if err := s.store.checkReviewer(body.AgentID, task.AgentID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.runner.cancelPeer(id)
	task, err := s.store.UpdateTask(id, func(t *Task) {
		t.ReviewerID = body.AgentID
		t.Peer = nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.runner.publishTask(task)
	if !s.runner.IsRunning(id) {
		s.runner.StartPeerReview(id)
	}
	task, _ = s.store.GetTask(id)
	writeJSON(w, http.StatusOK, task)
}
