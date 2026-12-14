package server

// Les alarmes CloudWatch comme source de signaux (voir incidents.go pour le
// pipeline commun).
//
// **Pourquoi le CLI `aws` et pas le SDK.** Le SDK AWS pour Go, c'est une
// cinquantaine de modules et une chaîne de signature SigV4 à tenir à jour, pour
// un produit qui n'a qu'une dépendance externe (invariant 4). Signer à la main
// serait possible (HMAC-SHA256 est dans la bibliothèque standard) mais
// demanderait aussi de résoudre les identifiants comme le fait la chaîne AWS :
// variables d'environnement, profil, SSO, rôle d'instance, jeton de session.
// Le CLI résout déjà tout ça, et c'est exactement le choix fait pour la forge
// (`gh`, pas une bibliothèque GitHub). Conséquence assumée : sans `aws` dans le
// PATH, le moniteur le dit et ne relève rien.
//
// **Lecture seule, par construction.** Un seul verbe est appelé,
// `describe-alarms`, et la liste d'arguments est écrite ici, pas composée à
// partir de la saisie : rien ne permet d'atteindre `put-metric-alarm`,
// `set-alarm-state` ou `delete-alarms`. Les arguments ne passent pas par un
// shell (exec.Command sans `sh -c`), et region/profile sont validés à la saisie
// (safeAWSToken) pour qu'une valeur ne puisse pas se faire passer pour un
// drapeau.
//
// **L'enveloppe, pour un accès isolé.** Un profil nommé ne suffit pas partout :
// aws-vault, un rôle assumé, un conteneur ou un bastion demandent de poser des
// identifiants avant l'appel, parfois de nettoyer après, souvent d'envelopper
// la commande elle-même. D'où `Monitor.PreCmd`, `Monitor.AwsCmd` et
// `Monitor.PostCmd` : quand l'un des trois est réglé, la relève passe par
// `sh -c` (cloudwatchScript), le pre et le post écrivent sur stderr pour que
// stdout ne porte que le JSON, et le code de sortie reste celui de l'appel aws.
// La garantie de lecture seule change alors de nature : elle ne vient plus de
// la forme de la commande, mais de ce que l'utilisateur a écrit, comme pour la
// commande de vérification d'un projet. Les trois champs restent vides par
// défaut, et le chemin sans shell est celui qui sert dans ce cas.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const (
	// cloudwatchTimeout borne l'appel au CLI. Un `describe-alarms` répond en
	// une seconde ; au-delà, c'est un problème de réseau ou d'identifiants.
	cloudwatchTimeout = 30 * time.Second
	// cloudwatchMaxItems : alarmes rendues par relève. Au-delà ce n'est plus
	// une file de décisions, et une infrastructure qui a 25 alarmes rouges a un
	// problème qu'aucun agent ne corrigera.
	cloudwatchMaxItems = 25
)

// awsAlarms est la réponse de `aws cloudwatch describe-alarms --output json`.
// Trois tableaux, dont les deux derniers peuvent manquer selon la version du
// CLI : les champs d'état sont les mêmes, seuls les champs de métrique sont
// propres aux alarmes de métrique (une alarme composite porte une AlarmRule).
type awsAlarms struct {
	MetricAlarms    []awsAlarm `json:"MetricAlarms"`
	CompositeAlarms []awsAlarm `json:"CompositeAlarms"`
	LogAlarms       []awsAlarm `json:"LogAlarms"`
}

type awsAlarm struct {
	AlarmName             string `json:"AlarmName"`
	AlarmArn              string `json:"AlarmArn"`
	AlarmDescription      string `json:"AlarmDescription"`
	StateValue            string `json:"StateValue"`
	StateReason           string `json:"StateReason"`
	StateUpdatedTimestamp string `json:"StateUpdatedTimestamp"`
	MetricName            string `json:"MetricName"`
	Namespace             string `json:"Namespace"`
	AlarmRule             string `json:"AlarmRule"`
}

