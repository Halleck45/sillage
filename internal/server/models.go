// Package server implémente le backend HTTP/JSON/SSE de l'application Sillage.
package server

import "time"

// Tokens représente une consommation de tokens LLM et son coût estimé.
type Tokens struct {
	Input   int     `json:"input"`
	Output  int     `json:"output"`
	CostUsd float64 `json:"costUsd"`
}

// Repo est un dépôt git parmi ceux d'un projet. Name est court et affichable,
// unique dans le projet ; Path est un chemin absolu vers un dépôt git valide.
type Repo struct {
	Name string `json:"name"`
	Path string `json:"path"`

	// PreviewCmd est la commande de recette manuelle du dépôt, lancée par
	// Sillage dans le worktree d'un chantier ou d'une tâche (voir
	// docs/SPEC-RECETTE.md). Vide = pas de recette pour ce dépôt.
	PreviewCmd string `json:"previewCmd"`

	// PreviewURL est l'adresse à ouvrir quand la commande tourne (optionnelle).
	// Elle accepte les mêmes variables que la commande.
	PreviewURL string `json:"previewUrl"`
}

// Link est une URL épinglée sur un projet (site, dépôt, dashboard...). Title
// est fourni par l'utilisateur ou récupéré best-effort depuis la page
// (voir links.go), avec le nom d'hôte en repli.
type Link struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

// Delivery définit ce que « livrer » veut dire pour un projet (voir
// docs/SPEC-LIVRAISON.md). Le fournisseur (github, gitlab) n'est jamais
// persisté : il est redéduit du remote origin à chaque opération.
type Delivery struct {
	// Mode est l'un des quatre comportements de livraison :
	//
	//	pr         pousse la branche du chantier, puis ouvre la pull/merge request
	//	push       pousse la branche du chantier, sans rien ouvrir
	//	merge      fusionne la branche du chantier dans Target, en local, sans jamais pousser
	//	merge-push fusionne dans Target puis pousse Target
	//
	// Les deux modes de fusion sont fast-forward uniquement (voir MergeLocal).
	Mode string `json:"mode"` // pr|push|merge|merge-push

	// Target est la branche de destination : base de la PR en mode "pr",
	// branche fusionnée en modes "merge" et "merge-push". Vide = branche par
	// défaut du dépôt (branche courante au moment de la création de la branche
	// de chantier).
	Target string `json:"target"`

	// StackedPrs réserve l'option « une PR par tâche, empilées » (lot 3, voir
	// docs/SPEC-LIVRAISON.md) : persistée mais ignorée pour l'instant.
	StackedPrs bool `json:"stackedPrs"`
}

// Project est suivi par Sillage et peut regrouper plusieurs dépôts git (Repos).
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"` // une phrase, affichée sous le nom
	Repos       []Repo `json:"repos"`
	Links       []Link `json:"links"` // liens épinglés (max 12, http(s) uniquement)
	Unread      int    `json:"unread"`
	Tokens      Tokens `json:"tokens"`

	// CheckCmd est la commande de vérification lancée après chaque tâche
	// (ex : "go build ./..."). Exposée et modifiable via PATCH /api/projects/{id}.
	CheckCmd string `json:"checkCmd"`

	// ContextPrompt est un texte libre transmis aux agents (voir runner.go :
	// ajouté au system prompt claude, préfixe du prompt codex/copilot/agy/kiro,
	// ignoré par fake).
	ContextPrompt string `json:"contextPrompt"`

	// AllowedTools accorde aux agents claude de ce projet des outils en plus du
	// socle du binaire (typiquement la chaîne du langage : "Bash(pytest:*)").
	// Saisi par l'humain dans les réglages, jamais lu depuis un fichier du dépôt
	// (invariant 5 de CONTRIBUTING.md) : ces fichiers sont écrits par les agents.
	// Le refus figé (claudeDeniedTools) l'emporte sur toute entrée d'ici.
	// Ignoré par codex, copilot, agy, kiro et fake.
	AllowedTools []string `json:"allowedTools"`

	// PermissionProfiles are explicit, pre-packaged development stack choices
	// such as Ruby or Go. They add command permissions and writable package
	// caches without granting access to system directories.
	PermissionProfiles []string `json:"permissionProfiles"`

	// ReuseDependencies copie dans chaque worktree les vendor et node_modules
	// déjà installés du dépôt d'origine (dependencies.go).
	ReuseDependencies bool `json:"reuseDependencies"`

	// SharedCache partage entre les tâches du projet les téléchargements des
	// profils (permissionProfile.Shared), au prix de leur isolation.
	SharedCache bool `json:"sharedCache"`

	// Delivery définit ce que livrer veut dire pour ce projet (voir Delivery).
	Delivery Delivery `json:"delivery"`

	// Compliance liste les familles de règles de conformité à vérifier sur le
	// travail de chaque tâche ("a11y", "licenses", "privacy", voir
	// compliance.go). Vide : aucune porte, et c'est le défaut.
	Compliance []string `json:"compliance,omitempty"`

	// HiddenFromSidebar retire le projet de la barre latérale sans le
	// supprimer : il reste listé (et accessible) depuis la page "Tous les
	// projets", seul endroit d'où on peut le remettre dans la barre.
	HiddenFromSidebar bool `json:"hiddenFromSidebar"`

	// Space range le projet dans un espace (« Perso », « Boulot »…), un simple
	// libellé : la liste des espaces se déduit des projets. Vide : sans espace.
	// L'espace affiché n'est pas un état du serveur, il vit dans l'URL de
	// chaque fenêtre (#/@<espace>/…) ; le travail de fond l'ignore.
	Space string `json:"space"`

	// Watch est le réglage de Vigie du projet (voir watch.go) : surveillance
	// des PR et issues GitHub de ses dépôts, analysées par un agent en lecture
	// seule. Désactivée par défaut.
	Watch Watch `json:"watch"`

	// Factory règle ce que Sillage fait sans qu'on le lui demande sur ce projet
	// (voir Factory et docs/SPEC-FABRIQUE.md). Tout éteint par défaut.
	Factory Factory `json:"factory"`
}

// Watch règle la Vigie d'un projet. Since est posé à l'activation : rien de
// créé avant ne remonte, sinon activer la Vigie sur un dépôt actif ferait
// tomber d'un coup tout son backlog.
type Watch struct {
	Enabled bool      `json:"enabled"`
	AgentID string    `json:"agentId"`
	Since   time.Time `json:"since"`
	// UpkeepAt : la dernière veille d'entretien (voir upkeep.go), nil si
	// jamais faite ou redemandée.
	UpkeepAt *time.Time `json:"upkeepAt"`
	// Sources : les sources de veille d'écosystème (voir sources.go). Vide par
	// défaut : la Vigie ne lit rien d'autre que la forge tant qu'on ne lui a
	// pas dit quoi suivre.
	Sources []Source `json:"sources,omitempty"`
	// Monitors : les sources de signaux de production (voir incidents.go),
	// vide par défaut. Plusieurs genres cohabitent sur un même projet : un
	// Sentry, un CloudWatch et un UptimeRobot ne disent pas la même chose.
	Monitors []Monitor `json:"monitors,omitempty"`
	// Folders : les dossiers de documents suivis (voir connectors.go). Un
	// dossier Google Drive, Dropbox, OneDrive ou Nextcloud synchronisé sur la
	// machine est un dossier comme un autre : c'est ce qui permet de les suivre
	// sans OAuth ni jeton.
	Folders []DocFolder `json:"folders,omitempty"`
}

