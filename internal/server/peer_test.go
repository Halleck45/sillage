package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func addFakeReviewer(t *testing.T, f *deliveryFixture) Agent {
	t.Helper()
	a, err := f.srv.store.AddAgent("Relecteur", "🦉", "#888888", "fake", "sim", "")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}
	return a
}

func waitTask(t *testing.T, f *deliveryFixture, id string, what string, ok func(Task) bool) Task {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		task, _ := f.srv.store.GetTask(id)
		if ok(task) {
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	task, _ := f.srv.store.GetTask(id)
	t.Fatalf("%s : jamais atteint, statut %s, peer %+v", what, task.Status, task.Peer)
	return Task{}
}

func withReviewer(t *testing.T, f *deliveryFixture, reviewer string) string {
	t.Helper()
	old := fakePeerDelay
	fakePeerDelay = 50 * time.Millisecond
	t.Cleanup(func() { f.srv.runner.waitPeers(); fakePeerDelay = old })
	id, _ := f.addTask(t, "Binôme", "a.txt", "a\n")
	if _, err := f.srv.store.UpdateTask(id, func(tk *Task) { tk.ReviewerID = reviewer }); err != nil {
		t.Fatal(err)
	}
	return id
}

// La boucle complète : le relecteur demande un changement, l'agent repart avec,
// le relecteur donne son feu vert et la main revient à l'humain.
func TestPeerReviewLoop(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	rev := addFakeReviewer(t, f)
	id := withReviewer(t, f, rev.ID)

	if !f.srv.runner.StartPeerReview(id) {
		t.Fatal("la relecture aurait dû partir")
	}
	waitTask(t, f, id, "retour à l'agent", func(tk Task) bool { return tk.Status == "running" })
	task := waitTask(t, f, id, "feu vert", func(tk Task) bool {
		return tk.Status == "review" && tk.Peer != nil && tk.Peer.Verdict == "approve" && !tk.Peer.Running && tk.Unread
	})
	if task.Peer.Rounds != 2 {
		t.Fatalf("deux relectures attendues, reçu %d", task.Peer.Rounds)
	}
	if task.Review != nil {
		t.Fatal("le feu vert d'un agent ne vaut pas relecture humaine")
	}
	var verdicts []string
	for _, m := range f.srv.store.GetMessages(id) {
		if m.AgentID == rev.ID {
			verdicts = append(verdicts, m.Verdict)
		}
	}
	if strings.Join(verdicts, ",") != "changes,approve" {
		t.Fatalf("verdicts inattendus : %v", verdicts)
	}
	if f.srv.runner.StartPeerReview(id) {
		t.Fatal("un travail approuvé et inchangé ne se relit pas deux fois")
	}
}

func TestPeerReviewStopsAtLimit(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	id := withReviewer(t, f, addFakeReviewer(t, f).ID)
	if _, err := f.srv.store.UpdateTask(id, func(tk *Task) { tk.Peer = &PeerReview{Rounds: peerMaxRounds, Verdict: "changes"} }); err != nil {
		t.Fatal(err)
	}
	if f.srv.runner.StartPeerReview(id) {
		t.Fatal("la boucle doit s'arrêter à sa borne")
	}
	f.srv.runner.resetPeerRounds(id)
	if !f.srv.runner.StartPeerReview(id) {
		t.Fatal("un message humain doit rouvrir la boucle")
	}
	f.srv.runner.cancelPeer(id)
}

// Accepter pendant une relecture l'arrête : elle ne relance pas l'agent après.
func TestAcceptStopsPeerReview(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	id := withReviewer(t, f, addFakeReviewer(t, f).ID)
	fakePeerDelay = 10 * time.Second
	f.srv.runner.StartPeerReview(id)
	if rec := f.accept(t, id); rec.Code != http.StatusOK {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body)
	}
	task, _ := f.srv.store.GetTask(id)
	if task.Status != "accepted" || task.Peer.Running || task.Peer.Verdict != "" {
		t.Fatalf("relecture mal arrêtée : %s %+v", task.Status, task.Peer)
	}
}

func TestReviewerEndpoints(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	rev := addFakeReviewer(t, f)
	id := withReviewer(t, f, "")
	post := func(path, body string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		if strings.HasSuffix(path, "reviewer") {
			f.srv.handleSetReviewer(rec, req)
		} else {
			f.srv.handlePostMessage(rec, req)
		}
		return rec.Code
	}
	if c := post("/reviewer", `{"agentId":"echo"}`); c != http.StatusBadRequest {
		t.Fatalf("un agent ne se relit pas lui-même, reçu %d", c)
	}
	if c := post("/messages", `{"text":"et toi ?","to":"`+rev.ID+`"}`); c != http.StatusBadRequest {
		t.Fatalf("pas de relecteur, reçu %d", c)
	}
	if _, err := f.srv.store.UpdateTask(id, func(tk *Task) { tk.ReviewerID = rev.ID }); err != nil {
		t.Fatal(err)
	}
	if c := post("/messages", `{"text":"et toi ?","to":"`+rev.ID+`"}`); c != http.StatusAccepted {
		t.Fatalf("question au relecteur, reçu %d", c)
	}
	f.srv.runner.waitPeers()
	msgs := f.srv.store.GetMessages(id)
	if n := len(msgs); n != 2 || msgs[0].To != rev.ID || msgs[1].AgentID != rev.ID || msgs[1].Verdict != "" {
		t.Fatalf("fil inattendu : %+v", msgs)
	}
	if side := sideTalk(msgs); !strings.Contains(side, "et toi ?") || !strings.Contains(side, "Réponse simulée") {
		t.Fatalf("l'agent doit apprendre l'échange : %q", side)
	}
	if err := f.srv.store.DeleteAgent(rev.ID); err == nil {
		t.Fatal("un relecteur en poste ne se supprime pas")
	}
}

func TestExtractPeerVerdict(t *testing.T) {
	v, ok := extractPeerVerdict("Voici {pas du json}\n```json\n{\"verdict\":\"Changes\",\"comment\":\"a.go:1 { casse }\"}\n```")
	if !ok || v.Verdict != "changes" || v.Comment != "a.go:1 { casse }" {
		t.Fatalf("lecture inattendue : %v %+v", ok, v)
	}
	if _, ok := extractPeerVerdict(`{"verdict":"maybe","comment":"x"}`); ok {
		t.Fatal("verdict inconnu accepté")
	}
}
