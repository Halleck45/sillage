package server

// Persistance des signaux de la Vigie et du réglage de surveillance des
// projets. Tout passe par le verrou du Store, comme le reste de l'état.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// signalTerminal : un signal classé ou transformé en chantier ne réapparaît
// plus dans l'écran de la Vigie, mais reste en mémoire pour le dédoublonnage.
func signalTerminal(status string) bool {
	return status == "dismissed" || status == "handled" || status == "closed"
}

// activeSignals est ce que l'écran de la Vigie montre : tout sauf les signaux
// classés, du plus récent au plus ancien.
func activeSignals(m map[string]Signal) []Signal {
	out := make([]Signal, 0, len(m))
	for _, sig := range m {
		// Les signaux fermés sur la forge restent exposés : le kanban les
		// montre dans « Livré » jusqu'à ce qu'on les archive (dismissed).
		if sig.Status != "dismissed" && sig.Status != "handled" {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) > idNum(out[j].ID) })
	return out
}

// resetTransientSignals : une analyse en cours au moment de l'arrêt n'aboutira
// jamais. Le signal repasse en file, le veilleur la relancera.
func resetTransientSignals(s *Store) {
	for id, sig := range s.Signals {
		if sig.Status == "analyzing" {
			sig.Status = "queued"
			s.Signals[id] = sig
		}
	}
}

// SetProjectWatch active ou coupe la Vigie d'un projet. Since n'est posé qu'au
// passage de coupé à actif : changer d'agent ne doit pas faire oublier ce qui
// a déjà été vu, ni relâcher ce qui ne l'a pas été.
func (s *Store) SetProjectWatch(id string, enabled bool, agentID string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[id]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	if enabled {
		a, ok := s.Agents[agentID]
		if !ok {
			return Project{}, fmt.Errorf("agent not found")
		}
		if !canPlan(a.Cli) {
			return Project{}, fmt.Errorf("this agent cannot analyze")
		}
		if !p.Watch.Enabled {
			p.Watch.Since = time.Now().UTC()
		}
		p.Watch.AgentID = agentID
	}
	p.Watch.Enabled = enabled
	s.Projects[id] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// WatchedProjects liste les projets dont la Vigie est active.
func (s *Store) WatchedProjects() []Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Project
	for _, p := range s.Projects {
		if p.Watch.Enabled {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) < idNum(out[j].ID) })
	return out
}

// AddSignalIfNew enregistre sig s'il n'existe aucun signal pour le même
// élément de forge (projet, dépôt, type, numéro). Retourne false sinon : une
// PR vue une fois, même classée, ne remonte plus.
func (s *Store) AddSignalIfNew(sig Signal) (Signal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.ProjectID == sig.ProjectID && existing.RepoName == sig.RepoName &&
			existing.Kind == sig.Kind && existing.Number == sig.Number {
			return existing, false, nil
		}
	}
	s.NextSignalN++
	sig.ID = fmt.Sprintf("s%d", s.NextSignalN)
	if sig.DetectedAt.IsZero() {
		sig.DetectedAt = time.Now().UTC()
	}
	if sig.Status == "" {
		sig.Status = "queued"
	}
	s.Signals[sig.ID] = sig
	if err := s.save(); err != nil {
		return Signal{}, false, err
	}
	return sig, true, nil
}

// AddUpkeepSignalIfNew enregistre un constat d'entretien, sauf s'il existe
// déjà un signal d'entretien de même titre pour ce dépôt, quel que soit son
// statut : un constat classé ne revient pas chaque semaine.
func (s *Store) AddUpkeepSignalIfNew(sig Signal) (Signal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.ProjectID == sig.ProjectID && existing.RepoName == sig.RepoName &&
			existing.Kind == "upkeep" && strings.EqualFold(strings.TrimSpace(existing.Title), strings.TrimSpace(sig.Title)) {
			return existing, false, nil
		}
	}
	s.NextSignalN++
	sig.ID = fmt.Sprintf("s%d", s.NextSignalN)
	sig.DetectedAt = time.Now().UTC()
	s.Signals[sig.ID] = sig
	if err := s.save(); err != nil {
		return Signal{}, false, err
	}
	return sig, true, nil
}

