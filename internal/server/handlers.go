package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Server assemble l'état applicatif et expose le handler HTTP racine.
type Server struct {
	store        *Store
	hub          *Hub
	runner       *Runner
	previews     *PreviewSupervisor
	sessions     *SessionManager
	loginLimiter *LoginLimiter
	dataDir      string
	static       http.Handler

	// pwMu protège passwordHash, qui peut être remplacé en mémoire après le
	// rapatriement (clone) d'un espace de travail, sans redémarrage.
	pwMu         sync.RWMutex
	passwordHash string

	// lan : listener HTTPS optionnel sur le réseau local (voir lan.go).
	lan lanListener

	// autoSyncMu protège autoSyncStop (goroutine de synchronisation
	// automatique périodique, voir workspace.go).
	autoSyncMu   sync.Mutex
	autoSyncStop chan struct{}

	// syncErrMu protège lastSyncErr, état en mémoire uniquement (jamais
	// persisté) du dernier échec de synchronisation automatique.
	syncErrMu   sync.Mutex
	lastSyncErr string

	// updates : ce que la dernière vérification de mise à jour a appris, plus
	// la goroutine périodique (voir update.go). En mémoire uniquement.
	updates *updateTracker

	// rebaseMu sérialise les rebases automatiques déclenchés par une
	// acceptation (voir rebaseSiblingTasks) : deux acceptations rapprochées ne
	// doivent pas rejouer la même branche en parallèle. rebaseWG permet aux
	// tests d'attendre la fin de ces rebases, qui sont lancés en tâche de fond
	// pour ne pas retarder la réponse de l'acceptation.
	rebaseMu sync.Mutex
	rebaseWG sync.WaitGroup

	// bgWG suit les tâches de fond courtes lancées par une requête (le relevé
	// de mesures d'une livraison, voir metrics.go) : sans lui, un test rend la
	// main pendant qu'une goroutine écrit encore dans son dossier temporaire.
	bgWG sync.WaitGroup

	// watch : la Vigie (voir watch.go). En mémoire, hors signaux.
	watch *watcher

	// targetFetches espace les fetch de la branche de destination (target.go).
	targetFetches targetFetches
	prLookups     prLookups

	// autoconf : les autoconfigurations de projet (voir autoconfig.go).
	autoconf *autoconfTracker

	// factory : la fabrique (voir factory.go), fournée nocturne comprise.
	factory *factoryState
}

// waitRebases attend la fin des rebases automatiques en cours, et des tâches de
// fond courtes. Réservé aux tests : en production personne n'attend une
// opération de fond.
func (s *Server) waitRebases() { s.rebaseWG.Wait(); s.bgWG.Wait() }

// NewServer construit le serveur Sillage. webFS doit pointer vers le sous-répertoire
// "web" du système de fichiers embarqué (frontend statique).
func NewServer(store *Store, passwordHash, dataDir string, webFS fs.FS) *Server {
	hub := NewHub()
	s := &Server{
		store:        store,
		hub:          hub,
		runner:       NewRunner(store, hub),
		previews:     NewPreviewSupervisor(hub),
		sessions:     NewSessionManager(),
		loginLimiter: NewLoginLimiter(),
		passwordHash: passwordHash,
		dataDir:      dataDir,
		static:       staticWithRevalidation(webFS, http.FileServer(http.FS(webFS))),
		updates:      &updateTracker{},
		watch:        newWatcher(),
		autoconf:     newAutoconfTracker(),
		factory:      newFactoryState(),
	}
	// Avant d'écouter : aucun agent ne peut encore être lancé.
	s.runner.worktreeBusy = s.previews.IsRunningIn
	s.runner.autoAccept = s.factoryAutoAccept
	s.runner.sweepPackageCaches()
	s.runner.sweepDependencies()
	if store.GetWorkspace().AutoSync {
		s.startAutoSync()
	}
	// Sans effet sur une compilation locale (version "dev") ni si le réglage
	// est coupé : aucun appel réseau n'est fait dans ces deux cas.
	s.startUpdateChecker()
	// Ne fait rien, pas même un appel à gh, tant qu'aucun projet n'a activé
	// la Vigie.
	s.startWatcher()
	// Ne fait rien tant qu'aucun projet n'a réglé de fournée.
	s.startFactory()
	return s
}

// Shutdown arrête ce qui tourne pour le compte de Sillage : les recettes
// manuelles (voir docs/SPEC-RECETTE.md §3, rien ne survit à la fermeture) et la
// synchronisation automatique de l'espace de travail. Les agents ne sont pas
// interrompus : leur travail est dans un worktree, il survit au redémarrage.
func (s *Server) Shutdown() {
	s.previews.StopAll()
	s.stopAutoSync()
	s.stopUpdateChecker()
	s.stopWatcher()
	s.stopFactory()
	s.stopLAN()
	s.autoconf.stopAll()
}

// staticWithRevalidation ajoute un ETag (empreinte du contenu embarqué) et
// Cache-Control: no-cache aux fichiers statiques. Sans ça, embed.FS ne fournit
// aucune date de modification : la réponse n'a aucun validateur, le navigateur
// ne revalide jamais et continue de servir son ancienne copie de app.js après
// un rebuild. Les empreintes sont calculées une fois au démarrage (le frontend
// embarqué ne change pas en cours de route) ; http.ServeContent lit l'ETag déjà
// posé sur la réponse et répond 304 aux requêtes If-None-Match.
func staticWithRevalidation(webFS fs.FS, next http.Handler) http.Handler {
	etags := map[string]string{}
	_ = fs.WalkDir(webFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := fs.ReadFile(webFS, p)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(content)
		etags["/"+p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		if etag, ok := etags[path]; ok {
			w.Header().Set("Etag", etag)
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) getPasswordHash() string {
	s.pwMu.RLock()
	defer s.pwMu.RUnlock()
	return s.passwordHash
}

func (s *Server) setPasswordHash(hash string) {
	s.pwMu.Lock()
	defer s.pwMu.Unlock()
	s.passwordHash = hash
}

// Handler construit le mux HTTP complet avec ses middlewares.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/workspace", s.handleGetWorkspace)
	mux.HandleFunc("POST /api/workspace/setup", s.handleWorkspaceSetup)
	mux.HandleFunc("PATCH /api/workspace", s.handleUpdateWorkspace)
	mux.HandleFunc("POST /api/workspace/sync", s.handleWorkspaceSync)
	mux.HandleFunc("PATCH /api/settings", s.handleUpdateSettings)
	mux.HandleFunc("GET /api/update", s.handleGetUpdate)
	mux.HandleFunc("POST /api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /api/update/apply", s.handleUpdateApply)
	mux.HandleFunc("POST /api/agents", s.handleCreateAgent)
	mux.HandleFunc("PATCH /api/agents/{id}", s.handleUpdateAgent)
	mux.HandleFunc("DELETE /api/agents/{id}", s.handleDeleteAgent)
	mux.HandleFunc("POST /api/agents/{id}/fix-warning", s.handleFixAgentWarning)
	mux.HandleFunc("POST /api/projects", s.handleCreateProject)
	mux.HandleFunc("PATCH /api/projects/{id}", s.handleUpdateProject)
	mux.HandleFunc("POST /api/spaces/rename", s.handleRenameSpace)
	mux.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)
	mux.HandleFunc("POST /api/projects/{id}/mark-all-read", s.handleMarkProjectAllRead)
	mux.HandleFunc("POST /api/projects/{id}/archive-shipped", s.handleArchiveShipped)
	mux.HandleFunc("GET /api/projects/{id}/issues", s.handleProjectIssues)
	mux.HandleFunc("PUT /api/projects/{id}/watch", s.handleProjectWatch)
	mux.HandleFunc("GET /api/projects/{id}/claude-sessions", s.handleClaudeSessions)
	mux.HandleFunc("GET /api/projects/{id}/target-status", s.handleTargetStatus)
	mux.HandleFunc("POST /api/projects/{id}/target-status/update", s.handleTargetUpdate)
	mux.HandleFunc("POST /api/projects/{id}/upkeep", s.handleUpkeepNow)
	mux.HandleFunc("POST /api/projects/{id}/upkeep/stop", s.handleUpkeepStop)
	mux.HandleFunc("POST /api/projects/{id}/sources", s.handleAddSource)
	mux.HandleFunc("DELETE /api/projects/{id}/sources/{sourceId}", s.handleRemoveSource)
	mux.HandleFunc("POST /api/projects/{id}/monitors", s.handleAddMonitor)
	mux.HandleFunc("DELETE /api/projects/{id}/monitors/{monitorId}", s.handleRemoveMonitor)
	mux.HandleFunc("POST /api/projects/{id}/folders", s.handleAddFolder)
	mux.HandleFunc("DELETE /api/projects/{id}/folders/{folderId}", s.handleRemoveFolder)
	mux.HandleFunc("GET /api/projects/{id}/decisions", s.handleGetDecisions)
	mux.HandleFunc("PUT /api/projects/{id}/decisions", s.handleSetDecisions)
	mux.HandleFunc("POST /api/projects/{id}/factory/night", s.handleFactoryNightRun)
	mux.HandleFunc("POST /api/projects/{id}/autoconfigure", s.handleStartAutoconfig)
	mux.HandleFunc("POST /api/projects/{id}/autoconfigure/stop", s.handleStopAutoconfig)
	mux.HandleFunc("DELETE /api/projects/{id}/autoconfigure", s.handleForgetAutoconfig)
	mux.HandleFunc("POST /api/watch/check", s.handleWatchCheck)
	mux.HandleFunc("PATCH /api/signals/{id}", s.handleUpdateSignal)
	mux.HandleFunc("POST /api/signals/{id}/stop", s.handleStopSignal)
	mux.HandleFunc("POST /api/signals/{id}/refresh", s.handleRefreshSignal)
	mux.HandleFunc("POST /api/cards", s.handleCreateCard)
	mux.HandleFunc("PATCH /api/cards/{id}", s.handleUpdateCard)
	mux.HandleFunc("DELETE /api/cards/{id}", s.handleDeleteCard)
	mux.HandleFunc("GET /api/cards/{id}/delivery", s.handleCardDelivery)
	mux.HandleFunc("POST /api/cards/{id}/ship", s.handleCardShip)
	mux.HandleFunc("POST /api/cards/{id}/catch-up", s.handleCardCatchUp)
	mux.HandleFunc("POST /api/cards/{id}/plan", s.handleCardPlan)
	mux.HandleFunc("POST /api/cards/{id}/pr-draft", s.handleCardPRDraft)
	mux.HandleFunc("POST /api/tasks", s.handleCreateTask)
	mux.HandleFunc("PATCH /api/tasks/{id}", s.handleUpdateTask)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleDeleteTask)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("POST /api/tasks/{id}/messages", s.handlePostMessage)
	mux.HandleFunc("POST /api/tasks/{id}/reviewer", s.handleSetReviewer)
	mux.HandleFunc("POST /api/tasks/{id}/interrupt", s.handleInterrupt)
	mux.HandleFunc("POST /api/tasks/{id}/restart", s.handleRestartTask)
	mux.HandleFunc("POST /api/tasks/{id}/start", s.handleStartWaitingTask)
	mux.HandleFunc("POST /api/tasks/{id}/accept", s.handleAccept)
	mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleCancel)
	mux.HandleFunc("POST /api/tasks/{id}/reopen", s.handleReopen)
	mux.HandleFunc("POST /api/tasks/{id}/read", s.handleRead)
	mux.HandleFunc("POST /api/tasks/{id}/check", s.handleRunCheck)
	mux.HandleFunc("POST /api/tasks/{id}/review", s.handleReview)
	mux.HandleFunc("GET /api/tasks/{id}/attachments/{attId}", s.handleGetAttachment)
	mux.HandleFunc("GET /api/tasks/{id}/diff", s.handleDiff)
	mux.HandleFunc("POST /api/tasks/{id}/difftool", s.handleDifftool)
	mux.HandleFunc("GET /api/tasks/{id}/deliverables", s.handleDeliverables)
	mux.HandleFunc("GET /api/tasks/{id}/commits", s.handleTaskCommits)
	mux.HandleFunc("POST /api/cards/{id}/preview", s.handleCardPreview)
	mux.HandleFunc("POST /api/tasks/{id}/preview", s.handleTaskPreview)
	mux.HandleFunc("POST /api/previews/{id}/stop", s.handlePreviewStop)
	mux.HandleFunc("GET /api/previews/{id}/log", s.handlePreviewLog)
	mux.HandleFunc("GET /preview/{token}/{path...}", s.handlePreviewStatic)
	mux.HandleFunc("GET /api/events", s.hub.ServeSSE)
	mux.Handle("/", s.static)

	return s.withMiddleware(mux)
}

