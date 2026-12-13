# Spec : la fabrique (ce que Sillage fait sans qu'on le lui demande)

Spec de fournée. `docs/SPEC-API.md` §« Fabrique » est le contrat courant et fait foi sur les
détails. Ce document porte le « pourquoi » et la trace des pistes écartées (§7). Vocabulaire :
« fabrique » côté UI et docs, `Factory` côté code.

## 1. Le problème

Sillage a résolu la production. Il n'a pas résolu la relecture, et c'est devenu le seul goulot.

Le calcul est simple. Le temps de cycle d'une tâche vaut son encours divisé par le débit qui
l'absorbe (Little). Le débit de production est désormais élastique : trois agents de plus, et trois
fois plus de diffs arrivent. Le débit de relecture, lui, est fixe, parce que c'est une personne qui
lit. Ajouter des agents n'accélère donc rien, ça allonge la file devant l'humain. Et chez Sillage
cette file coûte deux fois, puisqu'une tâche qui attend finit par devoir être rebasée sur le travail
accepté avant elle (`rebaseSiblingTasks`).

Le modèle industriel de l'usine éteinte dit où chercher. Une ligne qui tourne la nuit sans personne
n'y arrive pas parce que ses robots sont bons, mais parce que son contrôle qualité est instrumenté
et que toute pièce hors tolérance est reprise sans opérateur. L'automatisation de la production
était acquise depuis trente ans ; ce qui a débloqué le reste, c'est la métrologie en ligne. La
conséquence, transposée : il ne s'agit pas de donner plus d'autonomie aux agents, il s'agit de
**faire varier le coût de relecture selon le risque**, et de ne déranger l'humain que pour ce que
les machines n'ont pas pu certifier.

Deux limites à poser tout de suite. Une usine éteinte exige un produit à faible variance, et le
logiciel n'en a aucune : chaque tâche est un prototype. La fabrique ne vise donc pas tout le flux,
mais les changements répétables, ceux que la veille d'entretien produit déjà. Et une ligne
automatisée ne supprime pas l'humain, elle déplace son travail de l'exécution vers l'outillage et
le traitement des exceptions : la fabrique se règle, et mal réglée elle produit du rebut plus vite.

## 2. Le modèle

**Cinq réglages par projet, sous un seul objet `Project.factory`, chacun répondant à une question
que l'humain se pose aujourd'hui à la main.**

| Réglage | La question à laquelle il répond |
| --- | --- |
| `repair` | Faut-il me montrer un travail qui ne passe pas les tests ? |
| `wip` | Combien de travail à relire j'accepte d'avoir devant moi ? |
| `readBudget` | Combien de temps de lecture ce travail me coûte-t-il ? |
| `autoAccept` | Qu'est-ce qui peut entrer dans la branche du chantier sans que je l'ouvre ? |
| `night` | Quand ce travail doit-il être fait ? |

Tout est éteint par défaut, projet par projet. Un Sillage sans fabrique réglée se comporte
exactement comme avant.

### La ligne que la fabrique ne franchit pas

L'acceptation d'une tâche est une **fusion locale** dans la branche du chantier : réversible,
confinée à la machine, sans effet sur une forge. La livraison, elle, est la seule action sortante du
produit et reste un geste humain confirmé (invariant 2 de `CONTRIBUTING.md`). La fabrique s'arrête
donc exactement là : elle peut produire, corriger, mesurer et accepter, elle ne livre jamais.

C'est ce qui rend l'automatisation acceptable. Une acceptation automatique qu'on regrette se défait
avec git ; un push qu'on regrette est public.

### `repair` : la reprise avant le contrôle

Aujourd'hui une vérification rouge remonte telle quelle à l'humain, qui lit un diff, constate que
les tests ne passent pas, et renvoie l'agent corriger. Trois gestes pour une information que la
machine avait déjà.

Avec `repair: n`, une vérification rouge relance l'agent avec la fin de sa sortie, au plus n fois
d'affilée. L'humain ne voit que ce qui n'a pas pu être réparé, et il le voit avec un marqueur
`[repair-limit:n]` au fil : la tâche a essayé, elle a échoué, c'est une information.

