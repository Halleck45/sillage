package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// La vérification projet (Project.CheckCmd) tourne en tâche de fond dans le
// worktree d'une tâche : à la fin de chaque exécution d'agent, après un rebase
// automatique, et à la demande. Elle ne tourne jamais en même temps que l'agent
// de la même tâche : tout départ d'agent, rebase, acceptation, refus ou
// suppression l'annule d'abord (CancelCheck), parce qu'elle lit (et souvent
// écrit, artefacts de build) le même arbre de travail.

const (
	// checkTimeout borne une vérification. Large : c'est la suite de tests du
	// projet, et un délai dépassé est rendu comme tel (Reason "timeout"), pas
	// comme un échec anonyme.
	checkTimeout = 10 * time.Minute
	// checkOutputTail : taille de la fin de sortie gardée. Assez pour la trace
	// d'un test cassé, pas assez pour gonfler state.json.
	checkOutputTail = 12 << 10

	// readPlanTimeout : cribelo lit un diff et un arbre de syntaxe, en local et
	// sans réseau. Au-delà d'une minute il ne rendra rien d'utile.
	readPlanTimeout = time.Minute
)

// cribeloBin est le nom du binaire du plan de relecture. Absent du PATH, il n'y
// a simplement pas de plan : ce n'est pas une erreur, et Sillage ne l'installe
// pas. Variable, et non constante, pour que les tests substituent un script :
// la suite de tests n'a pas à dépendre d'un binaire tiers.
var cribeloBin = "cribelo"

type checkHandle struct {
	cancel    context.CancelFunc
	done      chan struct{}
	cancelled bool // protégé par Runner.mu
}

// tailBuffer garde les derniers max octets écrits.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// WorkFingerprint résume le travail d'une tâche : le diff du worktree (non
// commité compris) depuis son point de départ sur la branche base. Les lignes
// qui bougent sans que le code de la tâche change (index git, en-têtes de
// hunk) sont ignorées : un rebase sans conflit garde la même empreinte, une
// relecture faite avant lui reste donc valable. Vide si git ne répond pas.
func WorkFingerprint(dir, base string) string {
	if dir == "" || base == "" {
		return ""
	}
	from := base
	if mb, err := runGit(dir, gitDefaultTimeout, "merge-base", base, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
		from = strings.TrimSpace(mb)
	}
	if _, err := runGit(dir, gitDefaultTimeout, "add", "-A", "-N"); err != nil {
		return ""
	}
	out, err := runGit(dir, gitDefaultTimeout, "diff", "--no-color", "--no-ext-diff", from)
	if err != nil {
		return ""
	}
	h := sha256.New()
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "@@") {
			continue
		}
		h.Write([]byte(line))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// StartCheck lance la vérification projet d'une tâche en tâche de fond, après
// avoir annulé celle qui tournait. Rend false sans rien lancer si le projet
// n'a pas de commande ou si un agent travaille dans le worktree.
func (r *Runner) StartCheck(taskID string) bool {
	if r.IsRunning(taskID) {
		return false
	}
	return r.startCheck(taskID)
}