// withMiddleware applique l'authentification et la protection CSRF sur /api/*.
func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}

		if isMutatingMethod(r.Method) {
			ct := r.Header.Get("Content-Type")
			if !strings.HasPrefix(ct, "application/json") {
				writeError(w, http.StatusForbidden, "Content-Type application/json required")
				return
			}
		}

		if r.URL.Path != "/api/login" && s.getPasswordHash() != "" {
			cookie, err := r.Cookie(sessionCookieName)
			if err != nil || !s.sessions.Validate(cookie.Value) {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

// --- Helpers JSON ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	return dec.Decode(v)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// statusForStoreError distingue "not found" (404) des autres erreurs de
// validation (400) renvoyées par les méthodes du Store.
func statusForStoreError(err error) int {
	if strings.Contains(err.Error(), "not found") {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

// --- Auth ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.loginLimiter.Blocked(ip) {
		writeError(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
		return
	}

	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if bcrypt.CompareHashAndPassword([]byte(s.getPasswordHash()), []byte(body.Password)) != nil {
		s.loginLimiter.RecordFailure(ip)
		writeError(w, http.StatusUnauthorized, "invalid password")
		return
	}

	token, err := s.sessions.Create()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session creation failed")
		return
	}
	setSessionCookie(w, r, token)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.sessions.Delete(cookie.Value)
	}
	clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// --- État global ---

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	state := s.store.Snapshot()
	state.Workspace = s.workspaceStatus()
	state.Previews = s.previews.List()
	state.Update = s.UpdateStatus()
	state.Watch = s.WatchStatus()
	state.Lan = s.LanStatus()
	state.Autoconfigs = s.autoconf.list()
	state.ReadPlan = hasReadPlan()
	state.Pulse = livePulses(s.store.DataDir())
	writeJSON(w, http.StatusOK, state)
}

// --- Réglages globaux ---

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DisplayName *string `json:"displayName"`
		Lang        *string `json:"lang"`
		UpdateCheck *bool   `json:"updateCheck"`
		LAN         *bool   `json:"lan"`
		// DefaultAgentID : "" revient au choix automatique.
		DefaultAgentID *string `json:"defaultAgentId"`
		// SpaceIcon : l'icône d'un seul espace à la fois.
		SpaceIcon *struct {
			Space string `json:"space"`
			Icon  string `json:"icon"`
		} `json:"spaceIcon"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.SpaceIcon != nil {
		if _, err := s.store.SetSpaceIcon(body.SpaceIcon.Space, body.SpaceIcon.Icon); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if body.LAN != nil {
		// Ouvrir au réseau d'abord : un échec (pas de mot de passe, port pris)
		// ne doit pas laisser le réglage allumé sur un listener absent.
		if *body.LAN {
			if err := s.startLAN(); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				s.publishLan()
				return
			}
		} else {
			s.stopLAN()
		}
		if err := s.store.SetLAN(*body.LAN); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.publishLan()
	}
	if body.DefaultAgentID != nil {
		if _, err := s.store.SetDefaultAgent(*body.DefaultAgentID); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
	}
	settings, err := s.store.UpdateSettings(body.DisplayName, body.Lang, body.UpdateCheck)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.UpdateCheck != nil {
		if *body.UpdateCheck {
			s.startUpdateChecker()
		} else {
			s.stopUpdateChecker()
		}
		s.runner.publishUpdate(s.UpdateStatus())
	}
	s.runner.publishSettings(settings)
	writeJSON(w, http.StatusOK, settings)
}

// --- Mises à jour de Sillage (voir update.go) ---

func (s *Server) handleGetUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.UpdateStatus())
}

// handleUpdateCheck force une vérification immédiate : le geste explicite de
// celui qui ne veut pas attendre le tick de 24 h (ou qui a coupé le réglage et
// veut regarder une fois).
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !isReleaseVersion(buildVersion) {
		writeError(w, http.StatusBadRequest, "this build has no version to compare")
		return
	}
	// La vérification explicite est aussi le moment de reregarder le lancement
	// à l'ouverture de session : c'est le seul geste qui suit, dans le temps, un
	// `brew services start` joué dans un terminal.
	s.refreshServiceStatus()
	ctx, cancel := context.WithTimeout(r.Context(), updateHTTPTimeout)
	defer cancel()
	st := s.checkForUpdate(ctx)
	if st.Error != "" {
		writeError(w, http.StatusBadGateway, st.Error)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleUpdateApply installe la nouvelle version puis remplace le process
// courant. Action sortante : {"confirm": true} obligatoire.
func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}

	version := s.UpdateStatus().Latest
	output, execPath, err := s.applyUpdate()
	if err != nil {
		if output != "" {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error(), "output": output})
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	resp := UpdateApplyResponse{Output: output, Version: version, Restarting: execPath != ""}
	if execPath == "" {
		resp.Note = "update installed, restart Sillage to run it"
	}
	writeJSON(w, http.StatusOK, resp)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if execPath == "" {
		return
	}

	// Le redémarrage se fait après la réponse : la nouvelle version prend la
	// place du process courant (même PID, même terminal), les navigateurs
	// ouverts se reconnectent tout seuls.
	go func() {
		time.Sleep(updateRestartGrace)
		log.Printf("Sillage updated to %s: restarting", version)
		s.Shutdown()
		if err := restartInPlace(execPath); err != nil {
			log.Printf("update installed but restart failed (%v): restart Sillage by hand", err)
		}
	}()
}

// --- Espace de travail (synchronisation git de dataDir) ---

func (s *Server) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.workspaceStatus())
}

func (s *Server) handleWorkspaceSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode   string `json:"mode"`
		Remote string `json:"remote"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	ws := s.store.GetWorkspace()
	// "init" reste autorisé après coup pour activer git sur un espace local ;
	// "local" et "clone" ne peuvent être joués qu'une seule fois.
	if body.Mode != "init" && ws.SetupDone {
		writeError(w, http.StatusBadRequest, "workspace setup already done")
		return
	}

	switch body.Mode {
	case "local":
		if _, err := s.store.UpdateWorkspace(func(w *Workspace) { w.SetupDone = true }); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save workspace")
			return
		}

	case "init":
		if err := InitWorkspaceGit(s.dataDir, body.Remote); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if _, err := s.store.UpdateWorkspace(func(w *Workspace) {
			w.SetupDone = true
			if body.Remote != "" {
				w.SyncRemote = body.Remote
			}
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save workspace")
			return
		}

	case "clone":
		if body.Remote == "" {
			writeError(w, http.StatusBadRequest, "remote is required")
			return
		}
		cloneDir, err := CloneWorkspace(s.dataDir, body.Remote)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if err := ReplaceWorkspaceFiles(s.dataDir, cloneDir); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.store.ReloadFromDisk(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reload workspace: "+err.Error())
			return
		}
		// Le mot de passe devient celui de l'espace rapatrié, sans redémarrage.
		if hash, ok, err := ReadPasswordHash(s.dataDir); err == nil && ok {
			s.setPasswordHash(hash)
		}
		if _, err := s.store.UpdateWorkspace(func(w *Workspace) {
			w.SetupDone = true
			w.SyncRemote = body.Remote
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save workspace")
			return
		}

	default:
		writeError(w, http.StatusBadRequest, "invalid mode: must be local, init or clone")
		return
	}

	status := s.workspaceStatus()
	s.runner.publishWorkspace(status)
	writeJSON(w, http.StatusOK, status)
}

// handleUpdateWorkspace applique remote et/ou autoSync (au moins un des deux
// requis). Activer autoSync exige git initialisé ET un remote déjà défini
// (celui fourni dans le même appel compte) : 400 sinon.
func (s *Server) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Remote   *string `json:"remote"`
		AutoSync *bool   `json:"autoSync"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Remote == nil && body.AutoSync == nil {
		writeError(w, http.StatusBadRequest, "remote or autoSync is required")
		return
	}

	if body.Remote != nil {
		if *body.Remote == "" {
			writeError(w, http.StatusBadRequest, "remote is required")
			return
		}
		if !WorkspaceGitEnabled(s.dataDir) {
			writeError(w, http.StatusBadRequest, "git is not initialized for this workspace")
			return
		}
		if err := SetWorkspaceRemote(s.dataDir, *body.Remote); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if _, err := s.store.UpdateWorkspace(func(w *Workspace) { w.SyncRemote = *body.Remote }); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save workspace")
			return
		}
	}

	if body.AutoSync != nil {
		if *body.AutoSync {
			ws := s.store.GetWorkspace()
			if !WorkspaceGitEnabled(s.dataDir) || ws.SyncRemote == "" {
				writeError(w, http.StatusBadRequest, "git must be initialized with a remote before enabling automatic sync")
				return
			}
		}
		if _, err := s.store.UpdateWorkspace(func(w *Workspace) { w.AutoSync = *body.AutoSync }); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save workspace")
			return
		}
		if *body.AutoSync {
			s.startAutoSync()
		} else {
			s.stopAutoSync()
		}
	}

	status := s.workspaceStatus()
	s.runner.publishWorkspace(status)
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleWorkspaceSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	if !WorkspaceGitEnabled(s.dataDir) {
		writeError(w, http.StatusBadRequest, "git is not initialized for this workspace")
		return
	}

	// SyncPush n'opère que sur s.dataDir (le dataDir configuré côté serveur) :
	// jamais une valeur issue de la requête.
	output, err := SyncPush(s.dataDir)
	if err != nil {
		if errors.Is(err, ErrSyncConflict) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	now := time.Now().UTC()
	// Une synchronisation manuelle réussie efface toujours lastSyncError,
	// même si elle ne venait pas d'un conflit : elle "relance" l'auto-sync
	// mise en pause le cas échéant (voir Server.autoSyncTick).
	s.setLastSyncError("")
	if _, err := s.store.UpdateWorkspace(func(w *Workspace) { w.LastSyncAt = &now }); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save workspace")
		return
	}
	s.runner.publishWorkspace(s.workspaceStatus())
	writeJSON(w, http.StatusOK, SyncResponse{Output: output, LastSyncAt: now})
}

// --- Agents ---

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string `json:"name"`
		Emoji         string `json:"emoji"`
		Color         string `json:"color"`
		Cli           string `json:"cli"`
		Model         string `json:"model"`
		ContextPrompt string `json:"contextPrompt"`
	}
	if err := decodeJSON(r, &body); err != nil || body.Name == "" || body.Cli == "" {
		writeError(w, http.StatusBadRequest, "name and cli are required")
		return
	}
	agent, err := s.store.AddAgent(body.Name, body.Emoji, body.Color, body.Cli, body.Model, body.ContextPrompt)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.runner.publishAgents()
	writeJSON(w, http.StatusOK, agent)
}

func (s *Server) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetAgent(id); !ok {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	var body struct {
		Name          *string `json:"name"`
		Emoji         *string `json:"emoji"`
		Color         *string `json:"color"`
		Cli           *string `json:"cli"`
		Model         *string `json:"model"`
		ContextPrompt *string `json:"contextPrompt"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	agent, err := s.store.UpdateAgent(id, body.Name, body.Emoji, body.Color, body.Cli, body.Model, body.ContextPrompt)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.runner.publishAgents()
	writeJSON(w, http.StatusOK, agent)
}

