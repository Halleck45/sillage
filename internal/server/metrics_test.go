package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseNumstatLine(t *testing.T) {
	cases := []struct {
		line string
		path string
		sum  int
		ok   bool
	}{
		{"12\t4\tinternal/server/store.go", "internal/server/store.go", 16, true},
		{"-\t-\tdocs/logo.png", "", 0, false},           // binaire
		{"3\t1\tweb/{old => new}/app.js", "", 0, false}, // renommage
		{"commit\tabc\tme@example.com", "", 0, false},   // en-tête
		{"", "", 0, false}, // ligne vide
		{"5\t5\tdir/sous-dossier/f.go", "dir/sous-dossier/f.go", 10, true},
	}
	for _, c := range cases {
		path, a, r, ok := parseNumstatLine(c.line)
		if ok != c.ok || path != c.path || (ok && a+r != c.sum) {
			t.Errorf("%q → (%q, %d, %d, %v), attendu (%q, %d, %v)", c.line, path, a, r, ok, c.path, c.sum, c.ok)
		}
	}
}

// TestMeasureRepoReadsTheChurn : la mesure se lit dans git, sans outil externe.
func TestMeasureRepoReadsTheChurn(t *testing.T) {
	repo := t.TempDir()
	initTestRepo(t, repo)
	// Un fichier retouché trois fois, un autre une seule.
	for i := 0; i < 3; i++ {
		write(t, filepath.Join(repo, "hot.go"), strings.Repeat("ligne\n", 10*(i+1)))
		runTestGit(t, repo, "add", "hot.go")
		runTestGit(t, repo, "commit", "-m", "touch hot")
	}
	write(t, filepath.Join(repo, "calm.go"), "une ligne\n")
	runTestGit(t, repo, "add", "calm.go")
	runTestGit(t, repo, "commit", "-m", "add calm")

	point, ok := measureRepo("widget", repo)
	if !ok {
		t.Fatal("un dépôt avec de l'historique doit rendre un point")
	}
	if point.RepoName != "widget" || point.Commit == "" || point.Commits < 4 {
		t.Fatalf("point mal formé : %+v", point)
	}
	if len(point.Hot) == 0 || point.Hot[0].Path != "hot.go" {
		t.Fatalf("le fichier le plus travaillé doit venir en tête : %+v", point.Hot)
	}
	if point.Hot[0].Commits != 3 {
		t.Fatalf("trois commits attendus sur hot.go, reçu %d", point.Hot[0].Commits)
	}
	if point.Hot[0].Lines != 30 {
		t.Fatalf("la taille actuelle doit être relue sur disque, reçu %d", point.Hot[0].Lines)
	}
	if point.Hot[0].Authors != 1 {
		t.Fatalf("un seul auteur attendu, reçu %d", point.Hot[0].Authors)
	}

	// Un dépôt vide n'est pas une erreur, il n'a simplement rien à dire.
	if _, ok := measureRepo("vide", t.TempDir()); ok {
		t.Fatal("un dossier sans dépôt ne doit rendre aucun point")
	}
}

func TestMetricsFileRoundtrip(t *testing.T) {
	dir := t.TempDir()
	if got := readMetrics(dir, "p1"); len(got.Points) != 0 {
		t.Fatal("sans fichier, aucun point")
	}
	f := metricsFile{}
	for i := 0; i < metricPointsMax+5; i++ {
		f.Points = append(f.Points, MetricPoint{At: time.Now().UTC(), RepoName: "widget", Commits: i})
	}
	if err := writeMetrics(dir, "p1", f); err != nil {
		t.Fatal(err)
	}
	got := readMetrics(dir, "p1")
	if len(got.Points) != metricPointsMax {
		t.Fatalf("les points doivent être bornés à %d, reçu %d", metricPointsMax, len(got.Points))
	}
	// Les plus anciens tombent, pas les plus récents.
	if got.Points[len(got.Points)-1].Commits != metricPointsMax+4 {
		t.Fatalf("le dernier point doit survivre : %+v", got.Points[len(got.Points)-1])
	}
	if _, err := metricsPath(dir, "../../etc/passwd"); err == nil {
		t.Fatal("un identifiant avec un séparateur doit être refusé")
	}
}

