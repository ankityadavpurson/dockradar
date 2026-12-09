// Package creds stores private registry credentials (Settings → Registries).
// Passwords and tokens are encrypted in the database and never returned by
// the API. An entry whose password can't be decrypted is kept as stored
// ("locked") so restoring the encryption key recovers it.
package creds

import (
	"context"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

var hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:\d{1,5})?$`)

// ValidationError carries a message per field (host, username, password).
type ValidationError struct{ Errors map[string]string }

func (e *ValidationError) Error() string {
	parts := []string{}
	for k, v := range e.Errors {
		parts = append(parts, k+": "+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

type cred struct{ username, password string }

// Entry is one registry as listed by the API.
type Entry struct {
	Host        string `json:"host"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	Locked      bool   `json:"locked"`
}

// Store holds the saved credentials.
type Store struct {
	db  *store.DB
	box *secrets.Box
	log *slog.Logger

	mu        sync.RWMutex
	creds     map[string]cred // decrypted
	locked    map[string]cred // password as stored (undecryptable)
	listeners []func()
}

// New returns an empty store; call Load.
func New(db *store.DB, box *secrets.Box, log *slog.Logger) *Store {
	if log == nil {
		log = slog.Default()
	}
	return &Store{db: db, box: box, log: log, creds: map[string]cred{}, locked: map[string]cred{}}
}

// OnChange registers fn to run after credentials are added, changed or removed.
func (s *Store) OnChange(fn func()) {
	s.mu.Lock()
	s.listeners = append(s.listeners, fn)
	s.mu.Unlock()
}

// Load reads the credentials from the database.
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT host, username, password FROM registry_credentials")
	if err != nil {
		return err
	}
	defer rows.Close()
	creds, locked := map[string]cred{}, map[string]cred{}
	for rows.Next() {
		var h, u, p string
		if err := rows.Scan(&h, &u, &p); err != nil {
			return err
		}
		plain, err := s.box.Decrypt(p)
		if err != nil {
			locked[h] = cred{u, p}
			s.log.Warn("saved registry credentials are kept but can't be used", "host", h, "error", err)
			continue
		}
		creds[h] = cred{u, plain}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.creds, s.locked = creds, locked
	s.mu.Unlock()
	return nil
}

// Import adds entries as stored (already-encrypted, legacy-encrypted or
// plain passwords) during the v13 import; plain ones get encrypted.
func (s *Store) Import(ctx context.Context, entries map[string][2]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, locked := cloneCreds(s.creds), cloneCreds(s.locked)
	for host, e := range entries {
		h := registry.NormalizeHost(host)
		if e[0] == "" || e[1] == "" || !hostRE.MatchString(h) {
			s.log.Warn("ignoring invalid imported registry credentials", "host", host)
			continue
		}
		if plain, err := s.box.Decrypt(e[1]); err == nil {
			creds[h] = cred{e[0], plain}
			delete(locked, h)
		} else {
			locked[h] = cred{e[0], e[1]}
			delete(creds, h)
		}
	}
	if err := s.write(ctx, creds, locked); err != nil {
		return err
	}
	s.creds, s.locked = creds, locked
	return nil
}