// handleFixAgentWarning applique le correctif de configuration machine que
// Sillage sait poser lui-même. Un seul avertissement est dans ce cas : les
// autorisations d'agy, qui vivent dans un fichier de l'utilisateur et qu'aucun
// drapeau n'expose. Les autres (CLI absente, sandbox codex bloqué par AppArmor)
// demandent une installation ou un sudo : ils restent expliqués, pas
// automatisés.
func (s *Server) handleFixAgentWarning(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	agent, ok := s.store.GetAgent(id)
	if !ok {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if agent.Cli != "agy" {
		writeError(w, http.StatusBadRequest, "no automatic fix for this agent")
		return
	}
	if err := fixAntigravityToolPermission(s.store.WorktreesDir()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.runner.publishAgents()
	for _, a := range s.store.ListAgents() {
		if a.ID == id {
			writeJSON(w, http.StatusOK, a)
			return
		}
	}
	writeError(w, http.StatusNotFound, "agent not found")
}

func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetAgent(id); !ok {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if err := s.store.DeleteAgent(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.runner.publishAgents()
	w.WriteHeader(http.StatusNoContent)
}

// --- Projets ---

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string    `json:"name"`
		Path          string    `json:"path"`
		Repos         []Repo    `json:"repos"`
		Description   string    `json:"description"`
		ContextPrompt string    `json:"contextPrompt"`
		Links         []Link    `json:"links"`
		Delivery      *Delivery `json:"delivery"`
		Space         string    `json:"space"`
	}
	// Le nom est optionnel : sans lui, AddProject prend celui du premier dépôt.
	// Créer un projet ne demande donc qu'un chemin.
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	repos := body.Repos
	if len(repos) == 0 && body.Path != "" {
		repos = []Repo{{Path: body.Path}}
	}
	normalized, err := NormalizeRepos(repos)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, repo := range normalized {
		if err := ValidateRepoPath(repo.Path); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	links, err := NormalizeLinks(body.Links)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	links = fillMissingLinkTitles(links)
	space, err := NormalizeSpace(body.Space)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	delivery := body.Delivery
	if delivery == nil {
		// Le réglage de livraison n'est jamais une question posée à froid :
		// sans valeur explicite, il est déduit des remotes des dépôts.
		detected := detectDelivery(normalized)
		delivery = &detected
	}
	project, err := s.store.AddProject(body.Name, body.Description, body.ContextPrompt, normalized, links, delivery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if space != "" {
		if project, err = s.store.SetProjectSpace(project.ID, space); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, projectOut(project))
}

// detectDelivery déduit le mode de livraison par défaut d'un projet : "pr" si
// tous les dépôts pointent vers une forge connue (GitHub ou GitLab), sinon
// fusion locale dans la branche courante du premier dépôt.
func detectDelivery(repos []Repo) Delivery {
	for _, repo := range repos {
		if DetectForge(repo.Path).Provider == "" {
			target := ""
			if len(repos) > 0 {
				target, _ = currentBranch(repos[0].Path)
			}
			return Delivery{Mode: "merge", Target: target}
		}
	}
	return Delivery{Mode: "pr"}
}

// repairMovedRepoWorktrees compare les dépôts d'un projet avant et après une
// mise à jour et rejoue `git worktree repair` (voir RepairWorktrees) pour
// chaque dépôt dont le chemin a changé : c'est le cas d'un dossier de code
// déplacé sur le disque, qui sinon casse les worktrees de tâches et de
// chantiers déjà créés à l'ancien chemin.
func repairMovedRepoWorktrees(before, after []Repo) {
	oldPaths := map[string]string{}
	for _, repo := range before {
		oldPaths[repo.Name] = repo.Path
	}
	for _, repo := range after {
		if old, ok := oldPaths[repo.Name]; ok && old != repo.Path {
			RepairWorktrees(repo.Path)
		}
	}
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Name               *string   `json:"name"`
		Description        *string   `json:"description"`
		CheckCmd           *string   `json:"checkCmd"`
		ContextPrompt      *string   `json:"contextPrompt"`
		AllowedTools       *[]string `json:"allowedTools"`
		Repos              *[]Repo   `json:"repos"`
		Links              *[]Link   `json:"links"`
		Delivery           *Delivery `json:"delivery"`
		HiddenFromSidebar  *bool     `json:"hiddenFromSidebar"`
		PermissionProfiles *[]string `json:"permissionProfiles"`
		ReuseDependencies  *bool     `json:"reuseDependencies"`
		SharedCache        *bool     `json:"sharedCache"`
		Space              *string   `json:"space"`
		Factory            *Factory  `json:"factory"`
		Compliance         *[]string `json:"compliance"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Space != nil {
		space, err := NormalizeSpace(*body.Space)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		body.Space = &space
	}
	// Validé avant toute écriture : un réglage de fabrique illisible ne doit pas
	// laisser derrière lui la moitié du PATCH déjà enregistrée.
	if body.Factory != nil {
		factory, ferr := NormalizeFactory(*body.Factory)
		if ferr != nil {
			writeError(w, http.StatusBadRequest, ferr.Error())
			return
		}
		body.Factory = &factory
	}
	before, _ := s.store.GetProject(id)
	if body.Repos != nil {
		normalized, err := NormalizeRepos(*body.Repos)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		for _, repo := range normalized {
			if err := ValidateRepoPath(repo.Path); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		body.Repos = &normalized
	}
	if body.Links != nil {
		links, err := NormalizeLinks(*body.Links)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		links = fillMissingLinkTitles(links)
		body.Links = &links
	}
	project, err := s.store.UpdateProject(id, body.Name, body.Description, body.CheckCmd, body.ContextPrompt, body.AllowedTools, body.Repos, body.Links, body.Delivery, body.HiddenFromSidebar, body.PermissionProfiles)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	if body.ReuseDependencies != nil || body.SharedCache != nil {
		if project, err = s.store.SetProjectReuse(id, body.ReuseDependencies, body.SharedCache); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
	}
	if body.Space != nil {
		if project, err = s.store.SetProjectSpace(id, *body.Space); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
	}
	if body.Factory != nil {
		if project, err = s.store.SetProjectFactory(id, *body.Factory); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
	}
	if body.Compliance != nil {
		if project, err = s.store.SetProjectCompliance(id, *body.Compliance); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
	}
	if body.Repos != nil {
		repairMovedRepoWorktrees(before.Repos, project.Repos)
	}
	out := projectOut(project)
	s.runner.publishProject(out)
	writeJSON(w, http.StatusOK, out)
}

// handleRenameSpace renomme un espace sur tous ses projets (voir RenameSpace).
func (s *Server) handleRenameSpace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	projects, settings, err := s.store.RenameSpace(body.From, body.To)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	out := make([]ProjectOut, 0, len(projects))
	for _, p := range projects {
		po := projectOut(p)
		s.runner.publishProject(po)
		out = append(out, po)
	}
	s.runner.publishSettings(settings)
	writeJSON(w, http.StatusOK, map[string]any{"projects": out, "settings": settings})
}

// handleDeleteProject supprime un projet, avec cascade sur ses chantiers et
// tâches (interruption des agents en cours, retrait best-effort des
// worktrees). Ne publie que projectDeleted, le front recharge l'état complet.
func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	if err := s.runner.DeleteProject(id); err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleMarkProjectAllRead marque comme lues toutes les tâches non lues d'un
// projet (menu "..." d'un projet dans la sidebar). Action locale et
// réversible (une nouvelle activité repasse une tâche à non lue) : aucune
// confirmation.
func (s *Server) handleMarkProjectAllRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tasks, err := s.store.MarkAllTasksReadForProject(id)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	for _, t := range tasks {
		s.runner.publishTask(t)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProjectIssues liste les issues ouvertes d'un dépôt du projet (voir
// issues.go). Lecture seule de bout en bout : rien n'est écrit sur la forge,
// rien n'est créé dans l'état. Le paramètre q est passé à la recherche GitHub.
func (s *Server) handleProjectIssues(w http.ResponseWriter, r *http.Request) {
	project, ok := s.store.GetProject(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	repo, err := s.store.ResolveTaskRepo(project.ID, r.URL.Query().Get("repoName"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	issues, err := ListGithubIssues(r.Context(), repo.Path, r.URL.Query().Get("q"))
	if err != nil {
		// 502 : l'échec vient de gh ou de GitHub, pas de la requête reçue.
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, IssueListResponse{RepoName: repo.Name, Issues: issues})
}

// --- Cartes ---

func (s *Server) handleCreateCard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID     string `json:"projectId"`
		Title         string `json:"title"`
		Column        string `json:"column"`
		ContextPrompt string `json:"contextPrompt"`
	}
	if err := decodeJSON(r, &body); err != nil || body.ProjectID == "" || body.Title == "" {
		writeError(w, http.StatusBadRequest, "projectId and title are required")
		return
	}
	card, err := s.store.AddCard(body.ProjectID, body.Title, body.Column, body.ContextPrompt)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.runner.publishCards(card.ProjectID)
	writeJSON(w, http.StatusOK, card)
}

func (s *Server) handleUpdateCard(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Column        *string `json:"column"`
		Title         *string `json:"title"`
		ContextPrompt *string `json:"contextPrompt"`
		Archived      *bool   `json:"archived"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	card, err := s.store.UpdateCard(id, body.Column, body.Title, body.ContextPrompt)
	if err == nil && body.Archived != nil {
		card, err = s.store.ArchiveCard(id, *body.Archived)
	}
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	s.runner.publishCards(card.ProjectID)
	writeJSON(w, http.StatusOK, card)
}

// handleArchiveShipped archive d'un coup les chantiers livrés d'un projet :
// la colonne « Livré » ne grandit pas sans fin. Rien n'est détruit.
func (s *Server) handleArchiveShipped(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	n, signals, err := s.store.ArchiveShippedCards(id)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	if n > 0 {
		s.runner.publishCards(id)
	}
	for _, sig := range signals {
		s.publishSignal(sig)
	}
	writeJSON(w, http.StatusOK, map[string]int{"archived": n, "signals": len(signals)})
}

// handleDeleteCard supprime une carte (chantier), avec cascade sur ses
// tâches (interruption des agents en cours, retrait best-effort des
// worktrees).
func (s *Server) handleDeleteCard(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	if err := s.runner.DeleteCard(id); err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCardPlan demande à un agent de découper le chantier en une succession
// d'étapes. Aucune tâche n'est créée ici, aucune branche non plus : la
// proposition remonte à l'humain, qui la relit, la corrige et déclenche les
// créations lui-même par POST /api/tasks. L'appel est synchrone et peut durer
// quelques minutes (voir planTimeout).
func (s *Server) handleCardPlan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AgentID  string `json:"agentId"`
		RepoName string `json:"repoName"`
		Prompt   string `json:"prompt"`
	}
	if err := decodeJSON(r, &body); err != nil || body.AgentID == "" {
		writeError(w, http.StatusBadRequest, "agentId is required")
		return
	}
	card, project, ok := s.cardWithProject(w, r.PathValue("id"))
	if !ok {
		return
	}
	agent, ok := s.store.GetAgent(body.AgentID)
	if !ok {
		writeError(w, http.StatusBadRequest, "agent not found")
		return
	}
	if !canPlan(agent.Cli) {
		writeError(w, http.StatusBadRequest, "this agent cannot plan")
		return
	}
	repo, err := s.store.ResolveTaskRepo(project.ID, body.RepoName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Planifier ne fait que lire : on se contente du worktree du chantier s'il
	// existe déjà, et on lit le dépôt du projet sinon, plutôt que de créer une
	// branche de chantier pour une lecture. Planifier avant la première tâche
	// est justement le cas courant.
	dir := repo.Path
	if cb, ok := s.store.GetCardBranch(card.ID, repo.Name); ok && cb.WorktreeDir != "" {
		if _, err := os.Stat(cb.WorktreeDir); err == nil {
			dir = cb.WorktreeDir
		}
	}
	steps, err := ProposePlan(r.Context(), agent, project, card, dir, body.Prompt)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, PlanResponse{CardID: card.ID, AgentID: agent.ID, RepoName: repo.Name, Steps: steps})
}

// --- Tâches ---

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CardID         string            `json:"cardId"`
		Title          string            `json:"title"`
		AgentID        string            `json:"agentId"`
		Prompt         string            `json:"prompt"`
		RepoName       string            `json:"repoName"`
		WaitsForTaskID string            `json:"waitsForTaskId"`
		Attachments    []attachmentInput `json:"attachments"`
		// ProjectID sans CardID : chantier implicite. Le chantier est créé ici,
		// au nom de la tâche, et supprimé si la tâche ne peut pas l'être.
		ProjectID string `json:"projectId"`
		// SignalID : la tâche répond à un signal de la Vigie, qui passe en
		// "handled" une fois la tâche créée.
		SignalID string `json:"signalId"`
		// PullRequest : numéro d'une pull request ouverte du dépôt, dont la
		// branche devient celle du chantier (première tâche du chantier sur ce
		// dépôt seulement). Déduit du signal quand il porte sur une PR.
		PullRequest int `json:"pullRequest"`
		// ReviewerID : second agent qui relit et fait ses retours (peer.go).
		ReviewerID string `json:"reviewerId"`
		// Night arme la tâche pour la fournée du projet : elle reste "waiting"
		// jusqu'à ce que l'heure entre dans la fenêtre (voir factory.go).
		Night bool `json:"night"`
	}
	if err := decodeJSON(r, &body); err != nil || (body.CardID == "" && body.ProjectID == "") || body.Title == "" || body.AgentID == "" {
		writeError(w, http.StatusBadRequest, "cardId (or projectId), title and agentId are required")
		return
	}
	if _, ok := s.store.GetAgent(body.AgentID); !ok {
		writeError(w, http.StatusBadRequest, "agent not found")
		return
	}
	if err := s.store.checkReviewer(body.ReviewerID, body.AgentID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.CardID == "" {
		if body.WaitsForTaskID != "" {
			writeError(w, http.StatusBadRequest, "waitsForTaskId needs an existing workstream")
			return
		}
		if _, err := s.store.ResolveTaskRepo(body.ProjectID, body.RepoName); err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
		// Une PR ouverte déjà portée par un chantier se retouche dans ce
		// chantier : un second ne pourrait ni extraire sa branche, ni livrer
		// autrement que par une seconde PR.
		if owner, ok := s.openPRCard(body.ProjectID, body.RepoName, body.PullRequest, body.SignalID); ok {
			body.CardID = owner.ID
		}
	}
	if body.CardID == "" {
		implicit, err := s.store.AddCard(body.ProjectID, body.Title, "", "")
		if err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
		body.CardID = implicit.ID
		// Le chantier implicite ne survit que si la tâche a été enregistrée.
		defer func() {
			if len(s.store.TasksByCard(implicit.ID)) == 0 {
				_, _ = s.store.DeleteCard(implicit.ID)
			}
			s.runner.publishCards(implicit.ProjectID)
		}()
	}
	card, ok := s.store.GetCard(body.CardID)
	if !ok {
		writeError(w, http.StatusBadRequest, "card not found")
		return
	}
	// waitsForTaskId : la tâche reste "waiting" (agent non lancé) jusqu'à
	// l'acceptation de la tâche référencée (voir Server.startDependentTasks).
	// Seule une tâche du même chantier, pas déjà terminale, a un sens ici : une
	// tâche accepted/cancelled ne fera plus jamais rien.
	if body.WaitsForTaskID != "" {
		dep, ok := s.store.GetTask(body.WaitsForTaskID)
		if !ok || dep.CardID != body.CardID {
			writeError(w, http.StatusBadRequest, "waitsForTaskId must reference a task of the same workstream")
			return
		}
		if dep.Status == "accepted" || dep.Status == "cancelled" {
			writeError(w, http.StatusBadRequest, "waitsForTaskId task is already finished")
			return
		}
	}
	project, ok := s.store.GetProject(card.ProjectID)
	if !ok {
		writeError(w, http.StatusInternalServerError, "project not found")
		return
	}
	// Les deux attentes ne se combinent pas : la dépendance décide du tour
	// d'une tâche, ou l'heure, pas les deux (voir Store.NightQueue).
	if body.Night && body.WaitsForTaskID != "" {
		writeError(w, http.StatusBadRequest, "a task waits for another task or for the night, not both")
		return
	}
	// Limite d'encours : un projet saturé refuse de lancer, pas d'enregistrer.
	// Une tâche qui attend (une autre tâche, ou la nuit) ne lance rien ici, et
	// la fournée revérifiera la limite à son tour.
	if body.WaitsForTaskID == "" && !body.Night {
		if load, full := s.store.WipExceeded(project.ID); full {
			writeError(w, http.StatusConflict, wipError(load, project.Factory.Wip))
			return
		}
	}
	repo, err := s.store.ResolveTaskRepo(project.ID, body.RepoName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// La tâche part de la branche du chantier (créée à la première tâche du
	// chantier sur ce dépôt) : une tâche créée après une acceptation démarre
	// donc sur le travail déjà accepté.
	cardBranch, err := s.ensureCardBranch(card, project, repo, s.taskPullRequest(card, repo, body.PullRequest, body.SignalID))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	id, ref := s.store.ReserveTaskID()
	// Les images sont écrites avant le worktree : rien de lourd n'est engagé si
	// l'une d'elles est refusée. Tout échec après ce point les efface.
	atts, err := saveAttachments(s.dataDir, id, body.Attachments)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	branch := fmt.Sprintf("sillage/%d-%s", ref, Slugify(body.Title))
	dir, base, err := CreateWorktree(repo.Path, s.dataDir, id, branch, cardBranch.Branch)
	if err != nil {
		removeTaskAttachments(s.dataDir, id)
		writeError(w, http.StatusBadRequest, "failed to create worktree: "+err.Error())
		return
	}

	var task Task
	if body.Night {
		task, err = s.store.CreateNightTask(id, ref, card.ID, project.ID, body.Title, body.AgentID, branch, base, dir, repo.Name, body.Prompt)
	} else if body.WaitsForTaskID != "" {
		task, err = s.store.CreateWaitingTask(id, ref, card.ID, project.ID, body.Title, body.AgentID, branch, base, dir, repo.Name, body.WaitsForTaskID, body.Prompt)
	} else {
		task, err = s.store.CreateTask(id, ref, card.ID, project.ID, body.Title, body.AgentID, branch, base, dir, repo.Name)
	}
	if err != nil {
		removeTaskAttachments(s.dataDir, id)
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}

	if updated, err := s.store.UpdateTask(task.ID, func(t *Task) {
		t.Prompt = body.Prompt
		t.ReviewerID = body.ReviewerID
	}); err == nil {
		task = updated
	}

	// Les images jointes à la création entrent dans le fil : le prompt initial
	// n'est pas un message, mais une image doit rester revisible quelque part.
	if len(atts) > 0 {
		if msg, updated, err := s.store.AddMessage(task.ID, "user", s.store.GetSettings().DisplayName, "", atts...); err == nil {
			task = updated
			s.runner.publishMessage(msg)
		}
	}
	s.runner.publishTask(task)
	s.runner.publishCards(project.ID)
	if body.SignalID != "" {
		if sig, err := s.store.UpdateSignal(body.SignalID, func(x *Signal) { x.Status = "handled"; x.CardID = card.ID }); err == nil {
			s.publishSignal(sig)
		}
	}

	if task.Status == "waiting" {
		// L'agent démarrera plus tard : les chemins des images attendent avec le
		// prompt (voir startWaitingTask).
		if len(atts) > 0 {
			if updated, err := s.store.UpdateTask(task.ID, func(t *Task) { t.PendingAttachments = atts }); err == nil {
				task = updated
			}
		}
		writeJSON(w, http.StatusOK, task)
		return
	}

	cliInput := withAttachmentPaths(contextualizeCliInput(body.Title, body.Prompt), atts)
	if err := s.runner.Start(task.ID, true, cliInput); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start agent: "+err.Error())
		return
	}
	task, _ = s.store.GetTask(task.ID)
	writeJSON(w, http.StatusOK, task)
}

// handleStartWaitingTask lance manuellement une tâche "waiting", sans
// attendre l'acceptation de sa dépendance : débloque une tâche dont la
// dépendance a été refusée ou supprimée, ou permet simplement de changer
// d'avis sur l'ordre.
func (s *Server) handleStartWaitingTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if task.Status != "waiting" {
		writeError(w, http.StatusBadRequest, "only a waiting task can be started")
		return
	}
	if err := s.startWaitingTask(task); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start agent: "+err.Error())
		return
	}
	task, _ = s.store.GetTask(id)
	writeJSON(w, http.StatusOK, task)
}

