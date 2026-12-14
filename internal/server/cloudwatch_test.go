package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cloudwatchFixture : une réponse de `aws cloudwatch describe-alarms
// --output json` réduite à ce que Sillage lit. Les trois tableaux sont
// présents, y compris LogAlarms, que le CLI rend aussi.
const cloudwatchFixture = `{
  "MetricAlarms": [
    {"AlarmName":"prod-api-5xx","AlarmArn":"arn:aws:cloudwatch:eu-west-3:1:alarm:prod-api-5xx",
     "AlarmDescription":"Trop de 500 sur l'API","StateValue":"ALARM",
     "StateReason":"Threshold Crossed: 3 datapoints were greater than the threshold (5.0).",
     "StateUpdatedTimestamp":"2026-12-10T08:00:00.000Z",
     "MetricName":"HTTPCode_Target_5XX_Count","Namespace":"AWS/ApplicationELB","Threshold":5.0},
    {"AlarmName":"prod-rds-cpu","AlarmArn":"arn:aws:cloudwatch:eu-west-3:1:alarm:prod-rds-cpu",
     "StateValue":"ALARM","StateReason":"CPU over 90%",
     "StateUpdatedTimestamp":"2026-12-12T09:30:00.000Z",
     "MetricName":"CPUUtilization","Namespace":"AWS/RDS"},
    {"AlarmName":"prod-queue-ok","AlarmArn":"arn:aws:cloudwatch:eu-west-3:1:alarm:prod-queue-ok",
     "StateValue":"OK","StateUpdatedTimestamp":"2026-12-12T10:00:00.000Z"},
    {"AlarmArn":"arn:aws:cloudwatch:eu-west-3:1:alarm:sans-nom","StateValue":"ALARM"}
  ],
  "CompositeAlarms": [
    {"AlarmName":"prod-global","AlarmArn":"arn:aws:cloudwatch:eu-west-3:1:alarm:prod-global",
     "StateValue":"ALARM","AlarmRule":"ALARM(prod-api-5xx) OR ALARM(prod-rds-cpu)",
     "StateReason":"Child alarm in ALARM","StateUpdatedTimestamp":"2026-12-11T00:00:00.000Z"}
  ],
  "LogAlarms": []
}`

