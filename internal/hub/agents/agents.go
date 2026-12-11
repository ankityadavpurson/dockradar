// Package agents tracks the Docker hosts the hub manages and the agent
// connected for each. The local agent runs in-process; remote agents dial
// the hub over WebSocket (ws.go) and are driven through the same Agent
// interface.
package agents

import (
	"context"
	"crypto/ed25519"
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

	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/hub/tokens"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// LocalID is the host id of the in-process agent.
const LocalID = "local"

// Agent carries out commands on one Docker host.
type Agent interface {
	Info(ctx context.Context) protocol.AgentInfo
	Inventory(ctx context.Context) (protocol.Inventory, error)
	Update(ctx context.Context, req protocol.UpdateRequest, progress func(string)) (protocol.UpdateResult, error)
	Remove(ctx context.Context, req protocol.RemoveRequest) (protocol.RemoveResult, error)
	StreamLogs(ctx context.Context, req protocol.LogsRequest, onLine func(string)) error
	ComposeRead(ctx context.Context, req protocol.ComposeReadRequest) (protocol.ComposeFile, error)
	ComposeUpdate(ctx context.Context, req protocol.ComposeUpdateRequest, progress func(string)) (protocol.ComposeUpdateResult, error)
	ComposeCheck(ctx context.Context, req protocol.ComposeCheckRequest) (protocol.ComposeCheckResult, error)
}

// Errors.
var (
	ErrOffline  = errors.New("host is offline")
	ErrNotFound = errors.New("host not found")
	// ErrUnsupported: the agent is older than the request.
	ErrUnsupported = errors.New("the host's agent doesn't support this; update the agent")
	ErrIsLocal     = errors.New("the local host is managed by the hub itself (set LOCAL_AGENT=false to drop it)")
)

// ValidationError carries a message per field.
type ValidationError struct{ Errors map[string]string }

func (e *ValidationError) Error() string {
	var parts []string
	for k, v := range e.Errors {
		parts = append(parts, k+": "+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

// Host is a snapshot of one host.
type Host struct {
	ID        string
	Name      string
	IsLocal   bool
	ReadOnly  bool // set on the hub: no updates or removals
	Online    bool
	Info      protocol.AgentInfo // last reported; Info.ReadOnly is AGENT_READONLY
	LastSeen  time.Time
	KeyPinned bool // an agent key has been pinned for this host
	CreatedAt time.Time
}

// Writable reports whether the hub may change containers on the host.
func (h Host) Writable() bool { return !h.ReadOnly && !h.Info.ReadOnly }

type host struct {
	Host
	tokenHash string
	keyFP     string
	agent     Agent
	sess      *session // remote agents only
}

// Events are the Manager's notifications to the rest of the hub.
type Events struct {
	Inventory func(hostID string, cs []protocol.Container) // an agent pushed its containers
	Online    func(hostID string)
	Offline   func(hostID string)
	Removed   func(hostID string)
}

// Manager holds the hosts.
type Manager struct {
	db     *store.DB
	log    *slog.Logger
	now    func() time.Time
	hubKey ed25519.PrivateKey

	// Session timing, overridable in tests.
	PingInterval  time.Duration
	PingTimeout   time.Duration
	HandshakeWait time.Duration

	mu     sync.RWMutex
	hosts  map[string]*host
	events Events
}

// NewManager returns a Manager signing with hubKey; call Load.
func NewManager(db *store.DB, hubKey ed25519.PrivateKey, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{db: db, log: log, now: time.Now, hubKey: hubKey, hosts: map[string]*host{},
		PingInterval: 30 * time.Second, PingTimeout: 60 * time.Second, HandshakeWait: 15 * time.Second}
}

// SetEvents registers the hub's handlers.
func (m *Manager) SetEvents(e Events) {
	m.mu.Lock()
	m.events = e
	m.mu.Unlock()
}

func (m *Manager) ev() Events {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.events
}

// HubKey is the public key agents are configured with (HUB_KEY).
func (m *Manager) HubKey() string {
	if m.hubKey == nil {
		return ""
	}
	return protocol.EncodeKey(m.hubKey.Public().(ed25519.PublicKey))
}

func parseTime(s sql.NullString) time.Time {
	if !s.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s.String)
	return t
}

// Load reads the known hosts from the database (all offline).
func (m *Manager) Load(ctx context.Context) error {
	rows, err := m.db.QueryContext(ctx, `SELECT id, name, token_hash, agent_key_fp, readonly, is_local,
		agent_version, docker_version, os_arch, compose_cli, last_seen, created_at FROM hosts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	hosts := map[string]*host{}
	for rows.Next() {
		var h host
		var seen sql.NullString
		var created string
		if err := rows.Scan(&h.ID, &h.Name, &h.tokenHash, &h.keyFP, &h.ReadOnly, &h.IsLocal, &h.Info.AgentVersion,
			&h.Info.DockerVersion, &h.Info.OSArch, &h.Info.ComposeCLI, &seen, &created); err != nil {
			return err
		}
		h.LastSeen = parseTime(seen)
		h.CreatedAt = parseTime(sql.NullString{String: created, Valid: true})
		h.KeyPinned = h.keyFP != ""
		hosts[h.ID] = &h
	}
	if err := rows.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.hosts = hosts
	m.mu.Unlock()
	return nil
}

func (m *Manager) nameTaken(name, except string) bool {
	for _, h := range m.hosts {
		if h.ID != except && strings.EqualFold(h.Name, name) {
			return true
		}
	}
	return false
}

// AttachLocal registers the in-process agent as host "local", creating the
// host row on first use.
func (m *Manager) AttachLocal(ctx context.Context, name string, a Agent) error {
	info := a.Info(ctx)
	if name == "" {
		name = info.Hostname
	}
	if name == "" {
		name = "local"
	}
	now := m.now().UTC()
	m.mu.Lock()
	h, ok := m.hosts[LocalID]
	if !ok {
		if m.nameTaken(name, "") {
			name += " (local)"
		}
		if _, err := m.db.ExecContext(ctx, `INSERT INTO hosts(id, name, is_local, created_at) VALUES(?, ?, 1, ?)`,
			LocalID, name, now.Format(time.RFC3339Nano)); err != nil {
			m.mu.Unlock()
			return err
		}
		h = &host{Host: Host{ID: LocalID, Name: name, IsLocal: true, CreatedAt: now}}
		m.hosts[LocalID] = h
		m.log.Info("registered the local Docker host", "name", name)
	}
	h.agent, h.Online, h.Info, h.LastSeen = a, true, info, now
	m.mu.Unlock()
	m.saveInfo(ctx, LocalID)
	if f := m.ev().Online; f != nil {
		f(LocalID)
	}
	return nil
}

func (m *Manager) saveInfo(ctx context.Context, id string) {
	m.mu.RLock()
	h, ok := m.hosts[id]
	if !ok {
		m.mu.RUnlock()
		return
	}
	info, seen := h.Info, h.LastSeen
	m.mu.RUnlock()
	if _, err := m.db.ExecContext(ctx, `UPDATE hosts SET agent_version = ?, docker_version = ?, os_arch = ?,
		compose_cli = ?, last_seen = ? WHERE id = ?`, info.AgentVersion, info.DockerVersion, info.OSArch,
		info.ComposeCLI, seen.UTC().Format(time.RFC3339Nano), id); err != nil {
		m.log.Warn("could not save host info", "host", id, "error", err)
	}
}

// RefreshInfo updates every connected host's info: the local agent is
// asked; remote sessions report theirs with each heartbeat.
func (m *Manager) RefreshInfo(ctx context.Context) {
	m.mu.RLock()
	var local []*host
	for _, h := range m.hosts {
		if h.agent != nil && h.sess == nil {
			local = append(local, h)
		}
	}
	m.mu.RUnlock()
	for _, h := range local {
		info := h.agent.Info(ctx)
		m.mu.Lock()
		changed := info.DockerVersion != h.Info.DockerVersion || info.ComposeCLI != h.Info.ComposeCLI
		h.Info, h.LastSeen = info, m.now().UTC()
		m.mu.Unlock()
		if changed {
			m.saveInfo(ctx, h.ID)
		}
	}
}

// Hosts lists every host, local first then by name.
func (m *Manager) Hosts() []Host {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Host, 0, len(m.hosts))
	for _, h := range m.hosts {
		out = append(out, h.Host)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsLocal != out[j].IsLocal {
			return out[i].IsLocal
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// Get returns a host and its agent (nil when offline).
func (m *Manager) Get(id string) (Host, Agent, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	h, ok := m.hosts[id]
	if !ok {
		return Host{}, nil, false
	}
	return h.Host, h.agent, true
}

// Agent returns the connected agent of a host.
func (m *Manager) Agent(id string) (Agent, error) {
	_, a, ok := m.Get(id)
	if !ok || a == nil {
		return nil, ErrOffline
	}
	return a, nil
}

// DefaultID is the host to use when a request names none and nothing else
// decides: the local host, else the only host.
func (m *Manager) DefaultID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.hosts[LocalID]; ok {
		return LocalID
	}
	if len(m.hosts) == 1 {
		for id := range m.hosts {
			return id
		}
	}
	return ""
}

// PushInventory hands containers an agent reported to the hub.
func (m *Manager) PushInventory(hostID string, inv protocol.Inventory) {
	if f := m.ev().Inventory; f != nil {
		cs := inv.Containers
		if cs == nil {
			cs = []protocol.Container{}
		}
		f(hostID, cs)
	}
}

// ── enrolment ───────────────────────────────────────────────────────────────

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b32.EncodeToString(b)
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newToken() (token, hash string) { return tokens.New("drt_") }

func hashToken(token string) string { return tokens.Hash(token) }

func validName(name string) (string, error) {
	n := strings.TrimSpace(name)
	switch {
	case n == "":
		return "", &ValidationError{map[string]string{"name": "A host name is required."}}
	case len([]rune(n)) > 64:
		return "", &ValidationError{map[string]string{"name": "Must be at most 64 characters."}}
	case strings.IndexFunc(n, unicode.IsControl) >= 0:
		return "", &ValidationError{map[string]string{"name": "Must be a single line of text."}}
	}
	return n, nil
}

// Create adds a remote host and returns it with its agent token, which is
// shown once and stored only as a hash.
func (m *Manager) Create(ctx context.Context, name string) (Host, string, error) {
	n, err := validName(name)
	if err != nil {
		return Host{}, "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.nameTaken(n, "") {
		return Host{}, "", &ValidationError{map[string]string{"name": "Another host already has this name."}}
	}
	id := "h" + strings.ToLower(randomString(6))
	token, hash := newToken()
	now := m.now().UTC()
	if _, err := m.db.ExecContext(ctx, `INSERT INTO hosts(id, name, token_hash, created_at) VALUES(?, ?, ?, ?)`,
		id, n, hash, now.Format(time.RFC3339Nano)); err != nil {
		return Host{}, "", err
	}
	h := &host{Host: Host{ID: id, Name: n, CreatedAt: now}, tokenHash: hash}
	m.hosts[id] = h
	m.log.Info("added host", "host", id, "name", n)
	return h.Host, token, nil
}

// Update renames a host or toggles its hub-side read-only flag.
func (m *Manager) Update(ctx context.Context, id string, name *string, readOnly *bool) (Host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hosts[id]
	if !ok {
		return Host{}, ErrNotFound
	}
	newName, newRO := h.Name, h.ReadOnly
	if name != nil {
		n, err := validName(*name)
		if err != nil {
			return Host{}, err
		}
		if m.nameTaken(n, id) {
			return Host{}, &ValidationError{map[string]string{"name": "Another host already has this name."}}
		}
		newName = n
	}
	if readOnly != nil {
		newRO = *readOnly
	}
	if _, err := m.db.ExecContext(ctx, "UPDATE hosts SET name = ?, readonly = ? WHERE id = ?", newName, newRO, id); err != nil {
		return Host{}, err
	}
	h.Name, h.ReadOnly = newName, newRO
	return h.Host, nil
}

// RotateToken gives a remote host a new token, forgets the pinned agent
// key and disconnects the current agent: the next agent to connect with
// the new token is enrolled.
func (m *Manager) RotateToken(ctx context.Context, id string) (Host, string, error) {
	m.mu.Lock()
	h, ok := m.hosts[id]
	if !ok {
		m.mu.Unlock()
		return Host{}, "", ErrNotFound
	}
	if h.IsLocal {
		m.mu.Unlock()
		return Host{}, "", ErrIsLocal
	}
	token, hash := newToken()
	if _, err := m.db.ExecContext(ctx, "UPDATE hosts SET token_hash = ?, agent_key_fp = '' WHERE id = ?", hash, id); err != nil {
		m.mu.Unlock()
		return Host{}, "", err
	}
	h.tokenHash, h.keyFP, h.KeyPinned = hash, "", false
	sess := h.sess
	out := h.Host
	m.mu.Unlock()
	if sess != nil {
		sess.close("token rotated")
	}
	m.log.Info("rotated host token", "host", id)
	return out, token, nil
}

// Delete removes a remote host and everything stored for it.
func (m *Manager) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	h, ok := m.hosts[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	if h.IsLocal {
		m.mu.Unlock()
		return ErrIsLocal
	}
	if _, err := m.db.ExecContext(ctx, "DELETE FROM hosts WHERE id = ?", id); err != nil {
		m.mu.Unlock()
		return err
	}
	delete(m.hosts, id)
	sess := h.sess
	m.mu.Unlock()
	if sess != nil {
		sess.close("host removed")
	}
	if f := m.ev().Removed; f != nil {
		f(id)
	}
	m.log.Info("removed host", "host", id, "name", h.Name)
	return nil
}

// authenticate finds the host a token belongs to.
func (m *Manager) authenticate(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	want := hashToken(token)
	m.mu.RLock()
	defer m.mu.RUnlock()
	found := ""
	for _, h := range m.hosts {
		if h.tokenHash != "" && subtle.ConstantTimeCompare([]byte(h.tokenHash), []byte(want)) == 1 {
			found = h.ID
		}
	}
	return found, found != ""
}

// pin checks an agent key against the host's pinned one, pinning it on the
// first connection.
func (m *Manager) pin(ctx context.Context, id, fp string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hosts[id]
	if !ok {
		return ErrNotFound
	}
	if h.keyFP != "" {
		if subtle.ConstantTimeCompare([]byte(h.keyFP), []byte(fp)) != 1 {
			return errors.New("this agent's key doesn't match the agent this host was enrolled with - " +
				"rotate the host's token in Settings → Hosts to enroll a new agent")
		}
		return nil
	}
	if _, err := m.db.ExecContext(ctx, "UPDATE hosts SET agent_key_fp = ? WHERE id = ?", fp, id); err != nil {
		return err
	}
	h.keyFP, h.KeyPinned = fp, true
	m.log.Info("pinned agent key", "host", id, "fingerprint", fp[:16])
	return nil
}

// attach makes a session the host's agent, replacing an older one.
func (m *Manager) attach(ctx context.Context, id string, s *session) error {
	m.mu.Lock()
	h, ok := m.hosts[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	old := h.sess
	h.sess, h.agent, h.Online, h.Info, h.LastSeen = s, s, true, s.cachedInfo(), m.now().UTC()
	m.mu.Unlock()
	if old != nil {
		old.close("replaced by a new connection")
	}
	m.saveInfo(ctx, id)
	m.log.Info("agent connected", "host", id, "hostname", s.cachedInfo().Hostname, "version", s.cachedInfo().AgentVersion)
	if f := m.ev().Online; f != nil {
		f(id)
	}
	return nil
}

// detach marks a host offline when its current session ends.
func (m *Manager) detach(id string, s *session, reason string) {
	m.mu.Lock()
	h, ok := m.hosts[id]
	if !ok || h.sess != s {
		m.mu.Unlock()
		return
	}
	h.sess, h.agent, h.Online = nil, nil, false
	m.mu.Unlock()
	m.saveInfo(context.Background(), id)
	m.log.Info("agent disconnected", "host", id, "reason", reason)
	if f := m.ev().Offline; f != nil {
		f(id)
	}
}

// seen records a heartbeat.
func (m *Manager) seen(id string, s *session, info *protocol.AgentInfo) {
	m.mu.Lock()
	h, ok := m.hosts[id]
	if !ok || h.sess != s {
		m.mu.Unlock()
		return
	}
	h.LastSeen = m.now().UTC()
	changed := false
	if info != nil {
		changed = info.DockerVersion != h.Info.DockerVersion || info.ComposeCLI != h.Info.ComposeCLI ||
			info.AgentVersion != h.Info.AgentVersion
		h.Info = *info
	}
	m.mu.Unlock()
	if changed {
		m.saveInfo(context.Background(), id)
	}
}

// Close disconnects every remote agent (shutdown).
func (m *Manager) Close() {
	m.mu.RLock()
	var ss []*session
	for _, h := range m.hosts {
		if h.sess != nil {
			ss = append(ss, h.sess)
		}
	}
	m.mu.RUnlock()
	for _, s := range ss {
		s.close("hub shutting down")
	}
}