// startWaitingTask lance l'agent d'une tâche "waiting" : rejoue son worktree
// sur la tête courante de la branche du chantier (qui a pu avancer depuis la
// création de la tâche) puis démarre l'agent avec le prompt initial mémorisé
// à la création. Le rebase est best-effort et ignoré en cas d'échec : une
// tâche jamais démarrée n'a que sa base comme contenu, donc rien à perdre, et
// démarrer légèrement en retard reste rattrapable comme pour toute tâche
// (voir le badge "en retard").
func (s *Server) startWaitingTask(task Task) error {
	if cardBranch, ok := s.store.GetCardBranch(task.CardID, task.RepoName); ok && task.WorktreeDir != "" {
		if !IsBranchMergedInto(task.WorktreeDir, cardBranch.Branch, task.Branch) {
			_, _, _ = RebaseOnto(task.WorktreeDir, cardBranch.Branch)
		}
	}
	prompt := task.PendingPrompt
	atts := task.PendingAttachments
	if _, err := s.store.UpdateTask(task.ID, func(t *Task) {
		t.WaitsForTaskID = ""
		t.WaitsForNight = false
		t.PendingPrompt = ""
		t.PendingAttachments = nil
	}); err != nil {
		return err
	}
	cliInput := withAttachmentPaths(contextualizeCliInput(task.Title, prompt), atts)
	return s.runner.Start(task.ID, true, cliInput)
}

// startDependentTasks démarre les tâches "waiting" du chantier qui
// attendaient l'acceptation de acceptedTaskID (voir Task.WaitsForTaskID).
// Appelée après une acceptation réussie ; best-effort, une tâche qui échoue à
// démarrer n'empêche pas les autres.
func (s *Server) startDependentTasks(cardID, acceptedTaskID string) {
	for _, t := range s.store.TasksByCard(cardID) {
		if t.Status != "waiting" || t.WaitsForTaskID != acceptedTaskID {
			continue
		}
		_ = s.startWaitingTask(t)
	}
}

