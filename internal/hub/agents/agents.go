// Package agents tracks the Docker hosts the hub manages and the agent
// connected for each. The local agent runs in-process; remote agents (Phase
// 3) connect over WebSocket behind the same Agent interface.
package agents

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/hub/store"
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
	ComposeRead(ctx context.Context, req protocol.ComposeReadRequest) (protocol.ComposeFile, error)
	ComposeUpdate(ctx context.Context, req protocol.ComposeUpdateRequest, progress func(string)) (protocol.ComposeUpdateResult, error)
}

// ErrOffline is returned when a host's agent isn't connected.
var ErrOffline = errors.New("host is offline")

// Host is a snapshot of one host.
type Host struct {
	ID       string
	Name     string
	IsLocal  bool
	ReadOnly bool
	Online   bool
	Info     protocol.AgentInfo
	LastSeen time.Time
}

type host struct {
	Host
	agent Agent
}

// Manager holds the hosts.
type Manager struct {
	db  *store.DB
	log *slog.Logger
	now func() time.Time

	mu    sync.RWMutex
	hosts map[string]*host
}

// NewManager returns a Manager; call Load.
func NewManager(db *store.DB, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{db: db, log: log, now: time.Now, hosts: map[string]*host{}}
}

// Load reads the known hosts from the database (all offline).
func (m *Manager) Load(ctx context.Context) error {
	rows, err := m.db.QueryContext(ctx, `SELECT id, name, readonly, is_local, agent_version, docker_version,
		os_arch, compose_cli, last_seen FROM hosts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	hosts := map[string]*host{}
	for rows.Next() {
		var h host
		var seen sql.NullString
		if err := rows.Scan(&h.ID, &h.Name, &h.ReadOnly, &h.IsLocal, &h.Info.AgentVersion, &h.Info.DockerVersion,
			&h.Info.OSArch, &h.Info.ComposeCLI, &seen); err != nil {
			return err
		}
		if seen.Valid {
			h.LastSeen, _ = time.Parse(time.RFC3339Nano, seen.String)
		}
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
	defer m.mu.Unlock()
	h, ok := m.hosts[LocalID]
	if !ok {
		// Another host may already use the name.
		for _, o := range m.hosts {
			if o.Name == name {
				name += " (local)"
			}
		}
		if _, err := m.db.ExecContext(ctx, `INSERT INTO hosts(id, name, is_local, created_at) VALUES(?, ?, 1, ?)`,
			LocalID, name, now.Format(time.RFC3339Nano)); err != nil {
			return err
		}
		h = &host{Host: Host{ID: LocalID, Name: name, IsLocal: true}}
		m.hosts[LocalID] = h
		m.log.Info("registered the local Docker host", "name", name)
	}
	h.agent, h.Online, h.Info, h.LastSeen = a, true, info, now
	h.ReadOnly = h.ReadOnly || info.ReadOnly
	return m.saveInfo(ctx, h)
}

func (m *Manager) saveInfo(ctx context.Context, h *host) error {
	_, err := m.db.ExecContext(ctx, `UPDATE hosts SET agent_version = ?, docker_version = ?, os_arch = ?,
		compose_cli = ?, last_seen = ? WHERE id = ?`, h.Info.AgentVersion, h.Info.DockerVersion, h.Info.OSArch,
		h.Info.ComposeCLI, h.LastSeen.UTC().Format(time.RFC3339Nano), h.ID)
	return err
}

// RefreshInfo asks every connected agent for fresh info (Docker reachable,
// compose CLI, versions).
func (m *Manager) RefreshInfo(ctx context.Context) {
	m.mu.RLock()
	var online []*host
	for _, h := range m.hosts {
		if h.agent != nil {
			online = append(online, h)
		}
	}
	m.mu.RUnlock()
	var wg sync.WaitGroup
	for _, h := range online {
		wg.Add(1)
		go func(h *host) {
			defer wg.Done()
			info := h.agent.Info(ctx)
			m.mu.Lock()
			changed := info.DockerVersion != h.Info.DockerVersion || info.ComposeCLI != h.Info.ComposeCLI
			h.Info, h.LastSeen = info, m.now().UTC()
			m.mu.Unlock()
			if changed {
				if err := m.saveInfo(ctx, h); err != nil {
					m.log.Warn("could not save host info", "host", h.ID, "error", err)
				}
			}
		}(h)
	}
	wg.Wait()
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
		return out[i].Name < out[j].Name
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
