# Spec : la veille (ce que la Vigie regarde en dehors d'une forge)

Spec de fournée. `docs/SPEC-API.md` §« Vigie » est le contrat courant et fait foi sur les détails.
Ce document porte le « pourquoi », le modèle commun aux nouvelles sources et la trace des pistes
écartées (§9). Les lots 1 (§3.1, la veille d'écosystème), 2 (§3.5, la conformité), 3 (§3.2, les
erreurs de production), 4 (§3.3, la mémoire des décisions), 5 (§3.4, les mesures locales), 6
(§3.6, l'état du portefeuille), 7 (§3.7, les documents) et 8 (§3.2, les trois moniteurs de
production) sont implémentés, chacun avec les écarts notés dans sa section.

## 1. Le problème

La Vigie sait lire une forge. Elle sait aussi qu'un dépôt vieillit (`upkeep.go`). Elle ne sait rien
du reste de ce qui occupe la tête d'un mainteneur : ce qui casse en production, ce que l'écosystème
a publié cette semaine, ce que la dette a gagné depuis trois mois, ce qui expose à une obligation
légale, et ce qui a déjà été décidé puis oublié.

Ce qui rend la Vigie supportable n'est pas qu'elle collecte, c'est que chaque signal arrive avec un
jugement et un bouton (`signalPrimaryAction`). Une source qui ne sait pas finir sur une décision
devient un lecteur de flux, et un lecteur de flux ajoute de la charge mentale au lieu d'en enlever.
C'est le critère d'admission de toute source nouvelle, et la raison pour laquelle cette fournée
refuse les tableaux de bord : un chiffre affiché en permanence n'est pas un signal, son
franchissement en est un.

Six sources retenues, dans l'ordre du rapport décision/bruit.

## 2. Le modèle

### La relève appartient à Sillage, l'analyse à l'agent

Une relève a besoin d'une périodicité, d'une déduplication, d'un budget borné et d'un état
persisté : la Vigie en a déjà le vocabulaire (`watchInterval`, `watchMaxAnalysesPerRun`,
`SeenCommentAt`, `Watch.UpkeepAt`). C'est donc Sillage qui appelle la source, comme il appelle
déjà `gh` et endoflife.date, et l'agent n'intervient qu'après, sur un texte qu'on lui donne.

Cette frontière n'est pas qu'une affaire de coût. Un agent qui va chercher lui-même sa matière
décide combien de fois il le fait, et fait entrer du texte inconnu dans son propre contexte sans
que personne ait borné ce texte. Quand la relève appartient à Sillage, le contenu externe est une
donnée tronquée comme l'est un diff (`signalDiffMax`), pas une capacité.

### Un genre de signal par nature de constat

`Signal.Kind` vaut aujourd'hui `pr`, `issue` ou `upkeep`. Quatre genres s'y ajoutent, chacun avec
sa décision par défaut dans `signalPrimaryAction` :

| Genre | Source | Décision par défaut |
| --- | --- | --- |
| `ecosystem` | une publication amont ou concurrente | en faire un chantier, ou classer |
| `incident` | une erreur groupée en production | confier à un agent |
| `metric` | un seuil franchi par une mesure locale | confier à un agent |
| `document` | un document changé d'un dossier suivi | en faire un chantier, ou classer |

La conformité, qui figurait ici au premier jet, n'est pas devenue un genre de signal : voir §3.5.

Rien d'autre ne change dans le cycle de vie : `queued` → `analyzing` → `ready`, puis `handled` ou
`dismissed`, avec la même persistance (`signals_store.go`) et la même déduplication par identité
stable.

### Deux objets qui ne sont pas des signaux

L'état du portefeuille (§3.6) et la mémoire des décisions (§3.3) n'ont pas de décision attachée :
ce sont des textes que l'humain lit ou corrige. En faire des signaux produirait un signal permanent
que personne ne peut clore. Ils vivent donc ailleurs, et §3 dit où.

### Les secrets ne vivent pas dans l'état

`state.json` et `config.json` sont versionnés par l'espace de travail et poussés par `SyncPush`
(`workspaceTrackedFiles`). Aucun jeton d'API ne peut donc y entrer. Les connecteurs qui
s'authentifient lisent donc une **variable d'environnement** du serveur, et l'UI n'affiche jamais
que la présence du secret, jamais sa valeur.

