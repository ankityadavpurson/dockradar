// Package composestore keeps compose files uploaded through the UI
// ("stored" mode) as stacks: a file, the project and host it runs as, an
// optional project folder and companion files (.env, env_file targets).
// It also holds the per-container overrides (manual links and exclusions)
// and matches containers to stack services (match.go).
package composestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/composeedit"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

// ErrNotFound is returned for an unknown file_id.
var ErrNotFound = errors.New("compose file not found")

// Override kinds.
const (
	KindLink    = "link"    // pins a container to a service
	KindExclude = "exclude" // stops a container being matched automatically
)

// File is a stored compose file (a stack).
type File struct {
	FileID     string
	Filename   string
	Label      string // display name; the filename unless renamed
	Services   []string
	Content    string
	Created    time.Time
	Project    string // compose project it runs as ('' = not set: no auto matching)
	HostID     string // host it runs on ('' = any)
	ProjectDir string // project folder on that host ('' = none)
	Companions []string

	images, containerNames map[string]string // per service, from Content
}

// Info is a file as the API lists it.
type Info struct {
	FileID     string   `json:"file_id"`
	Filename   string   `json:"filename"`
	Services   []string `json:"services"`
	Label      string   `json:"label"`
	Project    string   `json:"project"`
	HostID     string   `json:"host_id"`
	ProjectDir string   `json:"project_dir"`
	Companions []string `json:"companions"`
}

// Info returns the API form of f.
func (f File) Info() Info {
	svcs, comps := f.Services, f.Companions
	if svcs == nil {
		svcs = []string{}
	}
	if comps == nil {
		comps = []string{}
	}
	label := f.Label
	if label == "" {
		label = f.Filename
	}
	return Info{FileID: f.FileID, Filename: f.Filename, Services: svcs, Label: label,
		Project: f.Project, HostID: f.HostID, ProjectDir: f.ProjectDir, Companions: comps}
}

// HasService reports whether the file defines service.
func (f File) HasService(service string) bool {
	for _, s := range f.Services {
		if s == service {
			return true
		}
	}
	return false
}

// ServiceImage is the service's image: value ("" if none).
func (f File) ServiceImage(service string) string { return f.images[service] }

// DisplayName is the label, or the filename.
func (f File) DisplayName() string {
	if f.Label != "" {
		return f.Label
	}
	return f.Filename
}

func (f *File) parse() {
	f.images, f.containerNames = map[string]string{}, map[string]string{}
	for _, s := range f.Services {
		f.images[s] = composeedit.ServiceImage(f.Content, s)
		f.containerNames[s] = composeedit.ServiceContainerName(f.Content, s)
	}
}

// Association is a per-container override: a manual link of a container on
// a host to a service of a stored file, or (Kind exclude) an opt-out of
// automatic matching.
type Association struct {
	HostID        string `json:"host_id"`
	ContainerName string `json:"container_name"`
	FileID        string `json:"file_id"`
	ServiceName   string `json:"service_name"`
	Kind          string `json:"kind"`
}

// Key identifies a container across hosts.
type Key struct{ Host, Name string }

// Secrets encrypts companion files at rest (secrets.Box).
type Secrets interface {
	Encrypt(string) (string, error)
	Decrypt(string) (string, error)
}

// Store holds the files and overrides, cached in memory.
type Store struct {
	db  *store.DB
	log *slog.Logger
	now func() time.Time
	box Secrets

	mu     sync.RWMutex
	files  map[string]File
	order  []string // file_ids in upload order
	assocs map[Key]Association
}

// New returns an empty store; call Load.
func New(db *store.DB, log *slog.Logger) *Store {
	if log == nil {
		log = slog.Default()
	}
	return &Store{db: db, log: log, now: time.Now, files: map[string]File{}, assocs: map[Key]Association{}}
}

// UseSecrets sets how companion files are encrypted. Without it companion
// files can't be stored.
func (s *Store) UseSecrets(box Secrets) { s.box = box }

