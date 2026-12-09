// Package composestore keeps compose files uploaded through the UI
// ("stored" mode) and which container uses which file and service.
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

// File is a stored compose file.
type File struct {
	FileID   string
	Filename string
	Services []string
	Content  string
	Created  time.Time
}

// Info is a file as the API lists it.
type Info struct {
	FileID   string   `json:"file_id"`
	Filename string   `json:"filename"`
	Services []string `json:"services"`
	Label    string   `json:"label"`
}

// Info returns the API form of f.
func (f File) Info() Info {
	svcs := f.Services
	if svcs == nil {
		svcs = []string{}
	}
	return Info{FileID: f.FileID, Filename: f.Filename, Services: svcs, Label: f.Filename}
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

// Association links a container on a host to a service of a stored file.
type Association struct {
	HostID        string `json:"host_id"`
	ContainerName string `json:"container_name"`
	FileID        string `json:"file_id"`
	ServiceName   string `json:"service_name"`
}

type assocKey struct{ host, name string }

// Store holds the files and associations, cached in memory.
type Store struct {
	db  *store.DB
	log *slog.Logger
	now func() time.Time

	mu     sync.RWMutex
	files  map[string]File
	order  []string // file_ids in upload order
	assocs map[assocKey]Association
}

// New returns an empty store; call Load.
func New(db *store.DB, log *slog.Logger) *Store {
	if log == nil {
		log = slog.Default()
	}
	return &Store{db: db, log: log, now: time.Now, files: map[string]File{}, assocs: map[assocKey]Association{}}
}

// Load reads files and associations from the database.
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT file_id, filename, services, content, created_at FROM compose_files ORDER BY created_at, file_id")
	if err != nil {
		return err
	}
	files, order := map[string]File{}, []string{}
	for rows.Next() {
		var f File
		var svcs, created string
		if err := rows.Scan(&f.FileID, &f.Filename, &svcs, &f.Content, &created); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal([]byte(svcs), &f.Services)
		f.Created, _ = time.Parse(time.RFC3339Nano, created)
		files[f.FileID] = f
		order = append(order, f.FileID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT host_id, container_name, file_id, service_name FROM compose_associations")
	if err != nil {
		return err
	}
	defer rows.Close()
	assocs := map[assocKey]Association{}
	for rows.Next() {
		var a Association
		if err := rows.Scan(&a.HostID, &a.ContainerName, &a.FileID, &a.ServiceName); err != nil {
			return err
		}
		assocs[assocKey{a.HostID, a.ContainerName}] = a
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
	f := File{FileID: id, Filename: filename, Services: services, Content: content, Created: now}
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

// Update replaces a file's content.
func (s *Store) Update(ctx context.Context, fileID, content string) (File, error) {
	services, err := composeedit.Validate(content)
	if err != nil {
		return File{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return File{}, ErrNotFound
	}
	svcJSON, _ := json.Marshal(services)
	if _, err := s.db.ExecContext(ctx, "UPDATE compose_files SET services = ?, content = ? WHERE file_id = ?",
		string(svcJSON), content, fileID); err != nil {
		return File{}, err
	}
	f.Services, f.Content = services, content
	s.files[fileID] = f
	s.log.Info("updated compose file", "filename", f.Filename, "services", len(services))
	return f, nil
}

// Delete removes a file and every association using it.
func (s *Store) Delete(ctx context.Context, fileID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return false, nil
	}
	// Associations go with it (ON DELETE CASCADE).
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

// Associate links a container to a service of a file. It returns false
// when the file or service doesn't exist.
func (s *Store) Associate(ctx context.Context, hostID, container, fileID, service string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok || !f.HasService(service) {
		return false, nil
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO compose_associations(host_id, container_name, file_id, service_name) VALUES(?, ?, ?, ?)
		 ON CONFLICT(host_id, container_name) DO UPDATE SET file_id = excluded.file_id, service_name = excluded.service_name`,
		hostID, container, fileID, service); err != nil {
		return false, err
	}
	s.assocs[assocKey{hostID, container}] = Association{hostID, container, fileID, service}
	s.log.Info("associated container with compose service", "host", hostID, "container", container, "file", f.Filename, "service", service)
	return true, nil
}

// Disassociate removes a container's link, if any.
func (s *Store) Disassociate(ctx context.Context, hostID, container string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM compose_associations WHERE host_id = ? AND container_name = ?",
		hostID, container); err != nil {
		return err
	}
	delete(s.assocs, assocKey{hostID, container})
	return nil
}

// Association returns a container's link.
func (s *Store) Association(hostID, container string) (Association, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.assocs[assocKey{hostID, container}]
	return a, ok
}

// Associations lists every link, sorted by host and container.
func (s *Store) Associations() []Association {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Association, 0, len(s.assocs))
	for _, a := range s.assocs {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HostID != out[j].HostID {
			return out[i].HostID < out[j].HostID
		}
		return out[i].ContainerName < out[j].ContainerName
	})
	return out
}

// Import adds a v13 file keeping its id; existing ids are left alone.
func (s *Store) Import(ctx context.Context, f File) error {
	if f.Services == nil {
		f.Services = composeedit.Services(f.Content)
	}
	if f.Created.IsZero() {
		f.Created = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[f.FileID]; ok {
		return nil
	}
	svcJSON, _ := json.Marshal(f.Services)
	if _, err := s.db.ExecContext(ctx,
		"INSERT INTO compose_files(file_id, filename, label, services, content, created_at) VALUES(?, ?, ?, ?, ?, ?)",
		f.FileID, f.Filename, f.Filename, string(svcJSON), f.Content, f.Created.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	s.files[f.FileID] = f
	s.order = append(s.order, f.FileID)
	return nil
}
