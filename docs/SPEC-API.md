# Sillage : contrat d'API (v0.3.7)

Serveur Go sur `:8787`. Frontend statique servi sur `/`. Tout le JSON est en camelCase.

Chaque fichier statique est servi avec un `ETag` (empreinte de son contenu embarqué, calculée au démarrage) et `Cache-Control: no-cache` : le navigateur revalide à chaque chargement et reçoit `304 Not Modified` tant que le contenu n'a pas changé. Sans ces en-têtes, `embed.FS` ne fournissant aucune date de modification, la réponse n'aurait aucun validateur et le navigateur garderait indéfiniment son ancienne copie de `app.js` après un rebuild.

Auth par cookie de session (`sillage_session`, HttpOnly). Toute route `/api/*` (sauf `/api/login`) renvoie `401` sans session valide : le frontend affiche alors l'écran de connexion. Le mot de passe est optionnel : sans `SILLAGE_PASSWORD` défini au démarrage (ni hash existant dans `config.json`), aucun mot de passe n'est configuré et le serveur ne demande aucune authentification (toute route `/api/*` répond directement, jamais de `401`).

Mono-utilisateur : un seul mot de passe partagé (pas de comptes, pas de rôles). Tous les messages d'erreur API (`{"error": "..."}`) sont en anglais, courts (ex : `"confirmation required"`, `"task not found"`, `"invalid project path: not a git repository"`).

## Modèles

```jsonc
Tokens  { "input": 0, "output": 0, "costUsd": 0.0 }

Repo    { "name": "api", "path": "/abs/path", "previewCmd": "make serve PORT=$SILLAGE_PORT",
          "previewUrl": "http://127.0.0.1:$SILLAGE_PORT" }
          // name court et unique dans le projet.
          // previewCmd : commande de recette manuelle, lancée dans le worktree d'un chantier
          // ou d'une tâche (voir "Recette manuelle"). Vide = pas de recette pour ce dépôt.
          // previewUrl : optionnelle, http(s) ou file:/// (rapport statique servi par Sillage), mêmes variables que la commande.

Link    { "url": "https://github.com/org/repo", "title": "org/repo" }
          // title fourni par l'utilisateur, ou récupéré best-effort (voir plus bas), ou nom d'hôte.

Delivery { "mode": "pr|push|merge|merge-push", "target": "main", "stackedPrs": false }
          // Ce que « livrer » veut dire dans ce projet (voir "Livraison d'un chantier") :
          //   pr         pousse la branche du chantier, puis ouvre la pull/merge request
          //   push       pousse la branche du chantier, sans rien ouvrir
          //   merge      fusionne dans target, en local, sans jamais pousser
          //   merge-push fusionne dans target puis pousse target
          // target vide = branche par défaut du dépôt. stackedPrs : réservé, ignoré.
          // target n'est pas qu'une destination de livraison : c'est aussi la branche
          // d'où partent les branches de chantier (voir "Livraison d'un chantier").
          // C'est donc la branche de référence du projet, présentée comme telle dans
          // l'UI (« Branche de base », panneau Dépôts) et non sous la livraison.

Project { "id": "p1", "name": "sillage", "description": "...", "repos": [Repo, ...],
          "links": [Link, ...], "unread": 2,
          "tokens": Tokens, "checkCmd": "go test ./...", "contextPrompt": "...",
          "allowedTools": ["Bash(pytest:*)", "Bash(ruff:*)"],
          "permissionProfiles": ["ruby", "node"],
          "reuseDependencies": false, "sharedCache": false,
          "delivery": Delivery, "deliveryWarning": "...", "githubRepos": ["api"], "githubSlugs": {"api": "owner/repo"},
          "monitorReady": {"sentry": true, "cloudwatch": false},
          "hiddenFromSidebar": false, "space": "Boulot", "factory": Factory }
          // monitorReady : par genre de moniteur de production, si la relève peut partir sur
          // cette machine (jeton présent dans l'environnement du serveur pour sentry et
          // uptimerobot, commande aws dans le PATH pour cloudwatch). Jamais le jeton
          // lui-même ; calculé à chaque requête, jamais persisté (comme deliveryWarning).
          // description : une phrase, affichée sous le nom. checkCmd/contextPrompt/description peuvent être vides.
          // allowedTools : outils supplémentaires accordés aux agents de ce projet, en plus
          // du socle du binaire (voir "Outils autorisés aux agents"). Vide par défaut.
          // permissionProfiles : profils technologiques explicitement activés par l'humain
          // (git|gh|ruby|node|php|python|go|rust|docker|browser|web). Vide par défaut ; voir plus bas.
          // reuseDependencies : les `vendor`, `node_modules` et `bower_components` installés
          // (et ignorés par git) du dépôt d'origine sont copiés dans le worktree avant le
          // départ de l'agent, et avant une recette. Ils en sont effacés quand la tâche est
          // tranchée. sharedCache : les téléchargements des profils sont communs aux tâches
          // du projet au lieu d'être propres à chacune. Faux par défaut tous les deux.
          // links : au plus 12, http(s) uniquement (voir "Liens épinglés" ci-dessous).
          // deliveryWarning : calculé à chaque lecture (jamais persisté), vide si tout va
          // bien ; voir "Santé de la livraison" ci-dessous.
          // githubRepos : les dépôts dont le remote origin est sur github.com. Calculé à
          // chaque lecture (jamais persisté), du même coup que deliveryWarning : le remote
          // de chaque dépôt n'est lu qu'une fois. Voir "Import d'une issue GitHub".
          // hiddenFromSidebar : retire le projet de la barre latérale sans le supprimer ;
          // il reste listé (et modifiable) depuis la page "Tous les projets". Faux par défaut.
          // space : l'espace du projet, un libellé libre ("" : aucun). Espaces de bord
          // repliés, 40 caractères au plus, caractères de contrôle refusés (400). La liste
          // des espaces se déduit des projets. L'espace affiché n'est pas un état du
          // serveur : il vit dans l'URL de chaque fenêtre (voir « Espaces »).
          // factory : ce que Sillage fait sans qu'on le lui demande (voir « Fabrique »).

Factory { "repair": 0, "wip": 0, "readBudget": "", "autoAccept": false,
          "night": { "from": "", "to": "", "max": 0 } }
          // Tout éteint par défaut (voir « Fabrique » et docs/SPEC-FABRIQUE.md).
          //   repair      tours de correction automatique après une porte d'exécution rouge
          //               (0 à 3, hors bornes ramené dans les bornes)
          //   wip         tâches à relire tolérées avant de refuser d'en lancer (0 = aucune
          //               limite, 100 au plus)
          //   readBudget  budget de lecture du plan de relecture ("20m") ; doit être une
          //               durée Go, sinon 400. Vide : plan produit, porte éteinte.
          //   autoAccept  une tâche approuvée par son relecteur et toutes portes vertes
          //               entre dans la branche du chantier sans geste humain
          //   night       fenêtre de la fournée, heures locales "HH:MM" (sinon 400) ;
          //               from vide = éteinte, from > to traverse minuit, max 0 = 3,
          //               20 au plus

CardBranch { "repoName": "api", "branch": "sillage/ws-101-refonte-auth", "base": "main",
             "worktreeDir": "...", "prUrl": "", "prState": "", "adopted": false, "shippedAt": null }
          // Branche de feature du chantier sur un dépôt (une par dépôt touché).
          // shippedAt : livré ET rien de nouveau depuis ; remis à null dès qu'une tâche
          // est ajoutée au chantier ou qu'une acceptation ajoute des commits.
          // prUrl : toujours une pull request réelle (/pull/<n>, /-/merge_requests/<n>),
          // jamais une page de création ; conservée après la remise à zéro de shippedAt.
          // prState : open|merged|closed, vide si inconnu (omis du JSON quand vide).
          // adopted : la branche est la tête d'une PR existante (voir « Partir d'une
          // pull request existante »), pas une branche sillage/ws-… (omis si faux).

Card    { "id": "c1", "projectId": "p1", "ref": 101, "column": "soon|doing|done", "title": "...",
          "tasksTotal": 4, "tasksDone": 1, "docsCount": 2, "messagesCount": 12,
          "reviewCount": 1, "progress": 25, "liveActivity": "..." | null,
          "branches": [CardBranch, ...], "shipReady": false,
          "shipBlocker": "|no-tasks|nothing-accepted|nothing-to-ship",
          "awaitingShip": false,
          "contextPrompt": "...", "updatedAt": "2026-08-02T10:00:00Z",
          "archivedAt": null }
          // Card = chantier (vocabulaire produit) ; nom technique inchangé. contextPrompt :
          // texte libre transmis aux agents (voir plus bas), peut être vide.
          // ref : référence courte du projet (compteur partagé avec les tâches), utilisée
          // dans le nom de la branche du chantier.
          // shipReady/shipBlocker : dérivés, état du bouton de livraison (voir plus bas).
          // updatedAt : dernière activité du chantier (édition ou, dérivé, la plus récente
          // updatedAt de ses tâches). Le frontend trie les chantiers de chaque colonne du
          // kanban du plus récent au plus ancien avec ce champ (comme Task.updatedAt pour
          // les listes de tâches).
          // awaitingShip : dérivé, vrai si toutes les tâches sont terminales (acceptées ou
          // refusées), qu'au moins une est acceptée, et que le chantier n'a pas été livré
          // (aucune branche shippedAt) ; c'est le signal affiché dans la liste des chantiers
          // et la boîte de réception. Faux pour un chantier entièrement refusé : rien à livrer,
          // et faux pour un chantier archivé.
          // archivedAt : date d'archivage, null si le chantier est visible. Un chantier
          // archivé quitte les colonnes du kanban (replié sous « Livré »), la boîte de
          // réception et « À livrer » ; rien n'est détruit. Remis à null dès qu'une de ses
          // tâches n'est plus terminale (nouvelle tâche, relance).

Agent   { "id": "bolt", "name": "Bolt", "emoji": "🐝", "color": "#f2b705",
          "model": "claude-sonnet-5", "cli": "claude", "contextPrompt": "...",
          "active": true, "warning": "...", "quota": null }
          // active = une tâche running lui est assignée. warning : calculé à chaque
          // liste d'agents (jamais persisté dans state.json), vide si tout va bien ;
          // voir "Santé des agents" ci-dessous. quota : voir "Quota des agents"
          // ci-dessous, absent/null pour cli ∈ {claude, copilot, agy, kiro, fake} et pour un agent
          // codex sans exécution encore observée.

Task    { "id": "t1", "cardId": "c1", "projectId": "p1", "ref": 482, "title": "...",
          "agentId": "bolt", "repoName": "api", "branch": "sillage/482-slug",
          "status": "waiting|running|review|accepted|cancelled",
          "messagesCount": 5, "filesCount": 3, "docsCount": 1, "commitsCount": 2,
          "checks": [ Check ],   // [] si aucune porte ; la plus grave en premier
                                 // (commande du projet, plan de lecture, conformité)
          "checking": false, "checkStartedAt": "..." | null,
          "workSha": "1b66ab97ce0bf17c", "acceptedBase": "9f2c1e0…", "reopened": false, "review": TaskReview | null, "tested": TaskReview | null,
          // Binôme (voir « Binôme ») : relecteur choisi, absent sans relecture automatique
          "reviewerId": "codex", "prompt": "consigne de création",
          "peer": { "running": false, "kind": "review|ask", "startedAt": "...", "verdict": "approve|changes|error", "sha": "...", "rounds": 1 },
          "liveActivity": "Edit · internal/server/store.go" | null,
          "commandLog": [ { "text": "Edit · internal/server/store.go", "at": "..." } ],
          "unread": true, "updatedAt": "2026-08-02T10:00:00Z", "tokens": Tokens,
          "rebasing": false, "waitsForTaskId": "t0",
          // Fabrique (voir « Fabrique ») : tous omis du JSON quand ils sont à zéro
          "repairs": 1, "cancelReason": "ne lit pas le contexte", "waitsForNight": true }
          // repoName : nom du Repo du projet utilisé pour le worktree
          // commitsCount : commits de base..branche, recalculé à la fin de chaque exécution
          //   (comme filesCount/docsCount) ; pas de recalcul entre-temps
          // checks / checking / workSha / review : voir "Revue d'une tâche" ci-dessous.
          //   checking et checkStartedAt sont volatils (remis à faux au chargement).
          // rebasing : un rebase automatique de cette tâche est en cours (voir
          //   "Rebase automatique après une acceptation"). État volatile, remis à false au
          //   chargement de state.json. N'affecte jamais updatedAt.
          // waitsForTaskId : absent/vide sauf statut "waiting" (voir "Démarrage différé
          //   d'une tâche" ci-dessous). Vidé dès que la tâche démarre, sans garder de trace.
          // repairs : corrections automatiques enchaînées sur le travail courant (voir
          //   « Fabrique »). Remis à zéro par un message humain et par « Repartir de zéro ».
          // cancelReason : motif du refus, écrit par l'humain, facultatif, 300 caractères
          //   au plus. Les cinq derniers motifs du projet partent dans le contexte des
          //   agents.
          // waitsForNight : la tâche attend la fournée du projet (statut "waiting"). Jamais
          //   posé en même temps que waitsForTaskId (400). Vidé dès que la tâche démarre.
          // pendingAttachments : images jointes à la création d'une tâche "waiting", en
          //   attente d'être remises à l'agent (voir "Images jointes"). Même cycle de vie
          //   que pendingPrompt : vidé dès que la tâche démarre.
          // commandLog : historique des commandes jouées par l'agent (tool_use, alimenté
          //   uniquement par l'adaptateur claude), les plus anciennes tombant au-delà de 500
          //   entrées. [] si aucune. Contrairement à liveActivity (remis à null en fin
          //   d'exécution), persiste : c'est l'onglet "Historique" du panneau de tâche.

Message { "id": "m1", "taskId": "t1", "author": "user|agent", "authorName": "Bolt",
          "text": "markdown...", "createdAt": "...", "attachments": [Attachment] }
          // authorName : nom de l'agent pour author="agent" ; displayName des Settings pour
          // author="user" (vide si non renseigné, le frontend affiche alors "Vous"/"You")
          // attachments : images jointes au message (absent si aucune) ; voir « Images
          // jointes » ci-dessous

Attachment { "id": "9f2c...", "name": "capture.png", "mime": "image/png",
             "size": 20481, "path": "/home/…/attachments/t1/9f2c….png" }
             // Le fichier vit sur le disque, jamais dans state.json : l'état ne porte que
             // ce descripteur. path est le chemin absolu passé à l'agent ; le frontend,
             // lui, affiche l'image via GET /api/tasks/{id}/attachments/{attId}

WorkspaceStatus { "setupDone": true, "gitEnabled": true, "remote": "git@host:org/repo.git",
                  "dirty": false, "lastCommitAt": "..." | null, "lastSyncAt": "..." | null,
                  "autoSync": false, "lastSyncError": "" }
                  // autoSync : persisté (Workspace.autoSync). lastSyncError : en mémoire
                  // uniquement (jamais persisté, remis à "" à chaque redémarrage) ; voir
                  // "Synchronisation automatique" ci-dessous.

Settings { "displayName": "Ada", "lang": "fr", "updateCheck": true | false | null, "lan": false, "defaultAgentId": "", "spaceIcons": {"Boulot": "briefcase"} }
// defaultAgentId : agent présélectionné dans les listes (nouvelle tâche, planification,
// configuration automatique), "" pour le premier agent en bon état. Effacé à la suppression de l'agent.
          // lang : ""|"fr"|"en". updateCheck : vérification périodique des mises à jour ;
          // null/absent = activé (voir "Mises à jour de Sillage" ci-dessous).
          // lan : accès depuis le réseau local (voir "Accès réseau local").

UpdateStatus { "current": "0.8.0", "latest": "0.9.0", "available": true,
               "method": "brew|binary|go|unknown|dev", "path": "/opt/homebrew/bin/sillage",
               "selfUpdatable": true, "command": "brew update && brew upgrade sillage",
               "releaseUrl": "https://github.com/...", "checkEnabled": true,
               "checkedAt": "..." | null, "error": "", "applying": false, "blocker": "",
               "service": ServiceStatus | absent }
          // JAMAIS persisté : une observation du binaire courant, recalculée à chaque
          // demande. method="dev" = compilation locale (tout le mécanisme est éteint).
          // Voir "Mises à jour de Sillage" ci-dessous.

ServiceStatus { "registered": false, "isThisOne": false, "customFlags": true,
                "command": "brew services start sillage" }
          // Lancement de Sillage à l'ouverture de session. Champ `service` ABSENT dès que la
          // réponse n'est pas sûre : installation autre que Homebrew, ou brew injoignable /
          // muet. Voir "Lancement à l'ouverture de session" ci-dessous.

PlanStep { "title": "Poser le modèle", "prompt": "Ajouter les structs et les tests." }
          // Le titre et le prompt d'une FUTURE tâche, proposés par un agent. Rien n'existe
          // encore côté serveur : voir "Plan de tâches" ci-dessous.

PlanResponse { "cardId": "c1", "agentId": "bolt", "repoName": "api", "steps": [PlanStep] }
          // Réponse de POST /api/cards/{id}/plan. agentId et repoName sont renvoyés parce
          // que le serveur a pu résoudre le dépôt lui-même (projet à un seul dépôt) :
          // l'UI crée ensuite les tâches sur ce même dépôt.
          // JAMAIS persisté : une proposition, pas un état.

GithubIssue { "number": 221, "title": "Importer une issue github",
              "url": "https://github.com/acme/demo/issues/221", "body": "...",
              "labels": ["bug"], "author": "jf", "updatedAt": "..." }
          // Une issue OUVERTE d'un dépôt de projet, lue via gh. body est tronqué à 4000
          // caractères (il part dans le prompt d'une tâche, où il est relu et corrigé).
          // JAMAIS persisté : voir "Import d'une issue GitHub" ci-dessous.

IssueListResponse { "repoName": "api", "issues": [GithubIssue] }
          // Réponse de GET /api/projects/{id}/issues. repoName est le dépôt effectivement
          // interrogé (résolu par le serveur si le projet n'en a qu'un) : la tâche créée
          // ensuite doit viser celui-là. Au plus 50 issues.

PreviewRun { "id": "pv1", "projectId": "p1", "cardId": "c1", "taskId": "",
             "repoName": "api", "cmd": "make serve PORT=4101",
             "url": "http://127.0.0.1:4101", "dir": ".../worktrees/ws-c1-api",
             "status": "running|exited|stopped|failed", "exitCode": 0, "error": "",
             "startedAt": "...", "endedAt": null }
          // Une exécution de recette manuelle (voir "Recette manuelle" ci-dessous).
          // taskId vide = run de chantier. cmd et url sont ce qui a réellement été lancé et
          // affiché (variables substituées). status : exited = sortie naturelle (exitCode),
          // stopped = arrêt humain, failed = n'a pas démarré (error).
          // JAMAIS persisté : ni dans state.json, ni dans l'espace de travail git. Un
          // redémarrage du serveur ne laisse ni process ni run.

Watch   { "enabled": true, "agentId": "bolt", "since": "...", "upkeepAt": "..." | null,
          "sources": [Source], "monitors": [Monitor], "folders": [DocFolder] }
          // Project.watch : la Vigie du projet (voir "Vigie" ci-dessous). since est posé au
          // passage de coupé à actif, jamais déplacé ensuite (changer d'agent le garde).
          // upkeepAt : la dernière veille d'entretien, null si jamais faite ou redemandée.
          // sources : les sources de veille d'écosystème, absent tant qu'il n'y en a aucune.
          // monitors : les moniteurs de production, absent tant qu'il n'y en a aucun.
          // folders : les dossiers de documents suivis, absent tant qu'il n'y en a aucun.

Monitor { "id": "mon1", "kind": "sentry|cloudwatch|uptimerobot", "label": "Sentry acme/widget",
          "baseUrl": "", "org": "acme", "scope": "widget", "region": "", "profile": "",
          "preCmd": "", "awsCmd": "", "postCmd": "",
          "minEvents": 10, "lastSeenAt": "..." | absent, "lastError": "" }
          // Un moniteur de production d'un projet (voir "Erreurs de production"). Plusieurs
          // genres cohabitent sur un même projet, six au plus. label est déduit du genre et
          // du périmètre quand il n'est pas donné. scope n'a pas le même sens d'un genre à
          // l'autre : projet Sentry (vide = toute l'organisation), préfixe de nom d'alarme
          // CloudWatch (vide = toutes), inutilisé pour UptimeRobot. org et minEvents ne
          // servent qu'à sentry, baseUrl non plus (vide = https://sentry.io, à renseigner
          // pour un Sentry auto-hébergé) ; region et profile qu'à cloudwatch, où ils sont
          // passés à la commande aws et donc limités à [A-Za-z0-9_-].
          // preCmd, awsCmd, postCmd : cloudwatch seulement, l'enveloppe d'un accès isolé
          // (aws-vault, SSO, rôle assumé, conteneur, bastion). 300 caractères chacun au plus,
          // vides par défaut. preCmd tourne avant et postCmd après, dans le même shell que la
          // relève ; awsCmd tient lieu du mot "aws". Ce sont des commandes écrites par
          // l'utilisateur, au même titre que Project.checkCmd : dès que l'une est réglée, la
          // relève n'est plus en lecture seule par construction (voir "Erreurs de production").
          // JAMAIS de jeton ici : il vient de l'environnement du serveur (SILLAGE_SENTRY_TOKEN,
          // SILLAGE_UPTIMEROBOT_KEY ; cloudwatch n'en demande aucun, il emprunte les
          // identifiants de la commande aws), parce que state.json est versionné et poussé
          // par la sync de l'espace.

Source  { "id": "src1", "kind": "release|feed|page", "url": "https://...", "label": "Symfony",
          "tokenEnv": "", "lastHash": "a1b2…", "lastSeenAt": "..." | absent, "lastError": "" }
          // Une publication suivie pour ce projet (voir "Veille d'écosystème"). kind décide
          // comment la réponse est réduite en texte : release (JSON de l'API GitHub), feed
          // (Atom ou RSS), page (HTML réduit à son texte). lastHash est l'empreinte du dernier
          // contenu relevé : tant qu'elle ne change pas, aucune analyse n'est lancée.
          // lastError : l'erreur de la dernière relève, vide si elle a abouti. 12 par projet.
          // tokenEnv : source privée (Notion, Linear, un flux interne). C'est le NOM d'une
          // variable d'environnement du serveur, jamais sa valeur ; elle part en en-tête
          // "Authorization: Bearer <valeur>". Le nom DOIT commencer par SILLAGE_ : sans cette
          // règle, une source pointant sur n'importe quelle URL exfiltrerait n'importe quelle
          // variable de la machine. Un nom hors préfixe est refusé à la saisie et ignoré à la
          // relève. Vide : aucun en-tête d'autorisation.

DocFolder { "id": "fld1", "path": "/home/vous/Drive/Specs", "label": "Specs client",
          "ext": ["md"], "seen": {"spec.md": "a1b2…"}, "lastSeenAt": "..." | absent,
          "lastError": "" }
          // Un dossier de documents suivi (voir "Documents"). Un dossier Google Drive, Dropbox,
          // OneDrive, iCloud ou Nextcloud synchronisé est un dossier local comme un autre :
          // c'est ce qui permet de les suivre sans OAuth, sans jeton et sans dépendance.
          // path : absolu, et le dossier doit exister à la saisie. label : vide = le nom du
          // dossier. ext : les extensions suivies, sans point, minuscules ; vide = md, markdown,
          // txt, adoc, rst, csv. seen : l'empreinte du dernier contenu lu de chaque document,
          // par chemin relatif ; un document dont l'empreinte ne change pas n'est jamais relu
          // par un agent. lastError : l'erreur de la dernière relève (dossier démonté, par
          // exemple), vide si elle a abouti. 6 par projet. Sillage n'y écrit jamais.

Signal  { "id": "s1", "projectId": "p1", "repoName": "api", "kind": "pr|issue|upkeep|ecosystem|incident|metric|document",
          "number": 552, "title": "...", "url": "https://github.com/...", "author": "login",
          "body": "...", "labels": ["bug"], "createdAt": "...", "detectedAt": "...",
          "status": "queued|analyzing|ready|error|dismissed|handled|closed", "closedAs": "merged|closed",
          "decision": "merge|changes|rework|close|fix|feature|needs-info",
          "priority": "high|normal|low", "verdict": "...", "review": "...", "error": "",
          "cardId": "", "analyzedAt": null, "sourceId": "",
          "comments": [{"author": "login", "body": "...", "createdAt": "..."}],
          "seenCommentAt": "...", "newComments": 0 }
          // comments : les 10 derniers messages (commentaires, et revues pour une PR), du plus
          // ancien au plus récent. newComments : messages de tiers qui ont relancé l'analyse.
          // fork (absent si faux) : la PR vient d'un fork, elle ne se confie pas à un agent.
          // kind "upkeep" : un constat de la veille d'entretien, sans numéro ni URL, créé
          // directement "ready" avec decision "upgrade" ; review porte le plan de travail.
          // kind "ecosystem" : un constat de la veille d'écosystème, sans numéro ni repoName,
          // créé directement "ready" avec decision "watch" ; sourceId désigne sa source, url
          // est celle de la source, author son libellé, review le plan de travail.
          // kind "incident" : un signal de production (erreur, alarme, panne), sans numéro,
          // créé directement "ready" avec decision "fix" ; sourceId est "<genre>:<référence>",
          // url le signal chez le fournisseur, author sa référence courte (WIDGET-42), body
          // ses chiffres (fichier fautif, événements sur 24 h, utilisateurs touchés, niveau,
          // première occurrence, raison d'une alarme), review le plan de correction. Repasse
          // en "closed" dès qu'il quitte la liste relevée chez le fournisseur.
          // kind "metric" : un fichier qui concentre le travail, sans numéro ni url, créé
          // directement "ready" avec decision "refactor" ; sourceId est "metric:<dépôt>:<chemin>",
          // title et author le chemin du fichier, body ses chiffres (commits sur la fenêtre,
          // lignes changées, taille actuelle, auteurs), review le plan d'allègement.
          // kind "document" : un document changé d'un dossier suivi, sans numéro ni url, créé
          // directement "ready" avec decision "watch" ; sourceId est "folder:<id du dossier>",
          // author "<libellé du dossier> · <chemin relatif>", body le chemin relatif seul,
          // review le plan de travail. Un constat de même titre pour le même dossier n'est
          // jamais recréé, même classé.
          // Une PR ou une issue repérée par la Vigie, avec l'analyse de l'agent. Persisté.
          // GET /api/state expose tous les signaux sauf dismissed et handled. Les closed ne
          // figurent ni dans la Vigie ni dans la boîte de réception : le kanban les range dans
          // « Livré » (tri par closedAt) jusqu'à l'archivage de la colonne.
          // closed : la PR ou l'issue a quitté la liste des éléments ouverts et la forge la dit
          // mergée ou fermée (`gh pr view` / `issue view`, champ state seul, une requête par
          // élément disparu ; une absence non confirmée ne ferme rien). closedAs dit comment.
          // Une relecture en cours est arrêtée. Rouverte sur la forge, elle revient : ready si
          // elle avait été analysée, queued sinon.
          // decision : le jugement (PR : merge, changes, rework, close ; issue : fix, feature,
          // needs-info, close), vide si l'agent n'en a pas donné de valide.
          // review : texte destiné à GitHub (commentaires de revue, réponse à l'issue),
          // toujours en anglais. verdict : pour le mainteneur, dans la langue de l'UI.

WatchStatus { "checkedAt": "...", "checking": false, "errors": {"p1": "api: gh not found in PATH"},
              "log": [WatchLogEntry], "current": AnalysisProgress | null }
          // État du veilleur, jamais persisté. log : les 80 dernières lignes, la plus récente
          // en premier. current : la relecture en cours (une seule à la fois), null sinon.

AnalysisProgress { "kind": "review|upkeep|source|incident|metric|folder", "projectId": "p1", "repoName": "api", "signalId": "s4", "startedAt": "...", "phase": "diff|reading",
                   "steps": ["Read · internal/watch.go"], "timeoutSec": 900 }
          // phase diff : lecture du diff via gh ; reading : l'agent lit. steps : les 12
          // derniers outils employés, le plus récent en dernier, chemins du dépôt relatifs.
          // kind folder : un document d'un dossier suivi ; repoName porte alors le libellé du
          // dossier, pas un dépôt.

SpacePulse { "space": "Boulot", "text": "...", "at": "..." }
          // L'état du portefeuille d'un espace, écrit une fois par jour par l'analyste d'un projet
          // surveillé de cet espace (voir "État du portefeuille"). Trois phrases de prose : ce qui a
          // bougé, ce qui dérive, la décision du jour. Un seul texte vivant par espace, le précédent
          // est écrasé. Vit dans <dataDir>/pulse.json, jamais dans state.json.

AutoconfigRun { "projectId": "p1", "agentId": "muse", "status": "running|ready|error",
                "startedAt": "...", "finishedAt": null, "repoName": "api", "steps": ["Read · Makefile"],
                "timeoutSec": 600, "proposal": AutoconfigProposal | null, "error": "" }
          // Jamais persisté. Une par projet au plus. error "stopped" : arrêtée par l'humain.
          // Dans l'événement SSE "autoconfig", status "" signifie « oubliée ».

AutoconfigProposal { "checkCmd": "go test ./...", "permissionProfiles": ["go"],
                     "repos": [{ "name": "api", "install": "", "build": "", "test": "",
                                 "check": "", "previewCmd": "", "previewUrl": "", "notes": "", "error": "" }] }
          // install, build, test : informatifs. checkCmd : le check du premier dépôt qui en a un.
          // Commandes ramenées à une ligne, previewUrl http(s) seulement, profils inconnus écartés,
          // check no-op (true, exit 0) écarté. permissionProfiles : les profils de l'agent plus les
          // piles lues dans les manifestes des dépôts, dans l'ordre stable de l'UI (voir plus bas).

LanStatus { "enabled": true, "urls": ["https://192.168.1.12:8788"], "fingerprint": "55:14:…",
            "error": "", "noPassword": false }
          // Jamais persisté. noPassword : aucun mot de passe défini, le réglage ne peut pas s'activer.

WatchLogEntry { "at": "...", "kind": "list|analysis|upkeep|source|folder|incident|metric|pulse|error", "projectId": "p1", "repoName": "api",
                "item": "pr|issue", "open": 3, "added": 1, "older": 1, "drafts": 1, "own": 0, "known": 0,
                "from": "...", "number": 0, "durationMs": 0, "error": "" }
          // list : une liste lue sur la forge (open = renvoyés par gh, added = nouveaux signaux,
          // older = créés avant from, drafts = brouillons, own = PR sorties de Sillage, known = déjà vus).
          // analysis : une analyse terminée (error vide) ou échouée. error : lecture impossible.
          // folder : un dossier de documents relevé (item = son libellé, open = documents lus,
          // known = inchangés, added = constats rendus) ; avec error, la lecture d'un document
          // (item = son chemin relatif).
          // Structuré plutôt que rédigé : l'UI le met en mots dans sa langue.
```