// DocFolder est un dossier de documents suivi par un projet : les specs d'un
// client, les comptes rendus d'une équipe, une base de connaissances exportée.
// Sillage relève les fichiers lui-même, compare l'empreinte de chacun, et ne
// fait lire que ceux qui ont changé.
//
// Pourquoi un dossier et non une API : Google Drive, Dropbox, OneDrive,
// iCloud et Nextcloud montent tous un dossier local sur la machine. Le suivre
// demande zéro OAuth, zéro jeton, zéro dépendance, et marche pour les cinq.
// Voir docs/SPEC-VEILLE.md §3.7 pour les API écartées.
type DocFolder struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Label string `json:"label"`
	// Ext : les extensions suivies, sans le point, minuscules. Vide = le
	// défaut (md, txt, markdown, adoc, rst, csv).
	Ext []string `json:"ext,omitempty"`
	// Seen : l'empreinte du dernier contenu lu de chaque fichier, par chemin
	// relatif. Un fichier absent de la carte est nouveau ; une empreinte
	// inchangée n'est jamais relue par un agent.
	Seen map[string]string `json:"seen,omitempty"`
	// LastSeenAt : la dernière relève aboutie, nil tant qu'il n'y en a aucune.
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
	// LastError : l'erreur de la dernière relève, vide si elle a abouti.
	LastError string `json:"lastError,omitempty"`
}

// Monitor règle la relève d'une source de signaux de production. Un projet en
// a autant qu'il veut et de genres différents : un Sentry pour les erreurs, un
// CloudWatch pour les alarmes d'infrastructure, un UptimeRobot pour les pannes
// vues du dehors. C'était un singleton (`Watch.Incidents`) jusqu'au format 22,
// ce qui empêchait justement d'en brancher deux.
//
// **Aucun secret ici.** Les jetons vivent dans l'environnement du serveur
// (SILLAGE_SENTRY_TOKEN, SILLAGE_UPTIMEROBOT_KEY), parce que state.json est
// versionné et poussé par SyncPush. CloudWatch n'a pas de jeton du tout : la
// relève passe par le CLI `aws` déjà installé et ses identifiants de machine,
// comme la Vigie passe par `gh`.
type Monitor struct {
	ID string `json:"id"`
	// Kind : "sentry" | "cloudwatch" | "uptimerobot".
	Kind string `json:"kind"`
	// Label : ce qui s'affiche dans la file et le journal. Vide à la saisie :
	// Sillage pose un libellé déduit du genre et de la portée.
	Label string `json:"label"`
	// BaseURL : l'hôte du fournisseur, pour un Sentry auto-hébergé seulement.
	BaseURL string `json:"baseUrl,omitempty"`
	// Org : l'organisation Sentry. Inutilisé par les deux autres genres.
	Org string `json:"org,omitempty"`
	// Scope restreint la relève, et veut dire autre chose par genre :
	// sentry → le slug du projet (vide = toute l'organisation) ;
	// cloudwatch → le préfixe des noms d'alarmes (vide = toutes) ;
	// uptimerobot → inutilisé (la clé porte déjà le périmètre du compte).
	Scope string `json:"scope,omitempty"`
	// Region, Profile : l'appel au CLI aws (vides = sa configuration par
	// défaut). CloudWatch seulement.
	Region  string `json:"region,omitempty"`
	Profile string `json:"profile,omitempty"`
	// PreCmd, AwsCmd, PostCmd : l'enveloppe de l'appel aws, CloudWatch
	// seulement, pour un accès qui ne se résume pas à un profil (aws-vault,
	// SSO, rôle assumé, conteneur, bastion). PreCmd tourne avant et PostCmd
	// après, dans le **même shell** que la relève : ce que PreCmd exporte vaut
	// pour l'appel qui suit, et PostCmd s'exécute même si la relève a échoué.
	// AwsCmd tient lieu du mot `aws` (par exemple `aws-vault exec prod -- aws`
	// ou `docker exec awsbox aws`) ; vide = `aws` trouvé dans le PATH.
	//
	// Ces trois champs sont du shell écrit par l'utilisateur : dès que l'un
	// d'eux est réglé, la relève n'est plus en lecture seule « par
	// construction » (voir cloudwatch.go), elle l'est sous la responsabilité de
	// qui l'a écrit, exactement comme Project.CheckCmd. C'est la raison pour
	// laquelle ils ne sont pas offerts aux deux autres genres, qui n'en ont
	// aucun besoin : un jeton suffit.
	PreCmd  string `json:"preCmd,omitempty"`
	AwsCmd  string `json:"awsCmd,omitempty"`
	PostCmd string `json:"postCmd,omitempty"`
	// MinEvents : seuil d'occurrences sur 24 h sous lequel une erreur n'est pas
	// remontée. 0 : tout remonte. Sentry seulement : une alarme et une panne
	// n'ont pas de compteur d'occurrences.
	MinEvents  int        `json:"minEvents,omitempty"`
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
	LastError  string     `json:"lastError,omitempty"`
}

// Source est une publication suivie par la veille d'écosystème : les releases
// d'une dépendance, le flux d'un blog, la page de tarifs d'un concurrent.
// Sillage fait la relève lui-même (un GET), compare l'empreinte du contenu, et
// ne dérange l'analyste qu'au changement : c'est la discipline de
// SeenCommentAt appliquée au web (voir docs/SPEC-VEILLE.md).
type Source struct {
	ID string `json:"id"`
	// Kind décide comment la réponse est réduite en texte :
	// "release" (JSON de l'API GitHub), "feed" (Atom ou RSS), "page" (HTML).
	Kind  string `json:"kind"`
	URL   string `json:"url"`
	Label string `json:"label"`
	// TokenEnv : le nom d'une variable d'environnement du serveur dont la
	// valeur part en `Authorization: Bearer`, pour une source qui demande un
	// jeton (Notion, Linear, une API interne, un flux privé). Jamais le jeton
	// lui-même, pour la même raison qu'Incidents. Le nom **doit** commencer par
	// SILLAGE_ : sans cette règle, une source pointant vers n'importe quelle
	// URL pourrait faire sortir AWS_SECRET_ACCESS_KEY de la machine.
	TokenEnv string `json:"tokenEnv,omitempty"`
	// LastHash : l'empreinte du dernier contenu relevé. Tant qu'elle ne change
	// pas, rien n'est analysé, quel que soit le nombre de relèves.
	LastHash string `json:"lastHash,omitempty"`
	// LastSeenAt : la dernière relève aboutie, nil tant qu'il n'y en a aucune.
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
	// LastError : l'erreur de la dernière relève, vide si elle a abouti. Une
	// source muette doit pouvoir dire pourquoi.
	LastError string `json:"lastError,omitempty"`
}

// Factory règle ce que la fabrique fait sans qu'on le lui demande, projet par
// projet (voir docs/SPEC-FABRIQUE.md). Zéro, vide ou faux veut partout dire
// « comme avant » : un projet sans fabrique réglée se comporte comme si elle
// n'existait pas.
type Factory struct {
	// Repair : tours de correction automatique après une vérification rouge,
	// avant toute remontée à l'humain (0 = aucun). La reprise prime sur le
	// relecteur, qu'elle annule : un binôme n'a pas à relire ce qui ne compile
	// pas. Un message humain remet le compteur de la tâche à zéro.
	Repair int `json:"repair"`

	// Wip : tâches à relire tolérées dans le projet avant de refuser d'en
	// lancer une nouvelle (0 = pas de limite). C'est le seul réglage qui agit
	// sur la cause du goulot et non sur ses symptômes.
	Wip int `json:"wip"`

	// ReadBudget : budget de lecture passé à cribelo (--fail-over), par exemple
	// "20m". Vide, le plan de relecture est quand même produit et la porte est
	// éteinte (voir readPlanCheck).
	ReadBudget string `json:"readBudget"`

	// AutoAccept : une tâche dont le relecteur a approuvé le travail courant et
	// dont toutes les portes sont vertes sur ce même travail entre dans la
	// branche du chantier sans que l'humain ouvre son diff. Une acceptation est
	// une fusion locale, réversible ; la livraison reste un geste humain.
	AutoAccept bool `json:"autoAccept"`

	// Night est la fenêtre de la fournée nocturne (voir Night).
	Night Night `json:"night"`
}

