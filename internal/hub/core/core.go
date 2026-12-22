// Package core is the hub's orchestration: the container list across hosts,
// registry checks, scans, updates, compose updates and notifications. The
// API layer is a thin JSON wrapper around it.
package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/notify"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
	"github.com/ankityadavpurson/dockradar/internal/redact"
)

// Settings is what the core reads from the settings store.
type Settings interface {
	Int(key string) int
	Bool(key string) bool
	String(key string) string
	IsHidden(names ...string) bool
	EmailConfigured() bool
}

// Error is a failure with an HTTP status and a detail for the API.
type Error struct {
	Status int
	Detail any
}

func (e *Error) Error() string { return fmt.Sprint(e.Detail) }

func errf(status int, format string, a ...any) *Error {
	return &Error{Status: status, Detail: fmt.Sprintf(format, a...)}
}

// Busy messages, as in v13.
const (
	msgScanBusy   = "A scan or update is already in progress."
	msgUpdateBusy = "A scan or update is already running."
)

// How old a host's container list may get before a read refreshes it.
var inventoryMaxAge = 15 * time.Second

type checkKey struct{ repo, tag, digest string }

type check struct {
	latest   string
	status   string
	errMsg   string
	verified bool
	at       time.Time
}

// Container is one container with the host it runs on.
type Container struct {
	protocol.Container
	HostID   string
	HostName string
}

func (c Container) key() checkKey { return checkKey{c.Repository, c.Tag, c.LocalDigest} }

func (c Container) pinnedByDigest() bool { return strings.HasPrefix(c.Tag, "sha256:") }

// Deps are the services the core uses.
type Deps struct {
	DB       *store.DB
	Settings Settings
	Hosts    *agents.Manager
	Registry *registry.Checker
	Creds    *creds.Store
	Compose  *composestore.Store
	Mail     *notify.Mailer
	Sched    *Scheduler
	Log      *slog.Logger
}

// Core holds the hub's state.
type Core struct {
	Deps

	// bg runs background work; tests replace it to run synchronously.
	bg func(func())

	mu       sync.Mutex
	scanning bool
	updating map[string]bool // by host id
	progress []ProgressLine
	lineID   int64                           // last ProgressLine.ID; never reset
	snaps    map[string][]protocol.Container // by host id
	snapAt   map[string]time.Time
	pushed   map[string]bool // hosts whose agent pushes changes (no polling needed)
	checks   map[checkKey]check
	lastScan string
	notified map[string]bool   // "host\x00name\x00latest"
	auto     map[string]string // auto-update mode by "host\x00name"

	refreshMu sync.Mutex
	wg        sync.WaitGroup
}

// New wires a Core; call Restore then Start.
func New(d Deps) *Core {
	n := &Core{Deps: d}
	if n.Log == nil {
		n.Log = slog.Default()
	}
	n.updating = map[string]bool{}
	n.snaps = map[string][]protocol.Container{}
	n.snapAt = map[string]time.Time{}
	n.pushed = map[string]bool{}
	n.checks = map[checkKey]check{}
	n.notified = map[string]bool{}
	n.auto = map[string]string{}
	n.bg = func(f func()) {
		n.wg.Add(1)
		go func() { defer n.wg.Done(); f() }()
	}
	return n
}

// Wait blocks until background work finishes (shutdown, tests).
func (c *Core) Wait() { c.wg.Wait() }

// pyTime formats like Python's datetime.isoformat() (microseconds, ±hh:mm).
func pyTime(t time.Time) string { return t.Format("2006-01-02T15:04:05.000000-07:00") }

// ── persistence ─────────────────────────────────────────────────────────────