Le premier jet de cette spec proposait un `<dataDir>/secrets.json` « ajouté à
`workspaceGitignore` ». C'est faux : `workspaceGitignore` est une liste noire des dossiers de
travail (`worktrees/`, `attachments/`, `package-cache/`, `agent-homes/`, `*.tmp`), et un fichier
non listé n'y est pas ignoré. Un secret posé dans le dossier de données serait donc à un `git add`
d'un dépôt distant. L'environnement, lui, ne se commite pas par accident.

## 3. Les six sources

### 3.1 L'écosystème (`ecosystem`)

Un type `Source` par projet, sous `Project.Watch.Sources` :

| Champ | Rôle |
| --- | --- |
| `kind` | `release` (JSON de l'API GitHub), `feed` (Atom/RSS), `page` (HTML réduit à son texte) |
| `url`, `label` | la source et son nom dans l'UI |
| `lastHash`, `lastSeenAt`, `lastError` | l'état de la relève |

Sillage fait l'appel, compare l'empreinte du contenu réduit, et ne déclenche une analyse qu'au
changement : la discipline de `lastOtherComment` appliquée au web, ne relancer que sur du neuf. Le
constat ne dit pas « ils ont publié X », il dit ce que X change pour ce projet-ci, en nommant le
chantier ou le fichier concerné. Sans cette contrainte dans le prompt, la source produit un flux
d'anxiété hebdomadaire.

Deux écarts assumés au premier jet de cette spec, décidés à l'implémentation (lot 1) :

- **Pas de champ `interval` par source.** Un intervalle par source est un réglage de plus pour une
  question que personne ne se pose : une release ne sort pas toutes les heures. Un jour pour
  toutes (`sourceInterval`), et les plafonds font le reste.
- **La première relève n'analyse rien.** Elle enregistre l'empreinte et s'arrête, sinon la
  première lecture d'un flux remonte dix ans d'archives comme autant de nouveautés.

La réduction du contenu est ce qui rend l'empreinte stable : une page entière change à chaque
visite (jetons, compteurs, dates), ses titres non. C'est aussi ce qui borne le prompt.

Les sources des dépendances se découvrent depuis les manifestes, que `detectPermissionProfiles`
sait déjà lire. Le classement par nombre d'appels dans le code, pas par ordre du manifeste : vingt
dépendances suivies, pas deux cents. Cette découverte reste à faire : le lot 1 demande de coller
l'URL.

### 3.2 La production (`incident`)

Un moniteur par source de signaux, en lecture seule, et plusieurs par projet : une erreur Sentry,
une alarme CloudWatch et une panne UptimeRobot ne disent pas la même chose, et un même projet a
besoin des trois. D'où une liste (`Watch.Monitors`) plutôt qu'un réglage unique. La relève garde ce
qui est encore ouvert au-dessus d'un seuil, et l'analyste lit la trace dans le dépôt local, fait le
`git blame` du commit en cause, et rend une tâche déjà rédigée : le fichier, l'hypothèse, et si
c'est une régression, le chantier d'où elle vient.

Le pipeline est commun aux trois genres : relève, normalisation en `prodItem`, déduplication par
référence stable, analyse bornée, signal `incident`. Ajouter un quatrième fournisseur, c'est écrire
un relèveur et l'inscrire dans `watch.incidents`, rien d'autre.

L'identité du signal est la référence chez le fournisseur (groupe Sentry, ARN d'alarme,
identifiant de moniteur), pas le message : une erreur qui remonte deux fois ne fait pas deux
signaux. Ce qui sort de la liste relevée sort de la Vigie comme une PR mergée le fait déjà
(`closeGoneSignals`).

Les écarts assumés au premier jet, décidés à l'implémentation (lots 3 et 8) :

- **L'endpoint d'organisation, pas celui de projet.** `GET /api/0/projects/{org}/{projet}/issues/`
  est déprécié ; Sentry renvoie vers `GET /api/0/organizations/{org}/issues/`. Le filtre par projet
  se fait donc côté Sillage, sur le `slug` rendu avec chaque erreur, et `Monitor.Scope` reste
  facultatif : sans lui, toute l'organisation remonte.