La reprise prime sur le relecteur, qu'elle annule : un binôme n'a pas à relire un travail qui ne
compile pas. Un message humain remet le compteur à zéro, comme pour la boucle du binôme.

### `wip` : l'autorisation de produire

Un kanban n'est pas un tableau de bord, c'est un dispositif qui **refuse de produire** quand l'aval
est saturé. Sillage affichait le kanban sans en garder le mécanisme.

Avec `wip: n`, un projet qui a déjà n tâches à relire refuse d'en lancer une nouvelle, avec un
message qui dit combien attendent. Contre-intuitif pour un produit qui pilote des agents, mais c'est
le seul réglage qui agit sur la cause et non sur les symptômes : sans lui, les quatre autres ne font
que remplir la file plus vite.

### `readBudget` : la mesure, par cribelo

Une porte ne vaut que si elle mesure. La vérification projet répond par oui ou non, ce qui suffit
pour « est-ce que ça marche » et ne dit rien de « combien ça me coûte à relire ».

[cribelo](https://github.com/cribelo/cribelo) répond à cette question : il rend un plan de
relecture, en minutes de lecture, avec les fichiers à lire dans l'ordre et ceux à survoler, et sa
porte `--fail-over <durée>` sort en erreur quand le travail dépasse le budget. Avec
`readBudget: "20m"`, Sillage appelle cribelo dans le worktree après chaque exécution, garde son
texte comme plan de relecture, et le code de retour devient une porte à côté de la vérification
projet.

Un seul sous-process rend les deux : le plan est ce que l'humain lit, le code de retour est ce que
la fabrique décide. Et la sortie de cribelo n'est **pas parsée** : son texte est fait pour être lu,
il n'est pas un contrat, et un plan de relecture affiché tel quel vaut mieux qu'un plan reconstruit
à partir d'un format qui peut changer. Un budget vide garde le plan et éteint la porte ; cribelo
absent du PATH n'est pas une erreur, il n'y a simplement pas de plan.

### `autoAccept` : la relecture par exception

C'est le réglage qui change la journée, et le seul qui demande de la confiance. Une tâche
s'auto-accepte si, et seulement si, les quatre conditions tiennent ensemble :

1. le projet l'a demandé ;
2. la tâche a un **relecteur**, et son verdict est `approve` ;
3. **toutes les portes** sont vertes (vérification projet, budget de lecture) ;
4. verdict et portes portent sur le **travail courant** (même empreinte que `Task.workSha`).

Pas de règle sur les fichiers touchés, pas de score composite, pas de liste d'exceptions. Exiger un
second regard est une garantie plus solide qu'un périmètre de chemins, qui se contourne au premier
refactoring. Et l'exigence d'empreinte est ce qui empêche une approbation d'hier de valider le code
d'aujourd'hui.

Une tâche auto-acceptée porte un marqueur `[auto-accepted:factory]` au fil et reste ouvrable : rien
n'est caché, le diff est toujours là, et le chantier attend toujours une livraison humaine.

### `night` : la fournée

Le geste littéralement « dark » : la production se fait quand personne ne regarde.

Une tâche peut être créée **pour la nuit** (`waitsForNight`). Elle est visible, en attente, et la
fabrique la démarre quand l'heure entre dans la fenêtre du projet, au plus `max` par relève et sans
jamais dépasser la limite `wip`. Le matin, le travail est fait, les portes ont tourné, ce qui était
vert et approuvé est déjà dans la branche du chantier, et il reste à livrer.

L'humain arme, la ligne déclenche. C'est volontairement l'inverse d'un agent qui décide seul de
travailler : la règle « Sillage ne lance jamais un agent sur une tâche que personne n'a validée »
(`plan.go`) reste vraie, la validation est simplement donnée d'avance. C'est aussi ce qu'est un
signal kanban : une autorisation de produire, pas un ordre.

## 3. La boucle de rétroaction : les motifs de refus

Une usine qui éjecte trois fois la même pièce ne se contente pas de l'éjecter, elle corrige
l'outillage. Sillage oubliait chaque refus : le même travers revenait tâche après tâche.

Refuser une tâche demande donc un motif, en une ligne, facultatif. Les derniers motifs du projet
sont transmis aux agents avec le contexte du projet, sous un intitulé qui dit ce qu'ils sont : du
travail refusé ici, et pourquoi.

C'est la boucle la plus courte possible, et c'est délibéré. Pas d'agent de synthèse, pas de
proposition à valider : l'humain écrit la leçon lui-même, au moment où il est le plus précis, et
elle part telle quelle. Cinq motifs au plus, les plus récents ; au-delà c'est au contexte du projet
d'être écrit.

## 4. Ce que l'humain voit

Les cinq réglages tiennent dans un panneau « Fabrique » des réglages du projet, à côté de
Vérification et Recette. Chacun est une phrase avec un champ, pas une case à cocher dans une
grille : un réglage qui agit sans qu'on le regarde doit se lire comme une promesse.

Ailleurs, la fabrique se voit par ses effets, jamais par un indicateur de plus :

- les portes s'affichent comme la vérification projet s'affiche déjà (une ligne par porte, la plus
  grave en premier) ;
- le plan de relecture est un bloc de terminal en tête de l'onglet des modifications : le temps de
  lecture avant la lecture ;
- une tâche auto-acceptée se lit dans le fil, par son marqueur ;
- la limite d'encours ne s'affiche pas tant qu'elle n'est pas atteinte, et quand elle l'est, c'est
  le message d'erreur du lancement qui l'explique ;
- une tâche de nuit porte son attente comme une tâche qui attend une autre tâche la porte déjà.

Rien de tout cela n'est un nouvel écran.

## 5. Impacts sur les specs courantes

- `SPEC-API.md` : modèle `Project` (+`factory`), `Task` (+`repairs`, +`readPlan`, +`cancelReason`,
  +`waitsForNight`) ; `POST /api/tasks` (+`night`), `POST /api/tasks/{id}/cancel` (+`reason`) ;
  section « Fabrique » ; règles UI.
- `SPEC-BACKEND.md` : `factory.go` (fournée), portes et reprise dans `check.go`, motifs de refus
  dans le contexte des agents.
- `CONTRIBUTING.md` : l'invariant 2 reste vrai, l'auto-acceptation n'est pas une action sortante.

## 6. Découpage

1. **Reprise et encours** (`repair`, `wip`) : les deux réglages qui ne demandent aucune confiance
   nouvelle et qui agissent sur le goulot. C'est là qu'est le gain immédiat.
2. **Motifs de refus** : la boucle de rétroaction.
3. **Portes et plan de relecture** (`readBudget`, cribelo) : la métrologie, sans laquelle le 4
   n'est pas défendable.
4. **Acceptation par exception** (`autoAccept`).
5. **Fournée** (`night`).

## 7. Pistes écartées, et pourquoi

- **Un score de confiance composite.** Agréger les portes en un scalaire pondéré donne un nombre
  qu'on ne sait pas expliquer, et qui invite à régler un seuil au doigt mouillé. Quatre conditions
  booléennes se lisent dans la phrase qui les énonce.
- **Un périmètre de fichiers pour l'auto-acceptation** (« seuls les manifestes et la CI »). Séduisant
  sur le papier, faux dès le premier refactoring qui déplace un fichier. Le second regard d'un
  relecteur couvre le même besoin sans liste à maintenir.
- **Parser la sortie de cribelo** pour pondérer le diff fichier par fichier dans l'UI. Le format
  n'est pas un contrat, et un parser à l'aveugle casse au premier changement de rendu. À reprendre
  si cribelo publie une sortie machine : `cribelo --json` donnerait l'ordre de lecture dans l'arbre
  des fichiers du diff, ce qui est le bon endroit.
- **Un agent qui synthétise les refus** en consignes de projet. Un tour de modèle pour reformuler
  cinq lignes que l'humain a déjà écrites, avec le risque d'en changer le sens.
- **Une fournée qui choisit elle-même son travail** dans les constats d'entretien. C'est le seul
  endroit où la dark factory demanderait de franchir la ligne « jamais d'agent sur une tâche non
  validée ». Armer la tâche d'avance coûte un clic et garde la ligne intacte.
- **Livrer automatiquement.** Jamais : c'est la promesse du produit.