// AddSourceSignalIfNew enregistre un constat de veille d'écosystème, sauf s'il
// existe déjà un constat de même titre pour la même source, quel que soit son
// statut : un sujet classé ne revient pas à chaque publication.
func (s *Store) AddSourceSignalIfNew(sig Signal) (Signal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.ProjectID == sig.ProjectID && existing.SourceID == sig.SourceID &&
			existing.Kind == "ecosystem" && strings.EqualFold(strings.TrimSpace(existing.Title), strings.TrimSpace(sig.Title)) {
			return existing, false, nil
		}
	}
	s.NextSignalN++
	sig.ID = fmt.Sprintf("s%d", s.NextSignalN)
	sig.DetectedAt = time.Now().UTC()
	s.Signals[sig.ID] = sig
	if err := s.save(); err != nil {
		return Signal{}, false, err
	}
	return sig, true, nil
}

// SourceSignals : les constats de veille d'écosystème d'un projet, quel que
// soit leur statut, du plus récent au plus ancien.
func (s *Store) SourceSignals(projectID string) []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Signal
	for _, sig := range s.Signals {
		if sig.Kind == "ecosystem" && sig.ProjectID == projectID {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) > idNum(out[j].ID) })
	return out
}

// AddSource ajoute une source de veille au projet. Le genre et l'URL sont
// validés ici : une source est saisie à la main, et une URL qui n'est pas en
// http(s) n'a rien à faire dans une relève automatique.
func (s *Store) AddSource(projectID, kind, url, label, tokenEnv string) (Project, error) {
	kind = strings.TrimSpace(kind)
	url = strings.TrimSpace(url)
	label = strings.TrimSpace(label)
	tokenEnv = strings.TrimSpace(tokenEnv)
	if !sourceKinds[kind] {
		return Project{}, fmt.Errorf("unknown source kind")
	}
	if tokenEnv != "" && !strings.HasPrefix(tokenEnv, sourceTokenPrefix) {
		return Project{}, fmt.Errorf("the token variable must start with " + sourceTokenPrefix)
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return Project{}, fmt.Errorf("the source url must be http(s)")
	}
	if label == "" {
		return Project{}, fmt.Errorf("the source needs a label")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	if len(p.Watch.Sources) >= sourcesMax {
		return Project{}, fmt.Errorf("too many sources")
	}
	for _, existing := range p.Watch.Sources {
		if strings.EqualFold(existing.URL, url) {
			return Project{}, fmt.Errorf("this source is already watched")
		}
	}
	s.NextSourceN++
	p.Watch.Sources = append(p.Watch.Sources, Source{
		ID: fmt.Sprintf("src%d", s.NextSourceN), Kind: kind, URL: url,
		Label: truncate(label, 80), TokenEnv: truncate(tokenEnv, 80),
	})
	s.Projects[projectID] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// RemoveSource retire une source. Les constats qu'elle a produits restent :
// ils ont été jugés, et les effacer ferait revenir les sujets déjà classés.
func (s *Store) RemoveSource(projectID, sourceID string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	kept := make([]Source, 0, len(p.Watch.Sources))
	for _, src := range p.Watch.Sources {
		if src.ID != sourceID {
			kept = append(kept, src)
		}
	}
	if len(kept) == len(p.Watch.Sources) {
		return Project{}, fmt.Errorf("source not found")
	}
	p.Watch.Sources = kept
	s.Projects[projectID] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// UpdateSource modifie l'état de relève d'une source (empreinte, date,
// erreur). Une source disparue entre deux relèves n'est pas une erreur.
func (s *Store) UpdateSource(projectID, sourceID string, fn func(*Source)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return fmt.Errorf("project not found")
	}
	for i := range p.Watch.Sources {
		if p.Watch.Sources[i].ID != sourceID {
			continue
		}
		fn(&p.Watch.Sources[i])
		s.Projects[projectID] = p
		return s.save()
	}
	return fmt.Errorf("source not found")
}

// AddIncidentSignalIfNew enregistre une erreur de production, sauf si son
// groupe est déjà suivi (SourceID), quel que soit son statut : une erreur
// classée ne revient pas à chaque relève.
func (s *Store) AddIncidentSignalIfNew(sig Signal) (Signal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.Kind == "incident" && existing.ProjectID == sig.ProjectID && existing.SourceID == sig.SourceID {
			return existing, false, nil
		}
	}
	s.NextSignalN++
	sig.ID = fmt.Sprintf("s%d", s.NextSignalN)
	sig.DetectedAt = time.Now().UTC()
	s.Signals[sig.ID] = sig
	if err := s.save(); err != nil {
		return Signal{}, false, err
	}
	return sig, true, nil
}

// AddMetricSignalIfNew enregistre un constat de mesure, sauf si le même fichier
// en a déjà un, quel que soit son statut : un fichier qu'on a décidé de laisser
// tel quel ne revient pas à chaque livraison.
func (s *Store) AddMetricSignalIfNew(sig Signal) (Signal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.Kind == "metric" && existing.ProjectID == sig.ProjectID && existing.SourceID == sig.SourceID {
			return existing, false, nil
		}
	}
	s.NextSignalN++
	sig.ID = fmt.Sprintf("s%d", s.NextSignalN)
	sig.DetectedAt = time.Now().UTC()
	s.Signals[sig.ID] = sig
	if err := s.save(); err != nil {
		return Signal{}, false, err
	}
	return sig, true, nil
}