- **Les jetons viennent de l'environnement** (`SILLAGE_SENTRY_TOKEN`, `SILLAGE_UPTIMEROBOT_KEY`),
  pas d'un fichier (voir §2). L'UI dit seulement si la relève peut partir
  (`ProjectOut.MonitorReady`, par genre).
- **CloudWatch passe par la commande `aws`, pas par un SDK.** Signer en SigV4 et résoudre des
  identifiants (SSO, profil, rôle assumé, métadonnées d'instance) demanderait le SDK AWS, soit une
  dépendance Go de plus pour un produit qui n'en a qu'une (invariant 4). La commande `aws` est déjà
  installée et déjà configurée sur la machine d'un développeur, exactement comme `gh`. Un seul
  verbe est appelé, `describe-alarms`, avec une liste d'arguments écrite en dur et sans shell :
  l'appel est en lecture par construction, pas par confiance.
- **Un profil nommé ne suffit pas partout, d'où l'enveloppe.** Les accès AWS sérieux sont isolés :
  aws-vault, un rôle assumé, une session SSO, un conteneur, un bastion. Aucun ne se décrit par un
  `--profile`. Le moniteur CloudWatch porte donc trois commandes facultatives : `PreCmd` avant
  (dans le même shell, pour que ce qu'elle exporte vaille pour l'appel), `AwsCmd` à la place du mot
  `aws` (`aws-vault exec prod -- aws`, `docker exec awsbox aws`), `PostCmd` après, même en cas
  d'échec. C'est l'utilisateur qui les écrit, donc la garantie de lecture seule change de nature
  dès qu'une est réglée : elle ne tient plus à la forme de la commande mais à son auteur, comme
  pour `Project.CheckCmd`, que Sillage lance déjà sans l'examiner. Le choix inverse (ne rien offrir
  et imposer un profil) aurait simplement rendu le connecteur inutilisable là où il sert le plus.
- **UptimeRobot en v2, pas en v3.** Le schéma OpenAPI de la v3 déclare `status: {}`, sans type ni
  énumération : rien n'y dit comment « en panne » est encodé. La v2 documente `2` up, `8` seems
  down, `9` down. Même règle que pour les mesures locales : une lecture fausse vaut moins que pas
  de lecture. La clé part dans le corps du POST, jamais dans l'URL, où les journaux de proxy la
  garderaient.
- **La sortie de liste suffit à fermer, dans la limite d'un genre.** Une PR disparue demande une
  confirmation d'état (`gh pr view`), parce qu'elle peut sortir d'une page. Ici la liste est déjà
  filtrée sur « encore ouvert » : en sortir **est** le changement d'état. Mais une relève Sentry ne
  dit rien des alarmes CloudWatch, donc la fermeture ne touche que les signaux du genre relevé, et
  s'éteint complètement quand un projet a deux moniteurs du même genre : la liste de l'un ne dit
  rien de ce que l'autre suit.

### 3.3 La mémoire des décisions écartées

Un markdown par projet, `<dataDir>/decisions/<projectId>.md`, versionné par l'espace de travail.
Deux raisons de ne pas en faire un champ de `state.json` : il doit se relire et se corriger à la
main, et un fichier se cite dans un prompt comme le fait `Project.ContextPrompt`.

Le fichier est joint au contexte des agents du projet, ce qui arrête la boucle la plus coûteuse du
travail avec des agents, réexpliquer chaque semaine pourquoi on ne fait pas comme ça ici.

Un écart assumé à l'implémentation (lot 4) : **pas d'agrégateur**. Le premier jet confiait la
rédaction de la ligne à un agent, l'humain la gardant ou la jetant, sur le modèle de la
configuration automatique. Mais la ligne existe déjà : l'humain l'a écrite au moment du refus,
c'est-à-dire au moment où il était le plus précis (c'est tout le raisonnement de `ProjectLessons`).
La faire reformuler ajoute un appel, un délai et une déformation à une phrase qui n'en a pas
besoin. Le journal s'écrit donc seul, en tête de fichier, et se corrige dans les réglages du projet
ou dans un éditeur de texte.

### 3.4 Les mesures locales (`metric`)

Pas un connecteur : `check.go` étendu. `Check.Kind` distingue déjà la commande du projet du plan de
lecture de cribelo ; une mesure est un troisième genre, sauf qu'un `Check` est attaché à une tâche
alors qu'une tendance veut un point par livraison de chantier et par dépôt.