// Restore loads the last container lists, check results, last scan time
// and notified updates, so the UI shows last-known statuses at once.
func (c *Core) Restore(ctx context.Context) error {
	rows, err := c.DB.QueryContext(ctx, "SELECT host_id, raw_json FROM containers ORDER BY host_id, name")
	if err != nil {
		return err
	}
	snaps := map[string][]protocol.Container{}
	for rows.Next() {
		var host, raw string
		if err := rows.Scan(&host, &raw); err != nil {
			rows.Close()
			return err
		}
		var pc protocol.Container
		if json.Unmarshal([]byte(raw), &pc) == nil && pc.ID != "" {
			snaps[host] = append(snaps[host], pc)
		}
	}
	rows.Close()

	rows, err = c.DB.QueryContext(ctx, `SELECT repository, tag, local_digest, latest_tag, status, error,
		digest_verified, checked_at FROM image_checks`)
	if err != nil {
		return err
	}
	checks := map[checkKey]check{}
	for rows.Next() {
		var k checkKey
		var ch check
		var latest, errMsg sql.NullString
		var at string
		if err := rows.Scan(&k.repo, &k.tag, &k.digest, &latest, &ch.status, &errMsg, &ch.verified, &at); err != nil {
			rows.Close()
			return err
		}
		ch.latest, ch.errMsg = latest.String, errMsg.String
		ch.at, _ = time.Parse(time.RFC3339Nano, at)
		checks[k] = ch
	}
	rows.Close()

	rows, err = c.DB.QueryContext(ctx, "SELECT host_id, container_name, latest_tag FROM notified_updates")
	if err != nil {
		return err
	}
	notified := map[string]bool{}
	for rows.Next() {
		var h, n, l string
		if err := rows.Scan(&h, &n, &l); err != nil {
			rows.Close()
			return err
		}
		notified[h+"\x00"+n+"\x00"+l] = true
	}
	rows.Close()

	auto, err := c.restoreAuto(ctx)
	if err != nil {
		return err
	}

	last, _, err := c.DB.GetMeta(ctx, "last_scan")
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.snaps, c.checks, c.notified, c.auto, c.lastScan = snaps, checks, notified, auto, last
	c.mu.Unlock()
	return nil
}