// handleUpdateTask modifie une tâche : son titre et son agent, les deux
// facultatifs. Le renommage ne touche ni la branche ni le worktree, et entraîne
// le chantier quand celui-ci n'a été créé que pour cette tâche (voir
// Store.RenameTask). La réassignation est refusée si la tâche est en cours
// d'exécution ou si l'agent est inconnu ; elle ajoute un message marqueur au
// fil (détecté et localisé par le frontend) et republie message + agents.
func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		AgentID *string `json:"agentId"`
		Title   *string `json:"title"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.AgentID == nil && body.Title == nil {
		writeError(w, http.StatusBadRequest, "agentId or title is required")
		return
	}
	var task Task
	if body.Title != nil {
		renamed, card, err := s.store.RenameTask(id, *body.Title)
		if err != nil {
			writeError(w, statusForStoreError(err), err.Error())
			return
		}
		task = renamed
		// Chantier implicite renommé avec sa tâche : les listes affichent son
		// titre, elles ont besoin de l'événement.
		if card != nil {
			s.runner.publishCards(card.ProjectID)
		}
	}
	if body.AgentID != nil {
		if *body.AgentID == "" {
			writeError(w, http.StatusBadRequest, "agentId is required")
			return
		}
		reassigned, err := s.store.ReassignTask(id, *body.AgentID)
		if err != nil {
			status := http.StatusBadRequest
			if err.Error() == "task not found" {
				status = http.StatusNotFound
			}
			writeError(w, status, err.Error())
			return
		}
		msg, withMessage, err := s.store.AddMessage(reassigned.ID, "agent", "", "[reassigned:"+*body.AgentID+"]")
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.runner.publishMessage(msg)
		s.runner.publishAgents()
		task = withMessage
	}
	s.runner.publishTask(task)
	writeJSON(w, http.StatusOK, task)
}

// handleDeleteTask supprime une tâche : interrompt l'agent au préalable s'il
// tourne encore (même mécanique que cancel), retire le worktree (best-effort,
// jamais la branche), supprime la tâche et ses messages.
func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	if err := s.runner.DeleteTask(id); err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task":     task,
		"messages": s.store.GetMessages(id),
	})
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetTask(id); !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	var body struct {
		Text        string            `json:"text"`
		Attachments []attachmentInput `json:"attachments"`
		To          string            `json:"to"` // relecteur à qui parler, vide pour l'agent de la tâche
	}
	// Une image seule vaut instruction ("regarde ça") : le texte n'est exigé
	// que si le message est vide par ailleurs.
	if err := decodeJSON(r, &body); err != nil || (strings.TrimSpace(body.Text) == "" && len(body.Attachments) == 0) {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	if body.To != "" {
		s.askReviewer(w, id, body.To, body.Text, len(body.Attachments) > 0)
		return
	}
	atts, err := saveAttachments(s.dataDir, id, body.Attachments)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	queued, err := s.runner.Message(id, body.Text, atts...)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"queued": queued})
}

func (s *Server) handleInterrupt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetTask(id); !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	task, err := s.runner.Interrupt(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// handleRestartTask jette le travail d'une tâche à relire et oublie la session
// de son agent (voir Runner.RestartTask). Destructif pour le travail non
// accepté : {"confirm": true} est exigé, comme pour une suppression.
func (s *Server) handleRestartTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	task, _, err := s.runner.RestartTask(r.PathValue("id"))
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// ensureCardBranch retourne la branche de feature du chantier sur un dépôt, en
// la créant (branche + worktree dédié) si c'est la première tâche du chantier
// sur ce dépôt. La base est celle de cardBase.
//
// pr non nul : la branche du chantier sur ce dépôt est la tête de cette pull
// request (voir adoptPRBranch), pas une branche sillage/ws-… neuve. Refusé si
// le chantier a déjà une autre branche sur ce dépôt.
//
// Appelée à chaque création de tâche : si le chantier avait déjà été livré, il
// repasse en « non livré » (tout n'est plus livré dès qu'il reste du travail à
// faire), ce qui permet de continuer à travailler sur un chantier livré.
func (s *Server) ensureCardBranch(card Card, project Project, repo Repo, pr ...int) (CardBranch, error) {
	number := 0
	if len(pr) > 0 {
		number = pr[0]
	}
	if existing, ok := s.store.GetCardBranch(card.ID, repo.Name); ok {
		if number != 0 && !branchHasPR(existing, number) {
			return CardBranch{}, fmt.Errorf("this workstream already has the branch %s on %s: attach pull request #%d to a new workstream", existing.Branch, repo.Name, number)
		}
		if existing.ShippedAt != nil {
			if _, err := s.store.MarkCardBranchPending(card.ID, repo.Name); err != nil {
				return CardBranch{}, err
			}
			existing.ShippedAt = nil
			s.runner.publishCards(card.ProjectID)
		}
		return existing, nil
	}
	var cb CardBranch
	if number != 0 {
		// Une branche n'a qu'un worktree : le chantier qui porte déjà cette PR
		// est le seul où la retoucher.
		if owner, _, ok := s.store.PRCard(project.ID, repo.Name, number, ""); ok {
			return CardBranch{}, fmt.Errorf("pull request #%d already belongs to the workstream %q: add the task there", number, owner.Title)
		}
		adopted, err := s.adoptPRBranch(card, repo, number)
		if err != nil {
			return CardBranch{}, err
		}
		cb = adopted
	} else {
		base, err := cardBase(project, repo)
		if err != nil {
			return CardBranch{}, fmt.Errorf("failed to create workstream branch: %w", err)
		}
		branch := fmt.Sprintf("sillage/ws-%d-%s", card.Ref, Slugify(card.Title))
		dir, base, err := CreateCardWorktree(repo.Path, s.dataDir, card.ID, repo.Name, branch, base)
		if err != nil {
			return CardBranch{}, fmt.Errorf("failed to create workstream branch: %w", err)
		}
		cb = CardBranch{RepoName: repo.Name, Branch: branch, Base: base, WorktreeDir: dir}
	}
	if _, err := s.store.SetCardBranch(card.ID, cb); err != nil {
		return CardBranch{}, err
	}
	s.runner.publishCards(card.ProjectID)
	return cb, nil
}

// taskPullRequest choisit la pull request dont la branche portera le chantier
// sur ce dépôt : celle demandée explicitement, sinon celle du signal de la
// Vigie auquel la tâche répond. Aucune réserve n'est levée ici : une PR que
// Sillage ne peut pas reprendre (fork, fermée, forge muette) fait échouer la
// création (adoptPRBranch), parce qu'une branche neuve donnerait une seconde PR
// à côté de celle qu'on voulait retoucher.
func (s *Server) taskPullRequest(card Card, repo Repo, explicit int, signalID string) int {
	if explicit > 0 {
		return explicit
	}
	sig, ok := s.store.GetSignal(signalID)
	if !ok || sig.Kind != "pr" || sig.ProjectID != card.ProjectID || sig.RepoName != repo.Name {
		return 0
	}
	return sig.Number
}

// openPRCard retrouve le chantier qui porte déjà, ouverte, la pull request
// demandée (explicitement, ou par le signal auquel la tâche répond).
func (s *Server) openPRCard(projectID, repoName string, explicit int, signalID string) (Card, bool) {
	repo, err := s.store.ResolveTaskRepo(projectID, repoName)
	if err != nil {
		return Card{}, false
	}
	number := s.taskPullRequest(Card{ProjectID: projectID}, repo, explicit, signalID)
	if number <= 0 {
		return Card{}, false
	}
	card, b, ok := s.store.PRCard(projectID, repo.Name, number, "")
	return card, ok && b.PrState != "merged" && b.PrState != "closed"
}

// cardBase est la base d'une nouvelle branche de chantier : la destination du
// réglage de livraison, sinon, dans les modes qui livrent la branche elle-même
// ("pr", "push"), la branche par défaut d'origin (une pull request vers la
// branche qui se trouvait extraite ce jour-là, souvent locale, échouait), et
// la branche courante dans les modes de fusion locale.
func cardBase(project Project, repo Repo) (string, error) {
	if project.Delivery.Target != "" {
		return project.Delivery.Target, nil
	}
	if deliveryModeMerges(project.Delivery.Mode) {
		return currentBranch(repo.Path)
	}
	return defaultBranch(repo.Path)
}

// handleAccept accepte une tâche en revue : commite ce qui reste dans son
// worktree, puis fusionne sa branche dans celle du chantier (aucun réseau,
// donc aucune confirmation : l'action est locale et réversible par /reopen).
// En cas de conflit, la tâche RESTE en revue et un message marqueur
// "[merge-conflict:<fichiers>]" est ajouté au fil.
func (s *Server) handleAccept(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if task.Status != "review" {
		writeError(w, http.StatusBadRequest, "only a task in review can be accepted")
		return
	}
	// Un rebase automatique est en train de réécrire la branche de la tâche :
	// fusionner maintenant reviendrait à courir contre lui. C'est l'affaire de
	// quelques secondes, et l'UI désactive déjà le bouton.
	if task.Rebasing {
		writeError(w, http.StatusConflict, "task is being rebased, retry in a moment")
		return
	}
	cardBranch, ok := s.store.GetCardBranch(task.CardID, task.RepoName)
	if !ok {
		// Tâche antérieure aux branches de chantier (créée avant cette
		// version) : la branche du chantier est créée à la volée plutôt que de
		// refuser l'acceptation. Les deux branches descendent de la même base,
		// la fusion a donc le même sens qu'une acceptation ordinaire, et le
		// travail en cours n'est pas perdu.
		card, project, found := s.cardWithProject(w, task.CardID)
		if !found {
			return
		}
		repo, found := repoByName(project, task.RepoName)
		if !found {
			writeError(w, http.StatusBadRequest, "repository "+task.RepoName+" is no longer part of the project")
			return
		}
		created, err := s.ensureCardBranch(card, project, repo)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		cardBranch = created
	}
	s.acceptTaskInto(w, task, cardBranch, false)
}

// acceptTaskInto commite le worktree de la tâche puis fusionne sa branche dans
// celle du chantier, et écrit la réponse HTTP. byFactory distingue dans le fil
// une acceptation de la fabrique (personne n'a cliqué, voir factory.go) d'une
// acceptation humaine : c'est la seule différence entre les deux chemins.
func (s *Server) acceptTaskInto(w http.ResponseWriter, task Task, cardBranch CardBranch, byFactory bool) {
	id := task.ID
	if !IsOnBranch(task.WorktreeDir, task.Branch) {
		writeError(w, http.StatusUnprocessableEntity, "task worktree is not on the task branch "+task.Branch)
		return
	}

	// Accepter tranche : une vérification encore en cours s'arrête, sinon
	// CommitAll embarquerait ses artefacts à moitié écrits.
	s.runner.CancelCheck(id)
	output, err := CommitAll(task.WorktreeDir, fallbackCommitMessage)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// Historique linéaire : la tâche est rejouée sur la pointe du chantier si
	// elle n'en part plus (rebaseSiblingTasks l'a en général déjà fait), puis le
	// chantier avance en fast-forward. Un merge commit par tâche se retrouvait
	// dans chaque pull request, à côté du seul commit qui compte.
	var conflicts []string
	if !IsBranchMergedInto(task.WorktreeDir, cardBranch.Branch, task.Branch) {
		var rebaseOut string
		rebaseOut, conflicts, err = RebaseOnto(task.WorktreeDir, cardBranch.Branch)
		output += rebaseOut
	}
	shaBefore := HeadSha(cardBranch.WorktreeDir)
	if err == nil {
		var mergeOut string
		mergeOut, err = FastForwardBranch(cardBranch.WorktreeDir, task.Branch)
		output += mergeOut
	}
	if err != nil {
		if len(conflicts) > 0 {
			msg, updated, addErr := s.store.AddMessage(task.ID, "agent", "", "[merge-conflict:"+strings.Join(conflicts, " ")+"]")
			if addErr == nil {
				s.runner.publishTask(updated)
				s.runner.publishMessage(msg)
			}
			// L'agent reprend la main tout de suite avec l'instruction de rebase :
			// le conflit se résout souvent tout seul, sans attendre que l'humain
			// remarque le marqueur et clique sur « Demander le rebase ».
			_, _ = s.runner.Message(task.ID, conflictRebasePrompt(cardBranch.Branch, conflicts))
			writeJSON(w, http.StatusConflict, map[string]string{
				"error":             "merge conflict with the workstream branch",
				"conflictFilePaths": strings.Join(conflicts, " "),
			})
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if _, err := s.store.UpdateTask(id, func(t *Task) { t.AcceptedBase = shaBefore }); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Des commits ont réellement rejoint la branche du chantier (comparaison de
	// SHA, la sortie de git étant localisée) : le chantier n'est plus à jour
	// avec ce qui a été livré, il redevient livrable.
	if HeadSha(cardBranch.WorktreeDir) != shaBefore {
		if _, err := s.store.MarkCardBranchPending(task.CardID, task.RepoName); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	task, err = s.store.AcceptTask(id)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	marker := "[accepted:" + cardBranch.Branch + "]"
	if byFactory {
		marker = "[factory-accepted:" + cardBranch.Branch + "]"
	}
	msg, task, err := s.store.AddMessage(task.ID, "agent", "", marker)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.runner.releaseTaskCache(task.ID)
	s.runner.publishTask(task)
	s.runner.publishMessage(msg)
	s.runner.publishCards(task.ProjectID)
	s.runner.publishAgents()
	// La branche du chantier vient d'avancer : les autres tâches en revue sont
	// désormais en retard, et le seraient encore à leur propre acceptation. On
	// les remet d'aplomb sans faire attendre la réponse : l'UI a déjà tout ce
	// qu'il lui faut, le rebase s'annonce ensuite par SSE.
	s.rebaseWG.Add(1)
	go s.rebaseSiblingTasks(task.CardID, task.ID, cardBranch)
	// Tâches "waiting" sur celle-ci : leur tour est venu.
	s.startDependentTasks(task.CardID, task.ID)
	writeJSON(w, http.StatusOK, AcceptResponse{Task: task, WorkstreamBranch: cardBranch.Branch, Output: output})
}

// rebaseSiblingTasks rejoue les autres tâches en revue du chantier au-dessus de
// la branche du chantier, après qu'une acceptation l'a fait avancer. Sans ça,
// chaque tâche suivante se découvre en retard et conflicte à son tour à
// l'acceptation, alors que la reprise est presque toujours mécanique.
//
// Quatre garde-fous, dans cet ordre (une opération automatique doit être
// conservatrice, surtout quand elle réécrit un historique) :
//
//  1. même dépôt et statut "review" : une tâche en cours (running) appartient à
//     son agent, une tâche terminale n'a plus rien à rejouer ;
//  2. aucun agent en cours pour cette tâche, même en file d'attente ;
//  3. réellement en retard : rien à faire si la branche contient déjà celle du
//     chantier (et rien à annoncer dans le fil) ;
//  4. worktree propre APRÈS commit du travail en attente : les agents ne
//     commitent pas toujours, et un rebase perdrait leur travail. Le commit est
//     le même que celui de l'acceptation (`Sillage: <titre>`), et ne change
//     rien à la relecture : le diff d'une tâche se calcule contre sa base, que
//     le travail soit commité ou non.
//
// Un conflit annule le rebase (l'arbre revient intact) et pose un marqueur dans
// le fil : c'est alors à l'agent de reprendre la base, comme avant.
func (s *Server) rebaseSiblingTasks(cardID, acceptedTaskID string, cardBranch CardBranch) {
	defer s.rebaseWG.Done()
	s.rebaseMu.Lock()
	defer s.rebaseMu.Unlock()

	for _, task := range s.store.TasksByCard(cardID) {
		if task.ID == acceptedTaskID || task.Status != "review" || task.RepoName != cardBranch.RepoName {
			continue
		}
		if task.WorktreeDir == "" || s.runner.IsRunning(task.ID) || !IsOnBranch(task.WorktreeDir, task.Branch) {
			continue
		}
		if IsBranchMergedInto(task.WorktreeDir, cardBranch.Branch, task.Branch) {
			// Déjà à jour : la branche du chantier est contenue dans la tâche.
			// Elle a pu avancer jusqu'à elle (rattrapage d'une tâche rebasée à
			// la main sur la destination) : le travail mesuré a changé.
			s.refreshWorkCounts(task)
			continue
		}
		// La vérification relancée après le rebase remplacera celle-ci, qui
		// laisserait sinon ses artefacts dans le commit ci-dessous.
		s.runner.CancelCheck(task.ID)
		if _, err := CommitAll(task.WorktreeDir, fallbackCommitMessage); err != nil {
			continue
		}
		if !IsWorktreeClean(task.WorktreeDir) {
			continue
		}
		s.rebaseOneTask(task, cardBranch)
	}
}

// refreshWorkCounts relit depuis git les compteurs d'une tâche (fichiers,
// livrables, commits) et les publie s'ils ont changé : ils se mesurent contre
// la branche du chantier, qui peut avancer sans que la tâche bouge.
func (s *Server) refreshWorkCounts(task Task) {
	files, docs, commits := TaskWorkCounts(task)
	if files == task.FilesCount && docs == task.DocsCount && commits == task.CommitsCount {
		return
	}
	updated, err := s.store.PatchTask(task.ID, func(t *Task) {
		t.FilesCount, t.DocsCount, t.CommitsCount = files, docs, commits
	})
	if err != nil {
		return
	}
	s.runner.publishTask(updated)
	s.runner.publishCards(updated.ProjectID)
}

// rebaseOneTask rejoue une tâche sur la branche du chantier, en annonçant
// l'opération (Task.Rebasing, pour le fuseau de l'UI) puis son résultat.
func (s *Server) rebaseOneTask(task Task, cardBranch CardBranch) {
	if updated, err := s.store.SetTaskRebasing(task.ID, true); err == nil {
		s.runner.publishTask(updated)
	}
	_, conflicts, err := RebaseOnto(task.WorktreeDir, cardBranch.Branch)
	if updated, setErr := s.store.SetTaskRebasing(task.ID, false); setErr == nil {
		s.runner.publishTask(updated)
	}

	marker := "[rebased:" + cardBranch.Branch + "]"
	if err == nil {
		// Le code a changé de base : la vérification d'avant ne dit plus rien.
		// L'empreinte, elle, survit à un rebase sans conflit (WorkFingerprint),
		// la relecture reste donc acquise.
		if sha := WorkFingerprint(task.WorktreeDir, task.Base); sha != "" {
			if updated, setErr := s.store.PatchTask(task.ID, func(t *Task) { t.WorkSha = sha }); setErr == nil {
				s.runner.publishTask(updated)
			}
		}
		s.runner.StartCheck(task.ID)
		// Un relecteur interrompu par le rebase reprend sur la nouvelle base.
		s.runner.StartPeerReview(task.ID)
	}
	if err != nil {
		if len(conflicts) == 0 {
			// Échec sans conflit (worktree cassé, git indisponible) : rien à
			// raconter dans le fil, le badge de retard reste et le bouton
			// « Demander le rebase » fait toujours son travail.
			return
		}
		marker = "[rebase-conflict:" + strings.Join(conflicts, " ") + "]"
	}
	msg, updated, addErr := s.store.AddMessage(task.ID, "agent", "", marker)
	if addErr != nil {
		return
	}
	s.runner.publishTask(updated)
	s.runner.publishMessage(msg)
	s.runner.publishCards(updated.ProjectID)
	if err != nil {
		// Même logique qu'à l'acceptation (voir acceptTaskInto) : l'agent
		// reprend la main avec l'instruction de rebase plutôt que d'attendre
		// que l'humain remarque le marqueur.
		_, _ = s.runner.Message(task.ID, conflictRebasePrompt(cardBranch.Branch, conflicts))
	}
}

// conflictRebasePrompt construit l'instruction envoyée à l'agent après un
// conflit de fusion ou de rebase : Sillage n'en résout jamais un à sa place
// (voir MergeBranch/RebaseOnto dans git.go), seul l'agent sait reprendre la
// base et régler les conflits.
func conflictRebasePrompt(branch string, conflicts []string) string {
	return fmt.Sprintf(
		"Your branch conflicts with %s on: %s. Rebase your branch onto %s, resolve the conflicts, then rerun the project checks.",
		branch, strings.Join(conflicts, ", "), branch,
	)
}

// autoAcceptMergedTasks marque « acceptées » les tâches en revue dont la
// branche est déjà entièrement contenue dans la branche du chantier : le cas
// d'une fusion faite à la main, hors de Sillage. Appelée à chaque lecture de
// l'aperçu de livraison (ouverture de la vue chantier, puis rafraîchissement
// périodique côté frontend).
//
// Cinq garde-fous, dans cet ordre : aucun agent en cours pour la tâche, son
// worktree propre (du travail non commité ne serait par définition pas fusionné
// et serait perdu de vue) et resté sur la branche de la tâche (sinon c'est une
// branche abandonnée qui serait constatée fusionnée), aucune réouverture
// humaine sans travail de l'agent depuis (Task.Reopened), et sa branche
// effectivement contenue dans celle du chantier. Aucune écriture git : la fusion a déjà eu lieu, on ne fait que
// constater. Ne remet donc jamais le chantier en « non livré ».
func (s *Server) autoAcceptMergedTasks(card Card) bool {
	accepted := false
	for _, task := range s.store.TasksByCard(card.ID) {
		if task.Status != "review" || s.runner.IsRunning(task.ID) {
			continue
		}
		cb, ok := s.store.GetCardBranch(card.ID, task.RepoName)
		if !ok || task.WorktreeDir == "" {
			continue
		}
		// Une tâche qui n'a rien produit est contenue dans la branche du
		// chantier par construction : la fusionner « automatiquement » ne
		// constaterait rien. Elle reste à relire (accepter ou refuser).
		if task.FilesCount == 0 {
			continue
		}
		if !IsWorktreeClean(task.WorktreeDir) || !IsOnBranch(task.WorktreeDir, task.Branch) {
			continue
		}
		// Rouverte par un humain et pas retravaillée depuis : sa branche est
		// contenue parce qu'elle avait été acceptée, pas fusionnée à la main.
		if task.Reopened {
			continue
		}
		if !IsBranchMergedInto(cb.WorktreeDir, task.Branch, cb.Branch) {
			continue
		}
		s.runner.CancelCheck(task.ID)
		updated, err := s.store.AcceptTask(task.ID)
		if err != nil {
			continue
		}
		s.runner.releaseTaskCache(task.ID)
		msg, updated, err := s.store.AddMessage(updated.ID, "agent", "", "[auto-accepted:"+cb.Branch+"]")
		if err == nil {
			s.runner.publishMessage(msg)
		}
		s.runner.publishTask(updated)
		accepted = true
	}
	if accepted {
		s.runner.publishCards(card.ProjectID)
		s.runner.publishAgents()
	}
	return accepted
}

// autoShipMergedCardBranches marque « livrée » toute branche de chantier déjà
// entièrement contenue dans sa branche de destination : le pendant, un cran
// plus haut, de autoAcceptMergedTasks. Une livraison faite à la main (fusion
// dans main depuis un terminal, pull request fusionnée sur la forge) n'a aucune
// raison de laisser le chantier « à livrer » à vie : sans ça, seul Ship() pose
// ShippedAt, donc la carte ne quitte jamais « En cours » et le badge « À
// livrer » ment jusqu'à la fin des temps.
//
// Deux garde-fous : le chantier doit être livrable (au moins une tâche
// acceptée, voir shipReadiness) sinon une branche encore vide serait « déjà
// arrivée » par construction, et la branche doit être effectivement contenue
// dans la destination. Aucune écriture git : on ne fait que constater, comme
// l'UI qui affiche déjà « Déjà sur <destination> » dans ce cas.
func (s *Server) autoShipMergedCardBranches(card Card, project Project) bool {
	if !card.ShipReady {
		return false
	}
	shipped := false
	for _, b := range card.Branches {
		if b.ShippedAt != nil {
			continue
		}
		if !IsBranchMergedInto(b.WorktreeDir, b.Branch, deliveryTarget(project, b)) {
			continue
		}
		if _, err := s.store.MarkCardBranchShipped(card.ID, b.RepoName, "", time.Now().UTC()); err != nil {
			continue
		}
		s.metricsAfterShip(project, b.RepoName)
		shipped = true
	}
	if shipped {
		s.runner.publishCards(card.ProjectID)
	}
	return shipped
}

// handleCardDelivery est l'aperçu de livraison d'un chantier : ce qui va se
// passer, sur quels dépôts, et ce qui bloque le cas échéant. Aucune commande
// d'écriture git ; l'appel constate au passage ce qui a été fusionné à la main,
// tâche par tâche (autoAcceptMergedTasks) puis chantier par chantier
// (autoShipMergedCardBranches), avant de calculer l'aperçu. L'ordre compte :
// une tâche acceptée au passage peut rendre le chantier livrable, donc
// constatable comme déjà livré.
func (s *Server) handleCardDelivery(w http.ResponseWriter, r *http.Request) {
	card, project, ok := s.cardWithProject(w, r.PathValue("id"))
	if !ok {
		return
	}
	if s.autoAcceptMergedTasks(card) {
		card, _ = s.store.GetCard(card.ID)
	}
	if s.autoShipMergedCardBranches(card, project) {
		card, _ = s.store.GetCard(card.ID)
	}
	writeJSON(w, http.StatusOK, s.deliveryPreview(card, project))
}

// cardWithProject résout une carte et son projet, en écrivant la réponse
// d'erreur adéquate si l'un des deux manque.
func (s *Server) cardWithProject(w http.ResponseWriter, cardID string) (Card, Project, bool) {
	card, ok := s.store.GetCard(cardID)
	if !ok {
		writeError(w, http.StatusNotFound, "card not found")
		return Card{}, Project{}, false
	}
	project, ok := s.store.GetProject(card.ProjectID)
	if !ok {
		writeError(w, http.StatusInternalServerError, "project not found")
		return Card{}, Project{}, false
	}
	return card, project, true
}

// deliveryPreview construit l'aperçu de livraison d'un chantier : mode, cible,
// fournisseur détecté, état du bouton, avertissements de santé, compteurs de
// tâches et, par dépôt, le nombre de commits et de fichiers à livrer.
func (s *Server) deliveryPreview(card Card, project Project) DeliveryPreview {
	prev := DeliveryPreview{
		Mode:     project.Delivery.Mode,
		Target:   project.Delivery.Target,
		Ready:    card.ShipReady,
		Blocker:  card.ShipBlocker,
		Warnings: []string{},
		Repos:    []DeliveryRepoPreview{},
		Behind:   map[string]int{},
	}
	for _, t := range s.store.TasksByCard(card.ID) {
		switch t.Status {
		case "accepted":
			prev.Counts.Accepted++
		case "cancelled":
			prev.Counts.Refused++
		default:
			prev.Counts.Pending++
		}
		if behind := taskBehind(t); behind > 0 {
			prev.Behind[t.ID] = behind
		}
	}
	if warning := deliveryWarning(project, detectForges(project.Repos)); warning != "" {
		prev.Warnings = append(prev.Warnings, warning)
	}
	for _, b := range card.Branches {
		if project.Delivery.Mode == "pr" || project.Delivery.Mode == "push" {
			b = s.syncBranchPR(card.ID, b, false)
		}
		row := DeliveryRepoPreview{
			RepoName: b.RepoName, Branch: b.Branch, Base: b.Base,
			PrURL: b.PrURL, PrState: b.PrState, ShippedAt: b.ShippedAt,
		}
		if prev.Provider == "" {
			prev.Provider = DetectForge(b.WorktreeDir).Provider
		}
		base := freshestRef(b.WorktreeDir, b.Base)
		if commits, err := Commits(b.WorktreeDir, base); err == nil {
			row.Commits = len(commits)
		}
		if files, err := Diff(b.WorktreeDir, base); err == nil {
			row.Files = len(files)
		}
		row.Pending = pendingCommits(project, b, row.Commits)
		if row.Pending == 0 && row.Commits > 0 && s.prStillToOpen(project, b) {
			// Poussée, mais sa pull request n'a jamais été ouverte : la
			// livraison reste à faire, elle ouvrira la PR.
			row.Pending = row.Commits
		}
		if behind, err := CountCommits(b.WorktreeDir, b.Branch, base); err == nil {
			row.Behind = behind
		}
		// Où en est la branche du chantier par rapport à sa destination : déjà
		// arrivée (plus rien à livrer), ou fusionnable en fast-forward. Les deux
		// se lisent avec merge-base, sans rien écrire.
		target := deliveryTarget(project, b)
		row.MergedIntoTarget = IsBranchMergedInto(b.WorktreeDir, b.Branch, target)
		if project.Delivery.Mode == "pr" && b.PrState != "open" && row.Pending > 0 {
			row.PrTitle = defaultPRTitle(b.WorktreeDir, b.Base, b.Branch, card.Title)
			row.PrBody = prBody(b.WorktreeDir, b.Base, b.Branch)
		}
		row.FastForwardable = IsBranchMergedInto(b.WorktreeDir, target, b.Branch)
		prev.Repos = append(prev.Repos, row)
	}
	return prev
}

// taskBehind compte les commits que la branche du chantier a et que la branche
// de la tâche n'a pas : le retard qui provoquera un conflit à l'acceptation.
// Zéro pour une tâche terminale (rien à rebaser, worktree possiblement retiré)
// ou quand la révision de comparaison manque : mieux vaut ne rien annoncer
// qu'annoncer faux.
func taskBehind(t Task) int {
	if t.Status != "running" && t.Status != "review" {
		return 0
	}
	if t.WorktreeDir == "" || t.Base == "" {
		return 0
	}
	n, err := CountCommits(t.WorktreeDir, t.Branch, t.Base)
	if err != nil {
		return 0
	}
	return n
}

// pendingCommits compte ce qu'il reste réellement à livrer sur un dépôt : les
// commits non poussés dans les modes de branche ("pr", "push"), ceux pas encore
// fusionnés dans la branche de destination dans les modes de fusion ("merge",
// "merge-push"). Repli sur total (tout est à livrer) quand la révision de
// comparaison n'existe pas encore (branche jamais poussée).
func pendingCommits(project Project, b CardBranch, total int) int {
	from := "origin/" + b.Branch
	if deliveryModeMerges(project.Delivery.Mode) {
		from = deliveryTarget(project, b)
	}
	n, err := CountCommits(b.WorktreeDir, from, b.Branch)
	if err != nil {
		return total
	}
	return n
}

// deliveryModeMerges indique si un mode de livraison fusionne dans la branche
// de destination plutôt que de livrer la branche du chantier elle-même.
func deliveryModeMerges(mode string) bool {
	return mode == "merge" || mode == "merge-push"
}

// deliveryTarget résout la branche de destination d'une livraison : le réglage
// du projet, ou la base de la branche de chantier quand il est vide (« branche
// par défaut du dépôt »).
func deliveryTarget(project Project, b CardBranch) string {
	if target := project.Delivery.Target; target != "" {
		return target
	}
	return b.Base
}

// handleCardShip livre un chantier : pour chaque dépôt touché, ce que le mode
// de livraison du projet prescrit (voir Delivery.Mode et shipCardBranch).
// C'est la SEULE action sortante du produit, d'où {"confirm":true}.
//
// Un dépôt en échec n'annule pas les autres : chaque ligne de la réponse porte
// sa propre erreur, et la livraison est rejouable telle quelle.
func (s *Server) handleCardShip(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
		// PRs : titre et description relus par l'humain, par dépôt. Absent, la
		// pull request prend le titre et le corps par défaut.
		PRs []PRDraft `json:"prs"`
	}
	if err := decodeJSON(r, &body); err != nil || !body.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation required")
		return
	}
	card, project, ok := s.cardWithProject(w, r.PathValue("id"))
	if !ok {
		return
	}
	if !card.ShipReady {
		writeError(w, http.StatusConflict, shipBlockerMessage(card.ShipBlocker))
		return
	}

	results := make([]ShipRepoResult, 0, len(card.Branches))
	for _, b := range card.Branches {
		var draft PRDraft
		for _, d := range body.PRs {
			if d.RepoName == b.RepoName {
				draft = d
			}
		}
		results = append(results, s.shipCardBranch(card, project, b, draft))
	}
	card, _ = s.store.GetCard(card.ID)
	s.runner.publishCards(card.ProjectID)
	writeJSON(w, http.StatusOK, ShipResponse{Card: card, Mode: project.Delivery.Mode, Repos: results})
}

// shipCardBranch livre la branche de chantier d'un seul dépôt et retourne son
// résultat (jamais d'erreur remontée : elle est portée par le résultat).
func (s *Server) shipCardBranch(card Card, project Project, b CardBranch, draft PRDraft) ShipRepoResult {
	res := ShipRepoResult{RepoName: b.RepoName, Branch: b.Branch, Base: b.Base}

	commits, err := Commits(b.WorktreeDir, freshestRef(b.WorktreeDir, b.Base))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	// La PR que la forge connaît pour la branche (ouverte à la main, fusionnée,
	// fermée) : relue à chaque livraison, sans cache.
	if project.Delivery.Mode == "pr" {
		b = s.syncBranchPR(card.ID, b, true)
	}
	// Rien à livrer : aucun commit, ou déjà tout poussé/fusionné. En mode "pr",
	// une branche poussée dont la pull request n'a jamais pu être ouverte reste
	// à livrer : relivrer retente l'ouverture.
	pending := 0
	if len(commits) > 0 {
		pending = pendingCommits(project, b, len(commits))
	}
	if len(commits) == 0 || (pending == 0 && !s.prStillToOpen(project, b)) {
		res.Skipped = true
		res.PrURL = b.PrURL
		return res
	}
	if deliveryModeMerges(project.Delivery.Mode) {
		repo, ok := repoByName(project, b.RepoName)
		if !ok {
			res.Error = "repository " + b.RepoName + " is no longer part of the project"
			return res
		}
		target := deliveryTarget(project, b)
		merge := MergeLocal
		if project.Delivery.Mode == "merge-push" {
			merge = MergeAndPush
		}
		out, err := merge(repo.Path, s.dataDir, card.ID, b.RepoName, target, b.Branch)
		res.Output = out
		if err != nil {
			res.Error = err.Error()
			return res
		}
		res.Merged = true
		res.Pushed = project.Delivery.Mode == "merge-push"
		if _, err := s.store.MarkCardBranchShipped(card.ID, b.RepoName, "", time.Now().UTC()); err != nil {
			res.Error = err.Error()
		}
		s.metricsAfterShip(project, b.RepoName)
		return res
	}

	out, err := Ship(b.WorktreeDir, b.Branch)
	res.Output = out
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Pushed = true
	// La branche est poussée. Une pull request déjà ouverte est réutilisée
	// telle quelle : le push suffit à la mettre à jour. Le mode "push"
	// s'arrête ici : pousser sans ouvrir de pull request est ce qu'il promet.
	//
	// Sinon, en mode "pr", la PR est ouverte. Son échec est une erreur de
	// livraison sur GitHub et GitLab : le chantier reste à livrer, la page de
	// création pré-remplie est jointe, et relivrer retentera. Sur une forge
	// inconnue, son absence n'est pas une erreur (l'avertissement de santé du
	// projet le dit déjà) : le push était toute la livraison possible.
	if b.PrState == "open" && isPullURL(b.PrURL) {
		res.PrURL = b.PrURL
	} else if project.Delivery.Mode == "pr" {
		title := strings.TrimSpace(strings.SplitN(draft.Title, "\n", 2)[0])
		if title == "" {
			title = defaultPRTitle(b.WorktreeDir, b.Base, b.Branch, card.Title)
		}
		text := strings.TrimSpace(draft.Body)
		if draft.Title == "" && text == "" {
			text = prBody(b.WorktreeDir, b.Base, b.Branch)
		}
		prURL, fallback, err := forgePR.open(b.WorktreeDir, b.Branch, b.Base, title, text)
		switch {
		case err == nil:
			res.PrURL = prURL
		case errors.Is(err, errUnknownForge):
		default:
			res.CompareURL = fallback
			res.Error = "branch pushed, but the pull request was not opened: " + err.Error()
			return res
		}
	}
	if _, err := s.store.MarkCardBranchShipped(card.ID, b.RepoName, res.PrURL, time.Now().UTC()); err != nil {
		res.Error = err.Error()
	}
	s.metricsAfterShip(project, b.RepoName)
	return res
}

// prStillToOpen dit qu'une branche de chantier entièrement poussée attend
// encore sa pull request : mode "pr", forge connue, aucune PR connue pour la
// branche, et du travail que la destination n'a pas. Une PR fusionnée ou
// fermée, elle, a été traitée par un humain : sans commit nouveau, rien n'est
// relancé (avec du neuf, pendingCommits suffit à rouvrir la livraison).
func (s *Server) prStillToOpen(project Project, b CardBranch) bool {
	if project.Delivery.Mode != "pr" || b.PrState != "" || b.PrURL != "" {
		return false
	}
	if p := forgePR.provider(b.WorktreeDir); p != "github" && p != "gitlab" {
		return false
	}
	return !IsBranchMergedInto(b.WorktreeDir, b.Branch, deliveryTarget(project, b))
}

// handleCardCatchUp rattrape la branche de destination dans la branche du
// chantier : `git merge <destination>` dans le worktree du chantier, un dépôt
// après l'autre. C'est ce qui débloque la livraison quand la destination a
// avancé de son côté : la branche du chantier contient alors la destination, et
// la fusion redevient possible en fast-forward.
//
// Une fusion, pas un rebase : les branches des tâches déjà acceptées descendent
// de la branche du chantier, réécrire son historique les laisserait orphelines.
// Aucun réseau (la destination est une branche locale), aucune confirmation
// (rien ne sort de la machine), et un conflit annule tout (worktree intact).
func (s *Server) handleCardCatchUp(w http.ResponseWriter, r *http.Request) {
	card, project, ok := s.cardWithProject(w, r.PathValue("id"))
	if !ok {
		return
	}

	results := make([]CatchUpRepoResult, 0, len(card.Branches))
	for _, b := range card.Branches {
		results = append(results, s.catchUpCardBranch(card, project, b))
	}
	card, _ = s.store.GetCard(card.ID)
	s.runner.publishCards(card.ProjectID)
	writeJSON(w, http.StatusOK, CatchUpResponse{Card: card, Repos: results})
}

// catchUpCardBranch fusionne la destination dans la branche de chantier d'un
// dépôt. Jamais d'erreur remontée : elle est portée par le résultat, pour qu'un
// dépôt en échec n'empêche pas les autres d'être rattrapés.
func (s *Server) catchUpCardBranch(card Card, project Project, b CardBranch) CatchUpRepoResult {
	target := deliveryTarget(project, b)
	res := CatchUpRepoResult{RepoName: b.RepoName, Target: target}
	// La révision que mesure le retard affiché (deliveryPreview) : origin/main
	// quand le main local n'en est qu'un ancêtre. Rattraper le main local
	// laisserait le badge de retard en place.
	ref := strings.TrimPrefix(freshestRef(b.WorktreeDir, target), "refs/remotes/")

	if IsBranchMergedInto(b.WorktreeDir, ref, b.Branch) {
		res.UpToDate = true
		return res
	}
	if !IsWorktreeClean(b.WorktreeDir) {
		res.Error = "workstream worktree has uncommitted changes"
		return res
	}

	// Un chantier sans commit propre (rien d'accepté encore) avance en
	// fast-forward : un merge commit n'aurait rien à réunir.
	ownWork := !IsBranchMergedInto(b.WorktreeDir, b.Branch, ref)
	var out string
	var conflicts []string
	var err error
	if ownWork {
		out, conflicts, err = MergeBranch(b.WorktreeDir, ref)
	} else {
		out, err = FastForwardBranch(b.WorktreeDir, ref)
	}
	res.Output = out
	if err != nil {
		if len(conflicts) > 0 {
			res.ConflictFilePaths = strings.Join(conflicts, " ")
		}
		res.Error = err.Error()
		return res
	}
	res.Merged = true
	// La branche du chantier a de nouveaux commits : un chantier déjà livré ne
	// l'est plus tout à fait (même règle qu'à l'acceptation). Un fast-forward
	// n'apporte que la destination, rien de nouveau à livrer.
	if ownWork {
		if _, err := s.store.MarkCardBranchPending(card.ID, b.RepoName); err != nil {
			res.Error = err.Error()
		}
	}
	// Les tâches en revue repartent de la branche rattrapée, comme après une
	// acceptation : sinon chacune garderait le retard, et son diff compterait
	// la destination comme son propre travail si l'agent l'avait rebasée
	// dessus à la main.
	s.rebaseWG.Add(1)
	go s.rebaseSiblingTasks(card.ID, "", b)
	return res
}

// repoByName retrouve un dépôt du projet par son nom court.
func repoByName(project Project, name string) (Repo, bool) {
	for _, repo := range project.Repos {
		if repo.Name == name {
			return repo, true
		}
	}
	return Repo{}, false
}

// shipBlockerMessage traduit un blocage de livraison en message d'API.
func shipBlockerMessage(blocker string) string {
	switch blocker {
	case "no-tasks":
		return "workstream has no task to ship"
	case "nothing-accepted":
		return "workstream has no accepted task"
	case "nothing-to-ship":
		return "workstream has no branch to ship"
	}
	return "workstream cannot be shipped"
}

// handleCancel refuse (ou annule) une tâche : autorisé depuis running/review ;
// si elle est en cours d'exécution, l'agent est interrompu au préalable.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// reason est le motif du refus, facultatif : une ligne, écrite au moment où
	// l'humain est le plus précis. Les derniers motifs du projet accompagnent
	// le contexte transmis aux agents (voir Store.ProjectLessons).
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &body)
	task, err := s.runner.Cancel(id, body.Reason)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// handleReopen remet une tâche en revue (autorisé depuis shipped/done/cancelled).
func (s *Server) handleReopen(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, err := s.store.ReopenTask(id)
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	s.runner.publishTask(task)
	s.runner.publishCards(task.ProjectID)
	writeJSON(w, http.StatusOK, task)
}

// handleRead marque une tâche comme lue. N'affecte jamais UpdatedAt : ouvrir
// une tâche ne doit pas la faire remonter dans une liste triée par date.
func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, err := s.store.MarkTaskRead(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	s.runner.publishTask(task)
	w.WriteHeader(http.StatusNoContent)
}

// handleRunCheck relance la vérification projet d'une tâche (bouton
// « Relancer »). Rend la tâche, Checking à vrai ; le résultat suit par SSE.
func (s *Server) handleRunCheck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	project, _ := s.store.GetProject(task.ProjectID)
	// Sans commande de vérification, il reste le plan de relecture : il n'y a
	// rien à relancer seulement quand le projet n'a aucune porte du tout.
	if strings.TrimSpace(project.CheckCmd) == "" && !hasReadPlan() {
		writeError(w, http.StatusBadRequest, "project has no check command")
		return
	}
	if task.Status != "review" {
		writeError(w, http.StatusBadRequest, "only a task in review can be checked")
		return
	}
	if task.Rebasing {
		writeError(w, http.StatusConflict, "task is being rebased, retry in a moment")
		return
	}
	if !s.runner.StartCheck(id) {
		writeError(w, http.StatusConflict, "an agent is running for this task")
		return
	}
	task, _ = s.store.GetTask(id)
	writeJSON(w, http.StatusAccepted, task)
}

// handleReview pose (ou retire) un verdict humain, de relecture (step "read",
// défaut) ou de recette (step "test") : "approved"
// (j'ai relu, c'est bon), "changes" (des changements sont demandés, le message
// part ensuite par POST /messages), "" pour l'effacer. Le verdict est attaché à
// l'empreinte du travail relue maintenant, pas à celle du dernier événement.
func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	var body struct {
		Verdict string `json:"verdict"`
		Step    string `json:"step"` // "read" (défaut) ou "test"
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if body.Step != "" && body.Step != "read" && body.Step != "test" {
		writeError(w, http.StatusBadRequest, "step must be read or test")
		return
	}
	switch body.Verdict {
	case "", "approved", "changes":
	default:
		writeError(w, http.StatusBadRequest, "verdict must be approved, changes or empty")
		return
	}
	if body.Verdict != "" && task.Status != "review" {
		writeError(w, http.StatusBadRequest, "only a task in review can be reviewed")
		return
	}
	sha := ""
	if body.Verdict != "" && !s.runner.IsRunning(id) {
		sha = WorkFingerprint(task.WorktreeDir, task.Base)
	}
	updated, err := s.store.PatchTask(id, func(t *Task) {
		target := &t.Review
		if body.Step == "test" {
			target = &t.Tested
		}
		if body.Verdict == "" {
			*target = nil
			return
		}
		if sha != "" {
			t.WorkSha = sha
		}
		*target = &TaskReview{Verdict: body.Verdict, Sha: t.WorkSha, At: time.Now().UTC()}
	})
	if err != nil {
		writeError(w, statusForStoreError(err), err.Error())
		return
	}
	s.runner.publishTask(updated)
	writeJSON(w, http.StatusOK, updated)
}

// handleTaskCommits liste les commits de la tâche (onglet Commits) : de quoi
// relire les messages avant d'accepter, puisqu'ils partent tels quels dans la
// branche du chantier puis dans la pull request.
func (s *Server) handleTaskCommits(w http.ResponseWriter, r *http.Request) {
	task, ok := s.store.GetTask(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	commits, err := Commits(task.WorktreeDir, TaskDiffBase(task))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list commits: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, CommitsResponse{Commits: commits, Uncommitted: UncommittedCount(task.WorktreeDir)})
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	base := TaskDiffBase(task)
	files, err := Diff(task.WorktreeDir, base)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute diff: "+err.Error())
		return
	}
	// Les compteurs stockés ne sont relus qu'en fin d'exécution : une branche
	// déplacée entre-temps (à la main, ou par une base de chantier rattrapée)
	// les laisserait contredire le diff qu'on affiche. Le diff fait foi.
	if nf, nd, nc := countWork(task.WorktreeDir, base, files); nf != task.FilesCount || nd != task.DocsCount || nc != task.CommitsCount {
		if updated, err := s.store.UpdateTask(id, func(t *Task) {
			t.FilesCount, t.DocsCount, t.CommitsCount = nf, nd, nc
		}); err == nil {
			s.runner.publishTask(updated)
		}
	}
	writeJSON(w, http.StatusOK, DiffResponse{Branch: task.Branch, Base: task.Base, Files: files, Tool: DifftoolName(task.WorktreeDir)})
}

// handleDifftool lance l'outil de diff configuré par git (diff.tool) sur un
// fichier de la tâche. Local, réversible, sans effet sur l'état : aucune
// confirmation.
func (s *Server) handleDifftool(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	// path vide : toutes les modifications d'un coup (git difftool --dir-diff).
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if err := OpenDifftool(task.WorktreeDir, TaskDiffBase(task), body.Path); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeliverables(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := s.store.GetTask(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}

	resp := DeliverablesResponse{Code: []Item{}, Docs: []Item{}, Images: []Item{}}
	resp.Code = append(resp.Code, Item{Kind: "branch", Title: task.Branch, Meta: "base: " + task.Base})
	base := TaskDiffBase(task)
	if files, err := Diff(task.WorktreeDir, base); err == nil {
		for _, f := range files {
			meta := fmt.Sprintf("+%d −%d", f.Additions, f.Deletions)
			switch {
			case isDocFile(f.Path):
				resp.Docs = append(resp.Docs, Item{Kind: "doc", Title: f.Path, Meta: meta, Path: f.Path})
			case isImageFile(f.Path):
				resp.Images = append(resp.Images, Item{Kind: "image", Title: f.Path, Meta: meta, Path: f.Path})
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