Les points vivent donc dans `<dataDir>/metrics/<projectId>.json`, hors de `state.json`, qui est
relu et réécrit en entier à chaque sauvegarde. Un point par livraison : les mesures du dépôt
(AST Metrics, PhpMetrics), le volume de lecture (cribelo) et le churn (`git log`). Le signal naît
au franchissement d'un seuil ou quand le croisement couplage × churn désigne un fichier, jamais à
chaque mesure.

Réserve : la stabilité du format de sortie machine d'AST Metrics n'est pas vérifiée. Tant qu'elle
ne l'est pas, le connecteur de mesure lit un JSON décrit par un petit adaptateur par outil, comme
`runner.go` a un adaptateur par CLI.

Écart assumé à l'implémentation (lot 5) : **le relevé n'appelle aucun outil externe**. La réserve
ci-dessus n'a pas été levée (le schéma du `--report-json` d'AST Metrics n'est pas documenté
publiquement, et aucun des trois outils n'était installé pour le vérifier sur une sortie réelle),
donc le point se calcule avec ce dont le format est stable et documenté : `git log --numstat` pour
le churn et les auteurs, la lecture du fichier pour sa taille. Un parser écrit à l'aveugle casse au
premier changement de rendu, et une mesure fausse vaut moins que pas de mesure, ce qui est déjà le
raisonnement de `readPlanCheck` face à cribelo. Le point d'extension est prêt : un genre de mesure
de plus s'ajoute au `MetricPoint` sans toucher au reste.

Deuxième écart : **le relevé est à la livraison, l'analyse dans la relève de la Vigie**. Un relevé
coûte deux commandes git, une analyse coûte un agent. Les séparer garde la livraison rapide et met
l'agent là où les analyses sont déjà sérialisées et plafonnées. L'analyste a aussi le droit de
répondre « rien à faire » (`decision: "ok"`), auquel cas aucun constat ne naît : un fichier long et
très modifié peut être exactement à sa place.

### 3.5 La conformité (`compliance`)

Un profil d'analyse, pas une source : trois familles de règles jouées en lecture seule par
l'analyste, sur le diff plutôt que sur le dépôt entier une fois par semaine. Un formulaire sans
label se corrige au moment où il est écrit, pas trois mois après.

Écart assumé à l'implémentation (lot 2) : **ce n'est pas un genre de signal, c'est une porte de
tâche** (`Check.Kind == "compliance"`, `compliance.go`), jouée dans le même passage que la
vérification du projet, par un agent autre que celui de la tâche. Trois raisons. La mécanique
existe déjà en entier (empreinte du travail, affichage, péremption, blocage de l'acceptation
automatique), un constat arrive encore plus tôt qu'à la livraison, et la décision à ce moment-là
n'est pas « que fait-on de ce constat » mais « est-ce que j'accepte ce travail », ce qu'un signal
ne sait pas poser. Un manquement ne déclenche jamais de reprise automatique : ce n'est pas à un
modèle de trancher seul qu'une règle d'accessibilité est satisfaite.