func (c *Core) saveSnapshot(ctx context.Context, hostID string, cs []protocol.Container) {
	err := func() error {
		tx, err := c.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "DELETE FROM containers WHERE host_id = ?", hostID); err != nil {
			return err
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for _, pc := range cs {
			raw, _ := json.Marshal(pc)
			var project, service, workdir, files string
			if pc.Compose != nil {
				project, service, workdir = pc.Compose.Project, pc.Compose.Service, pc.Compose.WorkingDir
				b, _ := json.Marshal(pc.Compose.ConfigFiles)
				files = string(b)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO containers(host_id, container_id, name, image, repository, tag,
				local_digest, state, compose_project, compose_service, compose_workdir, compose_files, raw_json, updated_at)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				hostID, pc.ID, pc.Name, pc.Image, pc.Repository, pc.Tag, pc.LocalDigest, pc.State,
				project, service, workdir, files, string(raw), now); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		c.Log.Warn("could not save container list", "host", hostID, "error", err)
	}
}

func (c *Core) saveCheck(ctx context.Context, k checkKey, ch check) {
	var latest, errMsg any
	if ch.latest != "" {
		latest = ch.latest
	}
	if ch.errMsg != "" {
		errMsg = ch.errMsg
	}
	_, err := c.DB.ExecContext(ctx, `INSERT INTO image_checks(repository, tag, local_digest, latest_tag, status, error,
		digest_verified, checked_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(repository, tag, local_digest) DO UPDATE SET latest_tag = excluded.latest_tag,
		status = excluded.status, error = excluded.error, digest_verified = excluded.digest_verified,
		checked_at = excluded.checked_at`,
		k.repo, k.tag, k.digest, latest, ch.status, errMsg, ch.verified, ch.at.UTC().Format(time.RFC3339Nano))
	if err != nil {
		c.Log.Warn("could not save check result", "image", k.repo+":"+k.tag, "error", err)
	}
}

// pruneChecks drops results no container uses any more.
func (c *Core) pruneChecks(ctx context.Context) {
	c.mu.Lock()
	used := map[checkKey]bool{}
	for _, cs := range c.snaps {
		for _, pc := range cs {
			used[Container{Container: pc}.key()] = true
		}
	}
	var drop []checkKey
	for k := range c.checks {
		if !used[k] {
			drop = append(drop, k)
			delete(c.checks, k)
		}
	}
	c.mu.Unlock()
	for _, k := range drop {
		_, _ = c.DB.ExecContext(ctx, "DELETE FROM image_checks WHERE repository = ? AND tag = ? AND local_digest = ?",
			k.repo, k.tag, k.digest)
	}
}

// ── inventory ───────────────────────────────────────────────────────────────

// refreshHost asks a host's agent for its containers.
func (c *Core) refreshHost(ctx context.Context, hostID string) error {
	a, err := c.Hosts.Agent(hostID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	inv, err := a.Inventory(ctx)
	if err != nil {
		c.Log.Warn("could not list containers", "host", hostID, "error", err)
		return err
	}
	cs := inv.Containers
	if cs == nil {
		cs = []protocol.Container{}
	}
	c.mu.Lock()
	c.snaps[hostID], c.snapAt[hostID] = cs, time.Now()
	c.mu.Unlock()
	c.saveSnapshot(context.WithoutCancel(ctx), hostID, cs)
	return nil
}

// SetInventory stores a container list an agent pushed.
func (c *Core) SetInventory(hostID string, cs []protocol.Container) {
	if _, _, ok := c.Hosts.Get(hostID); !ok {
		return
	}
	c.mu.Lock()
	c.snaps[hostID], c.snapAt[hostID], c.pushed[hostID] = cs, time.Now(), true
	c.mu.Unlock()
	c.saveSnapshot(context.Background(), hostID, cs)
}

// HostOnline runs when an agent connects: a scan brings its containers'
// statuses up to date (registry results are cached, so this is cheap).
func (c *Core) HostOnline(hostID string) {
	c.bg(func() {
		if c.beginScan() {
			c.runScan()
		}
	})
}

// HostOffline stops trusting pushes from a host until it reconnects.
func (c *Core) HostOffline(hostID string) {
	c.mu.Lock()
	delete(c.pushed, hostID)
	c.mu.Unlock()
}

// ForgetHost drops a removed host's state (its rows are deleted with it).
func (c *Core) ForgetHost(hostID string) {
	c.mu.Lock()
	delete(c.snaps, hostID)
	delete(c.snapAt, hostID)
	delete(c.pushed, hostID)
	for k := range c.notified {
		if strings.HasPrefix(k, hostID+"\x00") {
			delete(c.notified, k)
		}
	}
	for k := range c.auto {
		if strings.HasPrefix(k, hostID+"\x00") {
			delete(c.auto, k)
		}
	}
	c.mu.Unlock()
	if err := c.Compose.ForgetHost(context.Background(), hostID); err != nil {
		c.Log.Warn("could not unpin compose stacks from a removed host", "host", hostID, "error", err)
	}
}

// label prefixes progress lines: [name], or [host/name] with several hosts.
func (c *Core) label(hostName, name string) string {
	if len(c.Hosts.Hosts()) > 1 {
		return "[" + hostName + "/" + name + "] "
	}
	return "[" + name + "] "
}

// writable refuses changes on read-only hosts and offline ones.
func (c *Core) writable(hostID string) *Error {
	h, a, ok := c.Hosts.Get(hostID)
	switch {
	case !ok:
		return errf(http.StatusNotFound, "Host '%s' not found.", hostID)
	case a == nil:
		return errf(http.StatusServiceUnavailable, "Host '%s' is offline.", h.Name)
	case h.ReadOnly:
		return errf(http.StatusForbidden, "Host '%s' is read-only - turn read-only off in Settings → Hosts to change its containers.", h.Name)
	case h.Info.ReadOnly:
		return errf(http.StatusForbidden, "Host '%s' runs a read-only agent (AGENT_READONLY) - it can't change containers.", h.Name)
	}
	return nil
}

// refreshAll refreshes every online host (stale ones only when maxAge > 0).
func (c *Core) refreshAll(ctx context.Context, maxAge time.Duration) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	var wg sync.WaitGroup
	for _, h := range c.Hosts.Hosts() {
		if !h.Online {
			continue
		}
		c.mu.Lock()
		fresh := maxAge > 0 && (c.pushed[h.ID] || time.Since(c.snapAt[h.ID]) < maxAge)
		c.mu.Unlock()
		if fresh {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_ = c.refreshHost(ctx, id)
		}(h.ID)
	}
	wg.Wait()
}

func (c *Core) busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scanning {
		return true
	}
	for _, u := range c.updating {
		if u {
			return true
		}
	}
	return false
}

