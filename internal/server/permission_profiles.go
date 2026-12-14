package server

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// permissionProfile bundles the command permissions and writable package
// cache required by a development stack. Profiles are enabled explicitly in
// project settings; repository contents never grant command permissions.
type permissionProfile struct {
	ID           string
	AllowedTools []string
	// Denied s'ajoute au refus passé au CLI quand le profil est actif.
	Denied []string
	// Environment est nil pour un profil sans cache (git, gh).
	Environment func(string) map[string]string
	// Shared nomme les variables de Environment qui ne désignent que des
	// téléchargements ou un cache de build, sûrs en accès concurrent : elles
	// seules passent au niveau du projet avec Project.SharedCache. Binaires,
	// outils globaux et configuration restent propres à la tâche.
	Shared []string
}

// ghWriteDenied remplace Bash(gh:*) dans le refus quand le profil gh est
// actif : un refus l'emporte sur une autorisation, Bash(gh:*) bloquerait aussi
// la lecture. Toute écriture sur la forge reste refusée, gh api compris (il
// sait faire un POST). Une sous-commande absente d'ici n'est pas autorisée
// pour autant : seule l'allowlist l'est, ce refus garde le cas où l'humain
// ajouterait Bash(gh:*) à Project.AllowedTools.
var ghWriteDenied = []string{
	"Bash(gh api:*)", "Bash(gh browse:*)",
	"Bash(gh pr create:*)", "Bash(gh pr merge:*)", "Bash(gh pr close:*)", "Bash(gh pr reopen:*)",
	"Bash(gh pr edit:*)", "Bash(gh pr comment:*)", "Bash(gh pr review:*)", "Bash(gh pr ready:*)",
	"Bash(gh pr checkout:*)", "Bash(gh pr lock:*)", "Bash(gh pr unlock:*)", "Bash(gh pr revert:*)",
	"Bash(gh pr update-branch:*)",
	"Bash(gh issue create:*)", "Bash(gh issue close:*)", "Bash(gh issue reopen:*)",
	"Bash(gh issue edit:*)", "Bash(gh issue comment:*)", "Bash(gh issue delete:*)",
	"Bash(gh issue transfer:*)", "Bash(gh issue pin:*)", "Bash(gh issue unpin:*)",
	"Bash(gh issue lock:*)", "Bash(gh issue unlock:*)", "Bash(gh issue develop:*)",
	"Bash(gh run rerun:*)", "Bash(gh run cancel:*)", "Bash(gh run delete:*)", "Bash(gh run download:*)",
	"Bash(gh workflow run:*)", "Bash(gh workflow enable:*)", "Bash(gh workflow disable:*)",
	"Bash(gh release create:*)", "Bash(gh release edit:*)", "Bash(gh release delete:*)",
	"Bash(gh release upload:*)", "Bash(gh release delete-asset:*)", "Bash(gh release download:*)",
	"Bash(gh repo create:*)", "Bash(gh repo delete:*)", "Bash(gh repo edit:*)", "Bash(gh repo fork:*)",
	"Bash(gh repo rename:*)", "Bash(gh repo archive:*)", "Bash(gh repo unarchive:*)",
	"Bash(gh repo sync:*)", "Bash(gh repo clone:*)", "Bash(gh repo set-default:*)",
	"Bash(gh repo deploy-key:*)", "Bash(gh repo autolink:*)",
	"Bash(gh secret:*)", "Bash(gh variable:*)", "Bash(gh auth:*)", "Bash(gh gist:*)",
	"Bash(gh extension:*)", "Bash(gh label:*)", "Bash(gh ssh-key:*)", "Bash(gh gpg-key:*)",
	"Bash(gh codespace:*)", "Bash(gh cache:*)", "Bash(gh ruleset:*)", "Bash(gh project:*)",
	"Bash(gh org:*)", "Bash(gh alias:*)", "Bash(gh config:*)", "Bash(gh agent-task:*)",
	"Bash(gh copilot:*)", "Bash(gh attestation:*)",
}

// claudeDenied est le refus réellement passé au CLI claude d'une tâche : le
// refus figé, où Bash(gh:*) cède la place à ghWriteDenied si le profil gh est
// actif, plus les refus propres aux profils actifs. Il ne fait que grandir,
// sauf pour gh, et seulement vers la lecture.
func claudeDenied(profileIDs []string) string {
	denied := claudeDeniedTools
	var extra []string
	for _, id := range profileIDs {
		profile, ok := permissionProfileByID(id)
		if !ok {
			continue
		}
		if profile.ID == "gh" {
			denied = strings.Replace(denied, "Bash(gh:*),", strings.Join(ghWriteDenied, ",")+",", 1)
		}
		extra = append(extra, profile.Denied...)
	}
	if len(extra) > 0 {
		denied += "," + strings.Join(extra, ",")
	}
	return denied
}