// Night est la fenêtre horaire où la fabrique démarre les tâches armées pour la
// nuit (Task.WaitsForNight). From et To sont des heures locales "HH:MM" ; From
// vide éteint la fournée, et From après To traverse minuit (le cas ordinaire).
type Night struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Max : tâches démarrées par relève, pour qu'une fournée ne lance pas
	// trente agents à la même minute (0 = nightDefaultMax).
	Max int `json:"max"`
}

// Signal est une PR ou une issue GitHub repérée par la Vigie, avec l'analyse
// qu'en a faite l'agent. Verdict et Review restent sur la machine : Sillage
// n'écrit jamais rien sur la forge (voir watch.go).
type Signal struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	RepoName  string `json:"repoName"`
	// Kind : "pr" | "issue" (forge), "upkeep" (veille d'entretien, upkeep.go),
	// "ecosystem" (veille d'écosystème, sources.go), "incident" (erreur de
	// production, incidents.go), "metric" (mesure locale, metrics.go). Les
	// genres hors forge n'ont pas de Number ; un incident a une URL, celle de
	// l'erreur chez le fournisseur, un constat de mesure n'en a pas.
	Kind      string   `json:"kind"`
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Author    string   `json:"author"`
	Body      string   `json:"body"`
	Labels    []string `json:"labels"`
	CreatedAt string   `json:"createdAt"` // côté forge
	// Fork : la PR vient d'un fork. Sillage ne peut pas pousser sur sa branche,
	// elle ne se confie donc pas à un agent.
	Fork bool `json:"fork,omitempty"`

	// SourceID : la source de veille d'où vient le constat (Kind "ecosystem"),
	// le groupe d'erreurs chez le fournisseur, préfixé de son nom
	// ("sentry:1234", Kind "incident"), ou le fichier mesuré
	// ("metric:<dépôt>:<chemin>", Kind "metric") ; vide pour les autres genres.
	// Sert au dédoublonnage et à dire d'où ça sort dans la fiche.
	SourceID string `json:"sourceId,omitempty"`

	DetectedAt time.Time `json:"detectedAt"`
	// Status : "queued" | "analyzing" | "ready" | "error" | "dismissed" | "handled"
	// | "closed" (mergée ou fermée sur la forge, constaté par la relève : voir
	// closeGoneSignals ; ClosedAs dit comment).
	Status string `json:"status"`
	// ClosedAs : "merged" | "closed" quand Status vaut "closed", vide sinon.
	ClosedAs string `json:"closedAs,omitempty"`
	// ClosedAt : quand la relève a constaté la fermeture (tri de « Livré »).
	ClosedAt *time.Time `json:"closedAt,omitempty"`
	// Priority, donnée par l'analyse : "high" | "normal" | "low".
	Priority string `json:"priority"`
	// Decision est le jugement de l'agent, ce que le mainteneur doit faire.
	// PR : "merge" | "changes" | "rework" | "close".
	// Issue : "fix" | "feature" | "needs-info" | "close".
	Decision string `json:"decision"`
	Verdict  string `json:"verdict"`
	// Review est toujours en anglais : c'est un texte destiné à GitHub.
	// Verdict suit la langue de l'interface.
	Review string `json:"review"`
	Error  string `json:"error"`
	// CardID : le chantier ouvert depuis ce signal (statut "handled").
	CardID     string     `json:"cardId"`
	AnalyzedAt *time.Time `json:"analyzedAt"`

	// Comments : la discussion sur la forge, les signalCommentsMax derniers
	// messages (commentaires et revues), du plus ancien au plus récent.
	Comments []SignalComment `json:"comments"`
	// SeenCommentAt : la date du dernier message déjà vu (RFC 3339). Un
	// message d'un tiers plus récent relance l'analyse.
	SeenCommentAt string `json:"seenCommentAt"`
	// NewComments : les messages de tiers qui ont relancé la dernière analyse.
	NewComments int `json:"newComments"`
}