// ensureFresh refreshes stale container lists unless a scan or update is
// running (they refresh as they go).
func (c *Core) ensureFresh(ctx context.Context) {
	if !c.busy() {
		c.refreshAll(ctx, inventoryMaxAge)
	}
}

// all returns the visible containers of every host, sorted by host then name.
func (c *Core) all() []Container {
	hosts := c.Hosts.Hosts()
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Container
	for _, h := range hosts {
		for _, pc := range c.snaps[h.ID] {
			if c.Settings.IsHidden(pc.Name, pc.Repository) {
				continue
			}
			out = append(out, Container{Container: pc, HostID: h.ID, HostName: h.Name})
		}
	}
	return out
}

// find locates a container by name (and host, when given).
func (c *Core) find(name, hostID string) (Container, *Error) {
	var matches []Container
	for _, ct := range c.all() {
		if ct.Name == name && (hostID == "" || ct.HostID == hostID) {
			matches = append(matches, ct)
		}
	}
	switch len(matches) {
	case 0:
		return Container{}, errf(http.StatusNotFound, "Container '%s' not found.", name)
	case 1:
		return matches[0], nil
	}
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.HostID
	}
	return Container{}, &Error{Status: http.StatusBadRequest, Detail: map[string]any{
		"message": fmt.Sprintf("Container '%s' exists on several hosts - pass ?host=<id>.", name),
		"hosts":   ids,
	}}
}

// findFresh is find, refreshing the container list once when not found.
func (c *Core) findFresh(ctx context.Context, name, hostID string) (Container, *Error) {
	ct, err := c.find(name, hostID)
	if err != nil && err.Status == http.StatusNotFound {
		c.refreshAll(ctx, 0)
		ct, err = c.find(name, hostID)
	}
	return ct, err
}

func (c *Core) checkOf(ct Container) (check, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.checks[ct.key()]
	return ch, ok
}

// ── views ───────────────────────────────────────────────────────────────────

// ComposeOut is the compose summary on a container.
type ComposeOut struct {
	Project   string `json:"project"`
	Service   string `json:"service"`
	Reachable bool   `json:"reachable"`
	Writable  bool   `json:"writable"`
}

