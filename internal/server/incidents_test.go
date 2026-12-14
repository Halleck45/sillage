package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sentryFixture : une réponse d'organisation Sentry réduite à ce que Sillage
// lit. count arrive en chaîne, comme dans l'API.
const sentryFixture = `[
	{"id":"101","shortId":"WIDGET-1","title":"TypeError: cannot read 'id' of undefined",
	 "culprit":"app/cart.js in checkout","permalink":"https://sentry.io/organizations/acme/issues/101/",
	 "level":"error","status":"unresolved","count":"42","userCount":7,
	 "firstSeen":"2026-11-01T10:00:00Z","lastSeen":"2026-12-01T10:00:00Z","project":{"slug":"widget"}},
	{"id":"102","shortId":"WIDGET-2","title":"","metadata":{"type":"ValueError","value":"bad input"},
	 "permalink":"https://sentry.io/organizations/acme/issues/102/","status":"unresolved","count":"300",
	 "project":{"slug":"widget"}},
	{"id":"103","shortId":"OTHER-1","title":"Not our project","status":"unresolved","count":"900",
	 "project":{"slug":"autre-chose"}},
	{"id":"104","shortId":"WIDGET-3","title":"Already fixed","status":"resolved","count":"5",
	 "project":{"slug":"widget"}}
]`

func TestParseSentryIssuesFixture(t *testing.T) {
	got, err := parseSentryIssues([]byte(sentryFixture), "widget")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("deux erreurs du projet attendues, reçu %d : %+v", len(got), got)
	}
	// Les plus bruyantes d'abord.
	if got[0].Ref != "102" || got[0].Events != 300 {
		t.Fatalf("tri par nombre d'événements attendu : %+v", got)
	}
	// Titre absent : le type et la valeur le remplacent.
	if got[0].Title != "ValueError: bad input" {
		t.Fatalf("titre reconstruit attendu, reçu %q", got[0].Title)
	}
	if got[1].Ref != "101" || got[1].Users != 7 || got[1].Culprit != "app/cart.js in checkout" {
		t.Fatalf("erreur mal lue : %+v", got[1])
	}
	// Sans slug, le projet ne filtre plus, mais une erreur résolue reste dehors.
	all, err := parseSentryIssues([]byte(sentryFixture), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("trois erreurs non résolues attendues sans filtre, reçu %d", len(all))
	}
}

// setMonitorLister remplace le relèveur d'un genre, verrou tenu.
func setMonitorLister(srv *Server, kind string, fn incidentLister) {
	srv.watch.mu.Lock()
	srv.watch.incidents[kind] = fn
	srv.watch.mu.Unlock()
}

// addMonitor branche un moniteur et rend son identifiant.
func addMonitor(t *testing.T, srv *Server, projectID string, m Monitor) string {
	t.Helper()
	p, err := srv.store.AddMonitor(projectID, m)
	if err != nil {
		t.Fatal(err)
	}
	return p.Watch.Monitors[len(p.Watch.Monitors)-1].ID
}

// TestIncidentsNeedAToken : sans SILLAGE_SENTRY_TOKEN, rien ne sort sur le
// réseau et le réglage dit laquelle des variables manque.
func TestIncidentsNeedAToken(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "")
	setMonitorLister(srv, "sentry", func(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
		t.Error("aucun appel ne doit partir sans jeton")
		return nil, nil
	})
	addMonitor(t, srv, project.ID, Monitor{Kind: "sentry", Org: "acme"})
	srv.incidentsDue(context.Background())
	p, _ := srv.store.GetProject(project.ID)
	if !strings.Contains(p.Watch.Monitors[0].LastError, incidentEnvToken) {
		t.Fatalf("l'absence de jeton doit se lire sur le moniteur : %+v", p.Watch.Monitors[0])
	}
}

