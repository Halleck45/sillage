package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// uptimeFixture : une réponse de getMonitors réduite à ce que Sillage lit. Les
// valeurs de `status` sont celles que documente l'API v2 : 0 en pause,
// 1 jamais vérifié, 2 up, 8 seems down, 9 down.
const uptimeFixture = `{
  "stat": "ok",
  "pagination": {"offset": 0, "limit": 50, "total": 5},
  "monitors": [
    {"id": 777749809, "friendly_name": "API", "url": "https://api.acme.test", "status": 9},
    {"id": 777749810, "friendly_name": "Site", "url": "https://acme.test", "status": 8},
    {"id": 777749811, "friendly_name": "Admin", "url": "https://admin.acme.test", "status": 2},
    {"id": 777749812, "friendly_name": "Staging", "url": "https://staging.acme.test", "status": 0},
    {"id": 777749813, "friendly_name": "Neuf", "url": "https://neuf.acme.test", "status": 1}
  ]
}`

func TestParseUptimeMonitorsFixture(t *testing.T) {
	got, err := parseUptimeMonitors([]byte(uptimeFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("seules les deux pannes attendues, reçu %d : %+v", len(got), got)
	}
	// La panne franche avant le « seems down ».
	if got[0].Ref != "777749809" || !strings.Contains(got[0].Title, "down") {
		t.Fatalf("la panne franche doit passer devant : %+v", got)
	}
	if got[0].URL != "https://api.acme.test" || got[0].ShortID != "API" {
		t.Fatalf("moniteur mal lu : %+v", got[0])
	}
	if got[1].Detail != "seems down" {
		t.Fatalf("l'état hésitant doit rester lisible, reçu %q", got[1].Detail)
	}

	// L'API répond 200 même quand elle refuse la clé : c'est `stat` qui porte
	// l'échec, et il ne doit pas passer pour une absence de panne.
	refused := `{"stat":"fail","error":{"type":"invalid_parameter","message":"api_key is invalid"}}`
	if _, err := parseUptimeMonitors([]byte(refused)); err == nil {
		t.Fatal("une clé refusée doit remonter une erreur")
	} else if !strings.Contains(err.Error(), "api_key is invalid") {
		t.Fatalf("le message du fournisseur doit rester lisible : %v", err)
	}
}

// TestUptimeKeyGoesInTheBody : la clé ne doit jamais partir dans l'URL, où elle
// traverserait les journaux de proxy.
func TestUptimeKeyGoesInTheBody(t *testing.T) {
	var gotQuery, gotBody, gotMethod string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotQuery = r.URL.RawQuery
		_ = r.ParseForm()
		gotBody = r.PostForm.Get("api_key")
		_, _ = w.Write([]byte(uptimeFixture))
	}))
	defer ts.Close()

	previous := uptimeAPIURL
	uptimeAPIURL = ts.URL
	defer func() { uptimeAPIURL = previous }()

	got, err := listUptimeMonitors(context.Background(), Monitor{Kind: "uptimerobot"}, "secret-key")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("les deux pannes de la fixture attendues, reçu %d", len(got))
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("un POST est attendu, reçu %s", gotMethod)
	}
	if strings.Contains(gotQuery, "secret-key") {
		t.Fatalf("la clé ne doit pas être dans l'URL : %q", gotQuery)
	}
	if gotBody != "secret-key" {
		t.Fatalf("la clé doit être dans le corps, reçu %q", gotBody)
	}
}