// FindMetricSignal retrouve le constat d'un fichier d'un dépôt.
func (s *Store) FindMetricSignal(projectID, repoName, path string) (Signal, bool) {
	want := "metric:" + repoName + ":" + path
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sig := range s.Signals {
		if sig.Kind == "metric" && sig.ProjectID == projectID && sig.SourceID == want {
			return sig, true
		}
	}
	return Signal{}, false
}

// FindIncidentSignal retrouve le signal d'un élément de production : le genre
// du moniteur, puis la référence stable chez le fournisseur (identifiant de
// groupe Sentry, ARN d'alarme, identifiant de moniteur UptimeRobot).
func (s *Store) FindIncidentSignal(projectID, kind, ref string) (Signal, bool) {
	want := kind + ":" + ref
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sig := range s.Signals {
		if sig.Kind == "incident" && sig.ProjectID == projectID && sig.SourceID == want {
			return sig, true
		}
	}
	return Signal{}, false
}

// IncidentSignals : les erreurs de production suivies d'un projet.
func (s *Store) IncidentSignals(projectID string) []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Signal
	for _, sig := range s.Signals {
		if sig.Kind == "incident" && sig.ProjectID == projectID {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) > idNum(out[j].ID) })
	return out
}

// AddMonitor branche une source de signaux de production sur le projet. Tout
// est validé ici, par genre : un moniteur est saisi à la main, et un réglage
// incomplet ne rendrait qu'une ligne d'erreur à chaque relève.
func (s *Store) AddMonitor(projectID string, m Monitor) (Project, error) {
	m.Kind = strings.ToLower(strings.TrimSpace(m.Kind))
	m.Org = strings.TrimSpace(m.Org)
	m.Scope = strings.TrimSpace(m.Scope)
	m.BaseURL = strings.TrimSpace(m.BaseURL)
	m.Region = strings.TrimSpace(m.Region)
	m.Profile = strings.TrimSpace(m.Profile)
	m.PreCmd = strings.TrimSpace(m.PreCmd)
	m.AwsCmd = strings.TrimSpace(m.AwsCmd)
	m.PostCmd = strings.TrimSpace(m.PostCmd)
	m.Label = strings.TrimSpace(m.Label)
	if !monitorKinds[m.Kind] {
		return Project{}, fmt.Errorf("unknown monitor kind")
	}
	if m.Kind == "sentry" && m.Org == "" {
		return Project{}, fmt.Errorf("the error tracker needs an organization")
	}
	if m.BaseURL != "" && !strings.HasPrefix(m.BaseURL, "https://") && !strings.HasPrefix(m.BaseURL, "http://") {
		return Project{}, fmt.Errorf("the monitor url must be http(s)")
	}
	// Region et Profile partent en arguments du CLI aws : un nom exotique n'y a
	// rien à faire, et c'est la seule validation qui protège cet appel.
	if !safeAWSToken(m.Region) || !safeAWSToken(m.Profile) {
		return Project{}, fmt.Errorf("the aws region and profile must be plain names")
	}
	if m.Kind != "sentry" {
		m.MinEvents = 0 // une alarme et une panne n'ont pas de compteur
	}
	if m.MinEvents < 0 {
		m.MinEvents = 0
	}
	if m.Kind != "cloudwatch" {
		m.Region, m.Profile = "", ""
		// L'enveloppe est du shell : les deux autres genres n'en ont aucun
		// usage (un jeton suffit), donc ils ne la portent pas.
		m.PreCmd, m.AwsCmd, m.PostCmd = "", "", ""
	}
	// Une enveloppe est une ou deux lignes de shell. Au-delà, ce n'est plus un
	// réglage de connecteur mais un script, et un script vit dans un fichier.
	if len(m.PreCmd) > monitorCmdMax || len(m.AwsCmd) > monitorCmdMax || len(m.PostCmd) > monitorCmdMax {
		return Project{}, fmt.Errorf("the aws commands are too long")
	}
	if m.Kind != "sentry" {
		m.Org, m.BaseURL = "", ""
	}
	if m.Label == "" {
		m.Label = monitorLabel(m.Kind, m.Org, m.Scope)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	if len(p.Watch.Monitors) >= monitorsMax {
		return Project{}, fmt.Errorf("too many monitors")
	}
	for _, existing := range p.Watch.Monitors {
		if existing.Kind == m.Kind && strings.EqualFold(existing.Org, m.Org) &&
			strings.EqualFold(existing.Scope, m.Scope) && strings.EqualFold(existing.Region, m.Region) {
			return Project{}, fmt.Errorf("this monitor is already watched")
		}
	}
	s.NextMonitorN++
	m.ID = fmt.Sprintf("mon%d", s.NextMonitorN)
	m.Label = truncate(m.Label, 80)
	p.Watch.Monitors = append(p.Watch.Monitors, m)
	s.Projects[projectID] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// monitorLabel : le libellé par défaut d'un moniteur, celui qui dit d'où vient
// le signal sans qu'on ait à ouvrir les réglages.
func monitorLabel(kind, org, scope string) string {
	switch kind {
	case "sentry":
		if scope != "" {
			return "Sentry " + org + "/" + scope
		}
		return "Sentry " + org
	case "cloudwatch":
		if scope != "" {
			return "CloudWatch " + scope
		}
		return "CloudWatch"
	case "uptimerobot":
		return "UptimeRobot"
	}
	return kind
}

// safeAWSToken : ce qui peut partir en argument du CLI aws. Les arguments ne
// passent pas par un shell (exec.Command sans sh), donc il n'y a pas
// d'injection de commande possible ; cette règle évite seulement qu'une saisie
// absurde devienne un drapeau (`--profile`) ou un chemin.
func safeAWSToken(v string) bool {
	// Un tiret en tête ferait un drapeau une fois dans la liste d'arguments.
	if strings.HasPrefix(v, "-") {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// RemoveMonitor débranche un moniteur. Les signaux qu'il a produits restent :
// ils ont été jugés, comme pour une source.
func (s *Store) RemoveMonitor(projectID, monitorID string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	kept := make([]Monitor, 0, len(p.Watch.Monitors))
	for _, m := range p.Watch.Monitors {
		if m.ID != monitorID {
			kept = append(kept, m)
		}
	}
	if len(kept) == len(p.Watch.Monitors) {
		return Project{}, fmt.Errorf("monitor not found")
	}
	p.Watch.Monitors = kept
	s.Projects[projectID] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// UpdateMonitor modifie l'état de relève d'un moniteur (date, erreur).
func (s *Store) UpdateMonitor(projectID, monitorID string, fn func(*Monitor)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return fmt.Errorf("project not found")
	}
	for i := range p.Watch.Monitors {
		if p.Watch.Monitors[i].ID != monitorID {
			continue
		}
		fn(&p.Watch.Monitors[i])
		s.Projects[projectID] = p
		return s.save()
	}
	return fmt.Errorf("monitor not found")
}

// AddFolder ajoute un dossier de documents au projet. Le chemin est validé
// ici : il est saisi à la main, et un dossier illisible ne rendrait qu'une
// ligne d'erreur à chaque relève.
func (s *Store) AddFolder(projectID, path, label string, ext []string) (Project, error) {
	path = strings.TrimSpace(path)
	label = strings.TrimSpace(label)
	if path == "" || !filepath.IsAbs(path) {
		return Project{}, fmt.Errorf("the folder path must be absolute")
	}
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return Project{}, fmt.Errorf("this folder does not exist")
	}
	if label == "" {
		label = filepath.Base(path)
	}
	clean := make([]string, 0, len(ext))
	for _, e := range ext {
		e = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(e), ".")))
		if e != "" && !slices.Contains(clean, e) {
			clean = append(clean, e)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	if len(p.Watch.Folders) >= foldersMax {
		return Project{}, fmt.Errorf("too many folders")
	}
	for _, existing := range p.Watch.Folders {
		if existing.Path == path {
			return Project{}, fmt.Errorf("this folder is already watched")
		}
	}
	s.NextFolderN++
	p.Watch.Folders = append(p.Watch.Folders, DocFolder{
		ID: fmt.Sprintf("fld%d", s.NextFolderN), Path: path, Label: truncate(label, 80), Ext: clean,
	})
	s.Projects[projectID] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// RemoveFolder retire un dossier suivi. Les constats qu'il a produits restent,
// comme pour une source : ils ont été jugés.
func (s *Store) RemoveFolder(projectID, folderID string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return Project{}, fmt.Errorf("project not found")
	}
	kept := make([]DocFolder, 0, len(p.Watch.Folders))
	for _, f := range p.Watch.Folders {
		if f.ID != folderID {
			kept = append(kept, f)
		}
	}
	if len(kept) == len(p.Watch.Folders) {
		return Project{}, fmt.Errorf("folder not found")
	}
	p.Watch.Folders = kept
	s.Projects[projectID] = p
	if err := s.save(); err != nil {
		return Project{}, err
	}
	return p, nil
}

// UpdateFolder modifie l'état de relève d'un dossier (empreintes, date,
// erreur). Un dossier retiré entre deux relèves n'est pas une erreur.
func (s *Store) UpdateFolder(projectID, folderID string, fn func(*DocFolder)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return fmt.Errorf("project not found")
	}
	for i := range p.Watch.Folders {
		if p.Watch.Folders[i].ID != folderID {
			continue
		}
		fn(&p.Watch.Folders[i])
		s.Projects[projectID] = p
		return s.save()
	}
	return fmt.Errorf("folder not found")
}

// AddDocSignalIfNew enregistre un constat de document, sauf si le même dossier
// en a déjà un au même titre, quel que soit son statut.
func (s *Store) AddDocSignalIfNew(sig Signal) (Signal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.Kind == "document" && existing.ProjectID == sig.ProjectID && existing.SourceID == sig.SourceID &&
			strings.EqualFold(strings.TrimSpace(existing.Title), strings.TrimSpace(sig.Title)) {
			return existing, false, nil
		}
	}
	s.NextSignalN++
	sig.ID = fmt.Sprintf("s%d", s.NextSignalN)
	sig.DetectedAt = time.Now().UTC()
	s.Signals[sig.ID] = sig
	if err := s.save(); err != nil {
		return Signal{}, false, err
	}
	return sig, true, nil
}

