// Package webhooks stores the webhooks other apps and CI pipelines call to
// update the containers running one image (Settings → Webhooks). Each has
// its own token, shown once and stored only as a hash.
package webhooks

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/hub/tokens"
)

// TokenPrefix starts every webhook token.
const TokenPrefix = "drw_"

// Results recorded for a webhook's last trigger.
const (
	ResultStarted  = "started"       // updates started in the background
	ResultOK       = "ok"            // every update succeeded (wait mode)
	ResultFailed   = "failed"        // an update failed (wait mode)
	ResultBusy     = "busy"          // a scan or update was already running
	ResultNoMatch  = "no containers" // no container runs the image
	ResultRejected = "rejected"      // the request was refused (bad tag, read-only host...)
)

// ErrNotFound is a webhook id that doesn't exist.
var ErrNotFound = errors.New("webhook not found")

// ValidationError carries a message per field (name, image).
type ValidationError struct{ Errors map[string]string }

func (e *ValidationError) Error() string {
	var parts []string
	for k, v := range e.Errors {
		parts = append(parts, k+": "+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

// Webhook is one webhook.
type Webhook struct {
	ID              string
	Name            string
	Image           string // canonical repository
	Tag             string // '' matches every tag
	CreatedAt       time.Time
	LastTriggeredAt time.Time // zero if never
	LastResult      string
}

type entry struct {
	Webhook
	tokenHash string
}

// Store holds the webhooks.
type Store struct {
	db  *store.DB
	log *slog.Logger
	now func() time.Time

	mu    sync.RWMutex
	hooks map[string]*entry
}

// New returns an empty store; call Load.
func New(db *store.DB, log *slog.Logger) *Store {
	if log == nil {
		log = slog.Default()
	}
	return &Store{db: db, log: log, now: time.Now, hooks: map[string]*entry{}}
}

func parseTime(s sql.NullString) time.Time {
	if !s.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s.String)
	return t
}

// Load reads the webhooks from the database.
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, image, tag, token_hash, created_at, last_triggered_at,
		last_result FROM webhooks`)
	if err != nil {
		return err
	}
	defer rows.Close()
	hooks := map[string]*entry{}
	for rows.Next() {
		var e entry
		var created string
		var last sql.NullString
		if err := rows.Scan(&e.ID, &e.Name, &e.Image, &e.Tag, &e.tokenHash, &created, &last, &e.LastResult); err != nil {
			return err
		}
		e.CreatedAt = parseTime(sql.NullString{String: created, Valid: true})
		e.LastTriggeredAt = parseTime(last)
		hooks[e.ID] = &e
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.hooks = hooks
	s.mu.Unlock()
	return nil
}

// List returns the webhooks by name.
func (s *Store) List() []Webhook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Webhook, 0, len(s.hooks))
	for _, e := range s.hooks {
		out = append(out, e.Webhook)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Get returns one webhook.
func (s *Store) Get(id string) (Webhook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.hooks[id]
	if !ok {
		return Webhook{}, false
	}
	return e.Webhook, true
}

func validName(name string) (string, string) {
	n := strings.TrimSpace(name)
	switch {
	case n == "":
		return "", "A name is required."
	case len([]rune(n)) > 64:
		return "", "Must be at most 64 characters."
	case strings.IndexFunc(n, unicode.IsControl) >= 0:
		return "", "Must be a single line of text."
	}
	return n, ""
}

func (s *Store) nameTaken(name string) bool {
	for _, e := range s.hooks {
		if strings.EqualFold(e.Name, name) {
			return true
		}
	}
	return false
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "w" + strings.ToLower(b32.EncodeToString(b))
}

// Create adds a webhook for image ('ghcr.io/me/app', or with a tag to
// match only containers on that tag) and returns it with its token.
func (s *Store) Create(ctx context.Context, name, image string) (Webhook, string, error) {
	errs := map[string]string{}
	n, msg := validName(name)
	if msg != "" {
		errs["name"] = msg
	}
	repo, tag, err := registry.SplitRef(image)
	if err != nil {
		errs["image"] = err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n != "" && s.nameTaken(n) {
		errs["name"] = "Another webhook already has this name."
	}
	if len(errs) > 0 {
		return Webhook{}, "", &ValidationError{errs}
	}
	token, hash := tokens.New(TokenPrefix)
	now := s.now().UTC()
	e := &entry{Webhook: Webhook{ID: newID(), Name: n, Image: repo, Tag: tag, CreatedAt: now}, tokenHash: hash}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO webhooks(id, name, image, tag, token_hash, created_at)
		VALUES(?, ?, ?, ?, ?, ?)`, e.ID, e.Name, e.Image, e.Tag, hash, now.Format(time.RFC3339Nano)); err != nil {
		return Webhook{}, "", err
	}
	s.hooks[e.ID] = e
	s.log.Info("added webhook", "webhook", e.Name, "image", e.Image, "tag", e.Tag)
	return e.Webhook, token, nil
}

// RotateToken gives a webhook a new token; the old one stops working.
func (s *Store) RotateToken(ctx context.Context, id string) (Webhook, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.hooks[id]
	if !ok {
		return Webhook{}, "", ErrNotFound
	}
	token, hash := tokens.New(TokenPrefix)
	if _, err := s.db.ExecContext(ctx, "UPDATE webhooks SET token_hash = ? WHERE id = ?", hash, id); err != nil {
		return Webhook{}, "", err
	}
	e.tokenHash = hash
	s.log.Info("rotated webhook token", "webhook", e.Name)
	return e.Webhook, token, nil
}

// Delete removes a webhook.
func (s *Store) Delete(ctx context.Context, id string) (Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.hooks[id]
	if !ok {
		return Webhook{}, ErrNotFound
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM webhooks WHERE id = ?", id); err != nil {
		return Webhook{}, err
	}
	delete(s.hooks, id)
	s.log.Info("removed webhook", "webhook", e.Name)
	return e.Webhook, nil
}

// Authenticate finds the webhook a token belongs to.
func (s *Store) Authenticate(token string) (Webhook, bool) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return Webhook{}, false
	}
	want := []byte(tokens.Hash(token))
	s.mu.RLock()
	defer s.mu.RUnlock()
	var found *entry
	for _, e := range s.hooks {
		if subtle.ConstantTimeCompare([]byte(e.tokenHash), want) == 1 {
			found = e
		}
	}
	if found == nil {
		return Webhook{}, false
	}
	return found.Webhook, true
}

// RecordTrigger saves when a webhook last fired and how it went.
func (s *Store) RecordTrigger(ctx context.Context, id, result string) {
	now := s.now().UTC()
	s.mu.Lock()
	e, ok := s.hooks[id]
	if ok {
		e.LastTriggeredAt, e.LastResult = now, result
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE webhooks SET last_triggered_at = ?, last_result = ? WHERE id = ?",
		now.Format(time.RFC3339Nano), result, id); err != nil {
		s.log.Warn("could not save webhook trigger", "webhook", e.Name, "error", err)
	}
}
