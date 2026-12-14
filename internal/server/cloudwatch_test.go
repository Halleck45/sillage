package server

import (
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