// listCloudWatchAlarms rend les alarmes en état ALARM. Le jeton est ignoré :
// CloudWatch n'en a pas, ses identifiants sont ceux du CLI.
func listCloudWatchAlarms(ctx context.Context, m Monitor, _ string) ([]prodItem, error) {
	wrapped := m.PreCmd != "" || m.AwsCmd != "" || m.PostCmd != ""
	if !wrapped {
		if _, err := exec.LookPath("aws"); err != nil {
			return nil, errors.New("aws not found in PATH")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, cloudwatchTimeout)
	defer cancel()
	args := cloudwatchArgs(m)
	var cmd *exec.Cmd
	if wrapped {
		cmd = exec.CommandContext(ctx, "sh", "-c", cloudwatchScript(m, args))
	} else {
		cmd = exec.CommandContext(ctx, "aws", args...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Le CLI ouvre un pager par défaut sur certaines configurations, ce qui
	// bloquerait la lecture jusqu'au timeout.
	cmd.Env = append(cmd.Environ(), "AWS_PAGER=")
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("the aws cli did not answer in time")
		}
		return nil, fmt.Errorf("the aws cli failed: %s", truncate(lastLine(stderr.String()), 160))
	}
	return parseCloudWatchAlarms(stdout.Bytes())
}

// cloudwatchArgs : la commande, toujours la même, construite ici et nulle part
// ailleurs.
func cloudwatchArgs(m Monitor) []string {
	args := []string{"cloudwatch", "describe-alarms",
		"--state-value", "ALARM",
		"--max-items", fmt.Sprint(cloudwatchMaxItems),
		"--output", "json",
	}
	if m.Scope != "" {
		args = append(args, "--alarm-name-prefix", m.Scope)
	}
	if m.Region != "" {
		args = append(args, "--region", m.Region)
	}
	if m.Profile != "" {
		args = append(args, "--profile", m.Profile)
	}
	return args
}

// cloudwatchScript écrit le script lancé par `sh -c` quand le moniteur a une
// enveloppe. Trois règles le tiennent :
//   - le pre et le post sont groupés et redirigés vers stderr, sinon un `echo`
//     dans l'un d'eux casserait le JSON lu sur stdout ;
//   - un pre en échec arrête tout : relever sans identifiants rendrait une
//     erreur d'authentification difficile à lire ;
//   - le code de sortie rendu est celui de l'appel aws, pas celui du post, pour
//     qu'un nettoyage bavard ne fasse pas passer une relève saine pour un échec.
//
// D'où une asymétrie voulue : le pre est un groupe d'accolades, parce que ce
// qu'il exporte doit valoir pour l'appel qui suit, alors que le post est un
// sous-shell, parce qu'un `exit` dedans (un `aws sso logout` qui finit mal)
// sortirait sinon du script avant qu'il rende le code de la relève.
//
// Les arguments sont quotés un par un (`shellQuote`, claude_sessions.go) : ils
// viennent d'ici, mais `scope` vient de la saisie et traverse un shell.
func cloudwatchScript(m Monitor, args []string) string {
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, shellQuote(a))
	}
	awsCmd := strings.TrimSpace(m.AwsCmd)
	if awsCmd == "" {
		awsCmd = "aws"
	}
	var b strings.Builder
	if pre := strings.TrimSpace(m.PreCmd); pre != "" {
		b.WriteString("{ " + pre + "\n} >&2 || exit 1\n")
	}
	b.WriteString(awsCmd + " " + strings.Join(quoted, " ") + "\n")
	if post := strings.TrimSpace(m.PostCmd); post != "" {
		b.WriteString("__sillage_rc=$?\n")
		b.WriteString("( " + post + "\n) >&2 || true\n")
		b.WriteString("exit $__sillage_rc\n")
	}
	return b.String()
}

// parseCloudWatchAlarms normalise les trois tableaux de la réponse. Une alarme
// sans nom est écartée : c'est le seul champ dont la fiche a besoin, et son
// absence voudrait dire que le format a changé.
func parseCloudWatchAlarms(raw []byte) ([]prodItem, error) {
	var doc awsAlarms
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("could not read the list of alarms")
	}
	all := append(append(append([]awsAlarm{}, doc.MetricAlarms...), doc.CompositeAlarms...), doc.LogAlarms...)
	out := make([]prodItem, 0, len(all))
	for _, a := range all {
		name := strings.TrimSpace(a.AlarmName)
		if name == "" || (a.StateValue != "" && a.StateValue != "ALARM") {
			continue
		}
		// L'ARN est l'identité stable : un nom d'alarme se réutilise d'une
		// région à l'autre. Repli sur le nom quand le CLI ne le rend pas (cas
		// des résultats « enfants d'une alarme composite »).
		ref := strings.TrimSpace(a.AlarmArn)
		if ref == "" {
			ref = name
		}
		metric := strings.TrimSpace(a.Namespace + " " + a.MetricName)
		out = append(out, prodItem{
			Ref: ref, ShortID: name, Title: name,
			Culprit:   firstNonEmpty(metric, strings.TrimSpace(a.AlarmRule)),
			Level:     "alarm",
			FirstSeen: a.StateUpdatedTimestamp, LastSeen: a.StateUpdatedTimestamp,
			// Ce que l'alarme dit d'elle-même tient dans ces deux champs, et
			// c'est tout ce que l'analyste aura : il n'y a pas de trace à lire.
			Detail: firstNonEmpty(strings.TrimSpace(a.StateReason), strings.TrimSpace(a.AlarmDescription)),
		})
	}
	// Les plus récemment basculées d'abord : c'est ce qui vient de casser.
	sort.SliceStable(out, func(i, j int) bool { return out[i].FirstSeen > out[j].FirstSeen })
	return out, nil
}