`Card.progress` = tasksDone/tasksTotal en % (0 si vide). Les compteurs de Card sont calculés côté serveur. `tasksDone` = tâches `accepted`. `reviewCount` = tâches `review`, sauf celles que leur relecteur lit (`peer.running`, `kind` `review`). Les tâches `cancelled` (refusées) sont exclues de `tasksTotal`/`tasksDone`/`progress`, mais comptent comme terminales pour l'auto-déplacement de carte (voir plus bas).

`Project.repos` : un projet regroupe un ou plusieurs dépôts git. `Repo.name` est unique dans le projet (défaut : basename du chemin si omis en entrée). L'ancien champ `path` (v0.1/v0.2, un seul dépôt) n'est plus exposé dans le modèle mais reste accepté en entrée de `POST /api/projects` (voir ci-dessous) ; les projets existants migrent automatiquement au chargement (`repos = [{name: basename(path), path}]`).

`Project.contextPrompt` et `Card.contextPrompt` (le contexte du chantier de la tâche), s'ils sont non vides, sont transmis à l'agent lors du lancement d'une tâche (voir runner.go). Chaque bloc n'est ajouté que s'il est non vide :
- claude : ajoutés à `--append-system-prompt`, séparés par des lignes vides, dans cet ordre : contexte de l'agent, puis `Project context:\n<project.contextPrompt>`, puis `Workstream context:\n<card.contextPrompt>`.
- codex : préfixent le prompt utilisateur, dans le même ordre (sans le contexte agent, propre à claude) : `Project context:\n<project.contextPrompt>\n\nWorkstream context:\n<card.contextPrompt>\n\n---\n\n<prompt>`.
- copilot et agy : préfixent le prompt utilisateur comme codex, avec le contexte de l'agent en premier. Pour copilot, seulement à l'ouverture d'une session : les messages suivants la reprennent et partent seuls.
- fake : ignorés.

## Endpoints