func cloneCreds(m map[string]cred) map[string]cred {
	out := make(map[string]cred, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (s *Store) write(ctx context.Context, creds, locked map[string]cred) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "DELETE FROM registry_credentials"); err != nil {
		return err
	}
	ins := func(h string, c cred) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO registry_credentials(host, username, password) VALUES(?, ?, ?)", h, c.username, c.password)
		return err
	}
	for h, c := range locked {
		if err := ins(h, c); err != nil {
			return err
		}
	}
	for h, c := range creds {
		enc, err := s.box.Encrypt(c.password)
		if err != nil {
			return err
		}
		if err := ins(h, cred{c.username, enc}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) changed() {
	s.mu.RLock()
	fns := append([]func(){}, s.listeners...)
	s.mu.RUnlock()
	for _, fn := range fns {
		fn()
	}
}

// List returns hosts and usernames, never passwords. Locked entries need
// their token entered again.
func (s *Store) List() []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Entry{}
	for h, c := range s.locked {
		if _, ok := s.creds[h]; !ok {
			out = append(out, Entry{Host: h, Username: c.username, Locked: true})
		}
	}
	for h, c := range s.creds {
		out = append(out, Entry{Host: h, Username: c.username, HasPassword: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// Get returns the credentials for a registry host.
func (s *Store) Get(host string) (string, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.creds[registry.NormalizeHost(host)]
	return c.username, c.password, ok
}

// AuthFor returns the credentials to send to an agent for pulling images
// from the given repositories (only the registries they use).
func (s *Store) AuthFor(repositories ...string) []protocol.RegistryAuth {
	seen := map[string]bool{}
	var out []protocol.RegistryAuth
	for _, r := range repositories {
		h := registry.HostOf(r)
		if seen[h] {
			continue
		}
		seen[h] = true
		if u, p, ok := s.Get(h); ok {
			out = append(out, protocol.RegistryAuth{Host: h, Username: u, Password: p})
		}
	}
	return out
}

// Validate checks submitted values and returns the normalized host.
// password nil means "not given".
func Validate(host, username string, password *string, needPassword bool) (string, error) {
	errs := map[string]string{}
	h := registry.NormalizeHost(host)
	if h == "" || !hostRE.MatchString(h) {
		errs["host"] = "Enter a registry host, like ghcr.io or registry.example.com:5000."
	}
	u := strings.TrimSpace(username)
	if u == "" {
		errs["username"] = "A username is required."
	} else if strings.IndexFunc(u, func(r rune) bool { return unicode.IsSpace(r) || r == ':' }) >= 0 {
		errs["username"] = "Must not contain spaces or ':'."
	}
	if password != nil && strings.ContainsAny(*password, "\r\n") {
		errs["password"] = "Must be a single line."
	} else if needPassword && (password == nil || *password == "") {
		errs["password"] = "A password or access token is required."
	}
	if len(errs) > 0 {
		return "", &ValidationError{errs}
	}
	return h, nil
}

// Upsert adds or changes credentials. A nil or empty password keeps the
// saved one. It returns the normalized host.
func (s *Store) Upsert(ctx context.Context, host, username string, password *string) (string, error) {
	h := registry.NormalizeHost(host)
	s.mu.RLock()
	existing, has := s.creds[h]
	s.mu.RUnlock()
	h, err := Validate(host, username, password, !has)
	if err != nil {
		return "", err
	}
	pw := existing.password
	if password != nil && *password != "" {
		pw = *password
	}
	s.mu.Lock()
	creds, locked := cloneCreds(s.creds), cloneCreds(s.locked)
	creds[h] = cred{strings.TrimSpace(username), pw}
	delete(locked, h)
	if err := s.write(ctx, creds, locked); err != nil {
		s.mu.Unlock()
		return "", err
	}
	s.creds, s.locked = creds, locked
	s.mu.Unlock()
	s.log.Info("saved registry credentials", "host", h)
	s.changed()
	return h, nil
}

// Delete removes a registry's credentials. It reports whether there were any.
func (s *Store) Delete(ctx context.Context, host string) (bool, error) {
	h := registry.NormalizeHost(host)
	s.mu.Lock()
	_, inCreds := s.creds[h]
	_, inLocked := s.locked[h]
	if !inCreds && !inLocked {
		s.mu.Unlock()
		return false, nil
	}
	creds, locked := cloneCreds(s.creds), cloneCreds(s.locked)
	delete(creds, h)
	delete(locked, h)
	if err := s.write(ctx, creds, locked); err != nil {
		s.mu.Unlock()
		return false, err
	}
	s.creds, s.locked = creds, locked
	s.mu.Unlock()
	s.log.Info("removed registry credentials", "host", h)
	s.changed()
	return true, nil
}
