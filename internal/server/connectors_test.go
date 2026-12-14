package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// writeDoc pose un document dans un dossier suivi.
func writeDoc(t *testing.T, dir, rel, body string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// docSignals : les constats de document d'un projet, tous dossiers confondus.
func docSignals(srv *Server, projectID string) []Signal {
	var out []Signal
	for _, sig := range srv.store.Snapshot().Signals {
		if sig.Kind == "document" && sig.ProjectID == projectID {
			out = append(out, sig)
		}
	}
	return out
}

// TestScanFolderKeepsOnlyDocuments : ce qui est lu, et ce qui ne l'est pas.
func TestScanFolderKeepsOnlyDocuments(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "spec.md", "# Spec\nLe client veut un export CSV.")
	writeDoc(t, dir, "notes/atelier.txt", "Atelier du 2 mars.")
	writeDoc(t, dir, "logo.png", "\x89PNG pas du texte")
	writeDoc(t, dir, ".obsidian/workspace.json", "{}")
	writeDoc(t, dir, "vide.md", "")
	writeDoc(t, dir, "a/b/c/d/trop-profond.md", "invisible")

	docs, err := scanFolder(DocFolder{Path: dir, Label: "Drive"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range docs {
		got[d.Rel] = d.Text
	}
	if len(got) != 2 {
		t.Fatalf("deux documents attendus, reçu %v", got)
	}
	if !strings.Contains(got["spec.md"], "export CSV") {
		t.Fatalf("le markdown doit être lu : %v", got)
	}
	if _, ok := got["notes/atelier.txt"]; !ok {
		t.Fatalf("un sous-dossier doit être parcouru : %v", got)
	}
	for _, unwanted := range []string{"logo.png", ".obsidian/workspace.json", "vide.md", "a/b/c/d/trop-profond.md"} {
		if _, ok := got[unwanted]; ok {
			t.Fatalf("%s n'avait pas à être lu", unwanted)
		}
	}

	// Un dossier qui n'existe pas est une erreur lisible, pas un panic.
	if _, err := scanFolder(DocFolder{Path: filepath.Join(dir, "nope"), Label: "X"}); err == nil {
		t.Fatal("un dossier absent doit remonter une erreur")
	}
}

// TestAddFolderValidates : le chemin est saisi à la main, donc validé.
func TestAddFolderValidates(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.AddProject("Sillage", "", "", []Repo{{Name: "sillage", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeDoc(t, dir, "note.md", "ok")
	for _, bad := range []struct{ path, why string }{
		{"", "vide"},
		{"documents", "relatif"},
		{filepath.Join(dir, "note.md"), "fichier et non dossier"},
		{filepath.Join(dir, "absent"), "inexistant"},
	} {
		if _, err := store.AddFolder(p.ID, bad.path, "X", nil); err == nil {
			t.Fatalf("un chemin %s doit être refusé", bad.why)
		}
	}
	if _, err := store.AddFolder(p.ID, dir, "", []string{".MD", "md", " txt "}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddFolder(p.ID, dir, "Doublon", nil); err == nil {
		t.Fatal("le même dossier ne doit pas être suivi deux fois")
	}
	got, _ := store.GetProject(p.ID)
	if len(got.Watch.Folders) != 1 {
		t.Fatalf("dossier mal enregistré : %+v", got.Watch.Folders)
	}
	f := got.Watch.Folders[0]
	if f.ID == "" || f.Label != filepath.Base(dir) {
		t.Fatalf("le libellé par défaut est le nom du dossier : %+v", f)
	}
	if len(f.Ext) != 2 || f.Ext[0] != "md" || f.Ext[1] != "txt" {
		t.Fatalf("les extensions doivent être normalisées et dédoublonnées : %v", f.Ext)
	}
	if _, err := store.RemoveFolder(p.ID, "fld-inconnu"); err == nil {
		t.Fatal("retirer un dossier inconnu doit échouer")
	}
	if _, err := store.RemoveFolder(p.ID, f.ID); err != nil {
		t.Fatal(err)
	}
}

// TestFolderFirstPollRecordsWithoutAnalyzing : ouvrir un Drive de deux cents
// notes ne lance pas deux cents agents. La première relève enregistre.
func TestFolderFirstPollRecordsWithoutAnalyzing(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	dir := t.TempDir()
	writeDoc(t, dir, "spec.md", "# Spec v1\nUn export CSV.")
	if _, err := srv.store.AddFolder(project.ID, dir, "Drive", nil); err != nil {
		t.Fatal(err)
	}

	srv.foldersDue(context.Background())
	if n := len(docSignals(srv, project.ID)); n != 0 {
		t.Fatalf("la première relève ne doit rien analyser, %d constats", n)
	}
	p, _ := srv.store.GetProject(project.ID)
	f := p.Watch.Folders[0]
	if f.LastSeenAt == nil || len(f.Seen) != 1 {
		t.Fatalf("la première relève doit enregistrer les empreintes : %+v", f)
	}

	// Relève suivante, rien n'a changé : toujours aucun constat. La date de
	// relève est forcée pour ne pas attendre folderInterval.
	if err := srv.store.UpdateFolder(project.ID, f.ID, func(x *DocFolder) {
		old := time.Now().UTC().Add(-2 * folderInterval)
		x.LastSeenAt = &old
	}); err != nil {
		t.Fatal(err)
	}
	srv.foldersDue(context.Background())
	if n := len(docSignals(srv, project.ID)); n != 0 {
		t.Fatalf("un document inchangé ne doit rien produire, %d constats", n)
	}
}

// TestFolderChangedDocumentBecomesSignal : un document modifié devient un
// constat, et le même document ne remonte pas deux fois.
func TestFolderChangedDocumentBecomesSignal(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	dir := t.TempDir()
	writeDoc(t, dir, "spec.md", "# Spec v1\nUn export CSV.")
	if _, err := srv.store.AddFolder(project.ID, dir, "Drive", nil); err != nil {
		t.Fatal(err)
	}
	srv.foldersDue(context.Background())

	writeDoc(t, dir, "spec.md", "# Spec v2\nL'export devient XLSX.")
	p, _ := srv.store.GetProject(project.ID)
	folderID := p.Watch.Folders[0].ID
	rewind := func() {
		old := time.Now().UTC().Add(-2 * folderInterval)
		if err := srv.store.UpdateFolder(project.ID, folderID, func(x *DocFolder) { x.LastSeenAt = &old }); err != nil {
			t.Fatal(err)
		}
	}
	rewind()
	srv.foldersDue(context.Background())

	sigs := docSignals(srv, project.ID)
	if len(sigs) != 1 {
		t.Fatalf("un constat attendu, reçu %d", len(sigs))
	}
	sig := sigs[0]
	if sig.SourceID != "folder:"+folderID || !strings.Contains(sig.Author, "spec.md") {
		t.Fatalf("le constat doit porter son dossier et son document : %+v", sig)
	}
	if sig.Status != "ready" || sig.Verdict == "" {
		t.Fatalf("un constat de document arrive analysé : %+v", sig)
	}

	// Le document n'a pas rebougé : la relève suivante ne redemande rien.
	rewind()
	srv.foldersDue(context.Background())
	if n := len(docSignals(srv, project.ID)); n != 1 {
		t.Fatalf("un document stable ne doit pas produire un second constat, %d", n)
	}
}

// TestFolderErrorStaysOnTheFolder : un dossier retiré du disque (un Drive
// déconnecté) laisse une erreur lisible et n'arrête pas la Vigie.
func TestFolderErrorStaysOnTheFolder(t *testing.T) {
	srv, project := newWatchFixture(t, nil)
	dir := t.TempDir()
	writeDoc(t, dir, "spec.md", "# Spec")
	if _, err := srv.store.AddFolder(project.ID, dir, "Drive", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	srv.foldersDue(context.Background())
	p, _ := srv.store.GetProject(project.ID)
	if p.Watch.Folders[0].LastError == "" {
		t.Fatal("l'erreur doit rester lisible sur le dossier")
	}
	if n := len(docSignals(srv, project.ID)); n != 0 {
		t.Fatalf("un dossier illisible ne produit aucun constat, %d", n)
	}
}

// TestFolderRoutes : les deux routes de réglage, vues de l'extérieur.
func TestFolderRoutes(t *testing.T) {
	srv := newTestServer(t)
	dir := t.TempDir()
	writeDoc(t, dir, "spec.md", "# Spec")
	p, err := srv.store.AddProject("widget", "", "", []Repo{{Name: "widget", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/projects/"+p.ID+"/folders", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	if w := post(`{"path":"documents","label":"X"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("un chemin relatif doit être refusé, reçu %d : %s", w.Code, w.Body.String())
	}
	w := post(`{"path":` + strconv.Quote(dir) + `,"label":"Drive","ext":["md"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("attendu 200, reçu %d : %s", w.Code, w.Body.String())
	}
	var out ProjectOut
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Watch.Folders) != 1 || out.Watch.Folders[0].Label != "Drive" {
		t.Fatalf("la réponse doit porter le dossier : %+v", out.Watch.Folders)
	}
	folderID := out.Watch.Folders[0].ID

	del := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/projects/"+p.ID+"/folders/"+id, nil)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	if w := del("fld-inconnu"); w.Code != http.StatusNotFound {
		t.Fatalf("un dossier inconnu doit rendre 404, reçu %d", w.Code)
	}
	if w := del(folderID); w.Code != http.StatusOK {
		t.Fatalf("attendu 200, reçu %d : %s", w.Code, w.Body.String())
	}
	got, _ := srv.store.GetProject(p.ID)
	if len(got.Watch.Folders) != 0 {
		t.Fatalf("le dossier doit être retiré : %+v", got.Watch.Folders)
	}
}

// TestSourceTokenStaysOutOfState : le jeton d'une source privée ne vit que
// dans l'environnement, et seul un nom préfixé SILLAGE_ est lu.
func TestSourceTokenStaysOutOfState(t *testing.T) {
	t.Setenv("SILLAGE_NOTION_TOKEN", "secret-notion")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "surtout-pas")

	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("<p>ok</p>"))
	}))
	defer ts.Close()
	for _, tokenEnv := range []string{"SILLAGE_NOTION_TOKEN", "AWS_SECRET_ACCESS_KEY", ""} {
		if _, err := fetchSource(context.Background(), Source{Kind: "page", URL: ts.URL, TokenEnv: tokenEnv}); err != nil {
			t.Fatal(err)
		}
	}
	if seen[0] != "Bearer secret-notion" {
		t.Fatalf("un jeton SILLAGE_ doit partir en Bearer : %q", seen[0])
	}
	if seen[1] != "" || seen[2] != "" {
		t.Fatalf("aucune autre variable d'environnement ne doit sortir : %v", seen)
	}

	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.AddProject("Sillage", "", "", []Repo{{Name: "s", Path: t.TempDir()}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSource(p.ID, "page", "https://example.test/db", "Notion", "SILLAGE_NOTION_TOKEN"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(store.DataDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-notion") {
		t.Fatal("la valeur du jeton ne doit jamais toucher state.json")
	}
	if !strings.Contains(string(raw), "SILLAGE_NOTION_TOKEN") {
		t.Fatal("le nom de la variable, lui, est bien persisté")
	}
}