func TestParseCloudWatchAlarmsFixture(t *testing.T) {
	got, err := parseCloudWatchAlarms([]byte(cloudwatchFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("trois alarmes en ALARM attendues (dont la composite), reçu %d : %+v", len(got), got)
	}
	// La plus récemment basculée d'abord : c'est ce qui vient de casser.
	if got[0].ShortID != "prod-rds-cpu" {
		t.Fatalf("tri par date de bascule attendu : %+v", got)
	}
	if got[0].Ref != "arn:aws:cloudwatch:eu-west-3:1:alarm:prod-rds-cpu" {
		t.Fatalf("l'ARN est l'identité stable : %+v", got[0])
	}
	if got[0].Culprit != "AWS/RDS CPUUtilization" {
		t.Fatalf("le namespace et la métrique font le coupable, reçu %q", got[0].Culprit)
	}
	if got[0].Detail != "CPU over 90%" {
		t.Fatalf("la raison de l'alarme doit remonter, reçu %q", got[0].Detail)
	}
	// Une alarme composite n'a pas de métrique : sa règle en tient lieu.
	var composite prodItem
	for _, it := range got {
		if it.ShortID == "prod-global" {
			composite = it
		}
	}
	if !strings.Contains(composite.Culprit, "ALARM(prod-api-5xx)") {
		t.Fatalf("la règle d'une alarme composite doit remonter : %+v", composite)
	}
	// Ce qui ne doit pas remonter : l'alarme OK et celle sans nom.
	for _, it := range got {
		if it.ShortID == "prod-queue-ok" {
			t.Fatal("une alarme en état OK n'est pas un signal")
		}
		if it.ShortID == "" || it.Title == "" {
			t.Fatalf("une alarme sans nom doit être écartée : %+v", it)
		}
	}

	// Une réponse vide est une réponse, pas une erreur : c'est le cas normal
	// d'une infrastructure qui va bien.
	empty, err := parseCloudWatchAlarms([]byte(`{"MetricAlarms":[],"CompositeAlarms":[]}`))
	if err != nil || len(empty) != 0 {
		t.Fatalf("aucune alarme attendue sans erreur : %+v %v", empty, err)
	}
	if _, err := parseCloudWatchAlarms([]byte(`pas du json`)); err == nil {
		t.Fatal("une réponse illisible doit remonter une erreur")
	}
}

// L'enveloppe d'un accès isolé : le script doit garder stdout pour le seul
// JSON, s'arrêter si les identifiants ne se posent pas, et rendre le code de
// sortie de l'appel aws, pas celui du nettoyage.
func TestCloudWatchScriptShape(t *testing.T) {
	m := Monitor{Kind: "cloudwatch", Scope: "prod-", Region: "eu-west-3",
		PreCmd: `eval "$(aws-vault export --format=env prod)"`, PostCmd: "echo fini"}
	script := cloudwatchScript(m, cloudwatchArgs(m))
	if !strings.Contains(script, "} >&2 || exit 1") {
		t.Fatalf("un pre en échec doit arrêter la relève : %s", script)
	}
	// Le post est un sous-shell, le pre un groupe d'accolades : voir
	// cloudwatchScript, l'asymétrie est le cœur du script.
	if !strings.Contains(script, ") >&2 || true") {
		t.Fatalf("un post ne doit ni polluer stdout ni faire échouer la relève : %s", script)
	}
	if !strings.Contains(script, "{ eval") {
		t.Fatalf("ce que le pre exporte doit valoir pour l'appel qui suit : %s", script)
	}
	if !strings.Contains(script, "exit $__sillage_rc") {
		t.Fatalf("le code de sortie doit être celui de l'appel aws : %s", script)
	}
	if !strings.Contains(script, "\naws 'cloudwatch' 'describe-alarms'") {
		t.Fatalf("sans awsCmd, le mot aws reste : %s", script)
	}
	if !strings.Contains(script, "'--alarm-name-prefix' 'prod-'") {
		t.Fatalf("les arguments doivent être quotés un par un : %s", script)
	}
	// Une apostrophe dans le préfixe d'alarme ne doit pas pouvoir fermer la
	// chaîne : c'est la seule valeur de la saisie qui traverse le shell.
	hostile := Monitor{Kind: "cloudwatch", Scope: `a'; touch /tmp/pwned; '`, PreCmd: "true"}
	if out := cloudwatchScript(hostile, cloudwatchArgs(hostile)); !strings.Contains(out, `'\''`) {
		t.Fatalf("le préfixe doit rester une valeur : %s", out)
	}
}

// La relève complète avec enveloppe, lancée pour de vrai : un faux aws rend la
// fixture, le pre et le post laissent une trace, et le JSON remonte intact.
func TestCloudWatchEnvelopeRuns(t *testing.T) {
	dir := t.TempDir()
	fakeAWS := filepath.Join(dir, "fake-aws")
	body := "#!/bin/sh\nprintf '%s' " + shellQuote(cloudwatchFixture) + "\n"
	if err := os.WriteFile(fakeAWS, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	pre := filepath.Join(dir, "pre.txt")
	post := filepath.Join(dir, "post.txt")
	m := Monitor{Kind: "cloudwatch",
		PreCmd:  "echo pose > " + shellQuote(pre),
		AwsCmd:  shellQuote(fakeAWS),
		PostCmd: "echo nettoie > " + shellQuote(post),
	}
	got, err := listCloudWatchAlarms(context.Background(), m, "")
	if err != nil {
		t.Fatalf("relève en échec : %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("les trois alarmes de la fixture attendues, reçu %d : %+v", len(got), got)
	}
	if _, err := os.Stat(pre); err != nil {
		t.Fatalf("la commande d'avant n'a pas tourné : %v", err)
	}
	if _, err := os.Stat(post); err != nil {
		t.Fatalf("la commande d'après n'a pas tourné : %v", err)
	}
	// Un pre en échec arrête tout : relever sans identifiants ne rendrait
	// qu'une erreur d'authentification illisible.
	broken := m
	broken.PreCmd = "exit 3"
	if _, err := listCloudWatchAlarms(context.Background(), broken, ""); err == nil {
		t.Fatal("un pre en échec doit faire échouer la relève")
	}
	// Un post bavard et en échec ne fait pas passer une relève saine pour un
	// échec : seul le code de l'appel aws compte.
	noisy := m
	noisy.PostCmd = "echo bruit; exit 7"
	if _, err := listCloudWatchAlarms(context.Background(), noisy, ""); err != nil {
		t.Fatalf("un post en échec ne doit pas casser la relève : %v", err)
	}
}