Les trois familles : accessibilité (obligation légale sur un service éducatif), licences (une
dépendance nouvelle change le profil du produit, et les manifestes le disent), données
personnelles (une donnée d'élève qui part dans un log). Chacune se règle par projet, parce qu'un
outil en ligne de commande n'a pas d'obligation d'accessibilité.

### 3.6 L'état du portefeuille

Un texte court par espace, écrit une fois par jour, lu à l'accueil au-dessus de la file.
`buildInboxHelloHTML` en fait déjà la moitié, sauf que sa phrase est calculée à partir de
compteurs. Ici elle est écrite après lecture du réel, y compris de ce qui ne bouge pas, qui est
souvent l'information : trois phrases, ce qui a bougé, ce qui dérive, la décision du jour.

Le texte remplace la phrase calculée quand il existe et n'a pas plus d'un jour. Il ne s'empile pas :
un seul texte vivant par espace, le précédent est écrasé.

Écart assumé à l'implémentation (lot 6) : **l'agent ne lit rien**. Il reçoit un relevé que Sillage
construit depuis son propre état (chantiers livrables, tâches en revue, tâches immobiles depuis
quatre jours ou plus, agents au travail, constats prioritaires) et n'a qu'à écrire les trois
phrases. Lui laisser explorer les dépôts pour « lire le réel » coûterait un agent long chaque jour
et par espace, pour une information que Sillage a déjà. L'âge de ce qui ne bouge pas, lui, est
calculé et passé explicitement : c'est exactement ce qu'aucun compteur de l'accueil ne sait dire.

### 3.7 Les documents (`document`)

Lot 7. La veille regardait le code, la forge, l'écosystème et la production, pas ce qui **décide**
du travail : une spec de client, un compte rendu d'atelier, une note d'architecture, un export de
base de connaissances. C'est pourtant là qu'un changement coûte le plus cher quand il passe
inaperçu, parce qu'il ne casse aucun test.

Un type `DocFolder` par dossier suivi, sous `Project.Watch.Folders`, et un genre de signal
`document` dont la décision par défaut est la même qu'`ecosystem` : en faire un chantier, ou
classer.

**Pourquoi un dossier local et aucune API de fournisseur.** Google Drive, Dropbox, OneDrive, iCloud
et Nextcloud montent tous un dossier sur la machine. Un seul adaptateur les couvre donc tous les
cinq, sans OAuth (dans un binaire local, un flux de consentement veut dire un serveur de
redirection, un client secret à stocker et un jeton à rafraîchir), sans dépendance Go externe
(invariant 4), et sans qu'aucun document ne sorte de la machine : le fichier est lu sur le disque,
pas téléchargé. Le client de synchronisation du fournisseur fait le transport, et c'est son métier.
Sillage n'écrit jamais dans un dossier suivi.

La relève suit exactement le modèle du §3.1 : Sillage parcourt, compare une empreinte **par
fichier**, et ne fait lire par un agent que ce qui a changé. La première relève enregistre sans
analyser. Un document est écrit par n'importe qui, donc il entre tronqué et encadré `<untrusted>`,
et l'analyste tourne en `runReadOnly`.

Ce que l'analyste doit rendre est plus étroit qu'ailleurs : non pas un résumé du document, mais ce
que le document **exige du code** et que le code ne fait pas déjà. Un document qui décrit l'existant
ne vaut aucun constat.

Écarts assumés à l'implémentation : seul du texte est lu (`md`, `markdown`, `txt`, `adoc`, `rst`,
`csv` par défaut, réglables par dossier). Lire un `.docx`, un `.pdf` ou un Google Doc natif
demanderait soit une dépendance, soit un binaire externe, soit l'API écartée ci-dessus. Les bornes
du parcours (trois niveaux, 500 fichiers, 512 Kio par fichier, dossiers cachés et `node_modules`
écartés, liens symboliques non suivis) existent pour qu'un dossier mal choisi coûte une relève
inutile et pas un parcours de disque : un lien vers `/` suivi sans garde-fou ferait lire la machine
entière.

Deuxième écart, hors dossiers : une source HTTP du §3.1 peut désormais nommer une variable
d'environnement (`Source.TokenEnv`) dont la valeur part en `Authorization: Bearer`. C'est ce qui
ouvre Notion, Linear, une API interne ou un flux privé sans connecteur dédié. Le nom **doit**
commencer par `SILLAGE_`, à la saisie comme à la relève : sans cette règle, régler une source sur
une URL quelconque suffirait à faire sortir `AWS_SECRET_ACCESS_KEY` de la machine. La valeur n'est
jamais persistée, même règle qu'au §2.

## 4. MCP : ce qu'on en fait, ce qu'on n'en fait pas

Un serveur MCP est un bon format pour donner un outil à un agent pendant une analyse. C'est un
mauvais format pour une relève, puisque c'est le modèle qui décide d'appeler et combien de fois :
le plafond de coût et la reproductibilité partent avec lui. Les six sources ci-dessus n'en
demandent donc aucun.

Le cas Sentry l'illustre. Le serveur officiel est soit distant avec OAuth, ce dont Sillage n'a pas
le client, soit local par `npx @sentry/mcp-server@latest`, ce qui fait télécharger du code Node à
chaque exécution dans un produit qui tient à sa dépendance unique. Son catalogue annoncé dépasse
seize outils, triage compris, donc des écritures. Un `GET` sur l'API REST avec un jeton fait le
travail de la relève, et ne peut rien écrire.