var permissionProfiles = []permissionProfile{
	{
		// git au-delà du socle (qui lit et commite) : rejouer, fusionner,
		// défaire dans le worktree de la tâche, dont la branche est jetable, et
		// lire l'historique plus finement. Ni push (refus figé), ni amend, ni
		// changement ou suppression de branche : la tâche reste sur la sienne
		// (voir IsOnBranch). fetch est une lecture réseau.
		ID: "git",
		AllowedTools: []string{
			"Bash(git rebase:*)", "Bash(git merge:*)", "Bash(git cherry-pick:*)",
			"Bash(git reset:*)", "Bash(git restore:*)", "Bash(git stash:*)",
			"Bash(git rm:*)", "Bash(git mv:*)", "Bash(git fetch:*)",
			"Bash(git blame:*)", "Bash(git grep:*)", "Bash(git rev-parse:*)",
			"Bash(git rev-list:*)", "Bash(git merge-base:*)", "Bash(git ls-files:*)",
			"Bash(git show-ref:*)", "Bash(git describe:*)", "Bash(git shortlog:*)",
			"Bash(git reflog:*)", "Bash(git range-diff:*)",
			"Bash(git branch --show-current:*)", "Bash(git branch --list:*)",
			"Bash(git worktree list:*)",
		},
		Denied: []string{"Bash(git rebase --exec:*)", "Bash(git rebase -x:*)"},
	},
	{
		// gh en lecture seule : relire une PR, ses commentaires, sa CI, une
		// issue. Rien n'est écrit sur la forge hors livraison (invariant 3) :
		// les sous-commandes d'écriture et gh api restent refusées (ghWriteDenied).
		ID: "gh",
		AllowedTools: []string{
			"Bash(gh pr view:*)", "Bash(gh pr list:*)", "Bash(gh pr diff:*)",
			"Bash(gh pr checks:*)", "Bash(gh pr status:*)",
			"Bash(gh issue view:*)", "Bash(gh issue list:*)", "Bash(gh issue status:*)",
			"Bash(gh run view:*)", "Bash(gh run list:*)", "Bash(gh run watch:*)",
			"Bash(gh workflow list:*)", "Bash(gh workflow view:*)",
			"Bash(gh release list:*)", "Bash(gh release view:*)",
			"Bash(gh repo view:*)", "Bash(gh search:*)", "Bash(gh status:*)",
		},
	},
	{
		ID:     "ruby",
		Shared: []string{"BUNDLE_USER_CACHE"},
		AllowedTools: []string{
			"Bash(bundle:*)", "Bash(bundler:*)", "Bash(gem:*)",
			"Bash(rake:*)", "Bash(ruby:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"BUNDLE_APP_CONFIG": filepath.Join(root, "config"),
				"BUNDLE_BIN":        filepath.Join(root, "bin"),
				"BUNDLE_PATH":       filepath.Join(root, "bundle"),
				"BUNDLE_USER_CACHE": filepath.Join(root, "cache"),
				"GEM_HOME":          filepath.Join(root, "gems"),
			}
		},
	},
	{
		ID:     "node",
		Shared: []string{"NPM_CONFIG_CACHE", "YARN_CACHE_FOLDER"},
		AllowedTools: []string{
			"Bash(node:*)", "Bash(npm:*)", "Bash(npx:*)",
			"Bash(pnpm:*)", "Bash(yarn:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"COREPACK_HOME":      filepath.Join(root, "corepack"),
				"NPM_CONFIG_CACHE":   filepath.Join(root, "npm"),
				"PNPM_HOME":          filepath.Join(root, "pnpm"),
				"YARN_CACHE_FOLDER":  filepath.Join(root, "yarn"),
				"YARN_GLOBAL_FOLDER": filepath.Join(root, "yarn-global"),
			}
		},
	},
	{
		ID:     "php",
		Shared: []string{"COMPOSER_CACHE_DIR"},
		AllowedTools: []string{
			"Bash(composer:*)", "Bash(php:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"COMPOSER_CACHE_DIR": filepath.Join(root, "cache"),
				"COMPOSER_HOME":      filepath.Join(root, "composer"),
			}
		},
	},
	{
		ID:     "python",
		Shared: []string{"PIP_CACHE_DIR", "POETRY_CACHE_DIR", "UV_CACHE_DIR"},
		AllowedTools: []string{
			"Bash(pip:*)", "Bash(pip3:*)", "Bash(pytest:*)",
			"Bash(python:*)", "Bash(python3:*)", "Bash(ruff:*)", "Bash(uv:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"PIP_CACHE_DIR":                filepath.Join(root, "pip"),
				"PIPENV_CACHE_DIR":             filepath.Join(root, "pipenv"),
				"POETRY_CACHE_DIR":             filepath.Join(root, "poetry"),
				"UV_CACHE_DIR":                 filepath.Join(root, "uv"),
				"VIRTUALENV_OVERRIDE_APP_DATA": filepath.Join(root, "virtualenv"),
			}
		},
	},
	{
		ID:     "go",
		Shared: []string{"GOCACHE", "GOMODCACHE"},
		AllowedTools: []string{
			"Bash(go:*)", "Bash(gofmt:*)", "Bash(golangci-lint:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"GOBIN":      filepath.Join(root, "bin"),
				"GOCACHE":    filepath.Join(root, "build"),
				"GOMODCACHE": filepath.Join(root, "modules"),
			}
		},
	},
	{
		ID: "rust",
		AllowedTools: []string{
			"Bash(cargo:*)", "Bash(clippy:*)", "Bash(rustc:*)", "Bash(rustfmt:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"CARGO_HOME":       filepath.Join(root, "cargo"),
				"CARGO_TARGET_DIR": filepath.Join(root, "target"),
			}
		},
	},
	{
		// Docker, Compose (plugin et binaire historique) et act, qui rejoue les
		// workflows GitHub Actions dans des conteneurs. Accéder au démon Docker
		// équivaut à être root sur la machine (un -v /:/host suffit) : ce profil
		// sort l'agent du worktree, d'où un choix humain explicite. Le refus ne
		// couvre que les sorties évidentes vers un registre (push, login,
		// contexte distant) ; un --push glissé au milieu d'un build lui échappe.
		ID: "docker",
		AllowedTools: []string{
			"Bash(docker:*)", "Bash(docker-compose:*)", "Bash(act:*)",
		},
		Denied: []string{
			"Bash(docker push:*)", "Bash(docker image push:*)", "Bash(docker manifest push:*)",
			"Bash(docker compose push:*)", "Bash(docker-compose push:*)",
			"Bash(docker buildx imagetools create:*)", "Bash(docker trust:*)",
			"Bash(docker login:*)", "Bash(docker logout:*)",
			"Bash(docker context:*)", "Bash(docker plugin install:*)",
			"Bash(docker build --push:*)", "Bash(docker buildx build --push:*)",
		},
	},
	{
		// Piloter un navigateur pour vérifier son travail : les lanceurs
		// (Playwright, Cypress, chromedriver) et les binaires Chrome/Chromium
		// eux-mêmes. Les navigateurs téléchargés pèsent plusieurs centaines de
		// Mo : le cache les sort du worktree, donc du diff, et sa part
		// « téléchargements » se partage au niveau du projet.
		// Deux limites à dire franchement, car ce profil est un choix humain :
		//   - un navigateur a le réseau, et lancé sans --user-data-dir il ouvre
		//     le profil par défaut de l'utilisateur, avec ses cookies et ses
		//     sessions. Aucun refus par préfixe ne peut l'empêcher : les options
		//     viennent après le binaire, dans n'importe quel ordre ;
		//   - ce profil ne refuse donc que ce qu'un préfixe attrape vraiment,
		//     `playwright install-deps`, qui installe des paquets système avec
		//     sudo, hors du worktree comme hors du cache.
		ID:     "browser",
		Shared: []string{"CYPRESS_CACHE_FOLDER", "PLAYWRIGHT_BROWSERS_PATH", "PUPPETEER_CACHE_DIR"},
		AllowedTools: []string{
			"Bash(playwright:*)", "Bash(npx playwright:*)",
			"Bash(cypress:*)", "Bash(npx cypress:*)",
			"Bash(chromedriver:*)", "Bash(chrome-headless-shell:*)",
			"Bash(chrome:*)", "Bash(chromium:*)", "Bash(chromium-browser:*)",
			"Bash(google-chrome:*)", "Bash(google-chrome-stable:*)",
		},
		Denied: []string{
			"Bash(playwright install-deps:*)", "Bash(npx playwright install-deps:*)",
		},
		Environment: func(root string) map[string]string {
			return map[string]string{
				"CYPRESS_CACHE_FOLDER":     filepath.Join(root, "cypress"),
				"PLAYWRIGHT_BROWSERS_PATH": filepath.Join(root, "playwright"),
				"PUPPETEER_CACHE_DIR":      filepath.Join(root, "puppeteer"),
			}
		},
	},
	{
		// Explorer Internet : la recherche et la lecture de pages par les outils
		// de claude, plus curl et wget pour ce que WebFetch ne sait pas lire (une
		// API, un fichier à télécharger). C'est ce profil qui tient WebFetch :
		// hors de lui, le socle d'une tâche ne sort pas de la machine.
		// Un accès sortant est aussi un canal de fuite : tout ce que l'agent a lu
		// dans le dépôt peut partir dans une URL, et aucun refus ne distingue la
		// lecture de l'envoi. D'où un choix humain, par projet.
		// Le refus ne couvre donc que ce qu'un préfixe attrape vraiment : les
		// formes courantes d'envoi d'un corps de requête, et les deux options qui
		// lisent les arguments de curl dans un fichier, hors de portée du refus.
		// Les options venant après le binaire dans n'importe quel ordre, un envoi
		// déterminé lui échappe, comme un `| sh`.
		ID: "web",
		AllowedTools: []string{
			"WebFetch", "WebSearch",
			"Bash(curl:*)", "Bash(wget:*)",
		},
		Denied: []string{
			"Bash(curl -X POST:*)", "Bash(curl -X PUT:*)", "Bash(curl -X PATCH:*)",
			"Bash(curl -X DELETE:*)", "Bash(curl --request:*)",
			"Bash(curl -d:*)", "Bash(curl --data:*)",
			"Bash(curl -F:*)", "Bash(curl --form:*)",
			"Bash(curl -T:*)", "Bash(curl --upload-file:*)",
			"Bash(curl -K:*)", "Bash(curl --config:*)",
			"Bash(wget --post-data:*)", "Bash(wget --post-file:*)", "Bash(wget --method:*)",
		},
	},
}