// Load reads files and overrides from the database.
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT file_id, filename, label, services, content, created_at,
		project, host_id, project_dir FROM compose_files ORDER BY created_at, file_id`)
	if err != nil {
		return err
	}
	files, order := map[string]File{}, []string{}
	for rows.Next() {
		var f File
		var svcs, created string
		if err := rows.Scan(&f.FileID, &f.Filename, &f.Label, &svcs, &f.Content, &created,
			&f.Project, &f.HostID, &f.ProjectDir); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal([]byte(svcs), &f.Services)
		f.Created, _ = time.Parse(time.RFC3339Nano, created)
		f.parse()
		files[f.FileID] = f
		order = append(order, f.FileID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT file_id, path FROM compose_stack_files ORDER BY file_id, path")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		if f, ok := files[id]; ok {
			f.Companions = append(f.Companions, p)
			files[id] = f
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT host_id, container_name, file_id, service_name, kind FROM compose_associations")
	if err != nil {
		return err
	}
	defer rows.Close()
	assocs := map[Key]Association{}
	for rows.Next() {
		var a Association
		if err := rows.Scan(&a.HostID, &a.ContainerName, &a.FileID, &a.ServiceName, &a.Kind); err != nil {
			return err
		}
		assocs[Key{a.HostID, a.ContainerName}] = a
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.files, s.order, s.assocs = files, order, assocs
	s.mu.Unlock()
	return nil
}

// List returns every file, in upload order.
func (s *Store) List() []Info {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Info, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.files[id].Info())
	}
	return out
}

// Files returns every file, in upload order.
func (s *Store) Files() []File {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]File, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.files[id])
	}
	return out
}

// Get returns a file.
func (s *Store) Get(fileID string) (File, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.files[fileID]
	return f, ok
}

func fileIDPrefix(services []string) string {
	var toks []string
	for _, n := range services {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		toks = append(toks, strings.NewReplacer(" ", "_", "/", "_", "\\", "_").Replace(n))
	}
	if len(toks) == 0 {
		return "compose"
	}
	return strings.Join(toks, "_")
}

// Save validates and stores a new file. Its id is the service names and a
// timestamp, e.g. "web_db_1776793871".
func (s *Store) Save(ctx context.Context, filename, content string) (File, error) {
	services, err := composeedit.Validate(content)
	if err != nil {
		return File{}, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	base := fmt.Sprintf("%s_%d", fileIDPrefix(services), now.Unix())
	id := base
	for n := 1; ; n++ {
		if _, taken := s.files[id]; !taken {
			break
		}
		id = fmt.Sprintf("%s_%d", base, n)
	}
	f := File{FileID: id, Filename: filename, Label: filename, Services: services, Content: content, Created: now}
	f.parse()
	svcJSON, _ := json.Marshal(services)
	if _, err := s.db.ExecContext(ctx,
		"INSERT INTO compose_files(file_id, filename, label, services, content, created_at) VALUES(?, ?, ?, ?, ?, ?)",
		id, filename, filename, string(svcJSON), content, now.UTC().Format(time.RFC3339Nano)); err != nil {
		return File{}, err
	}
	s.files[id] = f
	s.order = append(s.order, id)
	s.log.Info("saved compose file", "filename", filename, "file_id", id, "services", len(services))
	return f, nil
}

// Update replaces a file's content. It returns the manual links that now
// point at a service the file no longer defines; they are kept (and shown
// as broken) until the user relinks or removes them.
func (s *Store) Update(ctx context.Context, fileID, content string) (File, []Association, error) {
	services, err := composeedit.Validate(content)
	if err != nil {
		return File{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return File{}, nil, ErrNotFound
	}
	svcJSON, _ := json.Marshal(services)
	if _, err := s.db.ExecContext(ctx, "UPDATE compose_files SET services = ?, content = ? WHERE file_id = ?",
		string(svcJSON), content, fileID); err != nil {
		return File{}, nil, err
	}
	f.Services, f.Content = services, content
	f.parse()
	s.files[fileID] = f
	var broken []Association
	for _, a := range s.assocs {
		if a.Kind == KindLink && a.FileID == fileID && !f.HasService(a.ServiceName) {
			broken = append(broken, a)
		}
	}
	sortAssocs(broken)
	s.log.Info("updated compose file", "filename", f.Filename, "services", len(services), "broken_links", len(broken))
	return f, broken, nil
}

// Meta is a partial update of a stack's settings; nil fields are kept.
type Meta struct {
	Label      *string `json:"label"`
	Project    *string `json:"project"`
	HostID     *string `json:"host_id"`
	ProjectDir *string `json:"project_dir"`
}

// SetMeta changes a stack's label, project, host or project folder.
func (s *Store) SetMeta(ctx context.Context, fileID string, m Meta) (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return File{}, ErrNotFound
	}
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	set(&f.Label, m.Label)
	set(&f.Project, m.Project)
	set(&f.HostID, m.HostID)
	set(&f.ProjectDir, m.ProjectDir)
	if f.Label == "" {
		f.Label = f.Filename
	}
	if f.Project != "" && !validProject(f.Project) {
		return File{}, errors.New("A project name may only contain lowercase letters, digits, '_' and '-', and must start with a letter or digit.")
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE compose_files SET label = ?, project = ?, host_id = ?, project_dir = ? WHERE file_id = ?",
		f.Label, f.Project, f.HostID, f.ProjectDir, fileID); err != nil {
		return File{}, err
	}
	s.files[fileID] = f
	s.log.Info("updated compose stack", "file_id", fileID, "project", f.Project, "host", f.HostID, "project_dir", f.ProjectDir)
	return f, nil
}

// validProject is compose's rule for project names.
func validProject(p string) bool {
	for i, r := range p {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || i > 0 && (r == '_' || r == '-')
		if !ok {
			return false
		}
	}
	return p != ""
}

// Delete removes a file, its companion files and every override using it.
func (s *Store) Delete(ctx context.Context, fileID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return false, nil
	}
	// Overrides and companions go with it (ON DELETE CASCADE).
	if _, err := s.db.ExecContext(ctx, "DELETE FROM compose_files WHERE file_id = ?", fileID); err != nil {
		return false, err
	}
	delete(s.files, fileID)
	for i, id := range s.order {
		if id == fileID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	for k, a := range s.assocs {
		if a.FileID == fileID {
			delete(s.assocs, k)
		}
	}
	s.log.Info("deleted compose file", "filename", f.Filename)
	return true, nil
}

// ForgetHost unpins stacks from a deleted host (they go back to "any host").
func (s *Store) ForgetHost(ctx context.Context, hostID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.ExecContext(ctx, "UPDATE compose_files SET host_id = '' WHERE host_id = ?", hostID); err != nil {
		return err
	}
	for id, f := range s.files {
		if f.HostID == hostID {
			f.HostID = ""
			s.files[id] = f
		}
	}
	for k := range s.assocs {
		if k.Host == hostID {
			delete(s.assocs, k) // the rows cascaded with the host
		}
	}
	return nil
}

func (s *Store) putOverride(ctx context.Context, a Association) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO compose_associations(host_id, container_name, file_id, service_name, kind) VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(host_id, container_name) DO UPDATE SET file_id = excluded.file_id,
		 service_name = excluded.service_name, kind = excluded.kind`,
		a.HostID, a.ContainerName, a.FileID, a.ServiceName, a.Kind); err != nil {
		return err
	}
	s.assocs[Key{a.HostID, a.ContainerName}] = a
	return nil
}

