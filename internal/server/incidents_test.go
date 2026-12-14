package server

import (
	"context"
	"errors"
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
	if got[0].ID != "102" || got[0].Events != 300 {
		t.Fatalf("tri par nombre d'événements attendu : %+v", got)
	}
	// Titre absent : le type et la valeur le remplacent.
	if got[0].Title != "ValueError: bad input" {
		t.Fatalf("titre reconstruit attendu, reçu %q", got[0].Title)
	}
	if got[1].ID != "101" || got[1].Users != 7 || got[1].Culprit != "app/cart.js in checkout" {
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

// TestIncidentsNeedAToken : sans SILLAGE_SENTRY_TOKEN, rien ne sort sur le
// réseau et le réglage dit pourquoi.
func TestIncidentsNeedAToken(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "")
	srv.watch.mu.Lock()
	srv.watch.incidents = func(ctx context.Context, cfg Incidents, token string) ([]forgeIncident, error) {
		t.Error("aucun appel ne doit partir sans jeton")
		return nil, nil
	}
	srv.watch.mu.Unlock()
	if _, err := srv.store.SetIncidents(project.ID, Incidents{Provider: "sentry", Org: "acme"}); err != nil {
		t.Fatal(err)
	}
	srv.incidentsDue(context.Background())
	p, _ := srv.store.GetProject(project.ID)
	if p.Watch.Incidents == nil || !strings.Contains(p.Watch.Incidents.LastError, incidentEnvToken) {
		t.Fatalf("l'absence de jeton doit se lire sur le réglage : %+v", p.Watch.Incidents)
	}
}

func TestSetIncidentsValidates(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.AddProject("widget", "", "", []Repo{{Name: "widget", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		cfg Incidents
		why string
	}{
		{Incidents{Provider: "rollbar", Org: "acme"}, "fournisseur inconnu"},
		{Incidents{Provider: "sentry"}, "sans organisation"},
		{Incidents{Provider: "sentry", Org: "acme", BaseURL: "ftp://x"}, "url non http"},
	} {
		if _, err := store.SetIncidents(p.ID, bad.cfg); err == nil {
			t.Fatalf("un réglage %s doit être refusé", bad.why)
		}
	}
	if _, err := store.SetIncidents(p.ID, Incidents{Provider: "sentry", Org: "acme", ProjectSlug: "widget", MinEvents: 10}); err != nil {
		t.Fatal(err)
	}
	// Régler un seuil ne doit pas faire repartir la relève de zéro.
	at := time.Now().UTC().Add(-time.Minute)
	if err := store.UpdateIncidents(p.ID, func(c *Incidents) { c.LastSeenAt = &at }); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncidents(p.ID, Incidents{Provider: "sentry", Org: "acme", MinEvents: 50}); err != nil {
		t.Fatal(err)
	}
	got, _ := store.GetProject(p.ID)
	if got.Watch.Incidents.LastSeenAt == nil || got.Watch.Incidents.MinEvents != 50 {
		t.Fatalf("la date de relève doit survivre au changement de seuil : %+v", got.Watch.Incidents)
	}
	// Fournisseur vide : le suivi s'arrête.
	if _, err := store.SetIncidents(p.ID, Incidents{}); err != nil {
		t.Fatal(err)
	}
	if got, _ = store.GetProject(p.ID); got.Watch.Incidents != nil {
		t.Fatal("un fournisseur vide doit retirer le suivi")
	}
}

// TestIncidentPollThresholdAndDedupe : le seuil écarte le bruit, une erreur
// déjà suivie ne revient pas, et une erreur qui sort de la liste des non
// résolues se range dans « Livré ».
func TestIncidentPollThresholdAndDedupe(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "tok")
	items := []forgeIncident{
		{ID: "101", ShortID: "WIDGET-1", Title: "TypeError", Events: 42, Users: 7, URL: "https://sentry.io/1"},
		{ID: "102", ShortID: "WIDGET-2", Title: "Du bruit", Events: 2},
	}
	calls := 0
	srv.watch.mu.Lock()
	srv.watch.incidents = func(ctx context.Context, cfg Incidents, token string) ([]forgeIncident, error) {
		calls++
		if token != "tok" {
			t.Errorf("jeton attendu, reçu %q", token)
		}
		return items, nil
	}
	srv.watch.mu.Unlock()
	if _, err := srv.store.SetIncidents(project.ID, Incidents{Provider: "sentry", Org: "acme", MinEvents: 10}); err != nil {
		t.Fatal(err)
	}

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
	ageIncidents(t, srv, project, -2*incidentInterval)
	srv.incidentsDue(context.Background())
	if n := len(srv.store.IncidentSignals(project.ID)); n != 1 {
		t.Fatalf("une erreur déjà suivie ne doit pas revenir, %d signaux", n)
	}

	// L'erreur est résolue chez le fournisseur : elle quitte la liste.
	items = items[1:]
	ageIncidents(t, srv, project, -2*incidentInterval)
	srv.incidentsDue(context.Background())
	sigs = srv.store.IncidentSignals(project.ID)
	if len(sigs) != 1 || sigs[0].Status != "closed" || sigs[0].ClosedAt == nil {
		t.Fatalf("une erreur résolue doit se ranger d'elle-même : %+v", sigs)
	}
}

// TestIncidentFetchErrorStaysOnTheProject : un fournisseur injoignable se lit
// dans le réglage et n'invente aucun signal.
func TestIncidentFetchErrorStaysOnTheProject(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	t.Setenv(incidentEnvToken, "tok")
	srv.watch.mu.Lock()
	srv.watch.incidents = func(ctx context.Context, cfg Incidents, token string) ([]forgeIncident, error) {
		return nil, errors.New("the error tracker refused the token")
	}
	srv.watch.mu.Unlock()
	if _, err := srv.store.SetIncidents(project.ID, Incidents{Provider: "sentry", Org: "acme"}); err != nil {
		t.Fatal(err)
	}
	srv.incidentsDue(context.Background())
	p, _ := srv.store.GetProject(project.ID)
	if !strings.Contains(p.Watch.Incidents.LastError, "refused the token") {
		t.Fatalf("l'erreur doit rester lisible : %+v", p.Watch.Incidents)
	}
	if p.Watch.Incidents.LastSeenAt != nil {
		t.Fatal("une relève en échec ne vaut pas une relève")
	}
	if n := len(srv.store.IncidentSignals(project.ID)); n != 0 {
		t.Fatalf("aucun signal ne doit sortir d'un échec, %d", n)
	}
}

// ageIncidents vieillit la dernière relève pour que le projet soit dû.
func ageIncidents(t *testing.T, srv *Server, project Project, d time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(d)
	if err := srv.store.UpdateIncidents(project.ID, func(c *Incidents) { c.LastSeenAt = &at }); err != nil {
		t.Fatal(err)
	}
}