// profileManifests nomme, pour chaque profil de pile, les fichiers de racine
// qui prouvent que le dépôt emploie cette technologie. docker n'y figure pas :
// un Dockerfile ne dit pas que les agents ont besoin du démon Docker, et ce
// profil vaut un accès root à la machine (voir sa déclaration plus haut).
// browser non plus, pour la même raison : un playwright dans les dépendances ne
// dit pas qu'on accepte un navigateur avec le réseau et le profil de
// l'utilisateur. web non plus : aucun fichier du dépôt ne dit qu'on accepte un
// accès sortant, donc un canal par lequel ce que l'agent a lu peut partir. git
// et gh non plus : ils ne décrivent pas une pile mais ce qu'on accepte de
// confier à un agent.
var profileManifests = map[string][]string{
	"node":   {"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb"},
	"go":     {"go.mod", "go.work"},
	"php":    {"composer.json", "composer.lock"},
	"python": {"pyproject.toml", "requirements.txt", "setup.py", "setup.cfg", "Pipfile", "tox.ini"},
	"ruby":   {"Gemfile", "Gemfile.lock", "Rakefile", "*.gemspec"},
	"rust":   {"Cargo.toml"},
}

// detectPermissionProfiles lit les manifestes à la racine d'un dépôt et rend
// les profils que sa pile demande, dans l'ordre stable de l'UI. C'est une
// proposition pour la configuration automatique, jamais une autorisation :
// seuls les réglages du projet activent un profil. Sillage le lit lui-même
// pour qu'un dépôt node reste un dépôt node même quand l'agent n'a pas
// répondu, ou qu'il n'a trouvé aucune commande à proposer.
func detectPermissionProfiles(dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	exists := func(pattern string) bool {
		if !strings.ContainsRune(pattern, '*') {
			st, err := os.Stat(filepath.Join(dir, pattern))
			return err == nil && !st.IsDir()
		}
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		return err == nil && len(matches) > 0
	}
	var ids []string
	for id, patterns := range profileManifests {
		for _, pattern := range patterns {
			if exists(pattern) {
				ids = append(ids, id)
				break
			}
		}
	}
	out, _ := NormalizePermissionProfiles(ids)
	return out
}