| Méthode | Route | Corps | Réponse |
|---|---|---|---|
| POST | `/api/login` | `{password}` | 204 ou 401 `{error}` |
| POST | `/api/logout` | | 204 |
| GET | `/api/state` | | `{projects, cards, tasks, agents, workspace, settings, previews, update, signals, watch, lan, autoconfigs:[AutoconfigRun], readPlan:bool, pulse:[SpacePulse], tokens:{global:Tokens}}`. `readPlan` dit si `cribelo` répond sur la machine : calculé à chaque requête, jamais persisté (comme `AgentOut.warning`). `pulse` : l'état du portefeuille de chaque espace (voir « État du portefeuille »), lu dans `<dataDir>/pulse.json` ; un texte de plus de 36 h n'est pas rendu |
| PUT | `/api/projects/{id}/watch` | `{enabled, agentId?}` | ProjectOut (voir "Vigie" ; `agentId` vide = l'analyste déjà choisi, sinon le premier agent claude, codex puis fake sans avertissement ; 400 `"this agent cannot analyze"` pour tout autre CLI) |
| POST | `/api/watch/check` | | 202 (relève immédiate, en tâche de fond) |
| POST | `/api/projects/{id}/upkeep` | | 202 : redemande la veille d'entretien du projet (remet `watch.upkeepAt` à null) et lance une relève ; 400 si la Vigie est coupée |
| POST | `/api/projects/{id}/upkeep/stop` | | 202 : arrête la veille en cours du projet ; 409 si rien ne tourne |
| POST | `/api/projects/{id}/sources` | `{kind, url, label, tokenEnv}` | ProjectOut : ajoute une source de veille (voir « Veille d'écosystème »). 400 `"unknown source kind"`, `"the source url must be http(s)"`, `"the source needs a label"`, `"the token variable must start with SILLAGE_"`, `"this source is already watched"` (même URL, casse ignorée) ou `"too many sources"` (12 par projet) |
| DELETE | `/api/projects/{id}/sources/{sourceId}` | | ProjectOut : retire la source. Les constats qu'elle a produits restent : ils ont été jugés |
| POST | `/api/projects/{id}/folders` | `{path, label, ext}` | ProjectOut : ajoute un dossier de documents suivi (voir « Documents »). `path` absolu et existant, `label` vide = le nom du dossier, `ext` vide = les extensions par défaut. 400 `"the folder path must be absolute"`, `"this folder does not exist"`, `"this folder is already watched"` ou `"too many folders"` (6 par projet) |
| DELETE | `/api/projects/{id}/folders/{folderId}` | | ProjectOut : retire le dossier. Les constats qu'il a produits restent, comme pour une source |
| POST | `/api/projects/{id}/monitors` | `Monitor` (sans jeton, `id`/`lastSeenAt`/`lastError` ignorés) | ProjectOut : branche un moniteur de production (voir « Erreurs de production »). 400 `"unknown monitor kind"`, `"the error tracker needs an organization"`, `"the monitor url must be http(s)"`, `"the aws region and profile must be plain names"`, `"the aws commands are too long"` (300 caractères), `"this monitor is already watched"` (même genre, organisation, périmètre et région) ou `"too many monitors"` (6 par projet) |
| DELETE | `/api/projects/{id}/monitors/{monitorId}` | | ProjectOut : retire le moniteur. Les constats qu'il a produits restent, comme pour une source. 404 `"monitor not found"` |
| GET | `/api/projects/{id}/decisions` | | `{text}` : le journal des décisions du projet (markdown), vide s'il n'existe pas. Voir « Décisions écartées » |
| PUT | `/api/projects/{id}/decisions` | `{text}` | `{text}` : remplace le journal, un texte vide efface le fichier. 400 `"the decisions log is too long"` (20 000 caractères) |
| GET | `/api/projects/{id}/target-status` | | `{repos:[TargetStatus]}` : retard de la branche de destination locale sur `origin` (voir « Branche de destination en retard ») |
| POST | `/api/projects/{id}/target-status/update` | | `{repos:[TargetStatus]}` : avance en fast-forward chaque destination en retard. **Aucune confirmation** : local, rien n'est poussé |
| GET | `/api/projects/{id}/claude-sessions` | | `{sessions:[ClaudeSession]}` : les sessions Claude Code interactives lancées dans un dépôt du projet (voir « Sessions Claude Code ») |
| POST | `/api/signals/{id}/stop` | | 202 : arrête la relecture en cours du signal, qui passe `error` avec `error:"stopped"` ; 409 si ce n'est pas lui qui est relu. Classer (`dismissed`) un signal en cours de relecture l'arrête aussi |
| POST | `/api/signals/{id}/refresh` | | Signal : relit tout de suite l'état de la PR ou de l'issue sur la forge (`gh pr view` / `issue view`, champ state seul) et la ferme si elle est mergée ou fermée, sans attendre la relève. Sans effet sur un signal terminal ou d'entretien. L'UI l'appelle à l'ouverture de la fiche et au retour sur l'onglet après un lien sortant vers la forge (au plus une fois toutes les 20 s par signal) |
| POST | `/api/projects/{id}/factory/night` | `{confirm:true}` | `{started: n}` : joue une relève de fournée tout de suite, sans attendre l'heure (voir « Fabrique »). 400 sans `confirm`, 409 si l'encours du projet est saturé |
| POST | `/api/projects/{id}/autoconfigure` | `{agentId?}` | 202 AutoconfigRun : lance la configuration automatique en tâche de fond (voir ci-dessous). `agentId` vide = l'analyste de la Vigie, sinon le choix par défaut de la Vigie. 400 `"this agent cannot run read-only"` hors claude/codex/fake, 409 si une tourne déjà |
| POST | `/api/projects/{id}/autoconfigure/stop` | | 202 ; 409 si rien ne tourne |
| DELETE | `/api/projects/{id}/autoconfigure` | | 204 : oublie la proposition ; 409 si elle tourne |
| PATCH | `/api/signals/{id}` | `{status:"dismissed"\|"handled"\|"queued", cardId?}` | Signal (`handled` exige un `cardId` existant ; `queued` relance l'analyse, 409 si elle tourne déjà) |
| GET | `/api/workspace` | | WorkspaceStatus |
| POST | `/api/workspace/setup` | `{mode:"local"\|"init"\|"clone", remote?}` | WorkspaceStatus (voir ci-dessous) |
| PATCH | `/api/workspace` | `{remote?, autoSync?}` | WorkspaceStatus (au moins un des deux champs requis ; `remote` définit/remplace origin, 400 si git non initialisé ; `autoSync:true` exige git initialisé ET un remote déjà défini, celui fourni dans le même appel compte, 400 sinon ; voir "Synchronisation automatique" ci-dessous) |
| POST | `/api/workspace/sync` | `{confirm:true}` | `{output, lastSyncAt}` (voir ci-dessous). **Validation humaine obligatoire** : refus 400 sans `confirm` |
| PATCH | `/api/settings` | `{displayName?, lang?, updateCheck?, lan?, defaultAgentId?}` | Settings (`defaultAgentId` doit être un agent existant ou `""`, 404 sinon ; `lang` doit être `""`, `"fr"` ou `"en"`, 400 sinon ; `updateCheck` démarre ou arrête la vérification périodique ; `lan` ouvre ou ferme l'accès réseau local, 400 sans mot de passe ou si le port est pris, le réglage n'est alors pas enregistré) |
| GET | `/api/update` | | UpdateStatus. Lecture du cache mémoire uniquement : **aucun appel réseau** |
| POST | `/api/update/check` | `{}` | UpdateStatus après un appel à l'API GitHub. 400 sur une compilation locale (rien à comparer), 502 si GitHub est injoignable |
| POST | `/api/update/apply` | `{confirm:true}` | `{output, version, restarting, note}` : installe la version publiée puis remplace le process. 400 sans `confirm`, 502 si l'installation échoue ou n'est pas possible en un clic (voir ci-dessous) |
| POST | `/api/agents` | `{name, emoji?, color?, cli, model?, contextPrompt?}` | Agent (name et cli requis ; cli ∈ {claude, codex, copilot, agy, kiro, fake} ; id = slug du name, 400 si déjà pris) |
| PATCH | `/api/agents/{id}` | mêmes champs, tous optionnels | Agent |
| DELETE | `/api/agents/{id}` | | 204 (400 si une tâche référence encore l'agent) |
| POST | `/api/agents/{id}/fix-warning` | | AgentOut, avertissement recalculé (donc vide si le correctif a marché). Applique le seul correctif de configuration machine que Sillage sait poser, dans `~/.gemini/antigravity-cli/settings.json` : `"toolPermission": "proceed-in-sandbox"` et les règles `read_file(<dataDir>/worktrees)` / `write_file(<dataDir>/worktrees)` ajoutées à `permissions.allow`. 404 agent inconnu, 400 `"no automatic fix for this agent"` si `cli != "agy"`, 500 si le fichier existe mais n'est pas du JSON valide (il n'est alors **pas** écrasé). Les autres clés et les règles déjà présentes sont conservées ; l'opération est idempotente. SSE : `agents` |
| POST | `/api/projects` | `{name?, path}` ou `{name?, repos:[{name?,path}, ...], description?, contextPrompt?, links?:[{url,title?}, ...], delivery?, space?}` | Project (400 si aucun dépôt, un path invalide/pas un dépôt git, noms de repo dupliqués, mode de livraison inconnu, ou lien invalide/en trop grand nombre). Seul le chemin d'un dépôt est requis : `name` absent ou vide = basename du premier dépôt, `delivery` absent = déduit des remotes des dépôts (voir « Livraison d'un chantier ») |
| PATCH | `/api/projects/{id}` | `{name?, description?, checkCmd?, contextPrompt?, allowedTools?, permissionProfiles?, reuseDependencies?, sharedCache?, repos?, links?, delivery?, hiddenFromSidebar?, space?}` | Project (repos/links/allowedTools/permissionProfiles, si fournis, remplacent la liste entière ; profil inconnu refusé en 400 ; retirer un repo ne casse pas les tâches existantes ; changer le `path` d'un repo (dossier de code déplacé) valide le nouveau chemin comme à la création et répare best-effort les worktrees de tâches/chantiers déjà créés sur ce dépôt (`git worktree repair`) ; `previewCmd`/`previewUrl` se posent sur chaque Repo, et une `previewUrl` qui n'est ni http(s) ni file:/// est refusée en 400) |
| DELETE | `/api/projects/{id}` | `{confirm:true}` | 204 (voir « Suppressions » ci-dessous). **Validation humaine obligatoire** : refus 400 sans `confirm` |
| POST | `/api/projects/{id}/mark-all-read` | | 204 (marque `unread=false` sur toutes les tâches non lues du projet, ne modifie jamais `updatedAt` : même règle que `/api/tasks/{id}/read`). **Aucune confirmation** : action locale et réversible |
| GET | `/api/projects/{id}/issues?repoName=&q=` | | IssueListResponse : les issues **ouvertes** d'un dépôt du projet, lues via `gh`. **Lecture seule de bout en bout** : rien n'est écrit sur la forge, rien n'est créé dans l'état. `repoName` optionnel si le projet n'a qu'un dépôt, sinon obligatoire (mêmes règles et mêmes erreurs 400 que `POST /api/tasks`). `q` est passé à la recherche GitHub. 404 projet inconnu ; 502 si le dépôt n'est pas sur github.com (`"origin remote is not a github repository"`), si `gh` manque au PATH, expire (20 s) ou échoue. Voir « Import d'une issue GitHub » ci-dessous |
| POST | `/api/cards` | `{projectId, title, column?, contextPrompt?}` | Card. `column`, si fourni, doit valoir `"soon"` (400 `"cards are created in the soon column"` sinon) : les cartes se créent toujours dans "Bientôt" |
| PATCH | `/api/cards/{id}` | `{column?, title?, contextPrompt?, archived?}` | Card. `title`, si fourni, doit être non vide. Le déplacement manuel de colonne (toutes colonnes acceptées) reste indépendant de l'auto-déplacement (voir plus bas). `archived: true` archive le chantier (400 `"workstream has unfinished tasks"` si une tâche tourne, attend ou est à relire), `false` le désarchive ; ne modifie pas `updatedAt` |
| POST | `/api/projects/{id}/archive-shipped` | | `{archived: n, signals: m}` : archive d'un coup ce que montre « Livré » : les chantiers livrés (`column == "done"`) du projet, et ses signaux `closed`, qui passent `dismissed` (événement SSE `signal` pour chacun). **Aucune confirmation** côté serveur : action locale et réversible (le kanban la demande en deux temps) |
| DELETE | `/api/cards/{id}` | `{confirm:true}` | 204 (voir « Suppressions » ci-dessous). **Validation humaine obligatoire** : refus 400 sans `confirm` |
| GET | `/api/cards/{id}/delivery` | | DeliveryPreview : ce que la livraison ferait, avant tout clic (voir « Livraison d'un chantier »). Lecture seule |
| POST | `/api/cards/{id}/ship` | `{confirm:true, prs?:[{repoName,title,body}]}` | ShipResponse : **la seule action sortante du produit** (push + pull request, ou fusion locale). 400 sans `confirm`, 409 si le chantier n'est pas livrable |
| POST | `/api/cards/{id}/catch-up` | | CatchUpResponse : fusionne la branche de destination dans celle du chantier pour débloquer la livraison (voir « Livraison d'un chantier »). Local, aucune confirmation ; un conflit est annulé et rapporté par dépôt |
| POST | `/api/cards/{id}/pr-draft` | `{repoName}` | PRDraft `{repoName, agentId, title, body}` : un agent rédige le titre et la description de la pull request du dépôt. **Lecture seule, n'écrit rien**, ni état ni forge. Synchrone, jusqu'à 5 min. 404 sans branche de chantier pour ce dépôt, 422 `"no agent can draft a pull request"`, 502 si l'agent échoue ou ne rend rien d'exploitable. Voir « Titre et description de la pull request » |
| POST | `/api/cards/{id}/plan` | `{agentId, repoName?, prompt?}` | PlanResponse : un agent propose un découpage du chantier en tâches. **Ne crée rien** (ni tâche, ni branche de chantier), **lecture seule**. Synchrone, jusqu'à 5 min. 400 si `agentId` manque, est inconnu, ou si son CLI ne sait pas planifier (`"this agent cannot plan"`) ; 400 sur `repoName` inconnu/manquant ; 502 si l'agent échoue, expire ou ne rend pas de plan. Voir « Plan de tâches » ci-dessous |
| POST | `/api/tasks` | `{cardId \| projectId, title, agentId, prompt?, repoName?, waitsForTaskId?, night?, attachments?, signalId?}` | Task (créée `running`, agent lancé avec title+prompt). `projectId` sans `cardId` : chantier implicite, voir ci-dessous. `signalId` : le signal de la Vigie passe en `handled`, rattaché au chantier de la tâche. `attachments` : mêmes règles et mêmes limites que pour un message (voir « Images jointes »). `repoName` optionnel si le projet n'a qu'un repo ; sinon 400 `"repoName required (project has several repositories)"` ou 400 si inconnu. `waitsForTaskId` : voir « Démarrage différé d'une tâche » ci-dessous. `night: true` arme la tâche pour la fournée du projet (créée `waiting`, voir « Fabrique ») ; 400 avec `waitsForTaskId`. 409 `work in progress limit reached (n of m waiting for review)` quand l'encours du projet est saturé, sauf pour une tâche qui attend |
| PATCH | `/api/tasks/{id}` | `{agentId?, title?}` | Task. `title` renomme la tâche, dans n'importe quel statut, sans toucher à `branch`, `worktreeDir` ni `updatedAt`, et entraîne le chantier quand il n'existe que pour elle (voir « Renommage » ci-dessous) ; 400 `"title is required"` s'il est vide. `agentId` réassigne l'agent (voir « Réassignation » ci-dessous) : 400 si `status=running` (`"interrupt the agent before reassigning"`) ou si l'agent est inconnu. 400 `"agentId or title is required"` si le corps ne demande ni l'un ni l'autre |
| DELETE | `/api/tasks/{id}` | `{confirm:true}` | 204 (voir « Suppressions » ci-dessous). **Validation humaine obligatoire** : refus 400 sans `confirm` |
| GET | `/api/tasks/{id}` | | `{task, messages}` |
| POST | `/api/tasks/{id}/reviewer` | `{agentId}` (vide : retirer) | Task ; sur une tâche `review`, la relecture part aussitôt. 400 (relecteur inconnu, sans lecture seule, ou identique à l'agent), 409 tâche terminée. Voir « Binôme » |
| POST | `/api/tasks/{id}/messages` | `{text, attachments?, to?}` (`to` : s'adresser au relecteur) | 202 ; relance l'agent (statut → running). `attachments` : `[{name, mime, data}]`, images en base64 (voir « Images jointes »). 400 `"text is required"` si le message est vide de texte **et** d'image |
| GET | `/api/tasks/{id}/attachments/{attId}` | | L'image elle-même (`Content-Type` de la pièce jointe). 404 si l'id est inconnu ou si le fichier a disparu |
| POST | `/api/tasks/{id}/interrupt` | | Task (running → review) |
| POST | `/api/tasks/{id}/restart` | `{confirm: true}` | Task. « Repartir de zéro » : seulement une tâche `review` sans agent ni rebase en cours (400 sinon). Le worktree revient à la pointe de `base` (`reset --hard` + `clean -fd`, les fichiers ignorés restent), `sessionId`, vérification, verdicts et journal de commandes sont vidés, et un message marqueur `[restarted:<agentId>]` borne le fil : le prochain message part sans rien rejouer d'avant. Destructif pour le travail non accepté, rien n'est poussé |
| POST | `/api/tasks/{id}/start` | | Task (waiting → running) : démarre manuellement une tâche en attente sans attendre sa dépendance (voir « Démarrage différé d'une tâche »). 400 si `status≠waiting` |
| POST | `/api/tasks/{id}/accept` | | `{task, workstreamBranch, output}` : commite le worktree de la tâche puis fusionne sa branche dans celle du chantier. Accepté depuis `review` uniquement (400 sinon). **Aucune confirmation** : action locale, réversible par `/reopen`. 409 en cas de conflit (voir ci-dessous). 422 `task worktree is not on the task branch <branche>` quand l'agent a changé de branche dans son worktree : fusionner la branche de la tâche n'accepterait rien. La constatation d'une fusion faite à la main et le rebase des tâches sœurs ignorent une telle tâche pour la même raison |
| POST | `/api/tasks/{id}/cancel` | `{reason?}` | Task (waiting/running/review → cancelled, c'est le « refuser » de l'UI). Si `running`, l'agent est d'abord interrompu (même mécanique qu'`/interrupt`). 400 depuis accepted/cancelled. `reason` est le motif du refus, facultatif, gardé sur la tâche (voir « Fabrique ») |
| POST | `/api/tasks/{id}/reopen` | | Task (accepted/cancelled → review), avec `reopened: true` jusqu'au prochain passage de l'agent ou à la prochaine acceptation. 400 sinon |
| POST | `/api/tasks/{id}/read` | | 204 (unread=false, ne modifie jamais `updatedAt` : voir plus bas) |
| POST | `/api/tasks/{id}/check` | | 202 Task (`checking=true`) : relance la vérification projet en tâche de fond, le résultat suit par SSE `task`. 400 sans `checkCmd` (`"project has no check command"`) ou hors `review` ; 409 pendant un rebase ou si un agent tourne. Voir « Revue d'une tâche » |
| POST | `/api/tasks/{id}/review` | `{verdict: "approved"\|"changes"\|"", step?: "read"\|"test"}` | 200 Task : pose (ou efface avec `""`) le verdict de relecture (`step` absent ou `read`, champ `review`) ou de recette (`step: "test"`, champ `tested`) sur l'empreinte courante du travail. 400 pour un verdict inconnu, ou un verdict non vide hors `review`. N'envoie rien à l'agent : une demande de changements enchaîne avec `POST /messages`. Ne modifie jamais `updatedAt` |
| GET | `/api/tasks/{id}/diff` | | voir ci-dessous |
| POST | `/api/tasks/{id}/difftool` | `{path?}` | 204 : lance `git difftool` entre `task.base` et l'état courant du worktree, avec l'outil configuré par l'utilisateur (`git config diff.tool`). `path` vide ou absent : toutes les modifications d'un coup (`--dir-diff`, fichiers non suivis compris), sinon ce seul fichier. Ne bloque pas la requête (l'outil est graphique et peut rester ouvert). 400 si aucun `diff.tool` n'est configuré. **Aucune confirmation** : local, lecture seule côté état |
| GET | `/api/tasks/{id}/commits` | | `{commits:[{hash, subject, body, author, relTime}], uncommitted}` : les commits de la tâche, du plus récent au plus ancien (même base que le diff), et le nombre de chemins encore hors commit, que l'acceptation commitera sous `chore: commit uncommitted agent changes`. Onglet Commits du détail |
| GET | `/api/tasks/{id}/deliverables` | | voir ci-dessous |
| POST | `/api/cards/{id}/preview` | `{repoName?}` | PreviewRun : lance la recette dans le worktree de la branche de chantier. `repoName` optionnel si le chantier n'a qu'une branche ; 400 `"repoName is required"` sinon, 400 si aucune branche de chantier ou aucune commande configurée. **Aucune confirmation** : local et réversible |
| POST | `/api/tasks/{id}/preview` | | PreviewRun : même chose dans le worktree de la tâche |
| POST | `/api/previews/{id}/stop` | | 204 (SIGINT au groupe de process, SIGKILL après 5 s). 404 si le run est inconnu ; sans effet si déjà terminé |
| GET | `/api/previews/{id}/log` | | `{runId, lines: ["..."]}` : le tampon du journal (2000 dernières lignes), la suite arrive en SSE |
| GET | `/api/events` | | SSE |

### Cycle de vie des tâches et auto-déplacement de carte

Statuts : `waiting → running → review → accepted`, plus `cancelled` (via `/cancel`, le « refuser » de l'UI). `waiting` est optionnel (voir « Démarrage différé d'une tâche » ci-dessous) : la plupart des tâches démarrent directement en `running`. Une tâche ne se livre plus seule : elle est acceptée (fusionnée) dans la branche de son chantier, et c'est le chantier qui se livre (voir « Livraison d'un chantier »). `/reopen` accepte accepted/cancelled et ramène en `review` ; le merge déjà fait n'est pas annulé, la prochaine acceptation fusionnera les nouveaux commits.

Compatibilité, au chargement de state.json : `ready` (antérieur à la v0.3.4) migre vers `review` ; `shipped` et `done` migrent vers `accepted`.

### Binôme

Une tâche peut avoir un relecteur (`reviewerId`, à la création ou par `/reviewer`) : un second agent qui lit le travail du premier et lui fait ses retours. Seuls les CLI dont la lecture seule est garantie (claude, codex, fake) peuvent l'être, jamais l'agent de la tâche.

Quand l'agent qui code a fini sans erreur, et une fois la vérification projet terminée, le relecteur tourne en lecture seule dans le worktree et rend un verdict, publié dans le fil (`Message.agentId`, `Message.verdict` : `approve` ou `changes`). `changes` renvoie son commentaire à l'agent, qui corrige ou argumente, puis la relecture recommence, au plus trois fois depuis le dernier message humain (marqueur `[peer-limit:3]` ensuite). `approve` rend la main : **un feu vert d'agent ne pose jamais `Task.review`** et n'accepte rien. La tâche n'est non lue qu'à ce moment. Un travail inchangé déjà approuvé n'est pas relu.

`POST /messages` avec `to` égal au `reviewerId` parle au relecteur (texte seul, 400 sinon ; 409 s'il travaille déjà) : il répond dans le fil (`Message.to` sur la question), sans relancer personne. L'agent qui code apprend l'échange à son prochain message. `/interrupt` arrête aussi le relecteur ; tout ce qui touche au worktree l'arrête de même, et il reprend après un rebase automatique. Ses tokens ne sont pas comptés dans ceux de la tâche.

**Une tâche `running` ne survit pas à un arrêt du serveur.** `running` décrit un processus, pas un travail : au chargement de state.json, ce processus n'existe plus (arrêt, redémarrage, mise à jour en place). Chaque tâche trouvée `running` repasse donc en `review`, `unread=true`, `liveActivity=null`, avec un message marqueur `"[interrupted:server-restart]"` au fil (`author="agent"`, `authorName=""`, ligne système localisée côté frontend) et ses compteurs `filesCount`/`docsCount`/`commitsCount` relus depuis git, puisqu'ils ne sont écrits qu'à la fin d'une exécution. Sans cette remise à plat la tâche est un cul-de-sac : plus aucune sortie n'arrive, `/interrupt` répond 400 `"no agent is running for this task"` faute de processus, la colonne du chantier reste figée et un travail commité s'affiche « 0 fichier ». Le travail lui-même n'est jamais perdu : il est dans la branche de la tâche. Un message envoyé à la tâche relance l'agent, avec reprise de session pour les CLI qui la portent (`claude`).

### Fabrique

`Project.factory` règle ce que Sillage fait sans qu'on le lui demande, projet par projet. Tout est éteint par défaut : un projet sans fabrique réglée se comporte comme si elle n'existait pas. Le « pourquoi » est dans `docs/SPEC-FABRIQUE.md`.

**La ligne que la fabrique ne franchit pas** : accepter une tâche est une fusion locale, réversible, confinée à la machine ; livrer est la seule action sortante du produit et reste un geste humain confirmé. La fabrique produit, corrige, mesure et accepte. **Elle ne livre jamais.**

#### `repair` : reprise automatique

Une porte d'exécution rouge (`Check.kind` vide) relance l'agent avec la fin de la sortie de la commande, au plus `repair` fois d'affilée. `Task.repairs` compte les tours, un marqueur `[repair:<n>]` entre au fil à chaque reprise, et `[repair-limit:<n>]` quand le crédit est épuisé (posé une seule fois, jamais répété par une vérification relancée). Un message humain, ou « Repartir de zéro », remet le compteur à zéro.

La reprise **prime sur le relecteur**, qu'elle annule : un binôme n'a pas à relire un travail qui ne compile pas. Le budget de lecture (`kind: "read"`) ne déclenche jamais de reprise, ni une mesure annulée (`reason: "cancelled"`).

#### `wip` : limite d'encours

L'encours d'un projet est le nombre de ses tâches `review` ou `running` : ce qui arrivera devant l'humain. Quand il atteint `wip`, `POST /api/tasks` répond 409 `work in progress limit reached (n of m waiting for review)`, et la fournée s'arrête pour ce projet.

La limite porte sur le **lancement**, pas sur l'enregistrement : une tâche qui attend (`waitsForTaskId`, `night`) se crée toujours, et `POST /api/tasks/{id}/start` n'est jamais bridé, parce qu'un geste humain explicite n'est pas un débordement.

#### `readBudget` : le plan de relecture (cribelo)

Après chaque exécution, si [cribelo](https://github.com/cribelo/cribelo) est dans le PATH, Sillage l'appelle dans le worktree de la tâche (`cribelo --base <base> [--fail-over <readBudget>]`, en local, sans réseau) et garde sa sortie dans un `Check` de `kind: "read"` : c'est le plan de relecture, les fichiers à lire dans l'ordre et le temps que ça coûte. Avec un budget, son code de sortie 1 rend la porte rouge (`reason: "over 20m"`).

Trois partis pris : la sortie **n'est pas parsée** (c'est un texte écrit pour être lu, pas un format documenté) ; cribelo absent n'est pas une erreur, il n'y a simplement pas de plan ; et un code de sortie inattendu (version trop ancienne, dépôt illisible) garde le texte comme plan sans rendre la porte rouge, parce qu'une porte qui ne sait pas mesurer ne doit pas peser sur une acceptation. Sans texte, aucune porte n'est ajoutée.

`POST /api/tasks/{id}/check` relance les deux portes ensemble ; un projet sans `checkCmd` **et** sans cribelo répond 400 `project has no check command`. Côté UI, `readPlan` de `GET /api/state` dit si cribelo répond, pour que le réglage annonce qu'il ne mesurera rien au lieu de rester muet.

#### `autoAccept` : acceptation par exception

Une tâche entre dans la branche de son chantier sans geste humain si, et seulement si, les quatre conditions tiennent ensemble :

1. le projet a `autoAccept: true` ;
2. la tâche a un `reviewerId`, et `peer.verdict` vaut `approve` ;
3. toutes ses portes sont vertes (au moins une) ;
4. verdict et portes portent sur le travail courant (`sha` égal à `workSha`), la tâche est `review`, sans rebase ni vérification en cours, et a quelque chose à fusionner.

La décision est reprise à deux moments : à la fin d'une vérification et à la fin d'une relecture de binôme, les deux instants où la dernière condition peut tomber. Le chemin d'acceptation est exactement celui de `/accept` (commit, rebase, fast-forward, rebase des tâches sœurs, démarrage des dépendantes) ; seul le marqueur du fil change, `[factory-accepted:<workstreamBranch>]` au lieu de `[accepted:…]`. Un conflit laisse la tâche à relire par un humain, comme une acceptation humaine en conflit.

#### `night` : la fournée

`POST /api/tasks` avec `night: true` crée une tâche `waiting` qui porte `waitsForNight`. Toutes les cinq minutes, les projets dont la fenêtre est ouverte (heures locales, `from > to` traverse minuit) démarrent leurs tâches armées, les plus anciennes d'abord, au plus `night.max` par relève et jamais au-delà de la limite d'encours. Le démarrage est celui d'une tâche en attente ordinaire (worktree rejoué sur la pointe du chantier, prompt initial mémorisé), et `waitsForNight` est vidé à ce moment.

`night` et `waitsForTaskId` ne se combinent pas (400) : la dépendance décide du tour d'une tâche, ou l'heure, pas les deux. `POST /api/projects/{id}/factory/night` joue une relève tout de suite, pour éprouver un réglage sans veiller.

#### Les motifs de refus

`POST /api/tasks/{id}/cancel` accepte un `reason` facultatif, gardé dans `Task.cancelReason` (300 caractères au plus). Les cinq derniers motifs du projet, les plus récents d'abord, accompagnent le contexte transmis aux agents de ce projet, sous un intitulé qui dit ce qu'ils sont : du travail refusé ici, et pourquoi. Un refus sans motif ne compte pas. Rien n'est synthétisé par un modèle : ce sont les mots de l'humain, tels quels.

#### Décisions écartées

Le même motif rejoint un markdown par projet, `<dataDir>/decisions/<projectId>.md`, qui lui survit à la suppression de la tâche et dépasse les cinq derniers refus. Une ligne `- <date> — <titre de la tâche>: <motif>`, posée **en tête** du fichier (sous l'en-tête et au-dessus des lignes existantes, les plus récentes d'abord), jamais deux fois la même. Le fichier entier, borné à 6 000 caractères (le début, là où sont les règles durables ; la coupe se voit, `[…]`), accompagne le contexte des agents du projet à côté des motifs de refus.

Il se relit et se corrige : `GET` et `PUT /api/projects/{id}/decisions`, un champ de l'onglet « Instructions » des réglages du projet, ou n'importe quel éditeur de texte, puisque c'est un fichier. Un `PUT` vide efface le fichier. Les journaux sont versionnés par l'espace de travail, comme `state.json` (`decisions/` est suivi par `git add`). Aucun agent ne rédige ces lignes : l'humain les a écrites au moment du refus, c'est-à-dire au moment où il était le plus précis.

#### Démarrage différé d'une tâche

`POST /api/tasks` accepte `reviewerId` (voir « Binôme ») et `waitsForTaskId`, l'identifiant d'une autre tâche du même chantier, pas encore terminale (400 `"waitsForTaskId must reference a task of the same workstream"` sinon, ou `"waitsForTaskId task is already finished"` si elle est déjà `accepted`/`cancelled`). Le worktree et la branche de la tâche sont créés normalement, mais l'agent n'est pas lancé : la tâche reste `waiting`, et `Task.waitsForTaskId` porte l'identifiant attendu.

Quand la tâche référencée est acceptée (`/accept`), les tâches `waiting` qui l'attendaient démarrent automatiquement : leur worktree est rejoué (best-effort) sur la tête courante de la branche du chantier, puis l'agent est lancé avec le prompt initial fourni à la création (`waiting → running`). `POST /api/tasks/{id}/start` démarre une tâche `waiting` manuellement, sans attendre : la dépendance a pu être refusée ou supprimée, ou l'utilisateur change simplement d'avis sur l'ordre. Dans tous les cas, `Task.waitsForTaskId` est vidé au démarrage réel (aucune trace historique).

Une tâche `waiting` refusée (`/cancel`, `cancelled`) ne redémarre jamais, même si sa dépendance est ensuite acceptée. Elle peut aussi être supprimée comme toute autre tâche (voir « Suppressions »).

Après une acceptation réussie : un Message marqueur est ajouté au fil (`author="agent"`, `authorName=""`, texte figé `"[accepted:<workstreamBranch>]"`). Une acceptation simplement constatée (la branche de la tâche était déjà contenue dans celle du chantier) pose `"[auto-accepted:<workstreamBranch>]"`. En cas de conflit, la fusion est annulée (`git merge --abort`), un marqueur `"[merge-conflict:<fichiers séparés par des espaces>]"` est ajouté au fil, et la réponse est 409 `{"error":"merge conflict with the workstream branch","conflictFilePaths":"..."}`. Le serveur ne résout jamais un conflit lui-même, mais n'attend pas non plus qu'un humain le remarque dans le fil : l'agent reçoit aussitôt un message l'instruisant de rebaser sa branche sur celle du chantier et de régler les conflits (`conflictRebasePrompt`, voir `handlers.go`), ce qui relance la tâche en `running`. Le frontend détecte le marqueur de conflit et affiche une ligne système localisée.

#### Rebase automatique après une acceptation

Une acceptation fait avancer la branche du chantier, ce qui met en retard les autres tâches du même chantier : chacune conflicterait à son tour à son acceptation, pour une reprise presque toujours mécanique. Une acceptation réussie déclenche donc, **en tâche de fond** (la réponse HTTP n'attend pas), le rebase des autres tâches du chantier sur la branche du chantier.

Quatre garde-fous, dans cet ordre : même dépôt et statut `review` (une tâche `running` appartient à son agent) ; aucun agent en cours pour cette tâche ; réellement en retard (branche du chantier pas déjà contenue) ; worktree propre après commit du travail en attente (`chore: commit uncommitted agent changes`, le même commit que celui de l'acceptation ; les agents ne commitent pas toujours, et un rebase perdrait leur travail). Les rebases sont sérialisés entre eux.

Pendant l'opération, `Task.rebasing` vaut `true` (événement SSE `task` à l'entrée et à la sortie ; `updatedAt` n'est jamais touché). `POST /api/tasks/{id}/accept` répond 409 `{"error":"task is being rebased, retry in a moment"}` tant qu'il vaut `true`.

Résultat au fil de la tâche : `"[rebased:<workstreamBranch>]"` en cas de succès. En cas de conflit, `git rebase --abort` remet le worktree exactement dans son état d'avant (rien n'est modifié, la branche est inchangée), le marqueur est `"[rebase-conflict:<fichiers séparés par des espaces>]"`, et comme pour un conflit à l'acceptation (voir ci-dessus), l'agent reçoit aussitôt l'instruction de reprendre la base : la tâche repasse en `running` au lieu de rester en `review` avec un marqueur que personne ne lit. Un échec sans conflit ne pose aucun marqueur (et ne relance rien).

Après chaque changement de statut de tâche, la carte est automatiquement replacée : si elle a au moins une tâche, qu'elles sont toutes terminales (`accepted`/`cancelled`) **et** que le chantier a été livré, `card.column` passe à `"done"` ; sinon elle passe (ou reste) en `"doing"`. La colonne « Terminé » veut donc dire livré, pas seulement relu. Le kanban n'affiche pas `soon`/`doing`/`done` tels quels : il les lit « à qui la main » en quatre colonnes dérivées côté frontend (`cardLane`) : *À lancer* (sans tâche, ou une tâche `waiting`), *Les agents travaillent* (une tâche `running`), *À vous* (`reviewCount > 0`, `awaitingShip`, ou du travail rendu sans rien qui tourne), *Livré* (`column == "done"`). Les signaux de la Vigie du projet y figurent comme des cartes : *Les agents travaillent* pendant l'analyse, *À vous* ensuite. Le déplacement manuel ne sert plus qu'aux chantiers sans tâche. Une carte déjà livrée en ressort dès qu'un travail nouveau y apparaît (voir « Continuer un chantier déjà livré »). Les cartes antérieures aux branches de chantier (`branches` vide) sont considérées livrées, pour garder leur colonne historique. Le déplacement manuel (PATCH `/api/cards/{id}`) reste indépendant de cette règle. Chaque changement republie l'événement SSE `cards`.

### Chantier implicite

Le cas courant est une tâche seule : un correctif, une issue. `POST /api/tasks` avec `projectId` et sans `cardId` crée le chantier au nom de la tâche, puis la tâche dedans. Le modèle ne change pas (un chantier reste une branche, donc une PR par sujet) ; seule la cérémonie disparaît. Si la tâche ne peut pas être créée (worktree, dépôt), le chantier est supprimé dans la foulée. `waitsForTaskId` exige un chantier existant (400).

Côté UI, « Que faut-il faire ? » (touche N) ouvre la nouvelle tâche et est la seule création de la page du projet. « Découper en plusieurs tâches », au pied de la modale, sert un sujet plus gros : le chantier est créé (`POST /api/cards`, la description en `contextPrompt`) et sa planification démarre aussitôt. Ouvrir un chantier qui n'a qu'une tâche mène directement à elle.

### Accès réseau local

Le listener de `-addr` reste sur localhost. `Settings.lan` en ajoute un second, sur toutes les interfaces, au port de `-addr` plus un (8788 par défaut), **en HTTPS uniquement** : un certificat auto-signé ECDSA est créé au premier usage dans `<dataDir>/tls/` (clé en 0600) et réutilisé ensuite, pour que l'exception du navigateur ne se demande qu'une fois. Le réglage est refusé sans mot de passe : une session sur ce listener vaut une exécution de code sur la machine (les agents écrivent et lancent du code). Les adresses affichées sont les IPv4 privées (et la plage 100.64/10 de Tailscale) des interfaces actives, hors bridges de conteneurs, plus `<hostname>.local`. L'empreinte SHA-256 du certificat est affichée pour être comparée à celle que montre le navigateur.

### Sessions Claude Code

`GET /api/projects/{id}/claude-sessions` lit, **en lecture seule**, les sessions que `claude --resume` liste pour les dossiers du projet : les fichiers `<profil>/projects/<chemin encodé>/<id>.jsonl` des profils `CLAUDE_CONFIG_DIR`, `~/.claude` et `~/.claude-*` (hors `.bak`, `.backup`, `.old`). Un dossier encodé n'est qu'un préfixe ambigu : le `cwd` lu dans le fichier doit être le dépôt ou un de ses sous-dossiers. Les exécutions non interactives (`entrypoint` autre que `cli`) sont écartées : ce sont les tâches, plans, relectures et configurations de Sillage lui-même. 30 sessions au plus, de moins de 60 jours, les plus récentes d'abord ; un fichier n'est relu que si sa taille ou sa date change.

```
ClaudeSession { "id": "9a16…", "repoName": "api", "cwd": "/abs/path", "title": "...", "lastPrompt": "...",
                "branch": "main", "startedAt": "...", "updatedAt": "...", "active": true,
                "promptsCount": 15, "prompts": ["..."], "configDir": "/home/u/.claude-perso",
                "resumeCmd": "cd '/abs/path' && CLAUDE_CONFIG_DIR='…' claude --resume 9a16…" }
// title : ai-title ou custom-title de Claude Code, sinon la première demande. active : fichier
// écrit il y a moins de 3 minutes. prompts : les 8 dernières demandes tapées (hors retours d'outils
// et commandes internes).
```

Sillage ne reprend pas ces sessions et n'en fait pas des tâches d'office : elles n'ont ni worktree ni diff à relire. L'UI propose de copier la commande de reprise, ou d'en faire un chantier (une tâche neuve, pré-remplie avec leurs dernières demandes). La modale de livraison prévient quand une session est active dans le projet.

### Configuration automatique

Un agent en lecture seule (mêmes garanties que la planification : `planAllowedTools` pour claude, sandbox `read-only` pour codex) lit chaque dépôt du projet, l'un après l'autre (10 minutes au plus par dépôt), et propose la commande de vérification, la commande et l'URL de recette (avec `$SILLAGE_PORT`) et les profils de permissions. **Rien n'est enregistré par cette route** : l'UI montre la proposition, « Reprendre ces valeurs » remplit le brouillon des réglages (les trois panneaux qu'elle remplit portent la section : Vérification, Recette, Permissions), et c'est l'enregistrement ordinaire (`PATCH /api/projects/{id}`) qui écrit.

`permissionProfiles` est l'union de ce que propose l'agent et des piles que Sillage lit lui-même à la racine de chaque dépôt (`detectPermissionProfiles` : `package.json` et les lockfiles npm/pnpm/yarn/bun → `node`, `go.mod`/`go.work` → `go`, `composer.json` → `php`, `pyproject.toml`/`requirements.txt`/`setup.py`/`setup.cfg`/`Pipfile`/`tox.ini` → `python`, `Gemfile`/`Rakefile`/`*.gemspec` → `ruby`, `Cargo.toml` → `rust`) : un dépôt node propose le profil node même quand l'agent n'y a trouvé aucune commande. Cinq profils ne se déduisent jamais d'un fichier : `docker` (le démon Docker vaut un accès root sur la machine, l'agent ne le propose que si une commande appelle docker, docker compose ou act), `browser` (un navigateur a le réseau et, lancé sans `--user-data-dir`, le profil de l'utilisateur ; l'agent ne le propose que si une commande pilote playwright ou cypress), `web` (un accès sortant est aussi un canal de fuite : l'agent ne le propose jamais, il ne figure pas dans la liste qui lui est donnée), `git` et `gh`, qui ne décrivent pas une pile mais ce qu'on accepte de confier à un agent. La commande de vérification s'exécute après chaque tâche, et les fichiers lus par l'agent peuvent avoir été écrits par n'importe qui : une commande que personne n'a relue ne s'exécute jamais.

### Vigie

La Vigie surveille les PR et issues GitHub des projets qui l'ont activée (`Project.watch.enabled`, coupée par défaut) et fait relire chaque nouvel élément par un agent **avant** d'en parler à l'humain : il ne reçoit pas « une PR est arrivée » mais un verdict d'une phrase, une priorité et une revue rédigée.

**Rien n'est écrit sur la forge.** Sillage lit GitHub avec `gh` (`pr list`, `issue list`, `pr diff`) et n'y poste jamais rien : ni revue, ni commentaire, ni label. Le verdict et la revue restent dans `state.json` ; l'UI propose de copier les commentaires proposés, c'est l'humain qui la publie, hors de Sillage.

**Le code d'une PR n'est jamais exécuté ni extrait.** L'agent reçoit le diff en texte et lit le dépôt local tel qu'il est. Lancer les tests d'une PR venue d'un fork reviendrait à exécuter le code d'un inconnu sur le poste.

- Relève toutes les 10 minutes (première 20 s après le démarrage), plus à l'activation d'un projet et sur `POST /api/watch/check`. Sans projet surveillé, aucun appel à `gh`.
- Ne remontent que les éléments ouverts, non brouillons, créés au plus 30 jours avant l'activation (`since`). Au plus 5 nouveaux par dépôt, type et relève, au plus 10 analyses par relève, une à la fois : un dépôt très actif est absorbé sur plusieurs relèves.
- Un élément ne remonte qu'une fois (clé projet, dépôt, type, numéro), même classé. Une PR qui reçoit de nouveaux commits ne repasse pas en analyse.
- **Les PR sorties de Sillage ne sont pas relues.** Une PR dont la tête est la branche d'un chantier du projet (livrée ou adoptée, hors fork), ou dont l'URL est celle d'une branche de chantier, n'entre pas dans la Vigie et ses commentaires n'y relancent rien : le chantier la suit. De même une branche `sillage/ws-…` du compte `gh` de la machine, quand le chantier a été supprimé. Un signal déjà enregistré pour une telle PR passe `handled` (avec le `cardId`), ou `dismissed` sans chantier, à la relève suivante.
- **La discussion est suivie.** La relève lit aussi les commentaires (et les revues d'une PR). Un message d'un tiers plus récent que `seenCommentAt` remet le signal en file, même classé (sauf `handled` ou en cours d'analyse), avec `newComments` ; l'analyste reçoit la discussion (encadrée `<untrusted>`) et son verdict précédent, et répond d'abord aux nouveaux messages. Les messages du compte `gh` de la machine (`gh api user`) et des robots (`[bot]`) ne relancent rien, mais mettent la discussion à jour. Dans le prompt, les messages de ce compte sont marqués comme ceux du mainteneur : dès qu'il en existe un, la relecture est une relecture de suivi (dire si chacun de ses derniers retours est traité, puis seulement ce qui bloque encore, sans revenir sur ce qu'il a tranché). La revue proposée est courte : cinq points au plus, les bloquants d'abord. `PATCH /api/signals/{id}` `{status:"queued"}` relance la relecture d'un signal prêt (bouton « Relire de nouveau » de la fiche). Un élément antérieur à `since` entre dans la Vigie s'il vient d'être commenté par un tiers. Un signal antérieur à ce suivi prend la discussion telle quelle au premier passage, sans relance.
- **Veille d'entretien.** Une fois par semaine par projet surveillé (`watch.upkeepAt`), après les analyses, l'analyste lit chaque dépôt en lecture seule et rend au plus trois constats (`{"findings":[{"title","priority","verdict","details"}]}`) : version de langage ou de framework publiée mais non déclarée ou non testée, version minimale en fin de vie, CI dépréciée, contrainte qui bloque une majeure. Sillage lui fournit les cycles de vie publiés par **endoflife.date** (GET `https://endoflife.date/api/<produit>.json`, en cache un jour) pour les technologies repérées dans les manifestes (`composer.json`, `go.mod`, `package.json`, `pyproject.toml`…), parce qu'un modèle ignore ce qui est sorti après sa date de coupure. Chaque constat devient un signal `upkeep` ; un constat de même titre pour le même dépôt n'est jamais recréé, même classé. Comme un modèle reformule, l'analyste reçoit aussi les 40 derniers constats du dépôt avec leur sort (proposé, classé, pris en chantier, livré) et les chantiers en cours du projet, avec la consigne de ne pas y revenir sans fait nouveau ; un constat dont `sameAs` désigne un constat du même dépôt est écarté. Il lit la branche de destination (`Delivery.target`, sinon la branche par défaut) relue par `git fetch origin` et extraite dans un worktree jetable (`worktrees/.upkeep-<projectId>-<repo>/`), pas la branche extraite dans le dépôt ; repli sur le dépôt si l'extraction échoue. 10 minutes au plus par dépôt.
- **Veille d'écosystème.** Un projet surveillé peut suivre jusqu'à 12 sources (`watch.sources`, voir `Source`). Une fois par jour et par source, après la veille d'entretien, Sillage fait le GET lui-même (rien du projet n'est envoyé), réduit la réponse en texte selon le genre, et compare son empreinte à `lastHash` : inchangée, aucun agent n'est lancé. La **première** relève d'une source enregistre l'empreinte sans analyser, sinon toute l'archive d'un blog remonterait d'un coup. Au changement, l'analyste lit le texte (tronqué à 12 000 caractères, encadré `<untrusted>`) dans le premier dépôt du projet et rend au plus deux constats, au même format que la veille d'entretien, avec la consigne de ne dire que ce que la publication change **pour ce projet** et de ne rien rendre sinon. Chaque constat devient un signal `ecosystem` (`decision: "watch"`, créé `ready`) ; un constat de même titre pour la même source n'est jamais recréé, même classé, et les constats déjà rendus sont passés à l'analyste. Au plus 3 sources analysées par relève, tous projets confondus ; 10 minutes au plus par source ; un projet sans dépôt n'est pas relevé. Une erreur de relève reste sur la source (`lastError`) et n'arrête pas les autres.
- **Documents.** Un projet surveillé peut suivre jusqu'à 6 dossiers de documents (`watch.folders`, voir `DocFolder`) : une spec de client, les comptes rendus d'une équipe, une base de connaissances exportée. Un dossier Google Drive, Dropbox, OneDrive, iCloud ou Nextcloud synchronisé sur la machine est un dossier local comme un autre, et c'est le seul connecteur : **aucune API de fournisseur n'est appelée**, donc aucun OAuth, aucun jeton, aucune dépendance, et le même adaptateur couvre les cinq. Toutes les six heures, après la veille d'écosystème, Sillage parcourt le dossier (trois niveaux de profondeur, les dossiers cachés et `node_modules` écartés, les liens symboliques non suivis, 500 fichiers au plus, les extensions de `ext`, 512 Kio par fichier) et compare l'empreinte de chaque document à `seen`. La **première** relève d'un dossier enregistre les empreintes sans analyser, sinon brancher un Drive de deux cents notes les remonterait toutes. Les empreintes sont enregistrées **avant** toute analyse : un agent qui échoue ne fait pas relire le même document à chaque relève. Au changement, l'analyste lit le document (tronqué à 12 000 caractères, encadré `<untrusted>` : un document est écrit par n'importe qui) dans le premier dépôt du projet et rend au plus deux constats, au format de la veille d'entretien, avec la consigne de ne dire que ce que le document exige **du code** et de ne rien rendre quand il décrit ce qui existe déjà. Chaque constat devient un signal `document` (`decision: "watch"`, créé `ready`), et les constats déjà rendus pour ce dossier (20 au plus) sont passés à l'analyste. Au plus 2 documents analysés par relève, tous projets confondus ; 10 minutes au plus par document ; un projet sans dépôt n'est pas relevé. Une erreur (dossier démonté, par exemple) reste sur le dossier (`lastError`) et n'arrête pas les autres. **Sillage n'écrit jamais dans un dossier suivi.**
- **Erreurs de production.** Un projet surveillé peut brancher jusqu'à six moniteurs de production (`watch.monitors`, voir `Monitor`), de trois genres qui cohabitent parce qu'ils ne disent pas la même chose :
  - `sentry` : les erreurs **non résolues** des dernières 24 h (`GET /api/0/organizations/<org>/issues/`, l'endpoint d'organisation que Sentry recommande, les 25 plus actives, filtrées sur `scope` côté Sillage), les plus bruyantes d'abord. Jeton : `SILLAGE_SENTRY_TOKEN`.
  - `cloudwatch` : les alarmes en état `ALARM` (`aws cloudwatch describe-alarms --state-value ALARM`, 25 au plus, préfixe de nom `scope`, `region` et `profile` passés tels quels), les dernières basculées d'abord. Aucun jeton : la commande `aws` déjà installée porte les identifiants, et Sillage n'appelle qu'un seul verbe, en lecture. Un accès isolé se règle par l'enveloppe (`preCmd`, `awsCmd`, `postCmd`) : la relève passe alors par `sh -c`, `preCmd` d'abord (son `export` vaut pour l'appel, un échec arrête tout), `awsCmd` à la place du mot `aws`, `postCmd` ensuite même en cas d'échec (dans un sous-shell, son code de sortie est ignoré). Le `stdout` ne porte que le JSON, l'enveloppe écrit sur `stderr`. **La lecture seule n'est alors plus garantie par la forme de la commande** mais par ce que l'utilisateur a écrit, exactement comme `checkCmd` : une requête authentifiée peut déjà faire exécuter une commande de vérification.
  - `uptimerobot` : les moniteurs « down » et « seems down » (`POST /v2/getMonitors`, clé dans le corps, jamais dans l'URL), les pannes franches d'abord. Clé : `SILLAGE_UPTIMEROBOT_KEY`.

  Une fois par heure et par moniteur, avant la veille d'entretien. Les jetons viennent de l'environnement du serveur, jamais de `state.json` ni du corps d'une requête : sans celui qu'un genre demande, la relève ne part pas et le dit (`lastError`). Chaque signal nouveau (au-dessus de `minEvents` pour Sentry) est lu par l'analyste dans le premier dépôt du projet (titre, chiffres et raison encadrés `<untrusted>` : un message d'erreur contient ce qu'un utilisateur a tapé), avec `git log` et `git show` pour dire si c'est une régression, et devient un signal `incident` (`decision: "fix"`, créé `ready`) ; des utilisateurs touchés relèvent une priorité `normal` en `high`. L'analyste sait qu'une alarme ou une panne peut n'avoir aucune cause dans le code, et doit le dire plutôt qu'inventer une correction. Une référence déjà suivie ne revient jamais, même classée ; un signal qui quitte la liste relevée passe `closed` et se range dans « Livré », mais cette fermeture automatique ne concerne que les signaux du genre relevé, et s'éteint quand un projet a deux moniteurs du même genre (la liste de l'un ne dit rien de l'autre). Au plus 3 analyses par relève, tous projets et tous moniteurs confondus ; 10 minutes au plus par signal ; un projet sans dépôt n'est pas relevé. **Rien n'est écrit chez le fournisseur** : Sillage ne résout, n'assigne et ne commente rien.
- **Mesures locales.** À chaque livraison réussie d'une branche de chantier, Sillage prend un point sur le dépôt livré, en tâche de fond : le churn des 90 derniers jours lu dans `git log --numstat --no-merges` (commits, lignes changées et auteurs par fichier), et la taille actuelle des dix fichiers les plus travaillés. Les points vivent dans `<dataDir>/metrics/<projectId>.json` (60 au plus, les plus anciens tombent), jamais dans `state.json`, qui est relu et réécrit en entier à chaque sauvegarde. **Aucun outil externe n'est appelé** : les adaptateurs AST Metrics et PhpMetrics attendent que leur format de sortie machine soit vérifié, une mesure fausse valant moins que pas de mesure (même règle que le plan de relecture, dont la sortie n'est jamais parsée). Dans la relève de la Vigie, en dernier, un fichier qui franchit **les deux** seuils (8 commits sur la fenêtre **et** 400 lignes) est lu par l'analyste, qui dit s'il y a quelque chose à en faire : `decision: "ok"` ne crée aucun signal (un routeur long et très modifié est à sa place), sinon un signal `metric` (`decision: "refactor"`, créé `ready`). Au plus un constat par relève et par semaine et par projet ; un fichier déjà signalé ne revient jamais, même classé.
- **État du portefeuille.** Une fois par jour, après tout le reste, l'analyste d'un espace qui a au moins un projet surveillé écrit trois phrases : ce qui a bougé, ce qui dérive (une tâche en revue depuis 4 jours ou plus est annoncée avec son âge), et la décision du jour. Il ne lit **aucun fichier et ne lance aucune commande** : Sillage lui donne un relevé construit depuis son propre état (chantiers livrables, tâches en revue, tâches immobiles, agents au travail, constats prioritaires, au plus cinq éléments par catégorie), encadré `<untrusted>` parce qu'il porte des titres de pull requests et d'issues écrits par des tiers. Le texte est nettoyé de ses titres, puces et blocs de code, borné à 600 caractères, et remplace la phrase calculée de l'accueil tant qu'il a moins de 36 h. Un seul espace par relève ; un seul texte vivant par espace, le précédent est écrasé. Événement SSE `pulse`.
- Analyse : mêmes garanties de lecture seule que le plan de tâches (allowlist figée pour claude, `--sandbox read-only` pour codex, fake simulé, aucun autre CLI). Le texte externe (titre, corps, labels, diff) est encadré de balises `<untrusted>` que le texte lui-même ne peut pas refermer, avec la consigne de le traiter comme une donnée. Réponse attendue : un objet JSON `{"decision","priority","verdict","review"}`, lu comme le plan (dernier objet exploitable). `review` est toujours en anglais, parce qu'il est destiné à GitHub ; `verdict` est en anglais si `settings.lang` vaut `en`, en français sinon.
- Un signal en `analyzing` au redémarrage repasse en `queued`. Un projet dont la Vigie est coupée garde ses signaux en file sans les analyser.
- Chaque relève et chaque analyse laisse une ligne au journal (`watch.log`), affiché dans l'onglet de configuration : une Vigie muette doit pouvoir dire ce qu'elle a lu et pourquoi elle l'a écarté. La date de la dernière vérification est dans l'infobulle du bouton qui la relance.
- Les signaux actifs d'un projet sont des lignes de sa liste, dans le groupe de qui a la main (les agents pendant l'analyse, vous ensuite) ; pas de bloc à part.
- Une PR hors fork porte « Confier à un agent » sur sa fiche : la création de tâche s'ouvre pré-remplie avec la revue, et le chantier travaille sur la branche de la PR (voir « Partir d'une pull request existante »).
- **Les connecteurs se règlent par projet, pas dans la Vigie** : l'onglet « Connecteurs » des réglages du projet porte les sources de veille, les dossiers de documents et les moniteurs de production, dans cet ordre. L'onglet « Configurer les projets à surveiller » de la Vigie garde ce qu'elle décide (surveiller ou non, l'analyste, l'entretien, le journal) et un lien « Connecteurs » par projet surveillé. Ces trois blocs n'attendent pas le bouton Enregistrer de la modale : chacun a son geste et son appel, comme les dépôts.
- Une issue, un constat d'entretien ou un constat de veille se transforme de deux façons, sur la fiche : « Confier à un agent » (action principale) ouvre la création de tâche pré-remplie, et le signal passe `handled` à la création ; « En faire un chantier » crée une carte dont le contexte porte le constat (`POST /api/cards` avec `contextPrompt`), marque le signal `handled` avec ce `cardId`, puis ouvre la planification pour découper le travail. Aucun agent ne démarre sans validation.
- Notification système (API Notification du navigateur, contexte sécurisé, sur permission explicite) quand un signal passe à `ready` avec une priorité autre que `low`, sauf si l'onglet est visible sur l'écran de la Vigie.


Un signal s'ouvre comme un chantier : la fiche `#/p/{projectId}/s/{signalId}` montre le jugement et ses actions, la revue ou la réponse proposée en entier, puis la description écrite par l'auteur (rendue échappée, c'est du texte externe). La référence `repo#n` est partout un lien vers GitHub. Une relecture a 15 minutes (`signalAnalysisTimeout`), plus que la planification : un gros modèle dépasse les 5 minutes de `planTimeout` sur une PR ordinaire.
### Plan de tâches

`POST /api/cards/{id}/plan` demande à un agent de découper un chantier en une succession de tâches. **La route ne crée rien** : elle rend une proposition (`PlanResponse`), l'humain la relit, la corrige, en retire ce qu'il ne veut pas, puis crée les tâches lui-même par `POST /api/tasks`. Sillage ne lance jamais un agent sur une tâche que personne n'a validée, et un plan ne fait pas exception.

**La planification est en lecture seule**, garanti par Sillage et non par la bonne volonté du modèle. C'est nécessaire parce qu'un planificateur ne tourne pas dans la branche jetable d'une tâche relue avant sortie : il lit le worktree de la branche du chantier s'il existe déjà pour ce dépôt, et le dépôt du projet lui-même sinon (planifier avant la première tâche est le cas courant, et créer une branche de chantier pour une simple lecture n'aurait pas de sens). Rien de ce qu'il écrirait ne passerait donc par une revue. D'où :

- `claude` : allowlist figée `planAllowedTools` (`Read,Glob,Grep` et les seules commandes git de lecture), sans `Edit` ni `Write`, plus le refus figé `claudeDeniedTools` (voir « Outils autorisés aux agents »).
- `codex` : `--sandbox read-only`, en dur. `SILLAGE_CODEX_SANDBOX` n'est **pas** consulté : ce réglage existe pour élargir les droits d'écriture d'une tâche, ce dont un plan n'a aucun besoin. Sur une machine où le sandbox de codex ne démarre pas (AppArmor, voir « Santé des agents »), planifier avec codex échoue comme n'importe quelle tâche codex.
- `fake` : réponse simulée, sans process externe, pour éprouver le flux sans coût.
- Tout autre CLI (`copilot`, `agy`, `kiro`) : 400 `"this agent cannot plan"`. Sillage n'y pose pas lui-même de cran d'arrêt en écriture, et un plan ne vaut pas d'y renoncer.

Le prompt de planification porte le titre du chantier, le contexte du projet et celui du chantier (mêmes blocs que pour une tâche, voir « Modèles »), les précisions facultatives de l'humain (`prompt`), et demande une réponse terminée par un seul objet JSON `{"steps":[{"title","prompt"}]}`. La langue n'est pas imposée par un réglage : elle est alignée sur celle du titre du chantier.

Lecture de la réponse : le serveur cherche l'objet JSON dans le texte de l'agent, en tentant chaque accolade ouvrante et en gardant le **dernier** objet exploitable (les CLI encadrent leur JSON de prose ou de barrières ```` ```json ````, et certains modèles recopient d'abord l'exemple du prompt). La proposition est ensuite mise aux normes : les étapes sans titre tombent, un titre est tronqué à 120 caractères, le plan est plafonné à 8 étapes. Tronquer plutôt que refuser, un plan presque bon restant éditable ; un plan vide, en revanche, est un échec (502).

Côté UI, la succession se traduit par le chaînage déjà existant : les tâches sont créées dans l'ordre, chacune avec `waitsForTaskId` sur la précédente (voir « Démarrage différé d'une tâche »), donc **seule la première démarre un agent**. Le chaînage est une case à cocher, décochable : sans elle, toutes les tâches partent en même temps.

### Import d'une issue GitHub

`GET /api/projects/{id}/issues` liste les issues **ouvertes** d'un dépôt du projet, via `gh issue list --state open --limit 50 --json ...` lancé dans le dépôt (timeout 20 s). Même philosophie que le plan de tâches : **la route ne crée rien**. Elle rend une liste, l'humain en choisit une, et cette issue ne fait que **pré-remplir le formulaire de création de tâche** (titre, consigne, dépôt visé), qu'il relit et corrige avant que le moindre agent démarre.

**Aucune écriture, ni côté Sillage ni côté forge.** Ni commentaire, ni assignation, ni fermeture, ni maintenant ni plus tard : importer une issue est une lecture, et la seule action sortante du produit reste la livraison d'un chantier. Une tâche créée depuis une issue est une tâche ordinaire ; rien ne remonte à GitHub quand elle est acceptée.

- `q` est passé à `--search` : les qualificatifs GitHub habituels y marchent (`label:bug`, `author:...`) comme du texte libre. Aucune interprétation côté Sillage.
- La liste est plafonnée à 50 issues (`issueListLimit`) : au-delà, ce n'est plus une liste qu'on parcourt des yeux, et c'est la recherche qui va chercher plus loin. L'UI dit le plafond quand il est atteint.
- Le `body` de chaque issue est renvoyé dans la liste (une seule requête, pas de second appel à la sélection), tronqué à 4000 caractères (`issueBodyMax`).
- Les entrées inexploitables (sans numéro, sans titre) sont écartées plutôt que de faire échouer la liste. Une sortie qui n'est pas du JSON de liste, en revanche, est une erreur (502) : une liste vide se lirait comme « aucune issue ouverte ».
- 502 couvre tout ce qui vient de l'extérieur : dépôt qui n'est pas sur github.com, `gh` absent du PATH, non authentifié, expiré, en échec. `Project.githubRepos` sert à ne proposer l'import que là où il a un sens ; l'absence de `gh` n'est pas cachée, elle est dite au moment du clic (même parti pris que `deliveryWarning`).

### Lecture d'une tâche : `updatedAt` inchangé

### Revue d'une tâche

Une tâche à relire porte deux faits indépendants, chacun attaché à une empreinte du travail.

```
Check      { "kind": "read", "label": "go test ./...",
             "ok": false, "reason": "exit 1" | "timeout" | "error: ..." | "over 20m",
             "output": "...fin de la sortie (12 Kio max, succès compris)...",
             "sha": "1b66ab97ce0bf17c", "at": "...", "durationMs": 4210 }
             // kind : absent pour la commande de vérification du projet ; "read" pour le
             // plan de relecture de cribelo, dont output est un texte à lire et non une
             // trace d'échec (voir « Fabrique ») ; "compliance" pour les règles de
             // conformité du projet (voir « Conformité »), dont reason vaut "n to fix".
TaskReview { "verdict": "approved" | "changes", "sha": "1b66ab97ce0bf17c", "at": "..." }
```

- `workSha` est l'empreinte du travail de la tâche : le diff du worktree (non commité compris) depuis son point de départ sur la branche du chantier, lignes `index` et en-têtes de hunk ignorés. Un rebase sans conflit la conserve. Relue à chaque fin d'exécution, après un rebase automatique, à chaque vérification et à chaque verdict.
- La vérification projet (`Project.checkCmd`, `sh -c` dans le worktree, délai de 10 min) tourne **en tâche de fond** : à la fin de chaque exécution d'agent (la tâche passe en `review` sans l'attendre), après un rebase automatique réussi, et sur `POST /check`. Elle est annulée sans écrire de résultat quand un agent repart, qu'un rebase commence, qu'on accepte, refuse ou supprime la tâche.
- Un `Check` ou un `TaskReview` dont le `sha` diffère de `workSha` est **périmé** : le code a changé depuis. L'UI redemande la vérification ou la relecture.
#### Conformité

`Project.compliance` liste les familles de règles relues sur le travail de chaque tâche : `"a11y"` (accessibilité), `"licenses"` (licences des dépendances), `"privacy"` (données personnelles). Vide par défaut, et une famille inconnue est écartée à l'enregistrement (`PATCH /api/projects/{id}` `{compliance: [...]}`) plutôt que refusée : c'est une liste de cases cochées.

Réglée, elle ajoute une porte `Check` de `kind: "compliance"` au même passage que la vérification du projet, après elle. Un agent **autre que celui de la tâche** (l'analyste de la Vigie du projet, sinon le premier agent capable de lecture seule) relit le diff du travail en lecture seule, avec les seules familles actives dans son prompt, et rend `{"findings":[{"family","file","what"}]}`, cinq au plus. `output` est le rapport rédigé, `ok` est vrai quand la liste est vide, `reason` vaut `"n to fix"` sinon. Un agent indisponible ou muet rend une porte **verte** avec la raison dans `output` : un modèle en panne ne déclare pas un travail non conforme. Délai de 5 minutes, diff tronqué à 30 000 caractères, aucune porte s'il n'y a pas de diff.

Un manquement n'arrête rien et ne déclenche **jamais** de reprise automatique (`maybeRepair` ne regarde que les portes d'exécution) : il s'affiche avec les autres vérifications et empêche l'acceptation automatique de la fabrique, qui exige toutes les portes vertes sur l'empreinte courante.

- L'UI montre les étapes en ligne : Vérification, Relecture, Recette (seulement si le dépôt de la tâche a une `previewCmd`), Décision. L'étape qui attend est la première dans cet ordre qui n'est pas acquise ; une vérification non configurée ou en cours ne bloque pas. L'étape ouverte (par défaut celle qui attend) est surlignée ; son titre, son détail, ce qu'il faut faire et ses boutons s'affichent au pied de la carte. Les autres se cliquent pour s'ouvrir.

`POST /api/tasks/{id}/read` (ouverture d'une tâche) ne met jamais à jour `updatedAt` (variante dédiée `Store.MarkTaskRead`, distincte de la mutation générique `UpdateTask` utilisée par toutes les autres actions) : une liste de tâches triée par `updatedAt` ne doit pas se réordonner sous le curseur quand on ouvre simplement une tâche pour la lire. Même règle pour `POST /api/projects/{id}/mark-all-read` (`Store.MarkAllTasksReadForProject`) : le menu « ... » d'un projet dans la sidebar, pour débloquer un badge non lu resté bloqué (une tâche déjà ouverte peut redevenir non lue côté serveur si l'agent termine pendant qu'elle est affichée).

### Liens épinglés de projet

`Project.links` : au plus 12 liens, http(s) uniquement (400 sinon, `file://` et tout autre schéma refusés). Pour chaque lien envoyé sans `title`, le serveur tente de récupérer le `<title>` de la page à l'enregistrement (POST ou PATCH) : GET avec timeout global de 5 s, lecture plafonnée à 64 Ko, redirections suivies uniquement si elles restent en http(s) (au plus 5). Cette récupération est best-effort et ne bloque ni n'échoue jamais l'enregistrement : en cas d'échec (timeout, erreur HTTP, page sans `<title>`, hôte injoignable...), `title` devient le nom d'hôte de l'URL.

### Outils autorisés aux agents

Un agent claude tourne avec une liste d'outils autorisés : tout ce qui n'y figure pas est refusé, sans invite possible puisque le CLI tourne en mode non interactif. Cette liste se compose de quatre couches, dans cet ordre.

1. **Le socle**, figé dans le binaire : lecture et écriture de fichiers, recherche, les commandes shell de base et le git en lecture (`status`, `diff`, `log`, `show`) plus `add` et `commit`, pour que l'agent commite lui-même selon les conventions du projet (`git commit --amend` est refusé : sur une tâche encore sans commit, il réécrirait la pointe du chantier). Ce socle ne contient que ce qui ne dépend d'aucun langage : git n'est pas un choix de stack ici mais le modèle même du produit, où toute tâche vit dans un worktree. Aucune commande de build, de test ou de format n'y figure, quel que soit le langage : elles vont toutes dans les couches 2 et 3. Il ne sort pas non plus de la machine : `WebFetch`, `WebSearch`, `curl` et `wget` sont dans le profil `web`, donc absents tant que personne ne l'a coché.
2. **`Project.permissionProfiles`**, choisi explicitement par l'humain parmi `git`, `gh`, `ruby`, `node`, `php`, `python`, `go`, `rust`, `docker`, `browser` et `web`. Chaque profil développe une allowlist lisible (`bundle`/`rake`, `npm`/`yarn`, `php`/`composer`, `pytest`/`uv`, etc.) et, pour les chaînes de langage, prépare les variables de cache correspondantes. `git` élargit le git du socle au travail local sur la branche de la tâche (`rebase`, `merge`, `cherry-pick`, `reset`, `restore`, `stash`, `rm`, `mv`, `fetch`, et des lectures fines : `blame`, `grep`, `rev-parse`, `reflog`…) ; jamais de push, d'amend, de changement ou de suppression de branche, et `git rebase --exec`/`-x` est refusé. `gh` est en **lecture seule** (`pr view/list/diff/checks/status`, `issue view/list/status`, `run view/list/watch`, `workflow`/`release` `list`/`view`, `repo view`, `search`, `status`) : il remplace, dans le refus, `Bash(gh:*)` par le refus explicite de toutes les sous-commandes d'écriture, `gh api` et `gh browse` compris. `docker` autorise `docker` (donc `docker compose`), `docker-compose` et `act`, et refuse les sorties vers un registre (`push` sous toutes ses formes connues, `login`, `logout`, `trust`, `context`, `plugin install`, `build --push`) ; l'accès au démon Docker équivaut à un accès root à la machine, ce profil sort donc l'agent de son worktree, et un `--push` placé après d'autres options d'un build échappe au refus par préfixe. `browser` autorise les lanceurs de navigateur (`playwright`, `npx playwright`, `cypress`, `npx cypress`, `chromedriver`, `chrome-headless-shell`) et les binaires `chrome`, `chromium`, `chromium-browser`, `google-chrome` et `google-chrome-stable`, refuse `playwright install-deps` (paquets système installés avec sudo), et range les navigateurs téléchargés dans le cache de la tâche (`CYPRESS_CACHE_FOLDER`, `PLAYWRIGHT_BROWSERS_PATH`, `PUPPETEER_CACHE_DIR`) ; un navigateur a le réseau, et lancé sans `--user-data-dir` il ouvre le profil par défaut de l'utilisateur, avec ses sessions, ce qu'aucun refus par préfixe ne peut empêcher. `web` est le seul profil qui ouvre Internet à l'agent lui-même : `WebFetch` et `WebSearch`, plus `curl` et `wget` pour une API ou un téléchargement. Une requête sortante emporte ce que l'agent veut bien y mettre, et aucun refus ne distingue la lecture de l'envoi : le refus se borne donc aux formes d'envoi qu'un préfixe attrape (`-X POST`/`PUT`/`PATCH`/`DELETE`, `--request`, `-d`/`--data`, `-F`/`--form`, `-T`/`--upload-file`, `--post-data`/`--post-file`/`--method` de wget) et aux deux options qui liraient les arguments de curl dans un fichier (`-K`, `--config`) ; des options placées dans un autre ordre, ou un `| sh`, lui échappent. Les profils ne concernent que les agents claude. Sillage ne détecte et n'active jamais un profil depuis le contenu du dépôt.
3. **`Project.allowedTools`**, saisi par l'humain pour les commandes qui ne rentrent pas dans un profil. Même niveau de confiance que `checkCmd` et `previewCmd` : aucune commande n'est lue depuis un fichier du dépôt, puisque ces fichiers sont écrits par les agents.
4. **Le refus figé**, également dans le binaire et appliqué après les autres couches : tout ce qui peut pousser (`git push`, `gh`, `glab` ; avec le profil `gh`, les seules écritures de `gh`) et l'édition des fichiers qui pilotent l'agent lui-même (`.claude/settings*.json`, hooks). Le refus l'emporte toujours sur l'autorisation, donc aucun profil ni aucune saisie dans `allowedTools` ne peut ouvrir ces portes.

Cette dernière couche est ce qui rend le champ défendable : elle attrape la maladresse, pas la détermination (une entrée `Bash(sh:*)` contournerait tout). Le confinement réel reste inchangé : worktree dédié, branche jetable, revue humaine, et `Ship` comme unique action sortante.

Migration : les projets antérieurs au champ (`allowedTools` absent du `state.json`) reçoivent au chargement la chaîne Go qui vivait dans le socle (`go build`, `go test`, `go vet`), pour garder exactement leur comportement d'avant la mise à jour. Une liste vide mais présente est un choix de l'utilisateur et n'est jamais réamorcée. Un projet créé après la mise à jour démarre donc à vide, et déclare ses commandes au premier refus.

Quand un outil est refusé, un Message marqueur est ajouté au fil de la tâche (`author="agent"`, `authorName=""`, texte figé `"[tool-denied:<outil demandé>]"`), suivi de l'événement SSE `message`. Sans lui, un refus reste invisible : l'agent s'excuse, contourne, et l'humain constate seulement une tâche qui a pris trois tours de plus. Le frontend affiche une ligne système localisée qui nomme l'outil et renvoie vers les réglages du projet. C'est ce marqueur qui apprend à l'utilisateur quoi mettre dans `allowedTools` ; sans lui, le champ n'est découvrable qu'en lisant un transcript.

Les autres adaptateurs ne consomment pas `Project.allowedTools`. Ils reçoivent en revanche l'environnement de cache des profils. Codex ajoute chaque cache sélectionné à son sandbox `workspace-write` ; les autres gardent leurs propres politiques headless (voir `SPEC-BACKEND.md`).

Les caches vivent dans `<dataDir>/package-cache/<taskId>/<profil>/`, jamais dans le worktree : ils ne polluent donc pas le diff. Ils sont propres à une tâche pour qu'un agent ne puisse pas altérer le toolchain d'une autre tâche, mais survivent aux tours successifs de cette tâche. Ruby fixe notamment `BUNDLE_PATH`, `BUNDLE_BIN`, `BUNDLE_APP_CONFIG`, `BUNDLE_USER_CACHE` et `GEM_HOME`, ce qui empêche Bundler/RubyGems de retomber sur `/usr/local/bin`. PHP fixe `COMPOSER_HOME` et `COMPOSER_CACHE_DIR`, et expose les outils Composer globaux depuis ce dossier isolé. Le cache est effacé dès que la tâche est acceptée, refusée ou supprimée (après l'arrêt effectif de son process si nécessaire) ; une tâche rouverte en reconstruit un. Au démarrage, le serveur efface aussi les caches restés sans tâche ou dont la tâche est tranchée.

### Réassignation d'une tâche à un autre agent

`PATCH /api/tasks/{id} {agentId}` : refusé si la tâche est `running` (l'interrompre d'abord via `/interrupt`) ou si l'agent est inconnu. Effets : `task.agentId` change, `task.sessionId` est vidé (le nouvel agent ne peut pas reprendre la session CLI de l'ancien), et un Message est ajouté au fil avec `author="agent"`, `authorName=""` et un texte figé `"[reassigned:<agentId>]"` : le frontend détecte ce marqueur et affiche une ligne système localisée (`author`/`authorName` volontairement neutres pour rester i18n-propre côté backend). SSE `task` + `message` + `agents`.

Départ frais : quand la session CLI est vide (lancement initial, ou premier message après une réassignation), le texte envoyé au CLI est préfixé par un rappel minimal : `Task: <title>\n\n<texte>` (pas de préfixe si le texte est vide).

### Renommage d'un chantier ou d'une tâche

Un titre se corrige après coup, des deux côtés : `PATCH /api/cards/{id} {title}` pour un chantier, `PATCH /api/tasks/{id} {title}` pour une tâche. Un titre vide est refusé (`"title is required"`), les espaces de bord sont retirés.

Ce que le renommage ne fait pas : la branche et le worktree sont dérivés du titre **à la création** (`sillage/ws-<ref>-<slug>` pour un chantier, `sillage/<ref>-<slug>` pour une tâche) et ne bougent plus. Les renommer reviendrait à déplacer le sol sous un agent qui travaille, et à réécrire un historique déjà publié dans le cas d'une branche de chantier poussée. Le titre n'est que l'intitulé lu par l'humain, plus le rappel `Task: <title>` d'un départ frais.

Un renommage de tâche ne touche pas `updatedAt` (corriger un titre n'est pas un travail de la tâche : la liste ne doit pas sauter sous le curseur) et n'écrit rien dans le fil. SSE `task`. Côté chantier, `PATCH /api/cards/{id}` met `updatedAt` à jour comme pour tout changement de la carte, et publie `cards`.

Le chantier implicite suit sa tâche. `POST /api/tasks` avec un `projectId` seul crée un chantier au nom de la tâche, et rien ne le marque comme tel en base : renommer la tâche renomme donc aussi le chantier dont c'est l'unique tâche et dont le titre est exactement l'ancien titre de celle-ci (SSE `cards` en plus de `task`). Sans cela, la boîte de réception et la liste d'un projet, qui affichent le titre du chantier pour une carte d'une seule tâche, garderaient l'ancien nom. Dès qu'une seconde tâche existe, ou que les deux titres ont divergé, le chantier ne bouge plus. L'inverse n'a pas lieu : renommer un chantier ne touche aucune de ses tâches.

Côté UI, les deux renommages vivent dans le menu « ⋯ » de la ligne du chantier et de l'en-tête de la tâche (plus le crayon de la page d'un chantier) : une action qu'on fait une fois ne prend pas la place d'une action fréquente.

### Images jointes à un message

Envoi : `POST /api/tasks/{id}/messages {text, attachments}` (message d'une conversation) ou `POST /api/tasks {…, attachments}` (dès la création d'une tâche), avec `attachments: [{name, mime, data}]` où `data` est le contenu de l'image en base64 (sans préfixe `data:`). Le multipart n'est pas accepté : toute mutation exige `Content-Type: application/json` (protection CSRF).

Limites, refusées en 400 sans rien écrire (les images déjà écrites d'un même message sont retirées) :

- formats acceptés : `image/png`, `image/jpeg`, `image/gif`, `image/webp` (`"unsupported image type"`) ;
- 8 Mo par image (`"image too large"`), 6 images par message (`"too many attachments"`) ;
- base64 invalide ou image vide (`"invalid image data"`, `"empty image"`).

Un message sans texte mais avec au moins une image est valide (l'image vaut instruction) ; un message vide des deux est refusé.

Stockage : le fichier est écrit dans `<dataDir>/attachments/<taskId>/<attId>.<ext>`, en 0600, sous un nom tiré au hasard (`name` n'est qu'une étiquette affichée, jamais un nom de fichier). `state.json` ne garde que le descriptif Attachment. La suppression d'une tâche efface son répertoire d'images.

Transmission à l'agent : le texte envoyé au CLI reçoit, une seule fois, les chemins absolus des images en fin de message (`"Attached images (local files, read them):"` puis une ligne `- <chemin>` par image). L'agent lit les fichiers lui-même ; le Message stocké, lui, garde le texte de l'utilisateur tel quel. Une image jointe pendant qu'un agent travaille suit la file d'attente habituelle (`pending`).

À la création d'une tâche (`POST /api/tasks`), les mêmes chemins s'ajoutent au prompt initial (`Task: <title>` + prompt). Deux différences :

- le prompt initial n'étant pas un Message, les images sont **posées dans le fil** en un Message `author="user"` au texte vide : c'est le seul endroit où l'on peut revoir ce qu'on a remis à l'agent ;
- pour une tâche à démarrage différé (`waitsForTaskId`), elles attendent avec le prompt dans `task.pendingAttachments` (vidé au démarrage réel, comme `pendingPrompt`).

Une image refusée annule la création (400, aucun worktree créé) ; un échec plus tard dans la création efface les images déjà écrites.

Affichage : `GET /api/tasks/{id}/attachments/{attId}` sert l'image (authentification de session comme le reste de l'API). Tout chemin qui sortirait de `<dataDir>/attachments/<taskId>/` est refusé en 404.

Côté UI : Ctrl+V d'une image dans le composeur, ou bouton joindre (trombone) à gauche de la ligne du composeur. Même chose dans la modale de création de tâche (collage dans le titre ou la description, trombone sous la description). Les images en attente s'affichent en vignettes, retirables une par une, et partent avec le message ou la tâche ; « Créer et une autre » repart sans elles. Dans le fil, elles s'affichent en vignettes sous le texte du message ; le clic ouvre l'image en grand.

### Suppressions (tâches, chantiers, projets)

Actions destructives, jamais déclenchées depuis les listes : confirmation double clic côté UI ET `{"confirm":true}` côté API (400 `"confirmation required"` sinon, pour les trois routes).

- `DELETE /api/tasks/{id}` : si la tâche est `running`, l'agent est d'abord interrompu (même mécanique que `/interrupt`/`/cancel` : SIGINT puis SIGKILL après 5 s). La tâche et ses messages sont ensuite supprimés du store. Le worktree est retiré du dépôt d'origine (`git worktree remove --force` puis `worktree prune`), **best-effort** : un échec de ce nettoyage n'empêche jamais la suppression de la tâche. La branche git n'est **jamais** supprimée (elle peut avoir été poussée). SSE : `cards` (compteurs recalculés), `agents`, `tokens`, et un événement dédié `taskDeleted`.
- `DELETE /api/cards/{id}` : cascade sur toutes les tâches du chantier (même traitement individuel que ci-dessus). SSE : `taskDeleted` par tâche supprimée, puis `cards`, `agents`, `tokens`, puis `cardDeleted`.
- `DELETE /api/projects/{id}` : cascade sur tous les chantiers du projet, puis leurs tâches (même traitement individuel). Ne publie que `projectDeleted` : le frontend recharge l'état complet (`GET /api/state`) à réception de cet événement, plus simple et plus sûr qu'une longue série d'événements de cascade.
- Les tokens déjà consommés par les tâches supprimées disparaissent des agrégats (`tokens.global`, `tokens.projects`, `tokens.tasks`) : les compteurs reflètent uniquement l'existant. L'événement `tokens` est republié après toute suppression de tâche (isolée ou en cascade).

### Santé des agents

`Agent.warning` (dans `AgentOut`, jamais `Agent` lui-même : le champ n'existe pas dans le modèle persisté) est recalculé à chaque liste d'agents (`GET /api/state`, événement SSE `agents`) :
- `cli=codex` : si `/proc/sys/kernel/apparmor_restrict_unprivileged_userns` vaut `1` et que `SILLAGE_CODEX_SANDBOX` n'est pas définie → `"codex sandbox is blocked on this machine (AppArmor); see README (SILLAGE_CODEX_SANDBOX)"`.
- `cli=codex`, `cli=claude`, `cli=copilot`, `cli=agy` ou `cli=kiro` : si le binaire correspondant est introuvable dans le PATH (`kiro-cli` pour Kiro) → `"<cli> CLI not found in PATH"`.
- `cli=agy` : si `~/.gemini/antigravity-cli/settings.json` ne permet pas de travailler sans confirmation, fichier absent inclus → `"agy cannot work headlessly with its current permissions; see ~/.gemini/antigravity-cli/settings.json"`. Il faut **les deux** conditions : une politique de commandes qui ne demande rien (`toolPermission` ∈ {`proceed-in-sandbox`, `always-proceed`} ou une règle `command(...)` dans `permissions.allow`) **et** une règle `read_file(...)` et `write_file(...)` couvrant la racine des worktrees (`<dataDir>/worktrees`). Une règle couvre un chemin si sa cible est `*`, le chemin exact, ou un dossier parent ; les motifs (`read_file(<dossier>/*)`) ne comptent pas, la CLI ne les interprète pas.
- `cli=kiro` : si `KIRO_API_KEY` est absente ou vide → `"KIRO_API_KEY is not set for headless Kiro CLI"`. Le mode headless officiel exige cette variable ; Sillage ne la lit jamais au-delà du test vide/non vide, ne l'affiche pas et ne la persiste pas.
- Sinon (ou `cli=fake`) : chaîne vide.

Un seul de ces avertissements se corrige en un clic (`POST /api/agents/{id}/fix-warning`) : la politique d'agy, parce qu'elle n'est qu'une ligne dans un fichier de configuration. Installer une CLI absente, fournir une clé Kiro au processus ou lever une restriction AppArmor demande une action extérieure : ces avertissements restent expliqués, avec commande ou documentation, et Sillage ne les exécute pas.

### Quota des agents

`Agent.quota` (dans `AgentOut`, jamais persisté) reflète le dernier instantané de quota connu chez le fournisseur du cli, quand ce dernier le publie :

- `cli=codex` : après chaque exécution, Sillage lit le fichier de session que codex écrit de son côté (`~/.codex/sessions/AAAA/MM/JJ/rollout-...-<thread_id>.jsonl`, même en mode `codex exec --json` qui ne porte pas cette info sur son flux stdout) et en extrait le dernier `rate_limits` vu : deux fenêtres glissantes, `"5h"` (300 min) et `"week"` (10080 min), chacune avec `usedPercent` et `resetsAt`. C'est un quota de compte OpenAI, donc identique pour tous les agents `cli=codex` (`Store.CodexQuota`, un seul instantané partagé). `quota` reste `null` tant qu'aucune tâche codex n'a encore tourné sur cette instance.
- `cli=claude`, `cli=copilot`, `cli=agy`, `cli=kiro` et `cli=fake` : toujours `null`. Ces adaptateurs ne publient aucune information de quota exploitable ; l'UI affiche un message "non disponible" plutôt que d'inventer une donnée.

Forme de `quota` quand non nul : `{ "updatedAt": "...", "windows": [ { "label": "5h", "usedPercent": 44.0, "resetsAt": "..." }, { "label": "week", "usedPercent": 49.0, "resetsAt": "..." } ] }`.

### Livraison d'un chantier

Le chantier est une branche de feature : une branche `sillage/ws-<card.ref>-<slug>` par couple (chantier, dépôt), avec son worktree dédié, créée à la première tâche du chantier sur ce dépôt depuis `project.delivery.target`. Si `target` est vide : la branche par défaut d'origin (`refs/remotes/origin/HEAD`, sans réseau, repli sur la branche courante) dans les modes `pr` et `push`, la branche courante dans les modes de fusion. La branche courante pouvait être une branche locale jamais poussée, base impossible pour une pull request. Les branches de tâche partent de cette branche et y sont fusionnées à l'acceptation ; elles ne sont jamais poussées.

**Réglage du projet** (`Project.delivery.mode`), quatre comportements. L'API l'accepte à la création comme à la modification ; l'UI ne le demande qu'après coup (onglet Livraison des réglages du projet), la création s'appuyant sur la déduction décrite plus bas :

- `"pr"` : pousse la branche du chantier puis ouvre la pull request (GitHub, `gh pr create`) ou la merge request (GitLab, `glab mr create`), sauf si une PR ouverte existe déjà pour la branche (le push la met à jour). En l'absence du CLI ou en cas d'échec, la branche reste poussée, mais le dépôt est **en erreur** (`error` : `"branch pushed, but the pull request was not opened: <sortie du CLI>"`), `compareUrl` porte la page de création pré-remplie (`https://<host>/<path>/compare/<base>...<branch>?expand=1`, ou `https://<host>/<path>/-/merge_requests/new?...`), et `shippedAt` n'est pas posé : le chantier reste à livrer, l'aperçu annonce `pending` > 0, et relivrer retente l'ouverture. La page de création n'est jamais enregistrée dans `prUrl`. Sur une forge inconnue, aucune PR n'est tentée et le push suffit à livrer.
- `"push"` : pousse la branche du chantier, et s'arrête là. Aucune pull request n'est ouverte, `prUrl` reste vide.
- `"merge"` : fusionne la branche du chantier dans `target` **en local, en fast-forward uniquement, et ne pousse jamais rien** (worktree transitoire dédié ; repli dans le dépôt lui-même seulement si `target` y est la branche courante et l'arbre propre ; 409 sinon).
- `"merge-push"` : comme `"merge"`, mais `target` est **poussée** ensuite. Avant la fusion, `target` est rattrapée depuis `origin` (`git fetch origin <target>` puis fast-forward) : une vraie divergence est un 409 `"target branch has diverged: ..."` **avant** toute écriture, jamais une fusion locale suivie d'un push rejeté. Jamais de `--force`. La branche du chantier, elle, n'est pas poussée.

Un mode inconnu est refusé en 400 (`"invalid delivery mode: must be pr, push, merge or merge-push"`).

À la création d'un projet sans champ `delivery`, le mode est déduit : `"pr"` si tous les dépôts pointent vers une forge connue (github.com, ou un hôte contenant `gitlab`), sinon `"merge"` avec `target` = branche courante du premier dépôt. Le fournisseur n'est jamais persisté : il est redéduit du remote `origin` à chaque opération.

**Conditions de livraison** (`Card.shipReady`, sinon `Card.shipBlocker`) : au moins une tâche, au moins une tâche `accepted`, au moins une branche de chantier. `POST /api/cards/{id}/ship` refuse en 409 avec le même vocabulaire.

**Livraison partielle.** Des tâches encore `running` ou `review` ne bloquent pas la livraison : la branche du chantier ne contient que le travail accepté, donc livrer un chantier inachevé n'envoie jamais rien qui n'ait été relu. On livre ce qui est prêt, on livre le reste ensuite (voir « Continuer un chantier déjà livré »). `counts.pending` de l'aperçu compte ces tâches ; l'UI l'annonce dans la barre de livraison et dans le récapitulatif de la modale, comme une information et non comme un avertissement. La colonne `done`, elle, exige toujours « tout terminal ET livré » : un chantier livré partiellement reste en `doing`.

Deux états supplémentaires ne se calculent qu'avec git, donc dans l'aperçu (`GET /api/cards/{id}/delivery`) et non dans `shipReady`, qui est recalculé sous verrou sans jamais lancer de commande :

- **Chantier arrivé à destination** (`repos[].mergedIntoTarget` partout) : il n'y a plus rien à livrer, que Sillage l'ait fait ou qu'un humain ait fusionné à la main. L'UI remplace le bouton par une ancre et « Déjà sur `<destination>` ».
- **Fusion fast-forward impossible** (modes `merge`/`merge-push`, un dépôt à livrer avec `fastForwardable: false`) : la destination a avancé de son côté, la livraison échouerait en 409 `ErrTargetDiverged`. Le bouton est désactivé et annonce le rattrapage à faire, au lieu de promettre une livraison certaine d'échouer.

Pourquoi « en retard » suffit à bloquer : une fusion fast-forward avance la destination jusqu'à la branche du chantier. Si la branche est en retard, cette avance serait un recul (les commits de la destination disparaîtraient), et git refuse. Être derrière ne veut pas dire que le travail du chantier est déjà arrivé : c'est `mergedIntoTarget` qui répond à cette question, pas `behind`.

Chaque mesure de la branche du chantier (`commits`, `files`, `behind`, et le « rien à livrer » de la livraison) se fait contre `origin/<destination>` quand la destination locale en est un ancêtre strict, contre la destination locale sinon : le chantier est parti de là (voir « Branche de destination en retard »), et le main local en retard compterait l'écart comme du travail du chantier.

### Branche de destination en retard

Une branche de chantier part de la version la plus fraîche de la destination que le dépôt connaît : `origin/<destination>` quand la destination locale en est un ancêtre strict (retard pur), la destination locale sinon (en avance ou divergente : du travail local que seul l'humain tranche). `CardBranch.base` reste le nom de la destination.

`GET /api/projects/{id}/target-status` fait un `git fetch origin <destination>` par dépôt, au plus une fois toutes les cinq minutes (lecture réseau, rien n'est envoyé, aucune invite d'identifiants), puis compare : `TargetStatus = {repoName, target, behind, ahead, error?, provider?, webUrl?}`. `provider` (`github`\|`gitlab`) et `webUrl` (page du dépôt sur la forge) sont déduits du remote origin sans réseau, absents pour une forge inconnue : l'UI en tire le lien GitHub posé à côté du crayon du titre du projet. Un fetch en échec n'empêche pas la comparaison sur les refs locales ; il est porté par `error`. L'UI l'appelle à l'ouverture d'un projet et affiche, sous son titre, une ligne par dépôt en retard.

`POST /api/projects/{id}/target-status/update` avance chaque destination en retard **en fast-forward seulement** : `merge --ff-only` si elle est extraite dans le dépôt (refusé s'il écraserait une modification locale), une mise à jour de ref sinon (refusée si la branche est extraite dans un autre worktree). Une destination divergente (`ahead > 0`) n'est jamais touchée : son `error` le dit, et l'UI renvoie au terminal.

**Rattraper la destination** : `POST /api/cards/{id}/catch-up` (aucun corps requis) fusionne la destination **dans** la branche du chantier, un dépôt après l'autre, dans le worktree du chantier. La révision fusionnée est celle que mesure `behind` : `origin/<destination>` quand la destination locale en est un ancêtre strict, la destination locale sinon. Un chantier qui a ses propres commits reçoit un `git merge` avec le sujet par défaut de git (« Merge branch '<destination>' into <chantier> ») ; un chantier sans commit propre (rien d'accepté encore) avance en `merge --ff-only`, sans merge commit, et ne repasse pas en « non livré ». La branche du chantier contient alors la destination, donc la livraison redevient fast-forward. Les tâches en revue sont ensuite rejouées en tâche de fond sur la branche rattrapée, avec les mêmes garde-fous et marqueurs qu'après une acceptation.

L'UI propose « Rattraper <destination> » dès que le chantier a du retard ou ne se fusionne plus en fast-forward, y compris tant que rien n'est accepté : une branche de chantier vide est trivialement contenue dans sa destination, mais ses tâches se mesurent contre elle. Seul un chantier déjà arrivé sur sa destination, avec du travail accepté, ne le propose pas.

Une fusion, pas un rebase : les branches des tâches acceptées descendent de la branche du chantier, réécrire son historique les laisserait orphelines. Aucun réseau (la révision fusionnée est déjà dans le dépôt), donc aucune confirmation, comme `/accept`. Réponse `{card, repos:[{repoName, target, merged, upToDate, conflictFilePaths, output, error}]}` en 200 même en cas de conflit : chaque dépôt porte son résultat.

Un conflit annule la fusion (`git merge --abort`) : le worktree du chantier revient intact, `merged` reste faux et `conflictFilePaths` liste les fichiers. Le serveur ne résout jamais un conflit ; l'UI propose alors de confier le rattrapage à un agent (modale de création de tâche pré-remplie, l'humain choisit l'agent et valide). Un rattrapage réussi ajoute des commits à la branche : `MarkCardBranchPending` est appelé, comme à l'acceptation.

**Acceptation automatique des branches fusionnées à la main.** Une branche de tâche peut être fusionnée dans celle du chantier hors de Sillage (`git merge` dans un terminal). `GET /api/cards/{id}/delivery` le constate au passage : une tâche `review` dont la branche est entièrement contenue dans celle du chantier passe `accepted`, avec un message marqueur `[auto-accepted:<branche du chantier>]` (le frontend affiche une ligne système localisée) et les événements SSE `task`, `message`, `cards`, `agents`. Cinq garde-fous : aucun agent en cours pour la tâche, `filesCount > 0` (une tâche vide est contenue par construction), son worktree propre (du travail non commité n'est par définition pas fusionné), `reopened` faux (une tâche acceptée puis rouverte reste contenue dans le chantier sans qu'aucune fusion ait eu lieu depuis ; la réouverture serait défaite à la lecture suivante), et sa branche effectivement contenue. Aucune écriture git : l'appel ne fait que constater. Le frontend rappelle cet endpoint à l'ouverture de la vue chantier et toutes les 60 s tant qu'elle reste ouverte.

**Livraison constatée d'un chantier fusionné à la main.** Même chose un cran plus haut : une branche de chantier peut arriver dans sa destination sans passer par Sillage (`git merge` dans un terminal, pull request fusionnée sur la forge). `GET /api/cards/{id}/delivery` le constate au passage : une branche de chantier `shippedAt: null` entièrement contenue dans sa destination reçoit un `shippedAt`, avec l'événement SSE `cards`. Sans ça, seul `POST /api/cards/{id}/ship` pose `shippedAt` : la carte garderait `awaitingShip: true` et ne rejoindrait jamais la colonne `done`, alors que l'aperçu affiche déjà « Déjà sur `<destination>` ». Deux garde-fous : le chantier doit être livrable (`shipReady`, donc au moins une tâche acceptée) sinon une branche encore vide serait « déjà arrivée » par construction, et la branche doit être effectivement contenue dans la destination. Aucune écriture git, aucun `prUrl` inventé (celle déjà connue est conservée). La constatation a lieu **après** l'acceptation automatique ci-dessus : une tâche acceptée au passage peut rendre le chantier livrable, donc constatable comme déjà livré.

**Continuer un chantier déjà livré.** `CardBranch.shippedAt` signifie « livré, et rien de nouveau depuis ». Il est remis à `null` dès que du travail nouveau apparaît sur ce dépôt : création d'une tâche sur le chantier, ou acceptation qui ajoute réellement des commits à la branche (comparaison de SHA avant/après la fusion). Le chantier quitte alors la colonne `done`, et le bouton de livraison redevient actif dès qu'une acceptation a remis des commits à livrer. `prUrl` est conservée : la pull request existe toujours, une nouvelle livraison la met à jour par un simple push (aucune tentative d'en ouvrir une seconde). Une acceptation automatique (voir ci-dessus) n'ajoute aucun commit et ne remet donc jamais le chantier en « non livré ».

`GET /api/cards/{id}/delivery` (aucune écriture git ; peut accepter des tâches déjà fusionnées et constater un chantier déjà arrivé, voir ci-dessus) :

```jsonc
{ "mode": "pr", "target": "main", "provider": "github|gitlab|",
  "ready": true, "blocker": "",
  "warnings": ["gh not found in PATH; ..."],
  "counts": { "accepted": 3, "refused": 1, "pending": 1 },
  "repos": [ { "repoName": "api", "branch": "sillage/ws-101-refonte-auth", "base": "main",
               "commits": 4, "files": 11, "pending": 4, "behind": 2,
               "mergedIntoTarget": false, "fastForwardable": true,
               "prUrl": "", "prState": "", "shippedAt": null,
               "prTitle": "fix(auth): refresh expired sessions", "prBody": "- fix(auth): refresh expired sessions" } ],
  "behind": { "t12": 2 } }
```

`mergedIntoTarget` (la branche du chantier est entièrement contenue dans la branche de destination) et `fastForwardable` (la destination est un ancêtre de la branche, donc la fusion fast-forward passerait) situent le chantier par rapport à sa destination. Les deux se lisent par `git merge-base --is-ancestor`, sans rien écrire.

`commits`/`files` décrivent le contenu de la livraison (`base..branche`) ; `pending` est ce qu'il reste réellement à livrer (commits non poussés dans les modes de branche `pr`/`push`, non encore fusionnés dans `target` dans les modes de fusion `merge`/`merge-push`). `pending` à zéro partout signifie « rien à livrer » : le bouton est inactif et la livraison marque le dépôt `skipped`.

**Retard sur la base** (`behind`, deux niveaux, jamais persistés, calculés par `git rev-list --count`) :

- `repos[].behind` = commits que la base a et que la branche du chantier n'a pas (`branche..base`) : le chantier est en retard sur la release. Ne bloque pas la livraison, l'annonce seulement.
- `behind` (table à la racine, par identifiant de tâche) = commits que la branche du chantier a et que la branche de la tâche n'a pas. Renseignée uniquement pour les tâches `running` et `review` ; une tâche à jour n'y figure pas. C'est le retard qui produit un conflit à l'acceptation, typiquement après l'acceptation d'une autre tâche du même chantier (les commits de la tâche acceptée : l'acceptation avance le chantier en fast-forward, sans merge commit).

Une révision manquante (branche jamais poussée, worktree retiré) rend `0` : mieux vaut n'annoncer aucun retard qu'un retard faux.

Règles UI : badge `↓{n}` ambre dans la ligne de tâche et dans l'en-tête du panneau de détail, avec l'explication en infobulle ; ligne de retard du chantier dans la barre de livraison. Le bouton **Demander le rebase** de l'en-tête n'appelle aucun endpoint git : il poste un message dans le fil de la tâche (`POST /api/tasks/{id}/messages`) demandant à l'agent de rebaser, ce qui le met en file si l'agent tourne encore.

Un retard qui subsiste veut donc dire que le rebase automatique de l'acceptation (voir ci-dessus) ne s'est pas appliqué ou a conflicté : agent au travail, tâche pas en revue, ou conflit réel. Le serveur ne rejoue jamais une branche autrement que par ce rebase, et n'y résout jamais un conflit : ça reste l'affaire de l'agent.

`POST /api/cards/{id}/ship` `{confirm:true}` (400 `"confirmation required"` sinon) traite chaque dépôt du chantier et répond :

```jsonc
{ "card": Card, "mode": "pr",
  "repos": [ { "repoName": "api", "branch": "...", "base": "main", "pushed": true,
               "merged": false, "skipped": false, "prUrl": "https://...",
               "compareUrl": "", "output": "...", "error": "" } ] }
```

**Pull request connue d'une branche.** La PR d'une branche de chantier n'est pas seulement celle que la livraison a ouverte : en mode `pr` ou `push` sur GitHub, `GET /api/cards/{id}/delivery` (au plus une fois par minute et par branche) et `POST /api/cards/{id}/ship` (à chaque fois) la relisent par `gh pr list --head <branche> --state all`, PR du dépôt même seulement (jamais un fork homonyme). Une PR ouverte l'emporte, sinon la plus récente fusionnée ; une PR fermée sans fusion est ignorée. Une PR ouverte à la main est ainsi rattachée (`prUrl`, `prState: "open"`), une PR fusionnée ou fermée change d'état, et une PR fermée n'est plus réutilisée : la livraison suivante en ouvre une nouvelle. Lecture seule, un échec de `gh` laisse l'état connu tel quel. Les URL de compare que d'anciennes versions enregistraient dans `prUrl` sont effacées au chargement de l'état.

**Partir d'une pull request existante.** `POST /api/tasks` accepte `pullRequest`, le numéro d'une PR **ouverte** du dépôt (GitHub). À la première tâche du chantier sur ce dépôt, la branche du chantier est alors la tête de cette PR, pas une branche `sillage/ws-…` : `git fetch origin <tête>` et `<base>` (lecture), worktree sur la branche (créée en suivi d'`origin/<tête>`, ou, si elle existe en local, extraite telle quelle et avancée en fast-forward seulement), `base` = base de la PR, `adopted: true`, `prUrl` connue. La livraison pousse sur cette branche (jamais en force) et n'ouvre pas de seconde PR. Refus en 400 : PR d'un fork (`"... comes from a fork ..."`), PR fermée ou fusionnée, nom de branche invalide (`git check-ref-format`, et rien qui commence par `-`), origin hors GitHub, ou chantier qui a déjà une autre branche sur ce dépôt. Une tâche qui répond à un signal de PR de la Vigie (`signalId`) adopte d'elle-même la branche de cette PR, avec les mêmes refus : jamais de branche neuve en silence, elle donnerait une seconde PR. Si un chantier porte déjà cette PR et qu'elle n'est ni fusionnée ni fermée, une création par `projectId` y ajoute la tâche au lieu de créer un chantier ; vers un autre chantier (`cardId`), refus en 400 (`"pull request #n already belongs to the workstream ..."`). L'UI propose le champ dans la modale de création tant que le chantier n'a aucune branche et qu'un dépôt est sur GitHub, et le remplit d'elle-même quand le titre ou la consigne saisis citent une PR (URL d'un dépôt du projet reconnue par `githubSlugs`, ou « PR #42 »), tant que l'humain n'y a pas touché.

**Titre et description de la pull request.** `repos[].prTitle` et `repos[].prBody` ne sont renseignés qu'en mode `pr`, pour un dépôt qui a quelque chose à livrer et pas de pull request ouverte (`prState` différent de `open`) : ce sont les valeurs par défaut, le sujet du commit quand le chantier n'en a qu'un (sinon le titre du chantier) et la liste des sujets de commits, merge commits exclus. À l'ouverture de la modale de livraison, l'UI les met dans deux champs éditables et lance `POST /api/cards/{id}/pr-draft` pour chacun de ces dépôts : l'agent de la dernière tâche acceptée du dépôt s'il sait tourner en lecture seule (claude, codex, fake), sinon le premier agent claude puis codex sans avertissement de santé. Il lit les commits, le `diff --stat` et le diff au besoin, avec le contexte du projet et du chantier, et rend un titre selon les conventions du projet et une description courte, dans la langue des commits. Les lignes de signature d'outil (« Generated with », `Co-Authored-By`) sont retirées de sa réponse. La proposition remplace les champs tant que l'humain n'y a rien tapé ; sinon elle s'offre en un clic (« La reprendre »). Ce qui est dans les champs au clic sur Livrer part dans `prs` ; un dépôt absent de `prs` prend les valeurs par défaut. Le titre et la description servent à `gh pr create` / `glab mr create`, et, sans CLI de la forge, sont ajoutés à l'URL de création préremplie (`title`/`body`, `merge_request[title]`/`merge_request[description]`, description tronquée à 2000 caractères). Une pull request déjà ouverte n'est jamais retitrée.

Un dépôt en échec n'annule pas les autres : chaque ligne porte sa propre erreur, et la livraison est rejouable telle quelle (les dépôts déjà livrés sont `skipped`). `pushed`/`merged` décrivent ce qui a réellement eu lieu : `pushed` seul dans les modes `pr` et `push`, `merged` seul en `merge`, les deux en `merge-push`.

### Santé de la livraison

`Project.deliveryWarning` (dans `ProjectOut`, jamais `Project` lui-même : le champ n'est pas persisté) est recalculé à chaque lecture d'état ou mutation de projet. Vide en mode `merge`, le seul qui ne touche jamais au réseau (aucun binaire externe, aucun remote requis). Sinon, par ordre de priorité : `"no 'origin' remote on repository <name>; nothing can be pushed"` (tout mode qui pousse), puis, en mode `pr` uniquement, `"unknown forge on repository <name>; the branch will be pushed without opening a pull request"`, `"gh not found in PATH; Sillage will fall back to a prefilled pull request URL"`, `"glab not found in PATH; ..."`. Les modes `push` et `merge-push` n'ont besoin d'aucune forge reconnue : ils poussent, point. Aucun de ces avertissements n'empêche quoi que ce soit.

### Espace de travail (synchronisation git de dataDir)

Le répertoire de données (dataDir) peut devenir un dépôt git optionnel, pour sauvegarder/synchroniser `state.json`, `config.json`, `.gitignore` et `decisions/` (seuls fichiers versionnés ; `.gitignore` exclut `worktrees/`, `attachments/`, `package-cache/`, `agent-homes/` et `*.tmp`). Un commit local est tenté silencieusement si git est activé, throttlé à au plus un par quart d'heure (`workspaceCommitInterval`) : chaque commit stocke un blob complet de `state.json`, et un agent qui travaille déclenche plusieurs sauvegardes par seconde. La sauvegarde de `state.json` elle-même reste atomique et immédiate à chaque mutation ; le commit n'est qu'un point de restauration. Le dépôt de l'espace de travail est configuré en `gc.auto 256` pour que git compacte souvent. Jamais de push automatique en dehors de la synchronisation automatique optionnelle (`autoSync`, voir ci-dessous), qui reste désactivée par défaut.

- `mode:"local"` : marque `setupDone`, aucun git. Refusé (400) si déjà fait.
- `mode:"init"` : `git init` (branche main), écrit `.gitignore`, premier commit ; `remote` optionnel (`git remote add`, jamais de push). Rejouable plus tard (depuis les réglages) pour activer git sur un espace resté local, même si `setupDone` est déjà vrai.
- `mode:"clone"` (`remote` requis) : clone dans un répertoire temporaire, vérifie que `state.json` existe à sa racine (sinon 400 `"remote does not look like a Sillage workspace"`) et qu'il n'a pas été écrit par un Sillage plus récent (sinon refus avant tout remplacement, `"state.json comes from a newer Sillage ..."` ; voir docs/SPEC-BACKEND.md §« Format de state.json »), puis remplace `state.json`/`config.json`/`.git` de dataDir par ceux du clone et recharge le store en mémoire, sans redémarrage (les sessions actives restent valides). Le mot de passe devient celui de l'espace rapatrié. Refusé (400) si déjà fait.
- `POST /api/workspace/sync` : commit d'abord si nécessaire, puis `git pull --rebase origin main`, puis `git push -u origin main` (fonction dédiée `SyncPush`, qui n'opère jamais sur un dépôt de projet). En cas de conflit de rebase : `git rebase --abort` puis 409 `{"error":"sync conflict: the remote workspace diverged, resolve manually in <dataDir>"}`. Une synchronisation manuelle réussie efface toujours `lastSyncError`, y compris si l'auto-sync était en pause sur conflit (voir ci-dessous).
- Compatibilité : un state.json existant sans champ `workspace` (installation antérieure à la v0.3) migre vers `setupDone=true` en mode local au chargement : l'onboarding ne s'affiche jamais sur un espace déjà utilisé.

### Synchronisation automatique de l'espace de travail (`autoSync`)

`Workspace.autoSync` (persisté, `false` par défaut) active une synchronisation périodique automatique de l'espace de travail (dataDir uniquement, jamais un dépôt de projet), avec la même logique que la synchronisation manuelle (`SyncPush`).

- Activation : `PATCH /api/workspace {autoSync:true}` exige que git soit initialisé ET qu'un remote soit déjà défini (celui fourni dans le même appel compte) ; 400 sinon (`"git must be initialized with a remote before enabling automatic sync"`).
- Une goroutine dédiée (ticker de 15 min) est démarrée au démarrage du serveur si `autoSync` est déjà actif dans state.json, et à chaque activation via PATCH ; elle est arrêtée proprement à la désactivation (`autoSync:false`).
- Chaque tick : si `autoSync` n'est plus actif, ou si une erreur de conflit non résolue est en attente (voir plus bas), le tick ne fait rien. Sinon, il appelle la même logique que `POST /api/workspace/sync` :
  - **Succès** : `lastSyncAt` est mis à jour, `lastSyncError` est vidé, l'événement SSE `workspace` est republié.
  - **Échec** (hors conflit) : `lastSyncError` est renseigné avec le message d'erreur, l'événement SSE `workspace` est republié, et `autoSync` **reste actif** (nouvelle tentative au tick suivant, 15 min plus tard).
  - **Conflit** (`ErrSyncConflict`) : `lastSyncError` est renseigné, l'événement SSE `workspace` est republié, et la synchronisation automatique **se met en pause** : `autoSync` reste `true`, mais les ticks suivants ne tentent plus rien tant que `lastSyncError` signale ce conflit. Seule une synchronisation manuelle réussie (`POST /api/workspace/sync`) efface l'erreur et relance l'auto-sync au tick suivant.
- `lastSyncError` n'est jamais persisté : un redémarrage du serveur repart avec `lastSyncError` vide (mais respecte `autoSync` s'il était actif).

### Recette manuelle

Sillage ne sait rien des stacks : il exécute la commande de recette d'un dépôt (`Repo.previewCmd`, écrite par l'humain dans les réglages du projet) dans le worktree de ce qu'on veut éprouver. Voir `docs/SPEC-RECETTE.md` pour le « pourquoi » et les pistes écartées.

- **Exécution** : `sh -c <previewCmd>`, répertoire courant = le worktree du chantier (`CardBranch.worktreeDir`) ou de la tâche (`Task.worktreeDir`), **jamais le dépôt de travail de l'utilisateur**. Le process est lancé dans son propre groupe (`Setpgid`) pour que l'arrêt tue aussi ses enfants (un `npm run dev` qui lance node, un `make` qui lance un serveur).
- **Un seul run par worktree** : relancer arrête le précédent et attend sa mort avant de démarrer le nouveau (deux serveurs sur le même port ne servent à personne).
- **Pas de genre de commande** : un serveur qui reste en vie et un script qui finit passent par le même chemin. Le statut dit lequel c'était (`running`, puis `exited` avec son `exitCode`).
- **Variables injectées** dans l'environnement, en plus de celui du serveur :

  | Variable | Valeur | Pour |
  | --- | --- | --- |
  | `SILLAGE_ID` | `ws-<cardRef>` ou `t-<taskRef>` | noms : base de données, conteneur, répertoire |
  | `SILLAGE_N` | `<cardRef>` ou `<taskRef>` | arithmétique explicite : `PORT=$((4000 + SILLAGE_N))` |
  | `SILLAGE_PORT` | `4000 + SILLAGE_N` | port prêt à l'emploi : `PORT=$SILLAGE_PORT` |
  | `SILLAGE_DIR` | le worktree (aussi le répertoire courant) | chemins absolus |
  | `SILLAGE_BRANCH` | la branche recettée | affichage, bannière de debug |

  `SILLAGE_ID`/`SILLAGE_N` dérivent de `Card.ref` et `Task.ref` : petits, **stables dans le temps** (la base de recette et son contenu survivent entre deux sessions) et uniques dans un projet, puisque le compteur de références est partagé entre chantiers et tâches. Aucun état nouveau n'est persisté pour ça : ni allocateur, ni table de slots. À charge du projet d'écrire une commande idempotente (créer-si-absent). `SILLAGE_PORT` existe parce qu'une référence assez petite (`SILLAGE_N=118`) rend l'arithmétique `$((4000 + SILLAGE_N))` facile à oublier dans la commande ; l'oubli retombe alors sur un port privilégié (< 1024) qui refuse de se lier (`bind: permission denied`, sans autre explication). `SILLAGE_PORT` n'est rien de plus que ce décalage précalculé : toujours dérivé de `SILLAGE_N`, sans allocateur ni sonde de disponibilité (voir `docs/SPEC-RECETTE.md` §5).
- **`previewUrl`** est développée par le shell dans le même environnement que la commande : elle accepte donc exactement la même syntaxe, arithmétique comprise. Elle est validée à l'enregistrement (`http(s)` ou `file:///`, parce qu'elle devient un lien cliquable) et rendue dans `PreviewRun.url` une fois substituée. Pas de sonde de disponibilité : le lien est cliquable dès le lancement.
- **Recette statique** : une `previewUrl` en `file:///chemin` (un rapport HTML produit par la commande, par exemple `file:///tmp/report$SILLAGE_N/index.html`) n'est pas donnée telle quelle au navigateur, qui bloque tout lien `file://` depuis une page http(s) et ne verrait pas les fichiers du serveur depuis le réseau local. Sillage sert le dossier du fichier sous `GET /preview/<jeton>/…` (`PreviewRun.static = true`, `PreviewRun.url` relative). Le jeton (128 bits, tiré à chaque lancement, perdu à la relance ou à l'arrêt du serveur) est le seul secret : la route est hors de `/api` et ne demande pas de session, parce que les ressources d'un document isolé ne porteraient pas le cookie. Le contenu, que l'agent a pu écrire, est servi avec `Content-Security-Policy: sandbox allow-scripts …` (origine opaque, aucun accès à l'API au nom de l'utilisateur), `nosniff`, `Referrer-Policy: no-referrer` et `no-store`. Le lien reste affiché après la fin de la commande, quel que soit son code de sortie.
- **Journal** : tampon circulaire en mémoire de 2000 lignes, stdout et stderr mêlés dans l'ordre d'arrivée. Lu une fois à l'ouverture (`GET /api/previews/{id}/log`), puis complété ligne à ligne par l'événement SSE `previewLog`. Jamais écrit sur disque.
- **Rien ne survit à l'arrêt du serveur** : SIGINT/SIGTERM déclenche l'arrêt de tous les runs (SIGINT au groupe, SIGKILL après 5 s) avant la fermeture du serveur HTTP. Il n'y a **ni plafond ni TTL d'inactivité** : à la place, l'interface affiche en permanence le nombre de recettes en cours, et c'est l'humain qui arrête (un TTL qui coupe un serveur pendant qu'on s'en sert est plus agaçant qu'utile).
- **Sans commande configurée**, il n'y a rien à lancer : l'interface affiche le chemin du worktree avec un bouton de copie. Ce repli est le minimum garanti, disponible sur 100 % des projets sans configuration.

### Mises à jour de Sillage

Sillage sait dire qu'une version plus récente existe, et l'installer en un clic quand son mode d'installation le permet. La version courante est injectée au build de release (`-ldflags "-X main.version=vX.Y.Z"`) : une compilation locale vaut `"dev"`, ce qui éteint tout le mécanisme (`method: "dev"`, `blocker: "dev"`, aucun appel réseau). À défaut de ldflags, la version du module est relue dans les informations de build (cas de `go install`).

- **Vérification** : un `GET https://api.github.com/repos/Halleck45/sillage/releases/latest`, au démarrage puis toutes les 24 h. C'est une lecture : aucune donnée de la machine n'est envoyée, aucun identifiant, aucune télémétrie. `Settings.updateCheck: false` arrête la goroutine ; `POST /api/update/check` reste possible à la main. `GET /api/update` et le champ `update` de `/api/state` ne lisent que le cache mémoire.
- **Comparaison** numérique sur `X.Y.Z` (donc `0.10.0 > 0.9.9`), suffixe de pré-release ignoré : une `1.0.0-rc1` et une `1.0.0` se valent.
- **Mode d'installation**, déduit une fois au démarrage du chemin réel du binaire (symlinks résolus) :

  | `method` | Détection | `command` | Clic |
  | --- | --- | --- | --- |
  | `brew` | chemin réel sous `.../Cellar/...` | `brew update && brew upgrade sillage` | oui, si `brew` est dans le PATH |
  | `binary` | tout le reste | `curl -fsSL .../install.sh \| sh` | oui, si le dossier du binaire est écrivable |
  | `go` | dossier = `$GOBIN`, `$GOPATH/bin` ou `~/go/bin` | `go install github.com/Halleck45/sillage@latest` | non |
  | `unknown` | chemin du binaire introuvable | l'installeur | non |

  `command` est **toujours** renseignée quand une mise à jour existe : c'est le recours universel, y compris quand le clic est impossible.
- **`blocker`** nomme ce qui empêche le clic. Deux valeurs sont temporaires et laissent `selfUpdatable: true` (le bouton s'affiche, éteint, avec la raison) : `tasksRunning` (un agent travaille) et `previewsRunning` (une recette tourne) ; on ne remplace pas un binaire sous les pieds d'un agent. Les autres sont structurelles et mettent `selfUpdatable: false` : `goInstall`, `notWritable`, `brewMissing`, `unknownMethod`, `dev`.
- **`POST /api/update/apply`** exige `{"confirm": true}` (même règle que la livraison et la sync). Mode `brew` : `brew update` puis `brew upgrade sillage`. Mode `binary` : téléchargement de `sillage_<goos>_<goarch>` depuis la release, **vérification du sha256 contre le `checksums.txt` de la même release** (une empreinte qui ne correspond pas annule tout, sans rien poser), écriture dans un temporaire du dossier de destination puis `os.Rename` par-dessus le binaire courant.
- **Lancement à l'ouverture de session** (champ `service`, installations Homebrew uniquement) : `brew services info sillage --json` donne `registered` (enregistré au login), `status` et `pid`. Sondé au démarrage et à chaque `POST /api/update/check`, jamais sur le chemin de `GET /api/state` (un demi-tour de process ruby, ~500 ms). `isThisOne` vaut vrai quand le `pid` rapporté est celui du process courant : c'est le seul marqueur exact de « je suis l'instance du service », là où la variable d'environnement `INVOCATION_ID` de systemd est héritée par tout ce qui descend de la session et donnerait un faux positif dans un simple terminal. `customFlags` signale que l'instance en cours a reçu des arguments que le service n'aura pas (il lance le binaire nu). Le champ est **absent** hors Homebrew, ou si brew ne permet pas de conclure : l'absence d'unité systemd/launchd ne prouve rien (superviseur maison, ligne dans un profil shell), et annoncer « ce n'est pas configuré » à quelqu'un qui l'a fait autrement serait faux. Aucune action côté API : la suggestion se limite à la commande à copier, parce que `brew services start` enregistre **et** démarre, donc lancerait une seconde instance qui échouerait à prendre le port tenu par celle qui affiche le message.
- **Redémarrage** : la réponse est envoyée d'abord, puis le process se remplace lui-même par la nouvelle version (`syscall.Exec` : même PID, même terminal, mêmes arguments). `restarting: true` l'annonce. Les sessions vivent en mémoire : un mot de passe configuré ramènera l'écran de connexion. Le frontend étant embarqué dans le binaire, l'interface **doit** recharger la page une fois le serveur de nouveau joignable. Si le nouveau binaire est introuvable (cas Homebrew où le Cellar de l'ancienne version a disparu et où `sillage` n'est pas dans le PATH), la réponse porte `restarting: false` et une `note` : la mise à jour est posée, le redémarrage reste à faire à la main.

### Diff

La base du diff (et des commits, des livrables, de `git difftool` et des compteurs `filesCount`/`docsCount`/`commitsCount`) est `task.base`, la branche du chantier, tant que la tâche n'y est pas fusionnée. Une fois acceptée, la pointe du chantier contient ce travail et le diff serait vide : la base devient `task.acceptedBase`, la pointe du chantier juste avant l'acceptation (`TaskDiffBase` ; une tâche acceptée avant ce champ l'a été par un merge commit, dont le premier parent tient lieu de base). Lire le diff réécrit les trois compteurs s'ils le contredisent (événement `task`) : ils ne sont sinon relus qu'en fin d'exécution, et une branche déplacée entre-temps les laissait faux.

```jsonc
{ "branch": "sillage/482-slug", "base": "main",
  "files": [ { "path": "a/b.go", "additions": 10, "deletions": 2,
               "hunks": [ { "header": "@@ -1,4 +1,6 @@",
                            "lines": [ {"type":"ctx|add|del", "text":"..."} ] } ] } ],
  "tool": "meld" }
```

`tool` est l'outil de diff réglé dans git (`git config diff.tool`) pour le worktree, vide s'il n'y en a pas : l'interface le nomme sur son bouton d'ouverture.

### Livrables

```jsonc
{ "code":   [ { "kind": "branch", "title": "...", "meta": "base: sillage/ws-…" } ],
  "docs":   [ { "kind": "doc",   "title": "README.md", "meta": "+12 −0", "path": "README.md" } ],
  "images": [ { "kind": "image", "title": "...", "meta": "...", "path": "..." } ] }
```

### SSE `/api/events`

Événements nommés, `data` = JSON :

- `task` : Task complet (création ou changement d'état/compteurs).
- `message` : Message (nouveau message agent ou user).
- `activity` : `{taskId, line}` : ligne d'activité live (peut être `null` = terminé).
- `tokens` : `{global: Tokens, projects: {projectId: Tokens}, tasks: {taskId: Tokens}}`.
- `cards` : liste des Cards recalculées du projet touché.
- `agents` : liste des Agents (pour l'indicateur d'activité, après chaque mutation CRUD, et après chaque exécution codex ayant révélé un nouvel instantané de quota, voir "Quota des agents").
- `project` : Project complet (après PATCH `/api/projects/{id}`).
- `workspace` : WorkspaceStatus (après setup, changement de remote/autoSync, sync manuelle, ou tick d'auto-sync).
- `settings` : Settings (après PATCH `/api/settings`).
- `update` : UpdateStatus (après une vérification périodique ou manuelle, un changement du réglage, et au début et à la fin d'une application de mise à jour).
- `preview` : PreviewRun (lancement, sortie, arrêt d'une recette manuelle).
- `previewLog` : `{runId, line}` : une ligne de sortie d'un run de recette.
- `taskDeleted` : `{taskId, cardId, projectId}` (après `DELETE /api/tasks/{id}`, une fois par tâche supprimée y compris en cascade).
- `cardDeleted` : `{cardId, projectId}` (après `DELETE /api/cards/{id}`).
- `signal` : Signal (détection, début et fin d'analyse, changement de statut).
- `watch` : WatchStatus (début et fin de chaque relève).
- `lan` : LanStatus (ouverture ou fermeture de l'accès réseau local).
- `watch` est aussi publié à chaque outil employé par l'analyste (`current.steps`).
- `autoconfig` : AutoconfigRun (lancement, chaque outil employé, fin, oubli avec `status:""`).
- `pulse` : `[SpacePulse]` (une fois par jour, quand l'état du portefeuille d'un espace vient d'être écrit).
- `projectDeleted` : `{projectId}` (après `DELETE /api/projects/{id}` ; le frontend recharge l'état complet plutôt que de rejouer la cascade).

Le frontend maintient son état en mémoire à partir de `/api/state` + SSE ; reconnexion SSE automatique (EventSource natif) et re-fetch de `/api/state` à la reconnexion.

## Règles produit à respecter côté UI

- Push / livraison uniquement via le bouton « Livrer » de l'en-tête du chantier, en deux clics : le bouton ouvre un récapitulatif (mode, dépôts, branche → base, commits, fichiers, avertissements) dont le bouton d'action **est** la confirmation (`{"confirm":true}`). Jamais automatique. Le bouton est grisé, avec la raison en infobulle, tant que `card.shipReady` est faux ou qu'il n'y a rien à livrer. Il reste actif quand des tâches sont encore en cours ou à relire : le récapitulatif annonce alors la livraison partielle (« n tâches ne sont pas encore acceptées ») plutôt que d'interdire d'envoyer ce qui est prêt. Même règle de confirmation explicite pour la synchronisation de l'espace de travail (`/api/workspace/sync`).
- Accepter ou refuser une tâche s'obtient en un clic depuis la liste de tâches (boutons révélés au survol d'une tâche à relire) : ces actions sont locales et réversibles (`/reopen`), donc sans confirmation. L'état de chaque tâche (acceptée, refusée) est lisible dans la liste sans ouvrir la tâche.
- Recette manuelle : le bouton « Recette » est présent dans l'en-tête du chantier (avant « Livrer » : on éprouve, puis on livre) et dans le panneau de détail d'une tâche (action secondaire, la principale reste « Accepter »). Il est **toujours affiché**, même sans commande configurée : le panneau propose alors le chemin du worktree à copier. Lancer et arrêter sont des actions locales, sans confirmation. Une pastille verte sur le bouton, et un compteur en bas de sidebar, disent ce qui tourne.
- Mise à jour : tout vit dans **Réglages > Mises à jour** (un panneau de la modale des réglages) : la version courante, le mode d'installation, la date de dernière vérification, l'annonce quand une version existe, le bouton « Mettre à jour et redémarrer » (éteint avec la raison quand `blocker` est temporaire), la commande à copier, « Vérifier maintenant », et la case de vérification automatique. Le seul rappel hors de cet onglet est une ligne en bas de sidebar, jamais une bannière ni une modale spontanée : `Version <current>` en gris, qui devient « Mise à jour disponible » (vert, avec pastille) quand `update.available` est vrai, et rien du tout sur une compilation locale (`method: "dev"`). Cette ligne ouvre les réglages directement sur l'onglet. Après une réponse `restarting: true`, le frontend attend que le serveur réponde à nouveau puis **recharge la page** (le frontend est embarqué dans le binaire). Le même onglet porte le bloc « Démarrage » quand `update.service` est présent : l'état du lancement à l'ouverture de session, et la commande à copier quand il ne l'est pas. Rien du tout quand le champ est absent.
- Tokens : jamais affichés dans le flux de travail (kanban, détail de tâche, liste des projets), pour ne pas ajouter de charge mentale. Seul endroit visible : Réglages > onglet Statistiques, consommation par projet, sans prix.
- Un outil refusé à un agent s'affiche dans le fil comme une ligne système, qui nomme l'outil demandé et pointe vers les réglages du projet (voir « Outils autorisés aux agents »). Un refus silencieux se paie en tours d'agent que personne ne sait expliquer.
- Le panneau Permissions propose d'abord cinq profils technologiques à cocher, chacun avec ses commandes et la conséquence sur les caches. `allowedTools` reste dessous comme option avancée, une règle Claude par ligne. Profils et champ avancé sont vides par défaut : aucune permission n'est inférée du dépôt.
- Une tâche s'ouvre → POST `/read`.

### Espaces

Un espace regroupe des projets (perso, open source, travail) : c'est `Project.space`, un libellé. Il n'y a ni entité ni route dédiée, la liste se déduit des projets, et un espace que plus aucun projet ne porte disparaît.

L'espace affiché vit dans l'URL de la fenêtre, en tête du hash : `#/@<espace encodé>/inbox`, `#/@<espace>/p/{id}/c/{cardId}`. Sans préfixe, la fenêtre montre tout. Deux fenêtres peuvent donc afficher deux espaces, et un lien copié emporte le sien. Le serveur n'en sait rien.

- Dans un espace, la barre latérale (projets et agents « Au travail »), l'accueil, la Vigie, la liste des projets et la recherche ne montrent que ses projets. Le travail de fond n'est pas filtré : agents, Vigie et vérifications tournent pour tous.
- Jusqu'à quatre espaces, ils sont côte à côte sous la marque, comme un interrupteur : « Tous » puis chaque espace, le segment actif avec son nom, les autres avec leur icône seule (nom et nombre d'éléments en attente en infobulle, un point quand il y en a), et un « + » pour en créer un. Recliquer l'espace actif ouvre ses réglages. Au-delà de quatre, la marque devient un menu déroulant qui liste les espaces avec leur compte, et un point sur la marque signale qu'un autre espace attend quelque chose.
- Le menu de la marque porte toujours « Nouvel espace… » (un nom, une icône, les projets à y ranger : au moins un, un espace vide n'existe pas, puis la fenêtre passe dans l'espace créé) et, dans un espace, « Modifier « X »… » (nom et icône).
- L'icône d'un espace est un identifiant choisi dans une liste fixe du frontend, gardé dans `Settings.spaceIcons` ; sans icône, l'espace montre son initiale. `PATCH /api/settings` prend `{"spaceIcon": {"space": "Boulot", "icon": "briefcase"}}` (`icon: ""` revient à l'initiale ; identifiant `^[a-z][a-z0-9-]{0,23}$`, 64 espaces au plus, sinon 400).
- `POST /api/spaces/rename` `{from, to}` renomme l'espace sur tous ses projets en une écriture et y reporte son icône (renommer vers un espace existant fusionne les deux). Réponse `{projects: [Project], settings: Settings}`, publie `project` pour chacun et `settings`. 404 si aucun projet ne porte `from`.
- Un lien vers un projet d'un autre espace fait passer la fenêtre dans le sien ; un espace inconnu ramène à « Tous ».
- On range un projet depuis son menu « ⋯ ». Un projet créé depuis un espace y naît (`space` sur `POST /api/projects`).

### Créer un projet : une seule question

La modale « Nouveau projet » ne demande **que le chemin d'un dépôt git**. Rien d'autre n'est posé à froid : le nom du projet est le basename du dépôt, le mode de livraison est déduit des remotes, la description, les instructions et les liens restent vides. Tout se règle ensuite, quand le besoin apparaît.

La règle vaut aussi côté serveur (`name` optionnel sur `POST /api/projects`) : elle n'est pas une astuce de formulaire.

### Réglages d'un projet : une modale à panneaux

L'édition d'un projet est une grande modale à navigation latérale (1180 × 820 px au plus, taille fixe), pas une colonne de champs empilés. Les réglages généraux de Sillage reprennent la même coquille. Huit panneaux, chacun nommé d'après ce qu'on vient y chercher :

| Panneau | Contenu |
|---|---|
| Général | nom, description, liens épinglés |
| Dépôts | les lignes nom + chemin, « + dépôt », puis la branche de base (`delivery.target`) |
| Vérification | `checkCmd`, puis la configuration automatique |
| Recette | par dépôt, la commande (`previewCmd`) et l'adresse à ouvrir (`previewUrl`), les variables `$SILLAGE_*`, puis la configuration automatique |
| Instructions | `contextPrompt`, sur toute la hauteur du panneau |
| Permissions | profils à cocher, puis `allowedTools` avancé |
| Livraison | les quatre modes en cartes à cocher, plus l'avertissement de santé s'il y en a un |
| Supprimer | conséquences chiffrées, puis le bouton de suppression en deux temps |

Règles qui tiennent ce découpage :

- **La colonne de navigation est le seul découpage** : aucun bloc encadré, aucun filet entre les réglages. La modale a une taille fixe, seul le panneau défile ; l'en-tête et le pied (Annuler, Enregistrer) restent en place, le pied séparé par l'unique filet de la modale.
- **Chaque panneau s'ouvre sur son nom et une phrase au plus** qui dit à quoi sert ce qu'on y règle. C'est la seule aide du panneau.
- **Vérification et recette ont chacune leur panneau** : ce sont les deux commandes qu'on vient régler, elles ne se rangent ni sous Instructions ni sous Dépôts. Les liens qui mènent aux réglages depuis une tâche sans vérification ou une recette sans commande ouvrent directement le bon panneau.
- **La branche de base est dans Dépôts, pas dans Livraison** : le serveur s'en sert aussi comme point de départ des branches de chantier, ce n'est donc pas un sous-réglage de la livraison.
- **Le mode de livraison se choisit en cartes**, chacune portant sa phrase de conséquence (les quatre sont lisibles d'un coup). Une liste déroulante obligerait à changer la sélection pour découvrir ce que chaque option ferait, alors que c'est le réglage qui décide si le produit pousse ou non.
- **La suppression est un panneau**, en bas de la colonne, détaché des autres : ce qu'on ne touche qu'une fois ne pèse pas en permanence sur ce qu'on change souvent. Elle garde la confirmation en deux temps.
- **Les libellés des champs courts sont en ligne** (libellé à gauche, saisie à droite, alignés d'un champ à l'autre) ; seuls les grands champs gardent leur libellé au-dessus.
- **Un seul enregistrement pour toute la modale** : les champs saisis sont conservés d'un panneau à l'autre, le pied affiche « Modifications non enregistrées » dès la première frappe, et une erreur de validation ramène sur le panneau fautif.

### Création de tâche et navigation clavier

- Le bouton de création principal d'un écran porte trois éléments : un pictogramme `+`, son libellé, et le badge du raccourci (`N`). Le badge disparaît sous 700 px de large (pas de clavier physique attendu).
- La modale « Nouvelle tâche » offre deux validations : **Créer et discuter** (la conversation s'ouvre, `Ctrl/⌘+Entrée`) et **Créer et enchaîner** (la modale reste ouverte, `Ctrl/⌘+Maj+Entrée`). Après un enchaînement, l'agent et le dépôt choisis sont conservés, le titre et le prompt sont vidés, le focus revient au titre, et une ligne de confirmation annonce la tâche créée (`Tâche #{ref} créée : {titre}`).
- Raccourcis clavier, tous documentés dans la modale d'aide ouverte par `?` (et par le lien « Raccourcis : ? » en bas de sidebar) :

  | Portée | Touche | Effet |
  | --- | --- | --- |
  | Partout | `Ctrl/⌘+K`, `/` | Ouvrir la recherche |
  | Partout | `N` | Créer l'objet de l'écran courant (tâche dans un chantier, chantier dans un projet, projet dans « Tous les projets ») |
  | Partout | `?` | Ouvrir l'aide des raccourcis |
  | Partout | `Esc` | Fermer recherche / modale / tiroir, ou revenir d'une tâche à son chantier |
  | Formulaire | `Ctrl/⌘+Entrée` | Valider |
  | Formulaire | `Ctrl/⌘+Maj+Entrée` | Valider et enchaîner (modale Nouvelle tâche) |
  | Formulaire | `Entrée` dans un champ d'une ligne | Valider (sauf dans le champ d'ajout d'un lien, où la validation est l'ajout du lien) |
  | Formulaire | `←` `→` `↑` `↓` | Changer d'agent dans le sélecteur |
  | Formulaire | `Tab` | Circuler dans les champs, sans jamais sortir de la modale |
  | Recherche | `↑` `↓` puis `Entrée` | Parcourir les résultats et ouvrir le résultat actif |
  | Tâche | `Entrée` | Envoyer le message du composeur |

- Aucun raccourci d'écran ne se déclenche pendant une saisie (champ, zone de texte, liste déroulante) ni avant l'authentification.
- Le sélecteur d'agent est un groupe de radios (`role="radiogroup"`, `aria-checked`) à tabulation roulante : un seul arrêt de `Tab` pour tout le groupe, les flèches déplacent la sélection et le focus ensemble.

### Plan de tâches : la proposition est un brouillon

- Deux entrées, pas trois : un bouton « Plan de tâches » à côté de « Nouvelle tâche » sur la page d'un chantier, et un bouton « Créer et planifier » dans la modale « Nouveau chantier », qui crée le chantier puis ouvre la modale de plan. Le geste est le même que « Nouvelle tâche » à une autre échelle, d'où le voisinage ; la barre du haut du chantier reste réservée à Recette et Livrer.
- La modale a deux temps dans le même cadre : un formulaire (précisions facultatives, dépôt à lire, agent), puis la proposition.
- **L'attente est l'attente d'un agent, et se montre comme telle** : le même objet que dans une conversation (`.msg-thinking`, voir « Micro-interactions » dans CLAUDE.md), à la place que la proposition occupera. L'avatar de l'agent respire, les trois points battent, le libellé ondule, et un compteur `m:ss` avance à côté. Le bouton cliqué porte lui aussi les trois points : c'est le premier endroit où l'on croit l'interface bloquée. Le compteur est le seul élément qui survit à `prefers-reduced-motion` (qui éteint toutes les animations), et c'est lui qui distingue vraiment « ça travaille » de « c'est figé » : lire un dépôt prend parfois deux minutes. Aucune barre de progression : on ne sait pas où en est l'agent, seul l'ordre de grandeur est annoncé, une fois. Fermer la modale arrête le minuteur et périme la réponse en vol, qui ne peut donc pas la rouvrir plus tard.
- Le sélecteur d'agent ne liste que les agents capables de planifier (voir « Plan de tâches » dans les endpoints). Aucun agent capable : la modale le dit et ne propose rien à remplir. L'agent choisi planifie **et** fait ensuite le travail (une tâche se réassigne après coup si besoin).
- La proposition est un brouillon : chaque étape est un bloc au titre et au prompt modifiables, avec une croix pour la retirer. Ce qui a été corrigé à la main est relu avant tout re-rendu (retirer une étape réécrit la liste). Retirer la dernière étape ramène au formulaire.
- Une seule case à cocher, cochée par défaut : « Enchaîner : chaque tâche démarre quand la précédente est acceptée ». C'est ce qui fait d'une liste d'étapes une succession, et donc un seul agent au travail à la fois.
- Le bouton de création dit combien de tâches il crée (« Créer les 3 tâches »). Les créations sont séquentielles ; une erreur en cours de route garde les étapes restantes dans la modale et annonce combien de tâches sont déjà créées, plutôt que de tout perdre.

### Importer une issue GitHub : un pré-remplissage, pas un troisième bouton

- **L'entrée est dans la modale « Nouvelle tâche »**, pas au-dessus de la liste des tâches : « Depuis une issue GitHub », au trait, de la même famille que « Joindre une image » (une action facultative posée au-dessus du champ qu'elle remplit). Deux raisons de ne pas en faire un bouton voisin de « Plan de tâches » et « Nouvelle tâche » : ce que l'import produit est exactement ce que ce formulaire produit (une tâche, un titre, une consigne, un agent, un dépôt), et une action rare ne prend pas la place d'une action fréquente. Et surtout pas caché sous un menu de « Plan de tâches » : une issue n'est pas un plan, personne n'irait la chercher là.
- **Visible seulement si le projet a un dépôt sur github.com** (`Project.githubRepos`). Sur un projet GitLab ou sans remote, la ligne n'existe pas.
- Le choix se fait dans une liste (numéro, titre, labels, auteur, âge), avec un champ de recherche qui interroge la forge (temporisation de 350 ms, `Entrée` cherche tout de suite). Une recherche en cours estompe la liste précédente au lieu de la vider : la vider ferait clignoter la modale à chaque frappe. Les labels ne portent pas leur couleur GitHub, qui décorerait sans rien décider.
- **Choisir une issue ne crée rien** : le titre de la tâche devient celui de l'issue, la consigne devient « Corrige l'issue GitHub #N : titre », son URL et son corps, et le dépôt visé devient celui de l'issue. Tout reste modifiable, et c'est le bouton de création habituel qui lance l'agent. La consigne s'ouvre sur plus de lignes quand elle est déjà remplie : une issue importée se relit.
- Les deux modales occupent le même emplacement : la saisie en cours est relue avant d'ouvrir la liste et restituée au retour, que l'on ait choisi une issue ou renoncé (« Annuler » revient au formulaire, pas au kanban).