// ContainerOut is a container as the API returns it (v13 fields + host).
type ContainerOut struct {
	ID             string      `json:"id"`
	ShortID        string      `json:"short_id"`
	Name           string      `json:"name"`
	ImageName      string      `json:"image_name"`
	Repository     string      `json:"repository"`
	Tag            string      `json:"tag"`
	Status         string      `json:"status"`
	LatestTag      *string     `json:"latest_tag"`
	UpdateStatus   string      `json:"update_status"`
	LocalDigest    *string     `json:"local_digest"`
	DigestVerified bool        `json:"digest_verified"`
	ErrorMessage   *string     `json:"error_message"`
	Compose        *ComposeOut `json:"compose"`
	// ComposeSource is how a compose update would run, and why.
	ComposeSource composestore.Source `json:"compose_source"`
	HostID        string              `json:"host_id"`
	HostName      string              `json:"host_name"`
	HostOnline    bool                `json:"host_online"`
	AutoUpdate    string              `json:"auto_update"` // off | pull | compose
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (c *Core) out(ct Container) ContainerOut {
	o := ContainerOut{
		ID: ct.ID, ShortID: shortID(ct.ID), Name: ct.Name, ImageName: ct.Image, Repository: ct.Repository,
		Tag: ct.Tag, Status: ct.State, UpdateStatus: registry.StatusUnknown, LocalDigest: strPtr(ct.LocalDigest),
		HostID: ct.HostID, HostName: ct.HostName, AutoUpdate: c.autoMode(ct.HostID, ct.Name),
	}
	if h, _, ok := c.Hosts.Get(ct.HostID); ok {
		o.HostOnline = h.Online
	}
	if !ct.pinnedByDigest() {
		if ch, ok := c.checkOf(ct); ok {
			o.LatestTag, o.UpdateStatus, o.DigestVerified = strPtr(ch.latest), ch.status, ch.verified
			if ch.status == registry.StatusError {
				o.ErrorMessage = strPtr(ch.errMsg)
			}
		}
	}
	if cl := ct.Compose; cl != nil {
		o.Compose = &ComposeOut{Project: cl.Project, Service: cl.Service, Reachable: cl.Reachable, Writable: cl.Writable}
	}
	o.ComposeSource = c.composeSource(ct.HostID, ct.Name, &ct)
	return o
}

// Containers lists every visible container with its last check result.
func (c *Core) Containers(ctx context.Context) []ContainerOut {
	c.ensureFresh(ctx)
	out := []ContainerOut{}
	for _, ct := range c.all() {
		out = append(out, c.out(ct))
	}
	return out
}

// Container returns one container.
func (c *Core) Container(ctx context.Context, name, hostID string) (ContainerOut, error) {
	c.ensureFresh(ctx)
	ct, err := c.findFresh(ctx, name, hostID)
	if err != nil {
		return ContainerOut{}, err
	}
	return c.out(ct), nil
}

// Details returns a container's configuration for the detail drawer.
func (c *Core) Details(ctx context.Context, name, hostID string) (map[string]any, error) {
	ct, err := c.findFresh(ctx, name, hostID)
	if err != nil {
		return nil, err
	}
	o := c.out(ct)
	d := ct.Details
	var compose any
	if s := o.ComposeSource; s.Mode == composestore.ModeStored {
		compose = map[string]any{"filename": s.Filename, "service_name": s.Service, "label": s.Label, "via": s.Via}
	}
	orEmpty := func(v any, empty any) any {
		if v == nil {
			return empty
		}
		return v
	}
	envKeys := d.EnvironmentKeys
	if envKeys == nil {
		envKeys = []string{}
	}
	sort.Strings(envKeys)
	return map[string]any{
		"name": ct.Name, "short_id": o.ShortID, "image": ct.Image, "status": ct.State,
		"repository": ct.Repository, "tag": ct.Tag, "latest_tag": o.LatestTag, "update_status": o.UpdateStatus,
		"local_digest": o.LocalDigest,
		"ports":        orEmpty(d.Ports, map[string]any{}), "volumes": orEmpty(d.Volumes, []string{}),
		"environment_keys": envKeys, "restart_policy": orEmpty(d.RestartPolicy, map[string]any{}),
		"network_mode": strPtr(d.NetworkMode), "networks": orEmpty(d.Networks, []string{}),
		"labels": orEmpty(d.Labels, map[string]string{}), "command": d.Command, "entrypoint": d.Entrypoint,
		"hostname": d.Hostname, "user": d.User, "working_dir": d.WorkingDir,
		"compose": compose, "host_id": ct.HostID, "host_name": ct.HostName,
	}, nil
}

// StreamLogs streams a container's live log lines from its host agent.
// onReady is called once the container and agent are resolved, before any line.
func (c *Core) StreamLogs(ctx context.Context, name, hostID string, tail int, follow bool, onReady func(), onLine func(string)) error {
	ct, err := c.findFresh(ctx, name, hostID)
	if err != nil {
		return err
	}
	a, aerr := c.Hosts.Agent(ct.HostID)
	if aerr != nil {
		return agentErr(aerr)
	}
	if tail <= 0 {
		tail = 200
	}
	if tail > 2000 {
		tail = 2000
	}
	if onReady != nil {
		onReady()
	}
	// Agents mask secrets before sending; masking again here also covers
	// agents older than that.
	if err := a.StreamLogs(ctx, protocol.LogsRequest{Name: ct.Name, Tail: tail, Follow: follow}, redact.Func(onLine)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return agentErr(err)
	}
	return nil
}

// ── progress & busy flags ───────────────────────────────────────────────────

// ProgressLine is one line of the scan/update log. IDs keep growing across
// scans, so a client can tell lines apart when old ones are dropped.
type ProgressLine struct {
	ID      int64     `json:"id"`
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

func (c *Core) say(msg string) {
	msg = redact.String(msg)
	c.mu.Lock()
	c.lineID++
	c.progress = append(c.progress, ProgressLine{ID: c.lineID, Time: time.Now().UTC(), Message: msg})
	if len(c.progress) > 1000 {
		c.progress = append([]ProgressLine(nil), c.progress[len(c.progress)-500:]...)
	}
	c.mu.Unlock()
}

func (c *Core) clearProgress() {
	c.mu.Lock()
	c.progress = nil
	c.mu.Unlock()
}

// beginScan claims the scan flag: no scan or update may be running.
func (c *Core) beginScan() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scanning {
		return false
	}
	for _, u := range c.updating {
		if u {
			return false
		}
	}
	c.scanning = true
	return true
}

func (c *Core) endScan() {
	c.mu.Lock()
	c.scanning = false
	c.mu.Unlock()
}

// beginUpdate claims the update flag of every given host: no scan may run
// and none of them may be updating.
func (c *Core) beginUpdate(hostIDs ...string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scanning {
		return false
	}
	for _, h := range hostIDs {
		if c.updating[h] {
			return false
		}
	}
	for _, h := range hostIDs {
		c.updating[h] = true
	}
	return true
}

func (c *Core) endUpdate(hostIDs ...string) {
	c.mu.Lock()
	for _, h := range hostIDs {
		delete(c.updating, h)
	}
	c.mu.Unlock()
}

// HostStatus is a host's line in /scan/status.
type HostStatus struct {
	Online   bool `json:"online"`
	Scanning bool `json:"scanning"`
	Updating bool `json:"updating"`
}

// ScanStatus is GET /api/scan/status.
type ScanStatus struct {
	Scanning       bool                  `json:"scanning"`
	Updating       bool                  `json:"updating"`
	ContainerCount int                   `json:"container_count"`
	OutdatedCount  int                   `json:"outdated_count"`
	Progress       []string              `json:"progress"` // the last 50 messages
	Log            []ProgressLine        `json:"log"`      // every line kept, with its time
	NextScan       *string               `json:"next_scan"`
	LastScan       *string               `json:"last_scan"`
	Hosts          map[string]HostStatus `json:"hosts"`
}

// Status reports scan/update state and the progress log.
func (c *Core) Status() ScanStatus {
	all := c.all()
	outdated := 0
	for _, ct := range all {
		if ch, ok := c.checkOf(ct); ok && !ct.pinnedByDigest() && ch.status == registry.StatusUpdateAvailable {
			outdated++
		}
	}
	hosts := c.Hosts.Hosts()
	c.mu.Lock()
	defer c.mu.Unlock()
	st := ScanStatus{Scanning: c.scanning, ContainerCount: len(all), OutdatedCount: outdated,
		NextScan: c.nextScan(), LastScan: strPtr(c.lastScan), Hosts: map[string]HostStatus{}}
	p := c.progress
	if len(p) > 50 {
		p = p[len(p)-50:]
	}
	st.Log = append([]ProgressLine{}, c.progress...)
	st.Progress = make([]string, 0, len(p))
	for _, l := range p {
		st.Progress = append(st.Progress, l.Message)
	}
	for _, h := range hosts {
		st.Hosts[h.ID] = HostStatus{Online: h.Online, Scanning: c.scanning && h.Online, Updating: c.updating[h.ID]}
		st.Updating = st.Updating || c.updating[h.ID]
	}
	return st
}

func (c *Core) nextScan() *string {
	if c.Sched == nil {
		return nil
	}
	if t, ok := c.Sched.Next(); ok {
		s := pyTime(t)
		return &s
	}
	return nil
}

// LastScan is the time of the last completed scan, if any.
func (c *Core) LastScan() *string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strPtr(c.lastScan)
}

// NextScan is the time of the next scheduled scan, if any.
func (c *Core) NextScan() *string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nextScan()
}

// SettingsChanged applies changed settings to the running hub.
func (c *Core) SettingsChanged(changed []string) {
	for _, k := range changed {
		switch k {
		case "SCAN_INTERVAL_HOURS":
			if c.Sched != nil {
				c.Sched.SetInterval(time.Duration(c.Settings.Int("SCAN_INTERVAL_HOURS")) * time.Hour)
			}
		case "REGISTRY_CACHE_TTL":
			c.Registry.SetTTL(time.Duration(c.Settings.Int("REGISTRY_CACHE_TTL")) * time.Second)
		}
		// HIDDEN_REPOSITORY needs nothing: the list is filtered on every read.
	}
}
