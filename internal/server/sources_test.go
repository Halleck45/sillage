package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestReduceSourceKeepsWhatMatters(t *testing.T) {
	releases := []byte(`[
		{"name":"v2.0.0","tag_name":"v2.0.0","published_at":"2026-01-02T00:00:00Z","body":"Drops PHP 8.1"},
		{"name":"v2.0.0-rc1","tag_name":"v2.0.0-rc1","published_at":"2026-01-01T00:00:00Z","body":"nope","prerelease":true}
	]`)
	got := reduceSource("release", releases)
	if !strings.Contains(got, "v2.0.0") || !strings.Contains(got, "Drops PHP 8.1") {
		t.Fatalf("la release publiée doit rester :\n%s", got)
	}
	if strings.Contains(got, "rc1") {
		t.Fatalf("une préversion n'est pas une publication :\n%s", got)
	}

	atom := []byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom">
		<entry><title>Deprecating the old API</title><updated>2026-02-01T00:00:00Z</updated>
		<summary>&lt;p&gt;The v1 endpoint goes away&lt;/p&gt;</summary></entry></feed>`)
	got = reduceSource("feed", atom)
	if !strings.Contains(got, "Deprecating the old API") || !strings.Contains(got, "v1 endpoint goes away") {
		t.Fatalf("l'entrée Atom doit être lisible :\n%s", got)
	}
	if strings.Contains(got, "<p>") {
		t.Fatalf("le HTML du résumé doit tomber :\n%s", got)
	}

	rss := []byte(`<rss><channel><item><title>Pricing change</title><pubDate>Mon, 02 Feb 2026</pubDate>
		<description>Now 20 per seat</description></item></channel></rss>`)
	if got = reduceSource("feed", rss); !strings.Contains(got, "Pricing change") {
		t.Fatalf("un flux RSS doit se lire aussi :\n%s", got)
	}

	page := []byte("<html><head><style>body{color:red}</style><script>var a='<b>'</script></head><body><h1>Plans</h1>\n<p>29&nbsp;per month</p></body></html>")
	got = reduceSource("page", page)
	if !strings.Contains(got, "Plans") || !strings.Contains(got, "29 per month") {
		t.Fatalf("le texte de la page doit rester :\n%s", got)
	}
	if strings.Contains(got, "color:red") || strings.Contains(got, "var a") {
		t.Fatalf("le style et le script doivent tomber :\n%s", got)
	}
}

// TestSourceHashIgnoresUnchangedContent : l'empreinte est ce qui évite de
// relancer un agent à chaque relève.
func TestSourceHashIgnoresUnchangedContent(t *testing.T) {
	a := reduceSource("page", []byte("<p>Hello</p>"))
	b := reduceSource("page", []byte("<div>Hello</div>"))
	if sourceHash(a) != sourceHash(b) {
		t.Fatal("deux balisages du même texte doivent donner la même empreinte")
	}
	if sourceHash(a) == sourceHash(reduceSource("page", []byte("<p>Hello world</p>"))) {
		t.Fatal("un texte différent doit changer l'empreinte")
	}
}

func TestAddSourceValidates(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.AddProject("Sillage", "", "", []Repo{{Name: "sillage", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct{ kind, url, label, token, why string }{
		{"nope", "https://example.com", "X", "", "genre inconnu"},
		{"page", "ftp://example.com", "X", "", "schéma non http"},
		{"page", "javascript:alert(1)", "X", "", "pseudo-schéma"},
		{"page", "https://example.com", "", "", "sans libellé"},
		{"page", "https://example.com", "X", "AWS_SECRET_ACCESS_KEY", "jeton hors préfixe SILLAGE_"},
	} {
		if _, err := store.AddSource(p.ID, bad.kind, bad.url, bad.label, bad.token); err == nil {
			t.Fatalf("une source %s doit être refusée", bad.why)
		}
	}
	if _, err := store.AddSource(p.ID, "page", "https://example.com/pricing", "Concurrent", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSource(p.ID, "feed", "https://EXAMPLE.com/pricing", "Doublon", ""); err == nil {
		t.Fatal("la même URL ne doit pas être suivie deux fois")
	}
	got, _ := store.GetProject(p.ID)
	if len(got.Watch.Sources) != 1 || got.Watch.Sources[0].ID == "" {
		t.Fatalf("source mal enregistrée : %+v", got.Watch.Sources)
	}
	srcID := got.Watch.Sources[0].ID
	if _, err := store.RemoveSource(p.ID, "src-inconnue"); err == nil {
		t.Fatal("retirer une source inconnue doit échouer")
	}
	if _, err := store.RemoveSource(p.ID, srcID); err != nil {
		t.Fatal(err)
	}
	if got, _ = store.GetProject(p.ID); len(got.Watch.Sources) != 0 {
		t.Fatal("la source aurait dû disparaître")
	}
}

// TestSourcePollOnlyAnalyzesChanges : la première relève pose l'empreinte sans
// analyser, une relève identique ne fait rien, et seul un changement rend un
// constat.
func TestSourcePollOnlyAnalyzesChanges(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	content := "## v1.0.0\nrien de neuf"
	srv.watch.mu.Lock()
	srv.watch.source = func(ctx context.Context, src Source) (string, error) { return content, nil }
	srv.watch.mu.Unlock()

	if _, err := srv.store.AddSource(project.ID, "release", "https://api.github.test/releases", "Amont", ""); err != nil {
		t.Fatal(err)
	}
	srv.sourcesDue(context.Background())
	if n := len(srv.store.SourceSignals(project.ID)); n != 0 {
		t.Fatalf("la première relève ne doit rien analyser, %d constats", n)
	}
	p, _ := srv.store.GetProject(project.ID)
	if p.Watch.Sources[0].LastHash == "" || p.Watch.Sources[0].LastSeenAt == nil {
		t.Fatalf("la première relève doit poser l'empreinte : %+v", p.Watch.Sources[0])
	}

	// Une relève trop rapprochée ne repasse pas.
	srv.sourcesDue(context.Background())

	// Contenu identique, relève due : rien à analyser.
	ageSource(t, srv, project, -2*sourceInterval)
	srv.sourcesDue(context.Background())
	if n := len(srv.store.SourceSignals(project.ID)); n != 0 {
		t.Fatalf("un contenu inchangé ne doit rien analyser, %d constats", n)
	}

	// Contenu nouveau : un constat, et un seul même si la source rebouge avec
	// le même titre de constat.
	content = "## v2.0.0\ngrosse rupture"
	ageSource(t, srv, project, -2*sourceInterval)
	srv.sourcesDue(context.Background())
	sigs := srv.store.SourceSignals(project.ID)
	if len(sigs) != 1 {
		t.Fatalf("un changement doit rendre un constat, reçu %d", len(sigs))
	}
	if sigs[0].Kind != "ecosystem" || sigs[0].Status != "ready" || sigs[0].SourceID == "" || sigs[0].Verdict == "" {
		t.Fatalf("constat mal formé : %+v", sigs[0])
	}
	content = "## v2.0.1\nencore"
	ageSource(t, srv, project, -2*sourceInterval)
	srv.sourcesDue(context.Background())
	if n := len(srv.store.SourceSignals(project.ID)); n != 1 {
		t.Fatalf("un constat de même titre ne doit pas revenir, %d constats", n)
	}
}

// TestSourceErrorStaysOnTheSource : une source injoignable n'arrête pas la
// relève et dit pourquoi elle est muette.
func TestSourceErrorStaysOnTheSource(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	srv.watch.mu.Lock()
	srv.watch.source = func(ctx context.Context, src Source) (string, error) {
		return "", context.DeadlineExceeded
	}
	srv.watch.mu.Unlock()
	if _, err := srv.store.AddSource(project.ID, "page", "https://example.test/pricing", "Concurrent", ""); err != nil {
		t.Fatal(err)
	}
	srv.sourcesDue(context.Background())
	p, _ := srv.store.GetProject(project.ID)
	if p.Watch.Sources[0].LastError == "" {
		t.Fatal("l'erreur doit rester lisible sur la source")
	}
	if p.Watch.Sources[0].LastHash != "" {
		t.Fatal("une relève en échec ne doit pas poser d'empreinte")
	}
}

// ageSource vieillit la dernière relève pour que la source soit due.
func ageSource(t *testing.T, srv *Server, project Project, d time.Duration) {
	t.Helper()
	p, _ := srv.store.GetProject(project.ID)
	for _, src := range p.Watch.Sources {
		at := time.Now().UTC().Add(d)
		if err := srv.store.UpdateSource(p.ID, src.ID, func(x *Source) { x.LastSeenAt = &at }); err != nil {
			t.Fatal(err)
		}
	}
}