// Associate links a container to a service of a file (a manual link, which
// wins over the container's own compose file and any automatic match). It
// returns false when the file or service doesn't exist.
func (s *Store) Associate(ctx context.Context, hostID, container, fileID, service string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok || !f.HasService(service) {
		return false, nil
	}
	if err := s.putOverride(ctx, Association{hostID, container, fileID, service, KindLink}); err != nil {
		return false, err
	}
	s.log.Info("associated container with compose service", "host", hostID, "container", container, "file", f.Filename, "service", service)
	return true, nil
}

// Exclude stops a container being matched to fileID automatically (and
// removes a manual link it had).
func (s *Store) Exclude(ctx context.Context, hostID, container, fileID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[fileID]; !ok {
		return ErrNotFound
	}
	if err := s.putOverride(ctx, Association{hostID, container, fileID, "", KindExclude}); err != nil {
		return err
	}
	s.log.Info("excluded container from automatic compose matching", "host", hostID, "container", container, "file_id", fileID)
	return nil
}

// Disassociate removes a container's override (link or exclusion), if any,
// so it is matched automatically again.
func (s *Store) Disassociate(ctx context.Context, hostID, container string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM compose_associations WHERE host_id = ? AND container_name = ?",
		hostID, container); err != nil {
		return err
	}
	delete(s.assocs, Key{hostID, container})
	return nil
}

// Association returns a container's manual link.
func (s *Store) Association(hostID, container string) (Association, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.assocs[Key{hostID, container}]
	return a, ok && a.Kind == KindLink
}

// Override returns a container's override of any kind.
func (s *Store) Override(hostID, container string) (Association, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.assocs[Key{hostID, container}]
	return a, ok
}