// SignalComment est un message de la discussion d'une PR ou d'une issue.
type SignalComment struct {
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

// WatchStatus est l'état du veilleur, en mémoire seulement (champ `watch` de
// GET /api/state, événement SSE "watch").
type WatchStatus struct {
	CheckedAt *time.Time        `json:"checkedAt"`
	Checking  bool              `json:"checking"`
	Errors    map[string]string `json:"errors"` // projectId -> dernière erreur
	// Log : le journal des dernières relèves et analyses, le plus récent en
	// premier. Structuré plutôt que rédigé : l'UI le met en mots dans sa langue.
	Log []WatchLogEntry `json:"log"`
	// Current : la relecture en cours, nil sinon. Une à la fois (voir
	// analyzeQueued).
	Current *AnalysisProgress `json:"current"`
}

// AnalysisProgress montre ce que fait l'analyste pendant qu'il relit : depuis
// quand, à quelle phase, et ses derniers outils. Sans lui, « Muse relit » ne
// dit pas si l'agent avance ou s'il est planté.
type AnalysisProgress struct {
	// Kind : "review" (un signal) | "upkeep" (veille d'entretien d'un dépôt,
	// SignalID vide) | "source" (veille d'écosystème, SignalID et RepoName
	// vides) | "incident" (une erreur de production, SignalID vide : le signal
	// n'existe qu'une fois l'analyse finie) | "metric" (un fichier qui
	// concentre le travail, SignalID vide pour la même raison) | "folder" (un
	// document changé d'un dossier suivi, SignalID vide et RepoName = le
	// libellé du dossier).
	Kind      string    `json:"kind"`
	ProjectID string    `json:"projectId"`
	RepoName  string    `json:"repoName"`
	SignalID  string    `json:"signalId"`
	StartedAt time.Time `json:"startedAt"`
	// Phase : "diff" (lecture du diff sur GitHub) | "reading" (l'agent lit).
	Phase string `json:"phase"`
	// Steps : les derniers outils employés, le plus récent en dernier.
	Steps []string `json:"steps"`
	// TimeoutSec : le délai au-delà duquel la relecture est abandonnée.
	TimeoutSec int `json:"timeoutSec"`
}

// WatchLogEntry est une ligne du journal de la Vigie.
//   - "list" : une liste lue sur la forge. Open = éléments ouverts renvoyés,
//     Added = nouveaux signaux, Older = trop anciens (avant From), Drafts =
//     brouillons écartés, Known = déjà vus.
//   - "analysis" : une analyse terminée (Error vide) ou échouée.
//   - "upkeep" : une veille d'entretien de dépôt, Added = constats rendus.
//   - "source" : une source de veille relevée, Item = son libellé, Added =
//     constats rendus. Sans Added ni Error : une première relève, qui
//     enregistre l'empreinte sans analyser.
//   - "incident" : une relève du suivi d'erreurs, Item = l'organisation, Open =
//     erreurs non résolues, Added = analysées, Closed = rangées parce qu'elles
//     ont quitté la liste. Avec Error : l'analyse d'une erreur (Item = sa
//     référence) ou la relève a échoué.
//   - "metric" : un fichier mesuré, Item = son chemin, Added = 1 si un constat
//     en est sorti. Sans Added ni Error : l'analyste a dit qu'il n'y avait rien
//     à faire, ce qui est une réponse et se journalise comme telle.
//   - "error" : la lecture de la forge, d'une source ou du suivi d'erreurs a
//     échoué.
type WatchLogEntry struct {
	At         time.Time `json:"at"`
	Kind       string    `json:"kind"`
	ProjectID  string    `json:"projectId"`
	RepoName   string    `json:"repoName"`
	Item       string    `json:"item"` // "pr" | "issue"
	Open       int       `json:"open"`
	Added      int       `json:"added"`
	Older      int       `json:"older"`
	Drafts     int       `json:"drafts"`
	Own        int       `json:"own,omitempty"` // PR sorties de Sillage, que la Vigie ne relit pas
	Known      int       `json:"known"`
	Updated    int       `json:"updated"`          // signaux relancés par de nouveaux commentaires
	Closed     int       `json:"closed,omitempty"` // signaux mergés ou fermés sur la forge depuis la relève précédente
	From       time.Time `json:"from"`
	Number     int       `json:"number"`
	DurationMs int64     `json:"durationMs"`
	Error      string    `json:"error"`
}

// ProjectOut est la représentation d'un Project exposée par l'API : les mêmes
// champs que Project (via embedding), plus DeliveryWarning, GithubRepos et
// GithubSlugs. Tous sont calculés à la volée depuis le remote origin de chaque dépôt et
// jamais persistés dans state.json : Project lui-même n'a pas ces champs, donc
// rien à vider à l'écriture disque. Même pattern qu'AgentOut.
type ProjectOut struct {
	Project
	DeliveryWarning string `json:"deliveryWarning"`

	// GithubRepos nomme les dépôts du projet dont le remote origin est sur
	// github.com : les seuls où importer une issue a un sens. C'est ce qui
	// décide de l'affichage de l'entrée « Importer une issue » côté UI.
	GithubRepos []string `json:"githubRepos"`

	// GithubSlugs donne l'owner/repo de chacun de ces dépôts, par nom : l'UI y
	// reconnaît l'URL d'une pull request collée dans une consigne.
	GithubSlugs map[string]string `json:"githubSlugs"`

	// MonitorReady dit, par genre de moniteur, si la machine a de quoi faire la
	// relève : le jeton dans l'environnement pour sentry et uptimerobot, le CLI
	// `aws` dans le PATH pour cloudwatch. Jamais le jeton lui-même : l'UI a
	// seulement besoin de prévenir que la relève restera muette sans lui.
	// Calculé à chaque requête, jamais persisté (comme AgentOut.Warning).
	MonitorReady map[string]bool `json:"monitorReady"`
}

// GithubIssue est une issue ouverte d'un dépôt de projet, telle que listée par
// GET /api/projects/{id}/issues (voir issues.go). Jamais persistée : elle ne
// sert qu'à pré-remplir un formulaire de création de tâche.
type GithubIssue struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Body      string   `json:"body"`
	Labels    []string `json:"labels"`
	Author    string   `json:"author"`
	UpdatedAt string   `json:"updatedAt"`
}

// IssueListResponse est la réponse de GET /api/projects/{id}/issues. RepoName
// est le dépôt effectivement interrogé (résolu par ResolveTaskRepo) : la tâche
// créée ensuite doit viser celui-là.
type IssueListResponse struct {
	RepoName string        `json:"repoName"`
	Issues   []GithubIssue `json:"issues"`
}

// CardBranch est la branche de feature d'un chantier sur un dépôt donné :
// un chantier qui touche deux dépôts a deux CardBranch, et livrera deux pull
// requests. Créée à la première tâche du chantier sur ce dépôt, avec son
// worktree dédié (les tâches partent de cette branche et y sont fusionnées à
// l'acceptation). ShippedAt est renseigné par la livraison.
//
// PrURL est toujours une pull request réelle, jamais une page de création :
// celle ouverte par la livraison, ou celle que la forge connaît pour la
// branche (ouverte à la main, retrouvée par `gh pr list --head`). PrState dit
// où elle en est : open | merged | closed, vide si inconnu.
//
// Adopted : la branche est la tête d'une pull request existante, adoptée à la
// création du chantier sur ce dépôt (au lieu d'une branche sillage/ws-… neuve).
// La livraison pousse alors sur cette PR.
type CardBranch struct {
	RepoName    string     `json:"repoName"`
	Branch      string     `json:"branch"`
	Base        string     `json:"base"`
	WorktreeDir string     `json:"worktreeDir"`
	PrURL       string     `json:"prUrl"`
	PrState     string     `json:"prState,omitempty"`
	Adopted     bool       `json:"adopted,omitempty"`
	ShippedAt   *time.Time `json:"shippedAt"`
}