### Le préalable, si un connecteur MCP arrive un jour

Deux trous à fermer avant, lus dans le code :

- `allowedToolRule` (`store.go`) accepte la forme `mcp__serveur__outil` dans `Project.AllowedTools`,
  et `claudeDeniedTools` (`runner.go`) ne contient aucune entrée `mcp__`. Le refus figé attrape
  `git push`, `gh` et `glab`, pas `mcp__github__merge_pull_request`. Un connecteur GitHub branché
  plus une ligne dans les réglages d'un projet, et l'invariant 3 de `CONTRIBUTING.md` tombe sans
  qu'aucun garde-fou s'allume.
- Aucun isolement MCP n'est demandé à claude (`--strict-mcp-config`, `--mcp-config`) ni à codex. Le
  périmètre MCP d'une tâche est donc celui de la configuration du poste, que Sillage ne lit ni ne
  montre. Côté ACP c'est déjà fermé (`session/new` avec `mcpServers: []`, `--disable-builtin-mcps`
  pour copilot), et le profil temporaire de kiro n'hérite d'aucun MCP.

La règle à tenir le jour venu : liste blanche d'outils par connecteur, refus par défaut, périmètre
déclaré par Sillage et pas par le poste, et aucun outil d'écriture d'une forge, quel que soit le
serveur qui le propose.

## 5. Ce que l'humain voit

Rien de neuf dans la Vigie : les signaux des nouveaux genres se rangent dans les groupes par projet
existants (`buildSignalGroupsHTML`), avec leur icône et leur phrase.

Le réglage, lui, a quitté la Vigie au lot 7 : les sources, les dossiers de documents et les
moniteurs de production vivent dans l'onglet « Connecteurs » des réglages du projet, une ligne par
connecteur avec sa dernière relève et son erreur éventuelle. Trois formulaires sous la ligne d'un projet, dans un
écran dont le métier est de décider, c'était un écran de réglage déguisé ; l'onglet de la Vigie
garde ce qu'elle décide (surveiller ou non, l'analyste, l'entretien, le journal) et un lien par
projet surveillé.

Un `incident` et un `metric` passent devant une PR dans la file : une erreur en production est le
seul genre qui justifie d'interrompre.

L'état du portefeuille est une phrase, pas un panneau. La mémoire des décisions est un lien sous le
titre du projet, et ne s'affiche qu'une fois qu'elle contient quelque chose.

## 6. Budget et sûreté

- Un plafond par genre et par relève, sur le modèle de `watchMaxNewPerList`, plus un plafond global
  d'analyses par projet et par jour, visible dans les réglages. Six sources de plus, c'est six fois
  plus d'analyses si personne ne borne.
- Le contenu externe entre dans un prompt comme une donnée tronquée, jamais comme une instruction,
  et l'analyste de veille tourne en lecture seule (`runReadOnly`). Un agent capable d'écrire dans
  un worktree ne lit jamais une page web.
- Aucune écriture sortante : la veille ne commente pas une issue, ne résout pas une erreur chez le
  fournisseur, ne met pas à jour un ticket. Elle lit, elle juge, elle propose un chantier.

## 7. Impacts sur les specs courantes

- `docs/SPEC-API.md` §« Vigie » : les quatre genres de `Signal.Kind`, le type `Source` sous
  `Project.Watch`, les routes de réglage des sources, le texte de portefeuille.
- `docs/SPEC-BACKEND.md` : les connecteurs, le lieu des secrets, les fichiers hors `state.json`.
- `CLAUDE.md` : la liste des appels réseau de l'invariant 3 s'allonge, et c'est le seul endroit où
  elle est tenue à jour.
- `stateFormatVersion` : incrémenté dès le premier champ persisté ajouté à `Project.Watch`.
- Frontend : une clé i18n `vigie.kind.<genre>` en fr et en en, plus une icône dans
  `signalKindIconHTML`, pour chaque genre.

## 8. Découpage

1. Le type `Source` et le genre `ecosystem` : la relève générique, l'empreinte, les plafonds, les
   réglages. C'est le lot qui crée le modèle dont les autres héritent.