// TestCloudWatchNeedsNoToken : CloudWatch ne demande aucun jeton, ses
// identifiants étant ceux du CLI aws.
func TestCloudWatchNeedsNoToken(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "")
	t.Setenv(uptimeEnvToken, "")
	called := false
	setMonitorLister(srv, "cloudwatch", func(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
		called = true
		if token != "" {
			t.Errorf("cloudwatch ne doit recevoir aucun jeton, reçu %q", token)
		}
		if m.Region != "eu-west-3" {
			t.Errorf("la région doit arriver au relèveur, reçu %q", m.Region)
		}
		return nil, nil
	})
	addMonitor(t, srv, project.ID, Monitor{Kind: "cloudwatch", Region: "eu-west-3", Scope: "prod-"})
	srv.incidentsDue(context.Background())
	if !called {
		t.Fatal("la relève cloudwatch doit partir sans jeton")
	}
}

func TestAddMonitorValidates(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.AddProject("widget", "", "", []Repo{{Name: "widget", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		m   Monitor
		why string
	}{
		{Monitor{Kind: "rollbar", Org: "acme"}, "genre inconnu"},
		{Monitor{Kind: ""}, "genre vide"},
		{Monitor{Kind: "sentry"}, "sentry sans organisation"},
		{Monitor{Kind: "sentry", Org: "acme", BaseURL: "ftp://x"}, "url non http"},
		{Monitor{Kind: "cloudwatch", Region: "eu-west-3; rm -rf /"}, "région non alphanumérique"},
		{Monitor{Kind: "cloudwatch", Profile: "--debug"}, "profil qui se fait passer pour un drapeau"},
		{Monitor{Kind: "cloudwatch", PreCmd: strings.Repeat("x", monitorCmdMax+1)}, "enveloppe trop longue"},
	} {
		if _, err := store.AddMonitor(p.ID, bad.m); err == nil {
			t.Fatalf("un moniteur %s doit être refusé", bad.why)
		}
	}

	// Trois genres cohabitent sur le même projet : c'est tout l'intérêt.
	addSentry := Monitor{Kind: "sentry", Org: "acme", Scope: "widget", MinEvents: 10}
	if _, err := store.AddMonitor(p.ID, addSentry); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMonitor(p.ID, Monitor{Kind: "cloudwatch", Region: "eu-west-3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMonitor(p.ID, Monitor{Kind: "uptimerobot", PreCmd: "echo nope"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMonitor(p.ID, addSentry); err == nil {
		t.Fatal("le même moniteur ne doit pas être branché deux fois")
	}
	got, _ := store.GetProject(p.ID)
	if len(got.Watch.Monitors) != 3 {
		t.Fatalf("trois moniteurs attendus : %+v", got.Watch.Monitors)
	}
	var sentry, cw, ur Monitor
	for _, m := range got.Watch.Monitors {
		switch m.Kind {
		case "sentry":
			sentry = m
		case "cloudwatch":
			cw = m
		case "uptimerobot":
			ur = m
		}
	}
	if sentry.Label != "Sentry acme/widget" || cw.Label != "CloudWatch" || ur.Label != "UptimeRobot" {
		t.Fatalf("libellés par défaut attendus : %q %q %q", sentry.Label, cw.Label, ur.Label)
	}
	// Les champs d'un autre genre sont nettoyés : un seuil n'a pas de sens
	// pour une alarme, une organisation Sentry non plus.
	// L'enveloppe de shell est réservée à CloudWatch : un jeton suffit aux
	// deux autres, et leur en donner une ouvrirait une porte pour rien.
	if cw.MinEvents != 0 || cw.Org != "" || ur.Region != "" || ur.PreCmd != "" {
		t.Fatalf("les champs hors genre doivent être vidés : %+v %+v", cw, ur)
	}
	if _, err := store.RemoveMonitor(p.ID, "mon-inconnu"); err == nil {
		t.Fatal("retirer un moniteur inconnu doit échouer")
	}
	if _, err := store.RemoveMonitor(p.ID, sentry.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = store.GetProject(p.ID); len(got.Watch.Monitors) != 2 {
		t.Fatalf("le moniteur doit être retiré : %+v", got.Watch.Monitors)
	}
}

// TestIncidentPollThresholdAndDedupe : le seuil écarte le bruit, une erreur
// déjà suivie ne revient pas, et une erreur qui sort de la liste des non
// résolues se range dans « Livré ».
func TestIncidentPollThresholdAndDedupe(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "tok")
	items := []prodItem{
		{Ref: "101", ShortID: "WIDGET-1", Title: "TypeError", Events: 42, Users: 7, URL: "https://sentry.io/1"},
		{Ref: "102", ShortID: "WIDGET-2", Title: "Du bruit", Events: 2},
	}
	calls := 0
	setMonitorLister(srv, "sentry", func(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
		calls++
		if token != "tok" {
			t.Errorf("jeton attendu, reçu %q", token)
		}
		return items, nil
	})
	monID := addMonitor(t, srv, project.ID, Monitor{Kind: "sentry", Org: "acme", MinEvents: 10})

	srv.incidentsDue(context.Background())
	sigs := srv.store.IncidentSignals(project.ID)
	if len(sigs) != 1 {
		t.Fatalf("seule l'erreur au-dessus du seuil doit rendre un signal, reçu %d : %+v", len(sigs), sigs)
	}
	sig := sigs[0]
	if sig.Kind != "incident" || sig.Status != "ready" || sig.SourceID != "sentry:101" {
		t.Fatalf("signal mal formé : %+v", sig)
	}
	if sig.Decision != "fix" || sig.Verdict == "" || sig.Review == "" || sig.AnalyzedAt == nil {
		t.Fatalf("le signal doit arriver déjà analysé : %+v", sig)
	}
	if sig.Priority != "high" {
		t.Fatalf("des utilisateurs touchés doivent relever la priorité, reçu %q", sig.Priority)
	}
	if !strings.Contains(sig.Body, "42 events") {
		t.Fatalf("les chiffres de l'erreur doivent rester lisibles : %q", sig.Body)
	}

	// Une relève trop rapprochée ne repart pas.
	srv.incidentsDue(context.Background())
	if calls != 1 {
		t.Fatalf("la périodicité doit tenir, %d appels", calls)
	}

	// Relève due, même liste : rien de neuf.
	ageMonitor(t, srv, project.ID, monID, -2*incidentInterval)
	srv.incidentsDue(context.Background())
	if n := len(srv.store.IncidentSignals(project.ID)); n != 1 {
		t.Fatalf("une erreur déjà suivie ne doit pas revenir, %d signaux", n)
	}

	// L'erreur est résolue chez le fournisseur : elle quitte la liste.
	items = items[1:]
	ageMonitor(t, srv, project.ID, monID, -2*incidentInterval)
	srv.incidentsDue(context.Background())
	sigs = srv.store.IncidentSignals(project.ID)
	if len(sigs) != 1 || sigs[0].Status != "closed" || sigs[0].ClosedAt == nil {
		t.Fatalf("une erreur résolue doit se ranger d'elle-même : %+v", sigs)
	}
}

// TestIncidentCloseStaysWithinItsKind : la relève d'un genre ne ferme pas les
// signaux d'un autre, et s'abstient quand deux moniteurs du même genre
// cohabitent (la liste de l'un ne dit rien des éléments de l'autre).
func TestIncidentCloseStaysWithinItsKind(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "tok")
	t.Setenv(uptimeEnvToken, "key")
	sentryItems := []prodItem{{Ref: "101", ShortID: "WIDGET-1", Title: "TypeError"}}
	upItems := []prodItem{{Ref: "7", ShortID: "api", Title: "api is down"}}
	setMonitorLister(srv, "sentry", func(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
		return sentryItems, nil
	})
	setMonitorLister(srv, "uptimerobot", func(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
		return upItems, nil
	})
	sentryID := addMonitor(t, srv, project.ID, Monitor{Kind: "sentry", Org: "acme"})
	upID := addMonitor(t, srv, project.ID, Monitor{Kind: "uptimerobot"})

	srv.incidentsDue(context.Background())
	if n := len(srv.store.IncidentSignals(project.ID)); n != 2 {
		t.Fatalf("un signal par moniteur attendu, reçu %d", n)
	}

	// La panne est réparée, l'erreur Sentry non : seul le signal uptimerobot
	// se range, celui de Sentry reste ouvert.
	upItems = nil
	ageMonitor(t, srv, project.ID, sentryID, -2*incidentInterval)
	ageMonitor(t, srv, project.ID, upID, -2*incidentInterval)
	srv.incidentsDue(context.Background())
	for _, sig := range srv.store.IncidentSignals(project.ID) {
		switch sig.SourceID {
		case "uptimerobot:7":
			if sig.Status != "closed" {
				t.Fatalf("la panne réparée doit se ranger : %+v", sig)
			}
		case "sentry:101":
			if sig.Status != "ready" {
				t.Fatalf("l'erreur Sentry ne doit pas être fermée par une autre relève : %+v", sig)
			}
		default:
			t.Fatalf("signal inattendu : %+v", sig)
		}
	}

	// Un second moniteur du même genre éteint la fermeture automatique.
	addMonitor(t, srv, project.ID, Monitor{Kind: "sentry", Org: "autre"})
	sentryItems = nil
	ageMonitor(t, srv, project.ID, sentryID, -2*incidentInterval)
	srv.incidentsDue(context.Background())
	for _, sig := range srv.store.IncidentSignals(project.ID) {
		if sig.SourceID == "sentry:101" && sig.Status != "ready" {
			t.Fatalf("avec deux moniteurs du même genre, rien ne se ferme tout seul : %+v", sig)
		}
	}
}

// TestIncidentFetchErrorStaysOnTheMonitor : un fournisseur injoignable se lit
// sur son moniteur et n'invente aucun signal.
func TestIncidentFetchErrorStaysOnTheMonitor(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "tok")
	setMonitorLister(srv, "sentry", func(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
		return nil, errors.New("the error tracker refused the token")
	})
	addMonitor(t, srv, project.ID, Monitor{Kind: "sentry", Org: "acme"})
	srv.incidentsDue(context.Background())
	p, _ := srv.store.GetProject(project.ID)
	if !strings.Contains(p.Watch.Monitors[0].LastError, "refused the token") {
		t.Fatalf("l'erreur doit rester lisible : %+v", p.Watch.Monitors[0])
	}
	if p.Watch.Monitors[0].LastSeenAt != nil {
		t.Fatal("une relève en échec ne vaut pas une relève")
	}
	if n := len(srv.store.IncidentSignals(project.ID)); n != 0 {
		t.Fatalf("aucun signal ne doit sortir d'un échec, %d", n)
	}
}

// TestLegacyIncidentsBecomeAMonitor : un projet branché sur Sentry avant le
// format 22 garde son réglage et sa date de relève. Sans cette migration, le
// champ disparaîtrait en silence à la première sauvegarde du nouveau binaire.
func TestLegacyIncidentsBecomeAMonitor(t *testing.T) {
	dir := t.TempDir()
	legacy := `{
  "FormatVersion": 21,
  "Projects": {"p1": {"id":"p1","name":"widget","watch":{"enabled":true,"agentId":"echo",
    "incidents":{"provider":"sentry","org":"acme","projectSlug":"widget","minEvents":10,
                 "baseUrl":"https://sentry.acme.test","lastSeenAt":"2026-12-01T10:00:00Z",
                 "lastError":"boom"}}}},
  "Cards": {}, "Tasks": {}, "Messages": {}, "Agents": {}
}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p, ok := s.GetProject("p1")
	if !ok {
		t.Fatal("projet perdu")
	}
	if len(p.Watch.Monitors) != 1 {
		t.Fatalf("le suivi d'erreurs doit devenir un moniteur : %+v", p.Watch.Monitors)
	}
	m := p.Watch.Monitors[0]
	if m.ID == "" || m.Kind != "sentry" || m.Org != "acme" || m.Scope != "widget" {
		t.Fatalf("réglage mal repris : %+v", m)
	}
	if m.MinEvents != 10 || m.BaseURL != "https://sentry.acme.test" {
		t.Fatalf("seuil ou hôte perdus : %+v", m)
	}
	if m.LastSeenAt == nil || m.LastError != "boom" {
		t.Fatalf("l'état de relève doit survivre : %+v", m)
	}
	if m.Label != "Sentry acme/widget" {
		t.Fatalf("libellé déduit attendu, reçu %q", m.Label)
	}
	// Rejouer la migration ne doit pas doubler le moniteur : le champ hérité
	// reste dans le JSON du fichier d'origine, pas dans celui qu'on réécrit.
	if _, err := NewStore(dir); err != nil {
		t.Fatal(err)
	}
	again, _ := s.GetProject("p1")
	if len(again.Watch.Monitors) != 1 {
		t.Fatalf("la migration ne doit pas doubler le moniteur : %+v", again.Watch.Monitors)
	}
}

// Les deux routes du panneau Connecteurs : brancher un moniteur, le retirer.
// Elles ne portent aucun secret, c'est tout l'intérêt du modèle.
func TestMonitorRoutes(t *testing.T) {
	srv := newTestServer(t)
	p, err := srv.store.AddProject("widget", "", "", []Repo{{Name: "widget", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/projects/"+p.ID+"/monitors", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	if w := post(`{"kind":"datadog"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("un genre inconnu doit être refusé, reçu %d : %s", w.Code, w.Body.String())
	}
	if w := post(`{"kind":"sentry"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("Sentry sans organisation doit être refusé, reçu %d : %s", w.Code, w.Body.String())
	}
	w := post(`{"kind":"cloudwatch","region":"eu-west-3","scope":"prod-"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("attendu 200, reçu %d : %s", w.Code, w.Body.String())
	}
	var out ProjectOut
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Watch.Monitors) != 1 || out.Watch.Monitors[0].Label != "CloudWatch prod-" {
		t.Fatalf("la réponse doit porter le moniteur : %+v", out.Watch.Monitors)
	}
	// La réponse dit si la relève pourra partir, jamais le jeton lui-même.
	if _, ok := out.MonitorReady["cloudwatch"]; !ok {
		t.Fatalf("monitorReady doit renseigner le genre branché : %+v", out.MonitorReady)
	}
	monitorID := out.Watch.Monitors[0].ID

	del := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/projects/"+p.ID+"/monitors/"+id, nil)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	if w := del("mon-inconnu"); w.Code != http.StatusNotFound {
		t.Fatalf("un moniteur inconnu doit rendre 404, reçu %d", w.Code)
	}
	if w := del(monitorID); w.Code != http.StatusOK {
		t.Fatalf("attendu 200, reçu %d : %s", w.Code, w.Body.String())
	}
	got, _ := srv.store.GetProject(p.ID)
	if len(got.Watch.Monitors) != 0 {
		t.Fatalf("le moniteur doit avoir disparu : %+v", got.Watch.Monitors)
	}
}

// ageMonitor vieillit la dernière relève d'un moniteur pour qu'il soit dû.
func ageMonitor(t *testing.T, srv *Server, projectID, monitorID string, d time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(d)
	if err := srv.store.UpdateMonitor(projectID, monitorID, func(m *Monitor) { m.LastSeenAt = &at }); err != nil {
		t.Fatal(err)
	}
}