// TestHotSpotNeedsBothThresholds : ni un fichier court très modifié, ni un
// fichier long et figé ne font un constat. C'est le croisement qui compte.
func TestHotSpotNeedsBothThresholds(t *testing.T) {
	none := func(string, string) bool { return false }
	base := time.Now().UTC()
	points := []MetricPoint{{At: base, RepoName: "widget", Hot: []HotFile{
		{Path: "routes.go", Commits: metricHotCommits + 5, Lines: 50},
		{Path: "vendor.go", Commits: 1, Lines: metricHotLines + 1000},
	}}}
	if _, _, found := hotSpot(points, none); found {
		t.Fatal("aucun des deux fichiers ne franchit les deux seuils")
	}

	points[0].Hot = append(points[0].Hot, HotFile{Path: "store.go", Commits: metricHotCommits, Lines: metricHotLines})
	point, file, found := hotSpot(points, none)
	if !found || file.Path != "store.go" || point.RepoName != "widget" {
		t.Fatalf("le fichier au croisement doit sortir : %+v", file)
	}

	// Déjà signalé : on ne le repropose pas.
	if _, _, found := hotSpot(points, func(repo, path string) bool { return path == "store.go" }); found {
		t.Fatal("un fichier déjà signalé ne revient pas")
	}

	// Seul le dernier point d'un dépôt compte : un fichier assaini n'est plus chaud.
	points = append(points, MetricPoint{At: base.Add(time.Hour), RepoName: "widget", Hot: []HotFile{
		{Path: "store.go", Commits: 2, Lines: 120},
	}})
	if _, _, found := hotSpot(points, none); found {
		t.Fatal("la mesure la plus récente fait foi")
	}
}

// TestMetricSignalIsAnalyzedOnce : un constat naît une fois par fichier, et la
// périodicité tient ensuite.
func TestMetricSignalIsAnalyzedOnce(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	f := metricsFile{Points: []MetricPoint{{
		At: time.Now().UTC(), RepoName: project.Repos[0].Name, Commit: "abc1234", Commits: 40, Files: 12,
		Hot: []HotFile{{Path: "store.go", Commits: metricHotCommits + 2, Churn: 900, Authors: 2, Lines: metricHotLines + 300}},
	}}}
	if err := writeMetrics(srv.store.DataDir(), project.ID, f); err != nil {
		t.Fatal(err)
	}

	srv.metricsDue(context.Background())
	metrics := metricSignals(srv)
	if len(metrics) != 1 {
		t.Fatalf("un constat attendu, reçu %d", len(metrics))
	}
	sig := metrics[0]
	if sig.Status != "ready" || sig.Decision != "refactor" || sig.Review == "" || sig.AnalyzedAt == nil {
		t.Fatalf("constat mal formé : %+v", sig)
	}
	if sig.SourceID != "metric:"+project.Repos[0].Name+":store.go" {
		t.Fatalf("identité du constat inattendue : %q", sig.SourceID)
	}
	if !strings.Contains(sig.Body, "commits") || !strings.Contains(sig.Body, "lines now") {
		t.Fatalf("les chiffres doivent rester lisibles : %q", sig.Body)
	}

	// La périodicité tient : une relève immédiate ne relance rien.
	srv.metricsDue(context.Background())
	if n := len(metricSignals(srv)); n != 1 {
		t.Fatalf("aucun constat de plus attendu, reçu %d", n)
	}

	// Même après le délai, le même fichier ne revient pas.
	stored := readMetrics(srv.store.DataDir(), project.ID)
	old := time.Now().UTC().Add(-2 * metricInterval)
	stored.AnalyzedAt = &old
	if err := writeMetrics(srv.store.DataDir(), project.ID, stored); err != nil {
		t.Fatal(err)
	}
	srv.metricsDue(context.Background())
	if n := len(metricSignals(srv)); n != 1 {
		t.Fatalf("un fichier déjà signalé ne doit pas revenir, reçu %d", n)
	}
}

func metricSignals(srv *Server) []Signal {
	var out []Signal
	for _, sg := range srv.store.Snapshot().Signals {
		if sg.Kind == "metric" {
			out = append(out, sg)
		}
	}
	return out
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