// Card est un chantier (vocabulaire produit) : regroupe des tâches dans une
// colonne du kanban d'un projet. Le nom technique Card/cards ne change pas.
type Card struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"projectId"`
	Ref           int     `json:"ref"` // référence courte du projet, utilisée dans le nom de branche
	Column        string  `json:"column"`
	Title         string  `json:"title"`
	TasksTotal    int     `json:"tasksTotal"`
	TasksDone     int     `json:"tasksDone"`
	DocsCount     int     `json:"docsCount"`
	MessagesCount int     `json:"messagesCount"`
	ReviewCount   int     `json:"reviewCount"`
	Progress      int     `json:"progress"`
	LiveActivity  *string `json:"liveActivity"`

	// Branches porte une entrée par dépôt touché par le chantier (voir CardBranch).
	Branches []CardBranch `json:"branches"`

	// ShipReady et ShipBlocker sont dérivés (recalculés dans recomputeCard) :
	// le bouton de livraison n'est actif que si le chantier a au moins une
	// tâche, qu'au moins une est acceptée, et qu'une branche de chantier
	// existe. Des tâches encore en cours ou à relire ne bloquent pas : on livre
	// le travail accepté et on relivre le reste ensuite. ShipBlocker nomme la
	// raison du blocage, vide sinon.
	ShipReady   bool   `json:"shipReady"`
	ShipBlocker string `json:"shipBlocker"` // ""|no-tasks|nothing-accepted|nothing-to-ship

	// AwaitingShip est vrai quand tout le travail du chantier est terminal
	// (accepté ou refusé), qu'au moins une tâche est acceptée (sinon rien à
	// livrer : un chantier entièrement refusé n'est pas "non livré", il n'a
	// simplement rien à envoyer) mais qu'il n'a pas encore été livré. La
	// colonne reste "doing" (voir recomputeCard) sans que rien ne le distingue
	// d'un chantier réellement encore en cours. C'est ce signal que l'UI
	// affiche clairement (liste des chantiers, boîte de réception).
	AwaitingShip bool `json:"awaitingShip"`

	// ContextPrompt est un texte libre transmis aux agents (voir runner.go :
	// ajouté au system prompt claude, préfixe du prompt codex/copilot/agy/kiro,
	// ignoré par fake).
	ContextPrompt string `json:"contextPrompt"`

	// UpdatedAt est la dernière activité du chantier : mise à jour explicite
	// (titre, colonne, contexte) ou, via recomputeCard, la plus récente
	// UpdatedAt de ses tâches. Sert à trier les chantiers d'une colonne du plus
	// récent au plus ancien (voir buildKanbanHTML côté frontend).
	UpdatedAt time.Time `json:"updatedAt"`

	// ArchivedAt range un chantier hors du kanban sans rien détruire (branches,
	// worktrees et tâches restent) : un chantier livré ou abandonné qu'on ne
	// veut plus voir. Seul un chantier sans travail en cours s'archive, et une
	// nouvelle tâche le fait revenir (voir createTask). nil : visible.
	ArchivedAt *time.Time `json:"archivedAt"`
}

// Agent est un profil d'agent IA (claude, codex, copilot, agy, kiro ou fake).
type Agent struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Emoji         string `json:"emoji"`
	Color         string `json:"color"`
	Model         string `json:"model"`
	Cli           string `json:"cli"`
	ContextPrompt string `json:"contextPrompt"`
	Active        bool   `json:"active"`
}

// AgentOut est la représentation d'un Agent exposée par l'API : les mêmes
// champs qu'Agent (via embedding), plus Warning. Warning est calculé à la
// volée à chaque ListAgents (jamais persisté dans state.json : Agent lui-même
// n'a pas ce champ, donc rien à vider à l'écriture disque).
type AgentOut struct {
	Agent
	Warning string      `json:"warning"`
	Quota   *AgentQuota `json:"quota,omitempty"`
}

// AgentQuotaWindow est une fenêtre glissante de consommation de quota chez le
// fournisseur du cli (ex : 5h, hebdomadaire).
type AgentQuotaWindow struct {
	Label       string    `json:"label"` // "5h"|"week"|"<n>m" (fenêtre inattendue)
	UsedPercent float64   `json:"usedPercent"`
	ResetsAt    time.Time `json:"resetsAt"`
}

// AgentQuota est le dernier instantané connu de consommation de quota pour un
// fournisseur cli. Seul codex publie cette information (voir runner.go
// readCodexRateLimits, lue dans le fichier de session codex après chaque
// exécution : le flux `codex exec --json` ne la porte pas). C'est un quota de
// compte OpenAI, donc partagé par tous les agents cli=codex, jamais calculé
// par agent. claude, copilot, agy, kiro et fake n'ont pas de source :
// AgentOut.Quota reste nil.
type AgentQuota struct {
	UpdatedAt time.Time          `json:"updatedAt"`
	Windows   []AgentQuotaWindow `json:"windows"`
}

// Check est le résultat d'une vérification projet (ex : go test) pour une tâche.
// Sha est l'empreinte du travail vérifié (WorkFingerprint) : différente de
// Task.WorkSha, le résultat ne décrit plus le code de la tâche et l'UI le donne
// pour périmé. Output garde la fin de la sortie, succès compris : sur un
// échec, c'est là qu'on lit quoi corriger ; sur un succès, ce qui a tourné.
type Check struct {
	// Kind distingue les portes : vide pour la commande de vérification du
	// projet, "read" pour le plan de relecture de cribelo, dont la sortie est
	// faite pour être lue et s'affiche donc ailleurs (voir readPlanCheck),
	// "compliance" pour les règles de conformité du projet (compliance.go). Une
	// porte de plus veut dire une valeur de plus ici, pas un champ de plus sur
	// Task.
	Kind       string     `json:"kind,omitempty"`
	Label      string     `json:"label"`
	Ok         bool       `json:"ok"`
	Reason     string     `json:"reason,omitempty"` // "exit 1", "timeout", "error: ..." ; vide si ok
	Output     string     `json:"output,omitempty"`
	Sha        string     `json:"sha,omitempty"`
	At         *time.Time `json:"at,omitempty"`
	DurationMs int64      `json:"durationMs,omitempty"`
}

// TaskReview est un verdict humain sur une tâche (relecture ou recette), posé sur une
// empreinte du travail : si l'agent change le code ensuite (Task.WorkSha
// différent de Sha), la relecture est périmée et l'UI redemande de relire.
type TaskReview struct {
	Verdict string    `json:"verdict"` // approved|changes
	Sha     string    `json:"sha"`
	At      time.Time `json:"at"`
}

// CommandLogEntry est une commande jouée par l'agent (tool_use), horodatée.
// Alimente l'onglet « Historique » du panneau de tâche (débogage de ce que
// l'agent a réellement exécuté) ; contrairement à Task.LiveActivity, persiste
// au-delà de l'exécution en cours.
type CommandLogEntry struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// Task est une tâche assignée à un agent, exécutée dans un worktree git dédié.
type Task struct {
	ID            string  `json:"id"`
	CardID        string  `json:"cardId"`
	ProjectID     string  `json:"projectId"`
	Ref           int     `json:"ref"`
	Title         string  `json:"title"`
	AgentID       string  `json:"agentId"`
	RepoName      string  `json:"repoName"` // dépôt du projet utilisé pour le worktree
	Branch        string  `json:"branch"`
	Status        string  `json:"status"` // waiting|running|review|accepted|cancelled
	MessagesCount int     `json:"messagesCount"`
	FilesCount    int     `json:"filesCount"`
	DocsCount     int     `json:"docsCount"`
	CommitsCount  int     `json:"commitsCount"` // commits de base..branche, recalculé à chaque fin d'exécution
	Checks        []Check `json:"checks"`
	LiveActivity  *string `json:"liveActivity"`

	// CommandLog conserve les commandes jouées par l'agent (tool_use), les plus
	// récentes en dernier, plafonné à commandLogLimit entrées (runner.go) : un
	// historique de débogage, pas un audit exhaustif.
	CommandLog []CommandLogEntry `json:"commandLog"`

	Unread    bool      `json:"unread"`
	UpdatedAt time.Time `json:"updatedAt"`
	Tokens    Tokens    `json:"tokens"`

	// Rebasing indique qu'un rebase automatique de cette tâche est en cours sur
	// la branche de son chantier (voir Server.rebaseSiblingTasks) : le frontend
	// affiche un fuseau à la place de l'icône d'état. État volatile, remis à
	// faux au chargement de state.json (resetTransientTaskFlags) pour qu'un
	// arrêt brutal en plein rebase ne laisse pas un fuseau tourner sans fin.
	Rebasing bool `json:"rebasing"`

	// Checking indique qu'une vérification projet tourne dans le worktree de la
	// tâche (voir check.go), depuis CheckStartedAt. Volatile comme Rebasing :
	// remis à faux au chargement.
	Checking       bool       `json:"checking"`
	CheckStartedAt *time.Time `json:"checkStartedAt"`

	// WorkSha est l'empreinte du travail de la tâche (WorkFingerprint), relue à
	// chaque fin d'exécution, après un rebase et à chaque verdict. Review est le
	// dernier verdict de relecture, nil tant que personne n'a relu.
	WorkSha string `json:"workSha"`
	// AcceptedBase est la pointe de la branche du chantier juste avant la
	// dernière acceptation de la tâche (fast-forward, sans merge commit) : la
	// base de son diff une fois acceptée (TaskDiffBase).
	AcceptedBase string `json:"acceptedBase,omitempty"`
	// Reopened dit qu'un humain a rouvert la tâche et que son agent n'a pas
	// retravaillé depuis. Son travail reste contenu dans la branche du chantier
	// parce qu'il avait été accepté : autoAcceptMergedTasks ne doit pas y voir
	// une fusion faite à la main et défaire la réouverture. Ni la pointe de la
	// branche ni les compteurs ne suffisent à le dire, un rebase après
	// l'acceptation d'une tâche sœur déplace l'une sans relire les autres.
	Reopened bool        `json:"reopened,omitempty"`
	Review   *TaskReview `json:"review"`
	// ReviewerID est l'agent relecteur (binôme, voir peer.go), vide sans
	// relecture automatique. Peer est l'état de sa relecture.
	ReviewerID string      `json:"reviewerId,omitempty"`
	Peer       *PeerReview `json:"peer,omitempty"`
	// Prompt est la consigne de création : le relecteur en a besoin, et le fil
	// ne la porte pas.
	Prompt string `json:"prompt,omitempty"`
	// Tested est le verdict de recette (le dépôt a une commande de recette et
	// l'humain a essayé le résultat), mêmes règles que Review.
	Tested *TaskReview `json:"tested"`

	// Repairs compte les corrections automatiques enchaînées sur le travail
	// courant (voir Factory.Repair) : plafonné par le réglage du projet, remis
	// à zéro par un message humain et par un redépart de zéro.
	Repairs int `json:"repairs,omitempty"`

	// CancelReason est le motif du refus, écrit par l'humain en une ligne au
	// moment où il refuse (facultatif). Les derniers motifs du projet
	// accompagnent le contexte transmis aux agents (voir ProjectLessons) : une
	// tâche refusée sans motif n'apprend rien à personne.
	CancelReason string `json:"cancelReason,omitempty"`

	// WaitsForNight arme la tâche pour la fournée : elle reste "waiting"
	// jusqu'à ce que l'heure entre dans la fenêtre du projet (voir factory.go).
	// L'humain a validé le travail, il en a seulement différé l'exécution.
	WaitsForNight bool `json:"waitsForNight,omitempty"`

	// WaitsForTaskID, si non vide, indique que le lancement de l'agent est
	// retardé jusqu'à l'acceptation de la tâche référencée (statut "waiting"
	// tant que ce n'est pas le cas ; voir Server.startWaitingTask et
	// Server.startDependentTasks). Vide dans tous les autres cas, y compris une
	// fois la tâche démarrée : le champ ne garde pas de trace historique.
	WaitsForTaskID string `json:"waitsForTaskId,omitempty"`

	// Champs internes ; persistés dans state.json (sinon perdus au redémarrage)
	// et visibles par le client authentifié, ce qui est sans enjeu en mono-utilisateur.
	Base        string `json:"base"`        // branche de base : la branche du chantier
	WorktreeDir string `json:"worktreeDir"` //
	SessionID   string `json:"sessionId"`   // session du CLI à reprendre (claude --resume, session/load en ACP)

	// PendingPrompt est le texte initial en attente d'envoi à l'agent, mémorisé
	// à la création d'une tâche "waiting" (le prompt fourni par l'utilisateur,
	// non encore préfixé par contextualizeCliInput). Vidé au démarrage réel.
	PendingPrompt string `json:"pendingPrompt,omitempty"`

	// PendingAttachments accompagne PendingPrompt : les images jointes à la
	// création d'une tâche "waiting", dont les chemins seront remis à l'agent
	// au démarrage. Vidé au démarrage réel comme PendingPrompt ; les images
	// restent visibles dans le fil, qui porte le message qui les affiche.
	PendingAttachments []Attachment `json:"pendingAttachments,omitempty"`
}

// Message est un message échangé dans le fil d'une tâche. AuthorName porte
// le nom de l'agent pour author="agent" ; pour author="user", c'est le
// displayName des Settings (vide si non renseigné, le frontend affiche alors
// "Vous"/"You").
// PreviewRun est une exécution de recette manuelle : la commande d'un dépôt
// lancée dans le worktree d'un chantier ou d'une tâche. Jamais persisté (le
// champ ne figure pas dans Store) : les runs et leur journal vivent en mémoire
// le temps de la session du serveur.
type PreviewRun struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	CardID    string `json:"cardId"`
	TaskID    string `json:"taskId"` // vide pour un run de chantier
	RepoName  string `json:"repoName"`

	Cmd string `json:"cmd"` // la commande telle qu'elle a été lancée
	URL string `json:"url"` // previewUrl du dépôt, variables substituées
	// Static : la previewUrl était un file:///, URL pointe alors vers
	// /preview/<jeton>/, servi par Sillage (voir staticPreviewTarget). Le lien
	// reste valable après la fin de la commande, qui a produit les fichiers.
	Static bool   `json:"static"`
	Dir    string `json:"dir"` // worktree d'exécution, jamais le dépôt du projet

	Status   string `json:"status"` // running|exited|stopped|failed
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error"` // renseigné quand le lancement a échoué

	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt"`
}