// startCheck est StartCheck sans le contrôle de l'agent : finalize l'appelle
// alors que le process de l'agent est encore compté (il a fini, mais le defer
// de run ne l'a pas encore retiré).
func (r *Runner) startCheck(taskID string) bool {
	r.cancelCheckOnly(taskID)
	task, ok := r.store.GetTask(taskID)
	if !ok || task.WorktreeDir == "" {
		return false
	}
	project, _ := r.store.GetProject(task.ProjectID)
	command := strings.TrimSpace(project.CheckCmd)
	// Le plan de relecture est une seconde porte, mesurée dans le même passage
	// (voir readPlanCheck) : un projet sans commande de vérification en a tout
	// de même une si cribelo est installé.
	readPlan := hasReadPlan()
	// La conformité est une troisième porte, mesurée dans le même passage (voir
	// complianceCheck) : un projet qui n'a que des règles réglées en a tout de
	// même une.
	compliance := len(NormalizeCompliance(project.Compliance)) > 0
	if command == "" && !readPlan && !compliance {
		if len(task.Checks) > 0 || task.Checking {
			if updated, err := r.store.PatchTask(taskID, func(t *Task) {
				t.Checks = []Check{}
				t.Checking = false
				t.CheckStartedAt = nil
			}); err == nil {
				r.publishTask(updated)
			}
		}
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	handle := &checkHandle{cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	r.checks[taskID] = handle
	r.mu.Unlock()

	now := time.Now().UTC()
	if updated, err := r.store.PatchTask(taskID, func(t *Task) {
		t.Checking = true
		t.CheckStartedAt = &now
	}); err == nil {
		r.publishTask(updated)
	}

	r.checkWG.Add(1)
	go r.runCheckJob(ctx, handle, task, project, command, readPlan)
	return true
}

// complianceAgent : qui joue la porte de conformité. L'analyste du projet s'il
// y en a un (c'est déjà l'agent à qui l'on confie les lectures), sinon le
// premier agent capable de lecture seule. Jamais l'agent de la tâche : on ne
// fait pas relire son propre travail (même raison que le binôme).
func (r *Runner) complianceAgent(task Task, project Project) (Agent, bool) {
	if a, ok := r.store.GetAgent(project.Watch.AgentID); ok && canPlan(a.Cli) && a.ID != task.AgentID {
		return a, true
	}
	agents := r.store.ListAgents()
	sort.Slice(agents, func(i, j int) bool { return idNum(agents[i].ID) < idNum(agents[j].ID) })
	for _, cli := range []string{"claude", "codex", "fake"} {
		for _, a := range agents {
			if a.Cli == cli && a.Warning == "" && a.ID != task.AgentID {
				return a.Agent, true
			}
		}
	}
	return Agent{}, false
}

func (r *Runner) runCheckJob(ctx context.Context, handle *checkHandle, task Task, project Project, command string, readPlan bool) {
	defer r.checkWG.Done()
	defer handle.cancel()

	sha := WorkFingerprint(task.WorktreeDir, task.Base)
	env := []string(nil)
	if runtime, err := preparePermissionRuntime(r.store.DataDir(), task, project); err == nil {
		env = runtime.Env
	}

	var gates []Check
	if command != "" {
		started := time.Now()
		ok, reason, output := runCheckCommand(ctx, task.WorktreeDir, command, env)
		at := time.Now().UTC()
		c := Check{Label: command, Ok: ok, Sha: sha, At: &at, DurationMs: time.Since(started).Milliseconds(), Output: output}
		if !ok {
			c.Reason = reason
		}
		gates = append(gates, c)
	}
	if readPlan && ctx.Err() == nil {
		if c, ok := readPlanCheck(ctx, task, project.Factory.ReadBudget, sha); ok {
			gates = append(gates, c)
		}
	}
	if len(NormalizeCompliance(project.Compliance)) > 0 && ctx.Err() == nil {
		if agent, ok := r.complianceAgent(task, project); ok {
			if c, ok := complianceCheck(ctx, agent, task, project, r.store.GetSettings().Lang, sha); ok {
				gates = append(gates, c)
			}
		}
	}
	// La plus grave en premier : c'est l'ordre dans lequel l'UI les affiche, et
	// celui dans lequel on les lit.
	sort.SliceStable(gates, func(i, j int) bool { return !gates[i].Ok && gates[j].Ok })

	r.mu.Lock()
	cancelled := handle.cancelled
	if r.checks[task.ID] == handle {
		delete(r.checks, task.ID)
	}
	r.mu.Unlock()

	updated, err := r.store.PatchTask(task.ID, func(t *Task) {
		t.Checking = false
		t.CheckStartedAt = nil
		if cancelled {
			return // annulée pour laisser la place : le résultat ne dit rien
		}
		t.Checks = gates
		if sha != "" {
			t.WorkSha = sha
		}
	})
	close(handle.done)
	if err != nil {
		return
	}
	r.publishTask(updated)
	if cancelled {
		return
	}
	// La fabrique décide de la suite : réparer d'abord (un relecteur n'a pas à
	// relire ce qui ne compile pas), accepter ensuite si tout est vert.
	if r.maybeRepair(updated, project, gates) {
		return
	}
	r.requestAutoAccept(updated.ID)
}

// maybeRepair relance l'agent sur une porte d'exécution rouge, au plus
// Factory.Repair fois d'affilée, avant toute remontée à l'humain. Rend true
// quand l'agent repart : l'appelant n'a plus rien à décider.
//
// Seules les portes d'exécution déclenchent une reprise. Le budget de lecture
// est exclu à dessein : demander à un agent de raccourcir son travail pour
// tenir dans un temps de lecture, c'est lui demander de le réécrire pour une
// raison de forme, et un diff trop long mérite un œil humain, pas un tour de
// modèle de plus.
func (r *Runner) maybeRepair(task Task, project Project, gates []Check) bool {
	limit := project.Factory.Repair
	if limit <= 0 || task.Status != "review" {
		return false
	}
	var failed *Check
	for i := range gates {
		if !gates[i].Ok && gates[i].Kind == "" && gates[i].Reason != "cancelled" {
			failed = &gates[i]
			break
		}
	}
	if failed == nil {
		return false
	}
	if task.Repairs >= limit {
		marker := fmt.Sprintf("[repair-limit:%d]", limit)
		if !r.lastMessageIs(task.ID, marker) {
			if msg, updated, err := r.store.AddMessage(task.ID, "agent", "", marker); err == nil {
				r.publishMessage(msg)
				r.publishTask(updated)
			}
		}
		return false
	}
	patched, err := r.store.PatchTask(task.ID, func(t *Task) { t.Repairs++ })
	if err != nil {
		return false
	}
	if msg, updated, err := r.store.AddMessage(task.ID, "agent", "", fmt.Sprintf("[repair:%d]", patched.Repairs)); err == nil {
		r.publishMessage(msg)
		r.publishTask(updated)
	}
	go r.startQueued(task.ID, repairFeedback(*failed))
	return true
}

// repairFeedback : ce que l'agent reçoit. La sortie de la commande, pas une
// paraphrase : c'est elle qui dit quoi corriger.
func repairFeedback(c Check) string {
	return fmt.Sprintf("The project check `%s` fails on your work (%s). Fix it. End of its output:\n\n%s\n\n"+
		"Change nothing else, and do not weaken the check itself to make it pass.", c.Label, c.Reason, lastChars(c.Output, 4000))
}

// lastMessageIs dit si le dernier message du fil est exactement text : un
// marqueur informatif ne se répète pas à chaque vérification relancée.
func (r *Runner) lastMessageIs(taskID, text string) bool {
	msgs := r.store.GetMessages(taskID)
	return len(msgs) > 0 && msgs[len(msgs)-1].Text == text
}

// resetRepairs : un message humain, ou un redépart de zéro, rouvre le crédit de
// reprises de la tâche.
func (r *Runner) resetRepairs(taskID string) {
	_, _ = r.store.PatchTask(taskID, func(t *Task) {
		if t.Repairs > 0 {
			t.Repairs = 0
		}
	})
}

// requestAutoAccept confie la tâche à la fabrique (hook posé par NewServer),
// qui décide seule si les conditions tiennent. Dans une goroutine à part :
// accepter annule la vérification et le relecteur, et les attend.
func (r *Runner) requestAutoAccept(taskID string) {
	if r.autoAccept == nil {
		return
	}
	go r.autoAccept(taskID)
}

// hasReadPlan dit si le plan de relecture peut être produit : cribelo installé.
// Le résultat n'est pas mémorisé, un LookPath coûte un accès disque et une
// installation en cours de session doit se voir.
func hasReadPlan() bool {
	if cribeloBin == "" {
		return false
	}
	_, err := exec.LookPath(cribeloBin)
	return err == nil
}

// readPlanCheck mesure le travail d'une tâche avec cribelo : son texte est le
// plan de relecture (les fichiers à lire, dans l'ordre, et le temps que ça
// coûte), son code de retour est la porte quand un budget est réglé.
//
// La sortie n'est pas parsée. Elle est écrite pour être lue par un humain, ce
// n'est pas un format documenté, et un parser à l'aveugle casserait au premier
// changement de rendu. Le texte est donc gardé tel quel et affiché tel quel.
func readPlanCheck(ctx context.Context, task Task, budget, sha string) (Check, bool) {
	args := []string{"--base", task.Base}
	label := cribeloBin + " --base " + task.Base
	if budget = strings.TrimSpace(budget); budget != "" {
		args = append(args, "--fail-over", budget)
		label += " --fail-over " + budget
	}
	runCtx, cancel := context.WithTimeout(ctx, readPlanTimeout)
	defer cancel()

	out := &tailBuffer{max: checkOutputTail}
	cmd := exec.CommandContext(runCtx, cribeloBin, args...)
	cmd.Dir = task.WorktreeDir
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	started := time.Now()
	err := cmd.Run()
	text := strings.TrimRight(out.String(), "\n")

	// Annulé, ou cribelo n'a pas su lire ce dépôt (langage inconnu, pas de
	// diff) : il n'y a pas de plan, et ce n'est pas un échec de la tâche. Une
	// porte qui ne sait pas mesurer ne doit pas peser sur une acceptation.
	if ctx.Err() != nil || text == "" {
		return Check{}, false
	}
	at := time.Now().UTC()
	c := Check{
		Kind: "read", Label: label, Ok: err == nil, Sha: sha, At: &at,
		DurationMs: time.Since(started).Milliseconds(), Output: text,
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case budget == "":
		// Sans budget, il n'y a pas de porte : le texte reste un plan, quel que
		// soit ce que cribelo a décidé de son côté (.cribelo.yaml peut porter
		// ses propres règles, qui ne sont pas un verdict de Sillage).
		c.Ok = true
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
		// La porte a parlé : le travail dépasse le budget de lecture.
		c.Reason = "over " + budget
	default:
		// cribelo n'a pas tourné (version trop ancienne, dépôt illisible) :
		// garder le texte comme plan, sans porte.
		c.Ok = true
	}
	return c, true
}

// CancelCheck arrête la vérification en cours d'une tâche et attend qu'elle ait
// rendu la main (processus tués, état écrit). Sans effet s'il n'y en a pas.
// Le relecteur (peer.go), qui lit le même worktree, s'arrête avec elle.
func (r *Runner) CancelCheck(taskID string) {
	r.cancelPeer(taskID)
	r.cancelCheckOnly(taskID)
}

func (r *Runner) cancelCheckOnly(taskID string) {
	r.mu.Lock()
	handle := r.checks[taskID]
	if handle != nil {
		handle.cancelled = true
		delete(r.checks, taskID)
	}
	r.mu.Unlock()
	if handle == nil {
		return
	}
	handle.cancel()
	<-handle.done
}

// waitChecks attend la fin des vérifications en cours. Réservé aux tests.
func (r *Runner) waitChecks() { r.checkWG.Wait() }

// runCheckCommand exécute command avec sh dans dir, dans son propre groupe de
// process : une suite de tests lance des enfants (go test → binaires de test,
// npm → node), et l'annulation doit les viser tous.
func runCheckCommand(ctx context.Context, dir, command string, env []string) (ok bool, reason, output string) {
	out := &tailBuffer{max: checkOutputTail}
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Un petit-enfant qui garde la sortie ouverte ne doit pas bloquer Wait.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return false, "error: " + err.Error(), ""
	}
	done := make(chan struct{})
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait(); close(done) }()

	var err error
	select {
	case err = <-waitErr:
	case <-ctx.Done():
		killGroup(cmd, done)
		err = <-waitErr
	}
	text := strings.TrimRight(out.String(), "\n")
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return false, "timeout", text
	case ctx.Err() != nil:
		return false, "cancelled", text
	case err == nil:
		return true, "", text
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return false, fmt.Sprintf("exit %d", exitErr.ExitCode()), text
	}
	return false, "error: " + err.Error(), text
}