// Associations lists every manual link, sorted by host and container.
func (s *Store) Associations() []Association {
	var out []Association
	for _, a := range s.Overrides() {
		if a.Kind == KindLink {
			out = append(out, a)
		}
	}
	return out
}

// Overrides lists every link and exclusion, sorted by host and container.
func (s *Store) Overrides() []Association {
	s.mu.RLock()
	out := make([]Association, 0, len(s.assocs))
	for _, a := range s.assocs {
		out = append(out, a)
	}
	s.mu.RUnlock()
	sortAssocs(out)
	return out
}

func sortAssocs(out []Association) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].HostID != out[j].HostID {
			return out[i].HostID < out[j].HostID
		}
		return out[i].ContainerName < out[j].ContainerName
	})
}

// Import adds a v13 file keeping its id; existing ids are left alone.
func (s *Store) Import(ctx context.Context, f File) error {
	if f.Services == nil {
		f.Services = composeedit.Services(f.Content)
	}
	if f.Created.IsZero() {
		f.Created = s.now()
	}
	if f.Label == "" {
		f.Label = f.Filename
	}
	f.parse()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[f.FileID]; ok {
		return nil
	}
	svcJSON, _ := json.Marshal(f.Services)
	if _, err := s.db.ExecContext(ctx,
		"INSERT INTO compose_files(file_id, filename, label, services, content, created_at) VALUES(?, ?, ?, ?, ?, ?)",
		f.FileID, f.Filename, f.Label, string(svcJSON), f.Content, f.Created.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	s.files[f.FileID] = f
	s.order = append(s.order, f.FileID)
	return nil
}

// ── companion files ─────────────────────────────────────────────────────────

// MaxCompanions is how many companion files one stack may hold.
const MaxCompanions = 32

// Companion is a file a stack needs next to its compose file.
type Companion struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// CleanCompanionPath checks a companion path is relative and stays inside
// the stack folder, and returns it slash-separated.
func CleanCompanionPath(p string) (string, error) { return composeedit.CleanRelPath(p) }

// SetCompanion adds or replaces a companion file, encrypted at rest.
func (s *Store) SetCompanion(ctx context.Context, fileID, p, content string) (string, error) {
	p, err := CleanCompanionPath(p)
	if err != nil {
		return "", err
	}
	if s.box == nil {
		return "", errors.New("companion files need the hub's secret key")
	}
	enc, err := s.box.Encrypt(content)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return "", ErrNotFound
	}
	exists := false
	for _, c := range f.Companions {
		exists = exists || c == p
	}
	if !exists && len(f.Companions) >= MaxCompanions {
		return "", fmt.Errorf("A stack can hold at most %d companion files.", MaxCompanions)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO compose_stack_files(file_id, path, content, created_at) VALUES(?, ?, ?, ?)
		 ON CONFLICT(file_id, path) DO UPDATE SET content = excluded.content`,
		fileID, p, enc, s.now().UTC().Format(time.RFC3339Nano)); err != nil {
		return "", err
	}
	if !exists {
		f.Companions = append(append([]string{}, f.Companions...), p)
		sort.Strings(f.Companions)
		s.files[fileID] = f
	}
	s.log.Info("saved compose companion file", "file_id", fileID, "path", p)
	return p, nil
}

// DeleteCompanion removes a companion file; false if it didn't exist.
func (s *Store) DeleteCompanion(ctx context.Context, fileID, p string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return false, ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, "DELETE FROM compose_stack_files WHERE file_id = ? AND path = ?", fileID, p)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	var keep []string
	for _, c := range f.Companions {
		if c != p {
			keep = append(keep, c)
		}
	}
	f.Companions = keep
	s.files[fileID] = f
	return true, nil
}

// Companions returns a stack's companion files, decrypted.
func (s *Store) Companions(ctx context.Context, fileID string) ([]Companion, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT path, content FROM compose_stack_files WHERE file_id = ? ORDER BY path", fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Companion
	for rows.Next() {
		var c Companion
		var enc string
		if err := rows.Scan(&c.Path, &enc); err != nil {
			return nil, err
		}
		if s.box == nil {
			return nil, errors.New("companion files need the hub's secret key")
		}
		if c.Content, err = s.box.Decrypt(enc); err != nil {
			return nil, fmt.Errorf("could not decrypt %s: %w", c.Path, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