// DocSignals : les constats rendus par un dossier de documents, du plus récent
// au plus ancien.
func (s *Store) DocSignals(projectID, folderID string) []Signal {
	want := "folder:" + folderID
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Signal
	for _, sig := range s.Signals {
		if sig.Kind == "document" && sig.ProjectID == projectID && sig.SourceID == want {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) > idNum(out[j].ID) })
	return out
}

// UpkeepSignals : les constats d'entretien d'un dépôt, quel que soit leur
// statut, du plus récent au plus ancien.
func (s *Store) UpkeepSignals(projectID, repoName string) []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Signal
	for _, sig := range s.Signals {
		if sig.Kind == "upkeep" && sig.ProjectID == projectID && sig.RepoName == repoName {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) > idNum(out[j].ID) })
	return out
}

// SetUpkeepAt note la date de la dernière veille d'entretien.
func (s *Store) SetUpkeepAt(projectID string, at time.Time) error {
	return s.setUpkeepAt(projectID, &at)
}

// ResetUpkeepAt redemande la veille à la prochaine relève.
func (s *Store) ResetUpkeepAt(projectID string) error {
	return s.setUpkeepAt(projectID, nil)
}

func (s *Store) setUpkeepAt(projectID string, at *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Projects[projectID]
	if !ok {
		return fmt.Errorf("project not found")
	}
	p.Watch.UpkeepAt = at
	s.Projects[projectID] = p
	return s.save()
}