func permissionProfileByID(id string) (permissionProfile, bool) {
	for _, profile := range permissionProfiles {
		if profile.ID == id {
			return profile, true
		}
	}
	return permissionProfile{}, false
}

// NormalizePermissionProfiles validates user-selected profile IDs, removes
// duplicates, and returns them in the stable order used by the UI.
func NormalizePermissionProfiles(ids []string) ([]string, error) {
	selected := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := permissionProfileByID(id); !ok {
			return nil, fmt.Errorf("unknown permission profile: %s", id)
		}
		selected[id] = true
	}
	out := []string{}
	for _, profile := range permissionProfiles {
		if selected[profile.ID] {
			out = append(out, profile.ID)
		}
	}
	return out, nil
}

func permissionProfileTools(ids []string) []string {
	var tools []string
	for _, id := range ids {
		if profile, ok := permissionProfileByID(id); ok {
			tools = append(tools, profile.AllowedTools...)
		}
	}
	return tools
}

type permissionRuntime struct {
	Env          []string
	WritableDirs []string
}

// preparePermissionRuntime creates task-scoped package caches outside Git
// worktrees. This keeps downloads reusable across follow-up turns without
// letting one task poison another task's toolchain or polluting reviewed diffs.
// Project.SharedCache lifts downloads (profile.Shared) to the project: faster,
// at the price of that isolation, hence an explicit human choice.
// WritableDirs lets the Codex sandbox expose only the selected caches.
func preparePermissionRuntime(dataDir string, task Task, project Project) (permissionRuntime, error) {
	if len(project.PermissionProfiles) == 0 {
		return permissionRuntime{}, nil
	}
	cacheRoot, err := filepath.Abs(filepath.Join(dataDir, packageCacheDir, task.ID))
	if err != nil {
		return permissionRuntime{}, err
	}
	overrides := map[string]string{}
	var pathDirs, writableDirs []string
	for _, id := range project.PermissionProfiles {
		profile, ok := permissionProfileByID(id)
		if !ok {
			continue
		}
		if profile.Environment == nil {
			continue
		}
		root := filepath.Join(cacheRoot, profile.ID)
		if err := os.MkdirAll(root, 0o700); err != nil {
			return permissionRuntime{}, fmt.Errorf("cannot prepare %s permission profile: %w", profile.ID, err)
		}
		writableDirs = append(writableDirs, root)
		for key, value := range profile.Environment(root) {
			overrides[key] = value
		}
		if project.SharedCache && len(profile.Shared) > 0 {
			shared := filepath.Join(filepath.Dir(cacheRoot), sharedCachePrefix+project.ID, profile.ID)
			if err := os.MkdirAll(shared, 0o700); err != nil {
				return permissionRuntime{}, fmt.Errorf("cannot prepare %s shared cache: %w", profile.ID, err)
			}
			writableDirs = append(writableDirs, shared)
			env := profile.Environment(shared)
			for _, key := range profile.Shared {
				overrides[key] = env[key]
			}
		}
		switch profile.ID {
		case "ruby":
			pathDirs = append(pathDirs, filepath.Join(root, "bin"), filepath.Join(root, "gems", "bin"))
		case "node":
			pathDirs = append(pathDirs, filepath.Join(root, "pnpm"))
		case "php":
			pathDirs = append(pathDirs, filepath.Join(root, "composer", "vendor", "bin"))
		case "go":
			pathDirs = append(pathDirs, filepath.Join(root, "bin"))
		case "rust":
			pathDirs = append(pathDirs, filepath.Join(root, "cargo", "bin"))
		}
	}
	if len(pathDirs) > 0 {
		overrides["PATH"] = strings.Join(append(pathDirs, os.Getenv("PATH")), string(os.PathListSeparator))
	}
	return permissionRuntime{
		Env:          environmentWithOverrides(os.Environ(), overrides),
		WritableDirs: writableDirs,
	}, nil
}

func environmentWithOverrides(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	blocked := make(map[string]bool, len(keys))
	for _, key := range keys {
		blocked[key] = true
	}
	out := make([]string, 0, len(base)+len(keys))
	for _, entry := range base {
		key, _, found := strings.Cut(entry, "=")
		if !found || !blocked[key] {
			out = append(out, entry)
		}
	}
	for _, key := range keys {
		out = append(out, key+"="+overrides[key])
	}
	return out
}
