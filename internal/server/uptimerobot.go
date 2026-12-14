package server

// Les pannes vues du dehors comme source de signaux (voir incidents.go pour le
// pipeline commun). Un moniteur d'uptime ne dit pas pourquoi, il dit qu'un
// service ne répond plus : c'est le seul genre dont la cause est souvent hors
// du dépôt, et le prompt le dit à l'analyste (incidentNature).
//
// **Pourquoi l'API v2 et pas la v3.** La v3 est l'API courante et la v2 est
// marquée « legacy, no longer receiving updates » (aucune date d'arrêt
// annoncée). Mais le schéma OpenAPI de la v3 déclare le champ `status` d'un
// moniteur sans type ni énumération : rien n'y dit comment « en panne » est
// encodé. On ne peut pas décider qu'un service est tombé sur un champ dont le
// format n'est pas spécifié. La v2, elle, documente ses valeurs
// (2 = up, 8 = seems down, 9 = down), et c'est exactement la décision qu'on a
// à prendre. Même règle que pour les mesures : une lecture fausse vaut moins
// que pas de lecture. À reprendre en v3 le jour où le spec décrit le champ.
//
// La clé part dans le **corps** du POST, jamais en paramètre d'URL (la doc
// autorise les deux pour getMonitors) : une URL traverse les journaux de proxy,
// un corps non.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// uptimeAPIURL : l'endpoint de liste, le seul appelé. Aucun verbe d'écriture
// (editMonitor, deleteMonitor) n'apparaît dans ce fichier. C'est une variable
// et non une constante pour qu'un test puisse vérifier que la clé part bien
// dans le corps et pas dans l'URL, sans sortir sur le réseau.
var uptimeAPIURL = "https://api.uptimerobot.com/v2/getMonitors"

// uptimeLimit : moniteurs demandés. 50 est le maximum de l'API v2.
const uptimeLimit = 50

// uptimeStatusDown : les états que la v2 documente comme « pas up ». 0 (en
// pause) et 1 (jamais vérifié) n'en sont pas : un moniteur en pause est une
// décision humaine, pas une panne.
var uptimeStatusDown = map[int]string{8: "seems down", 9: "down"}

// listUptimeMonitors rend les moniteurs en panne du compte. Lecture seule.
func listUptimeMonitors(ctx context.Context, m Monitor, token string) ([]prodItem, error) {
	form := url.Values{}
	form.Set("api_key", token)
	form.Set("format", "json")
	form.Set("limit", strconv.Itoa(uptimeLimit))
	ctx, cancel := context.WithTimeout(ctx, incidentHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uptimeAPIURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "sillage/"+buildVersion)
	resp, err := (&http.Client{Timeout: incidentHTTPTimeout}).Do(req)
	if err != nil {
		return nil, errors.New("could not reach the uptime monitor")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the uptime monitor answered %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, incidentBodyMax))
	if err != nil {
		return nil, errors.New("could not read the uptime monitor's answer")
	}
	return parseUptimeMonitors(raw)
}

// parseUptimeMonitors lit la réponse de getMonitors. L'API répond 200 même
// quand elle refuse la clé : c'est `stat` qui porte l'échec, d'où la lecture de
// `error.message` avant tout le reste.
func parseUptimeMonitors(raw []byte) ([]prodItem, error) {
	var doc struct {
		Stat  string `json:"stat"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		Monitors []struct {
			ID           json.Number `json:"id"`
			FriendlyName string      `json:"friendly_name"`
			URL          string      `json:"url"`
			Status       int         `json:"status"`
		} `json:"monitors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("could not read the list of monitors")
	}
	if doc.Stat != "ok" {
		if msg := strings.TrimSpace(doc.Error.Message); msg != "" {
			return nil, fmt.Errorf("the uptime monitor refused the key: %s", truncate(msg, 120))
		}
		return nil, errors.New("the uptime monitor refused the key")
	}
	out := make([]prodItem, 0, len(doc.Monitors))
	for _, mon := range doc.Monitors {
		state, down := uptimeStatusDown[mon.Status]
		if !down {
			continue
		}
		name := strings.TrimSpace(mon.FriendlyName)
		if name == "" {
			name = strings.TrimSpace(mon.URL)
		}
		if name == "" {
			continue
		}
		out = append(out, prodItem{
			Ref: mon.ID.String(), ShortID: name, Title: name + " is " + state,
			Culprit: strings.TrimSpace(mon.URL), URL: strings.TrimSpace(mon.URL),
			Level: "down", Detail: state,
		})
	}
	// Les pannes franches avant les « seems down » : un service qui ne répond
	// plus du tout passe devant un service qui hésite.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Detail == "down" && out[j].Detail != "down" })
	return out, nil
}