// FindSignal retrouve le signal d'un élément de forge.
func (s *Store) FindSignal(projectID, repoName, kind string, number int) (Signal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.Signals {
		if existing.ProjectID == projectID && existing.RepoName == repoName &&
			existing.Kind == kind && existing.Number == number {
			return existing, true
		}
	}
	return Signal{}, false
}

// PRCard retrouve le chantier qui porte une pull request : celui dont une
// branche du dépôt repoName y est rattachée (PrURL), ou en est la tête. headRef
// vide : recherche par numéro seul (nom inconnu, ou PR d'un fork, dont la
// branche peut être homonyme d'une des nôtres).
func (s *Store) PRCard(projectID, repoName string, number int, headRef string) (Card, CardBranch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.Cards {
		if c.ProjectID != projectID {
			continue
		}
		for _, b := range c.Branches {
			if b.RepoName != repoName {
				continue
			}
			if branchHasPR(b, number) || (headRef != "" && b.Branch == headRef) {
				return c, b, true
			}
		}
	}
	return Card{}, CardBranch{}, false
}

// OpenSignals : les signaux encore suivis (ni classés, ni devenus chantier, ni
// fermés) d'un dépôt et d'un type, pour constater ceux qui ont quitté la liste
// des éléments ouverts de la forge.
func (s *Store) OpenSignals(projectID, repoName, kind string) []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Signal
	for _, sig := range s.Signals {
		if sig.ProjectID == projectID && sig.RepoName == repoName && sig.Kind == kind && !signalTerminal(sig.Status) {
			out = append(out, sig)
		}
	}
	return out
}

func (s *Store) GetSignal(id string) (Signal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sig, ok := s.Signals[id]
	return sig, ok
}

func (s *Store) UpdateSignal(id string, fn func(sig *Signal)) (Signal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sig, ok := s.Signals[id]
	if !ok {
		return Signal{}, fmt.Errorf("signal not found")
	}
	fn(&sig)
	s.Signals[id] = sig
	if err := s.save(); err != nil {
		return Signal{}, err
	}
	return sig, nil
}

// QueuedSignals : les signaux qui attendent leur analyse, dans l'ordre
// d'arrivée.
func (s *Store) QueuedSignals() []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Signal
	for _, sig := range s.Signals {
		if sig.Status == "queued" {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) < idNum(out[j].ID) })
	return out
}