// PreviewLogEvent est le contenu de l'événement SSE "previewLog" : une ligne de
// sortie d'un run de recette.
type PreviewLogEvent struct {
	RunID string `json:"runId"`
	Line  string `json:"line"`
}

// PeerReview est l'état de la relecture d'une tâche par un second agent.
type PeerReview struct {
	Running   bool       `json:"running"`             // volatile, éteint au chargement
	Kind      string     `json:"kind,omitempty"`      // review|ask
	StartedAt *time.Time `json:"startedAt,omitempty"` // tant que Running
	Verdict   string     `json:"verdict,omitempty"`   // approve|changes|error
	Sha       string     `json:"sha,omitempty"`       // WorkSha jugé
	Rounds    int        `json:"rounds"`              // relectures depuis le dernier message humain
}

type Message struct {
	ID          string       `json:"id"`
	TaskID      string       `json:"taskId"`
	Author      string       `json:"author"` // user|agent
	AuthorName  string       `json:"authorName"`
	Text        string       `json:"text"`
	CreatedAt   time.Time    `json:"createdAt"`
	Attachments []Attachment `json:"attachments,omitempty"`
	// Binôme (peer.go). AgentID : le relecteur qui parle (vide pour l'agent de
	// la tâche). Verdict : approve|changes sur une relecture. To : le relecteur
	// à qui l'humain s'adresse.
	AgentID string `json:"agentId,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	To      string `json:"to,omitempty"`
}

// Attachment est une image jointe à un message. Le fichier vit sur le disque
// (<dataDir>/attachments/<taskId>/), jamais dans state.json : l'état ne porte
// que son descripteur. Path est le chemin absolu passé à l'agent, qui lit
// l'image lui-même ; le frontend, lui, l'affiche via
// GET /api/tasks/{id}/attachments/{attId}.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
	Path string `json:"path"`
}

// Workspace est l'état de synchronisation git persisté de l'espace de
// données (dataDir), stocké dans state.json. AutoSync active la
// synchronisation périodique automatique (voir Server.autoSyncTick) ;
// l'activer exige que git soit initialisé et qu'un remote soit défini.
type Workspace struct {
	SetupDone  bool       `json:"setupDone"`
	SyncRemote string     `json:"syncRemote"`
	LastSyncAt *time.Time `json:"lastSyncAt"`
	AutoSync   bool       `json:"autoSync"`
}

// WorkspaceStatus est la réponse de GET /api/workspace, le contenu de
// l'événement SSE "workspace" et le champ State.Workspace : elle combine
// l'état persisté (Workspace) et des faits git calculés à la volée.
// LastSyncError n'est jamais persisté (état en mémoire du serveur, remis à
// zéro à chaque redémarrage) : dernier message d'échec de la synchronisation
// automatique, vide si le dernier tick (ou la dernière sync manuelle) a
// réussi.
type WorkspaceStatus struct {
	SetupDone     bool       `json:"setupDone"`
	GitEnabled    bool       `json:"gitEnabled"`
	Remote        string     `json:"remote"`
	Dirty         bool       `json:"dirty"`
	LastCommitAt  *time.Time `json:"lastCommitAt"`
	LastSyncAt    *time.Time `json:"lastSyncAt"`
	AutoSync      bool       `json:"autoSync"`
	LastSyncError string     `json:"lastSyncError"`
}

// SyncResponse est la réponse de POST /api/workspace/sync.
type SyncResponse struct {
	Output     string    `json:"output"`
	LastSyncAt time.Time `json:"lastSyncAt"`
}

// Settings sont les préférences globales persistées de l'utilisateur.
type Settings struct {
	DisplayName string `json:"displayName"`
	Lang        string `json:"lang"` // ""|"fr"|"en"
	// UpdateCheck : vérification périodique des mises à jour. Pointeur pour
	// que "absent" (state.json écrit avant cette fonctionnalité) veuille dire
	// "activé", sans migration.
	UpdateCheck *bool `json:"updateCheck"`
	// LAN : Sillage répond aussi sur le réseau local, en HTTPS (voir lan.go).
	LAN bool `json:"lan"`
	// DefaultAgentID : l'agent présélectionné dans les listes (nouvelle tâche,
	// planification, configuration automatique). Vide : le premier agent en bon
	// état. Un agent supprimé ne laisse pas de référence morte (DeleteAgent).
	DefaultAgentID string `json:"defaultAgentId"`
	// SpaceIcons : l'icône choisie pour chaque espace (nom → identifiant d'une
	// icône du frontend, voir SPACE_ICONS dans app.js). Un espace absent garde
	// son initiale. Les espaces eux-mêmes vivent sur les projets (Project.Space).
	SpaceIcons map[string]string `json:"spaceIcons"`
}

// UpdateStatus décrit les mises à jour de Sillage (GET /api/update, champ
// `update` de GET /api/state, événement SSE "update"). Jamais persisté : ce
// n'est pas un état du produit mais une observation du binaire courant.
type UpdateStatus struct {
	Current   string `json:"current"`   // version en cours d'exécution, "dev" en local
	Latest    string `json:"latest"`    // dernière version publiée, "" si inconnue
	Available bool   `json:"available"` // latest > current
	// Method : "brew" | "binary" | "go" | "unknown" | "dev"
	Method        string     `json:"method"`
	Path          string     `json:"path"`          // binaire en cours d'exécution
	SelfUpdatable bool       `json:"selfUpdatable"` // POST /api/update/apply peut aboutir
	Command       string     `json:"command"`       // la mise à jour à la main, toujours renseignée
	ReleaseURL    string     `json:"releaseUrl"`
	CheckEnabled  bool       `json:"checkEnabled"`
	CheckedAt     *time.Time `json:"checkedAt"`
	Error         string     `json:"error"` // échec de la dernière vérification
	Applying      bool       `json:"applying"`
	Blocker       string     `json:"blocker"` // "" si un clic suffit, sinon la raison

	// Service : lancement à l'ouverture de session, nil quand la réponse n'est
	// pas sûre (voir ServiceStatus).
	Service *ServiceStatus `json:"service,omitempty"`
}

// ServiceStatus décrit le lancement de Sillage à l'ouverture de session.
// Absent (nil) dès que la question ne se pose pas ou n'a pas de réponse sûre :
// installation autre que Homebrew, ou brew qui ne sait pas répondre. Le silence
// est préférable à « ce n'est pas configuré » adressé à quelqu'un qui l'a fait
// autrement (unité systemd écrite à la main, ligne dans un profil shell...).
type ServiceStatus struct {
	Registered bool   `json:"registered"` // lancé à l'ouverture de session
	IsThisOne  bool   `json:"isThisOne"`  // l'instance en cours EST le service
	Command    string `json:"command"`    // la commande qui l'installe
	// CustomFlags : l'instance en cours a reçu des arguments, que le service
	// n'aura pas (il lance le binaire nu). Le dire, sinon « lancer au
	// démarrage » changerait la configuration en silence.
	CustomFlags bool `json:"customFlags"`
}

// UpdateApplyResponse est la réponse de POST /api/update/apply.
type UpdateApplyResponse struct {
	Output     string `json:"output"`
	Version    string `json:"version"`
	Restarting bool   `json:"restarting"` // faux : mise à jour posée, redémarrage à faire à la main
	Note       string `json:"note"`
}

// State est la réponse de GET /api/state.
type State struct {
	Projects  []ProjectOut    `json:"projects"`
	Cards     []Card          `json:"cards"`
	Tasks     []Task          `json:"tasks"`
	Agents    []AgentOut      `json:"agents"`
	Workspace WorkspaceStatus `json:"workspace"`
	Settings  Settings        `json:"settings"`
	Previews  []PreviewRun    `json:"previews"`
	Update    UpdateStatus    `json:"update"`
	Signals   []Signal        `json:"signals"`
	Watch     WatchStatus     `json:"watch"`
	Lan       LanStatus       `json:"lan"`
	// Autoconfigs : les autoconfigurations de projet en cours ou à relire.
	Autoconfigs []AutoconfigRun `json:"autoconfigs"`
	// ReadPlan dit si cribelo répond sur cette machine. Calculé à chaque
	// requête et jamais persisté, comme AgentOut.Warning : sans lui, le budget
	// de lecture serait un réglage qui ne fait rien sans dire pourquoi.
	ReadPlan bool `json:"readPlan"`
	// Pulse : l'état du portefeuille de chaque espace, écrit une fois par jour
	// (voir pulse.go). Lu dans <dataDir>/pulse.json, jamais dans state.json ;
	// un texte périmé n'est pas rendu.
	Pulse  []SpacePulse `json:"pulse"`
	Tokens struct {
		Global Tokens `json:"global"`
	} `json:"tokens"`
}

// TokensEvent est le contenu de l'événement SSE "tokens".
type TokensEvent struct {
	Global   Tokens            `json:"global"`
	Projects map[string]Tokens `json:"projects"`
	Tasks    map[string]Tokens `json:"tasks"`
}

// TaskDeletedEvent est le contenu de l'événement SSE "taskDeleted".
type TaskDeletedEvent struct {
	TaskID    string `json:"taskId"`
	CardID    string `json:"cardId"`
	ProjectID string `json:"projectId"`
}

// CardDeletedEvent est le contenu de l'événement SSE "cardDeleted".
type CardDeletedEvent struct {
	CardID    string `json:"cardId"`
	ProjectID string `json:"projectId"`
}

// ProjectDeletedEvent est le contenu de l'événement SSE "projectDeleted".
type ProjectDeletedEvent struct {
	ProjectID string `json:"projectId"`
}

// DiffLine est une ligne d'un hunk de diff unifié.
type DiffLine struct {
	Type string `json:"type"` // ctx|add|del
	Text string `json:"text"`
}

// Hunk est un bloc de diff unifié (@@ ... @@).
type Hunk struct {
	Header string     `json:"header"`
	Lines  []DiffLine `json:"lines"`
}

// DiffFile est le diff d'un fichier.
type DiffFile struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Hunks     []Hunk `json:"hunks"`
}

// DiffResponse est la réponse de GET /api/tasks/{id}/diff.
type DiffResponse struct {
	Branch string     `json:"branch"`
	Base   string     `json:"base"`
	Files  []DiffFile `json:"files"`
	// Tool est l'outil de diff configuré par git (`diff.tool`), vide s'il n'y
	// en a pas : le bouton d'ouverture le nomme, ou explique comment en régler un.
	Tool string `json:"tool"`
}

// CommitInfo est une ligne de `git log`.
type CommitInfo struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
	Author  string `json:"author"`
	RelTime string `json:"relTime"`
}

// CommitsResponse est la réponse de GET /api/tasks/{id}/commits : les commits
// de la tâche, du plus récent au plus ancien, et le nombre de fichiers encore
// hors commit, que Sillage commitera sous fallbackCommitMessage à
// l'acceptation.
type CommitsResponse struct {
	Commits     []CommitInfo `json:"commits"`
	Uncommitted int          `json:"uncommitted"`
}

// Item est un livrable (code, doc ou image) affiché dans le détail de tâche.
type Item struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Meta  string `json:"meta"`
	Path  string `json:"path,omitempty"`
}

// DeliverablesResponse est la réponse de GET /api/tasks/{id}/deliverables.
type DeliverablesResponse struct {
	Code   []Item `json:"code"`
	Docs   []Item `json:"docs"`
	Images []Item `json:"images"`
}

// AcceptResponse est la réponse de POST /api/tasks/{id}/accept : la tâche mise
// à jour et la branche de chantier dans laquelle son travail a été fusionné.
type AcceptResponse struct {
	Task              Task   `json:"task"`
	WorkstreamBranch  string `json:"workstreamBranch"`
	Output            string `json:"output"`
	ConflictFilePaths string `json:"conflictFilePaths,omitempty"`
}

// CatchUpRepoResult est le résultat, sur un dépôt, d'un rattrapage de la
// branche de destination dans la branche du chantier (voir handleCardCatchUp).
type CatchUpRepoResult struct {
	RepoName string `json:"repoName"`
	Target   string `json:"target"`

	Merged   bool `json:"merged"`   // la destination a été fusionnée dans le chantier
	UpToDate bool `json:"upToDate"` // rien à rattraper, la destination y était déjà

	// ConflictFilePaths liste les fichiers en conflit, séparés par des espaces.
	// La fusion est alors annulée : le worktree du chantier revient intact.
	ConflictFilePaths string `json:"conflictFilePaths,omitempty"`
	Output            string `json:"output"`
	Error             string `json:"error"`
}

// CatchUpResponse est la réponse de POST /api/cards/{id}/catch-up. Un dépôt en
// échec n'annule pas les autres : chaque ligne porte son propre résultat.
type CatchUpResponse struct {
	Card  Card                `json:"card"`
	Repos []CatchUpRepoResult `json:"repos"`
}

// PlanStep est une étape proposée par POST /api/cards/{id}/plan : le titre et
// le prompt d'une future tâche, tels quels. Rien n'est créé côté serveur, c'est
// l'humain qui déclenche les créations depuis la proposition.
type PlanStep struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
}

// PlanResponse est la réponse de POST /api/cards/{id}/plan. RepoName et AgentID
// sont renvoyés parce que le serveur peut les avoir résolus lui-même (dépôt par
// défaut du projet) : l'UI crée ensuite les tâches sur le même dépôt.
type PlanResponse struct {
	CardID   string     `json:"cardId"`
	AgentID  string     `json:"agentId"`
	RepoName string     `json:"repoName"`
	Steps    []PlanStep `json:"steps"`
}

// DeliveryRepoPreview décrit ce que la livraison ferait sur un dépôt donné.
// Commits/Files (contenu de la livraison, base..branche) et Pending (ce qui
// reste réellement à livrer) sont calculés à la volée par git.
type DeliveryRepoPreview struct {
	RepoName string `json:"repoName"`
	Branch   string `json:"branch"`
	Base     string `json:"base"`
	Commits  int    `json:"commits"`
	Files    int    `json:"files"`

	// Pending est le nombre de commits pas encore livrés : non poussés en mode
	// "pr" (origin/<branche>..<branche>), pas encore fusionnés dans la branche
	// de destination en mode "merge". Zéro partout signifie « rien à livrer ».
	Pending int `json:"pending"`

	// Behind est le nombre de commits que la base a et que la branche du
	// chantier n'a pas (branche..base) : le chantier est en retard sur la
	// release et devra être rebasé avant d'être livré proprement.
	Behind int `json:"behind"`

	// MergedIntoTarget dit que la branche du chantier est entièrement contenue
	// dans la branche de destination : tout est arrivé à destination, il n'y a
	// plus rien à livrer, que ce soit par Sillage ou à la main. L'UI remplace
	// alors le bouton par « Déjà sur <destination> ».
	MergedIntoTarget bool `json:"mergedIntoTarget"`

	// FastForwardable dit qu'une fusion fast-forward de la branche du chantier
	// dans la destination est possible (la destination est un ancêtre de la
	// branche). Faux avec Behind > 0 : les deux modes de fusion refuseraient,
	// l'UI désactive donc le bouton plutôt que d'annoncer un échec certain.
	FastForwardable bool `json:"fastForwardable"`

	PrURL     string     `json:"prUrl"`
	PrState   string     `json:"prState,omitempty"`
	ShippedAt *time.Time `json:"shippedAt"`

	// PrTitle et PrBody : titre et description par défaut de la pull request
	// que la livraison ouvrira (mode "pr", aucune PR encore ouverte, quelque
	// chose à livrer), vides sinon. La modale les préremplit avant qu'un agent
	// n'en propose une rédaction (POST /api/cards/{id}/pr-draft).
	PrTitle string `json:"prTitle,omitempty"`
	PrBody  string `json:"prBody,omitempty"`
}

// DeliveryPreview est la réponse de GET /api/cards/{id}/delivery : tout ce
// qu'il faut pour annoncer la livraison AVANT de la déclencher (sous-texte du
// bouton et panneau de récapitulatif). Lecture seule, ne pousse jamais rien.
type DeliveryPreview struct {
	Mode     string                `json:"mode"`
	Target   string                `json:"target"`
	Provider string                `json:"provider"` // github|gitlab|"" (déduit du remote origin)
	Ready    bool                  `json:"ready"`
	Blocker  string                `json:"blocker"`
	Warnings []string              `json:"warnings"`
	Counts   DeliveryCounts        `json:"counts"`
	Repos    []DeliveryRepoPreview `json:"repos"`

	// Behind indique, par identifiant de tâche encore vivante (running ou
	// review), le nombre de commits que la branche du chantier a et que la
	// branche de la tâche n'a pas : le retard qui produira un conflit à
	// l'acceptation. Une tâche à jour n'apparaît pas dans la table.
	Behind map[string]int `json:"behind"`
}

// DeliveryCounts compte les tâches du chantier par état, pour la ligne d'état
// affichée au-dessus du bouton de livraison.
type DeliveryCounts struct {
	Accepted int `json:"accepted"`
	Refused  int `json:"refused"`
	Pending  int `json:"pending"`
}

// ShipRepoResult est le résultat de la livraison d'un dépôt. Un dépôt en échec
// n'annule pas les autres : chaque ligne porte sa propre erreur.
type ShipRepoResult struct {
	RepoName string `json:"repoName"`
	Branch   string `json:"branch"`
	Base     string `json:"base"`
	Pushed   bool   `json:"pushed"`
	Merged   bool   `json:"merged"`
	Skipped  bool   `json:"skipped"` // rien à livrer (aucun commit sur la branche)
	PrURL    string `json:"prUrl"`
	// CompareURL : la page de création pré-remplie, quand la pull request n'a
	// pas pu être ouverte (Error dit pourquoi). Ce n'est pas une PR.
	CompareURL string `json:"compareUrl,omitempty"`
	Output     string `json:"output"`
	Error      string `json:"error"`
}

// ShipResponse est la réponse de POST /api/cards/{id}/ship.
type ShipResponse struct {
	Card  Card             `json:"card"`
	Mode  string           `json:"mode"`
	Repos []ShipRepoResult `json:"repos"`
}