2. `compliance` : aucune plomberie neuve, l'analyste existant sur le diff d'un chantier.
3. `incident` : le connecteur Sentry, le seuil, la fermeture automatique. Passé devant la mémoire
   des décisions : c'est la source dont le signal est le plus urgent, et la seule qui demande un
   secret, donc celle qui valide le modèle du §2 sur les jetons.
4. La mémoire des décisions : l'agrégateur, le fichier, l'injection dans le contexte.
5. `metric` : les séries, les adaptateurs par outil, les seuils.
6. L'état du portefeuille, qui se nourrit de tout ce qui précède et vient donc en dernier.
7. `document` : les dossiers de documents, le jeton des sources privées, et l'écran de réglage par
   projet qui rassemble les connecteurs. Vient après parce qu'il réutilise le modèle du lot 1 sans
   rien y changer, et parce que l'écran n'avait de sens qu'une fois les trois connecteurs écrits.
8. Les moniteurs de production au pluriel : `Watch.Monitors` à la place du réglage unique, plus
   CloudWatch et UptimeRobot. Vient en dernier parce qu'il demandait de savoir ce qu'un connecteur
   de production a vraiment en commun avec un autre, et ça ne se sait qu'en en ayant écrit un.

## 9. Pistes écartées, et pourquoi

**Un serveur MCP comme source de relève.** Le modèle décide des appels, donc du coût ; une relève
veut l'inverse. Gardé comme format possible pour outiller une analyse, jamais pour la collecte.

**Donner l'accès internet à l'analyste plutôt que pré-charger le contenu.** Le profil web existe
depuis peu, et il serait plus simple de laisser l'agent naviguer. Mais le budget devient
imprévisible, le même contenu est retéléchargé à chaque analyse, et surtout rien ne borne ce qui
entre dans le contexte. Sillage fetch, tronque, et passe.

**Un tableau de bord de métriques.** Trois chiffres affichés en permanence ne sont pas un signal :
on apprend à les sauter des yeux en une semaine. Seul le franchissement se montre, et il se montre
là où les décisions se prennent, dans la file.

**Une veille concurrentielle non bornée.** La plus séduisante des sources est aussi celle qui
produit le plus de bruit utile à personne. Un plafond strict, et l'obligation de finir sur une
décision, sinon elle est à éteindre.

**Publier les constats de veille sur la forge.** Même refus que pour les revues de la Vigie :
rien n'est jamais écrit sur une forge en dehors de la livraison.

**Le SDK AWS pour lire les alarmes CloudWatch.** Signer une requête en SigV4 se code en une
centaine de lignes, mais résoudre les identifiants ne se code pas : SSO, profil nommé, rôle
assumé, métadonnées d'instance, chaîne de repli, renouvellement. C'est précisément le travail que
la commande `aws` fait déjà sur la machine, avec la configuration que l'utilisateur a déjà écrite,
et que l'invariant 4 interdit de racheter au prix d'une dépendance. Même décision que pour `gh` :
l'outil installé est l'intégration.

**L'API UptimeRobot v3.** Elle est la version courante et son schéma OpenAPI est publié, mais ce
schéma déclare `status: {}`, sans type ni énumération. Rien n'y dit comment « en panne » est
encodé, donc rien ne permet d'écrire le filtre sans deviner. La v2 le documente (`2` up, `8` seems
down, `9` down) et répond toujours. Une lecture fausse vaut moins que pas de lecture : la v2 reste
en place jusqu'à ce que la v3 dise ce qu'elle renvoie.

**Les API Google Drive, Dropbox, OneDrive et Notion comme connecteurs de documents.** Quatre
intégrations OAuth à écrire, à stocker et à rafraîchir, dans un binaire sans serveur de
redirection, pour atteindre des fichiers que le client de synchronisation du fournisseur pose déjà
sur le disque. Le dossier local les couvre tous d'un seul adaptateur (§3.7). Une API ne redevient
intéressante que pour ce qu'un dossier ne donne pas : les commentaires d'un document, ou un espace
qui n'a aucun client de synchronisation. Ce jour-là, ce sera un connecteur de plus, pas un
remplacement.

**Convertir les documents bureautiques (`.docx`, `.pdf`) pour les lire.** Soit une dépendance Go,
soit un binaire externe appelé sur un fichier venu d'un tiers. Les deux coûtent plus que ce que ça
rapporte tant que les documents qui décident du travail sont, en pratique, du Markdown et du texte.
