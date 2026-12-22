package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/core"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/notify"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/settings"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/hub/webhooks"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// ── fakes ───────────────────────────────────────────────────────────────────

// imageDigests is what the fake registry serves: repo:tag → digest.
var imageDigests = map[string]string{
	"library/nginx:1.25": "sha256:n125", "library/nginx:1.27": "sha256:n127",
	"library/redis:latest": "sha256:r-new",
}

var hubTags = map[string][]string{
	"library/nginx": {"latest", "1.25", "1.27"},
	"library/redis": {"latest", "7"},
}

func fakeRegistry(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/hub/v2/repositories/"):
			repo := strings.TrimSuffix(strings.TrimPrefix(p, "/hub/v2/repositories/"), "/tags")
			tags, ok := hubTags[repo]
			if !ok {
				w.WriteHeader(404)
				return
			}
			var res []map[string]string
			for _, tg := range tags {
				res = append(res, map[string]string{"name": tg})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
		case strings.HasPrefix(p, "/v2/") && strings.Contains(p, "/manifests/"):
			rest := strings.TrimPrefix(p, "/v2/")
			i := strings.Index(rest, "/manifests/")
			if d, ok := imageDigests[rest[:i]+":"+rest[i+len("/manifests/"):]]; ok {
				w.Header().Set("Docker-Content-Digest", d)
				return
			}
			w.WriteHeader(404)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type fakeAgent struct {
	mu          sync.Mutex
	cs          []protocol.Container
	updates     []protocol.UpdateRequest
	composeReqs []protocol.ComposeUpdateRequest
	composeFile string
	checks      []protocol.ComposeCheckRequest
	block       chan struct{} // when set, Inventory waits on it
}

func (f *fakeAgent) Info(context.Context) protocol.AgentInfo {
	return protocol.AgentInfo{Hostname: "box", DockerConnected: true, DockerVersion: "27.3.1", ComposeCLI: true, AgentVersion: "test"}
}

func (f *fakeAgent) Inventory(context.Context) (protocol.Inventory, error) {
	f.mu.Lock()
	b := f.block
	f.mu.Unlock()
	if b != nil {
		<-b
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return protocol.Inventory{Containers: append([]protocol.Container(nil), f.cs...)}, nil
}

func (f *fakeAgent) Update(_ context.Context, req protocol.UpdateRequest, progress func(string)) (protocol.UpdateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, req)
	progress("Pulling image " + req.Repository + ":" + req.Tag + " ...")
	for i, c := range f.cs {
		if c.Name == req.Name {
			path := req.Repository
			if !strings.Contains(path, "/") {
				path = "library/" + path
			}
			c.ID = "new" + c.ID[3:]
			c.Tag, c.Image, c.LocalDigest = req.Tag, req.Repository+":"+req.Tag, imageDigests[path+":"+req.Tag]
			f.cs[i] = c
		}
	}
	progress("✓ Container updated and running → " + req.Repository + ":" + req.Tag)
	return protocol.UpdateResult{Container: req.Name, Success: true, Steps: []protocol.Step{{Step: "Pull image", Success: true}}}, nil
}

func (f *fakeAgent) Remove(_ context.Context, req protocol.RemoveRequest) (protocol.RemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.cs {
		if c.Name == req.Name {
			f.cs = append(f.cs[:i], f.cs[i+1:]...)
			return protocol.RemoveResult{Found: true, Stopped: true, Removed: true}, nil
		}
	}
	return protocol.RemoveResult{}, nil
}

func (f *fakeAgent) ComposeRead(context.Context, protocol.ComposeReadRequest) (protocol.ComposeFile, error) {
	return protocol.ComposeFile{Path: "/srv/app/compose.yml", Filename: "compose.yml", Content: f.composeFile}, nil
}

func (f *fakeAgent) ComposeUpdate(_ context.Context, req protocol.ComposeUpdateRequest, progress func(string)) (protocol.ComposeUpdateResult, error) {
	f.mu.Lock()
	f.composeReqs = append(f.composeReqs, req)
	f.mu.Unlock()
	progress("Service: " + req.Service)
	return protocol.ComposeUpdateResult{Success: true, Message: "ok"}, nil
}

func (f *fakeAgent) ComposeCheck(_ context.Context, req protocol.ComposeCheckRequest) (protocol.ComposeCheckResult, error) {
	f.mu.Lock()
	f.checks = append(f.checks, req)
	f.mu.Unlock()
	return protocol.ComposeCheckResult{OK: true, ProjectDir: req.ProjectDir, Items: []protocol.ComposeCheckItem{},
		Errors: []string{}, Warnings: []string{}}, nil
}

func (f *fakeAgent) StreamLogs(_ context.Context, req protocol.LogsRequest, onLine func(string)) error {
	if onLine != nil {
		onLine("2026-12-11T10:00:00Z started " + req.Name)
		onLine("2026-12-11T10:00:01Z listening on :80")
		onLine("2026-12-11T10:00:02Z db postgres://app:hunter22@db/app api_key=abcd1234efgh") // gitleaks:allow (fake test secret)
	}
	return nil
}

func (f *fakeAgent) gotUpdates() []protocol.UpdateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.UpdateRequest(nil), f.updates...)
}

func (f *fakeAgent) gotCompose() []protocol.ComposeUpdateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.ComposeUpdateRequest(nil), f.composeReqs...)
}

func ctr(id, name, image, digest string) protocol.Container {
	repo, tag, _ := strings.Cut(image, ":")
	return protocol.Container{ID: id + strings.Repeat("0", 64-len(id)), Name: name, Image: image, Repository: repo, Tag: tag,
		State: "running", LocalDigest: digest,
		Details: protocol.Details{EnvironmentKeys: []string{"B", "A"}, Ports: map[string]any{}, Volumes: []string{}}}
}

// ── harness ─────────────────────────────────────────────────────────────────

var testHubKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))

type hub struct {
	t     *testing.T
	hosts *agents.Manager
	srv   *httptest.Server
	core  *core.Core
	agent *fakeAgent
	set   *settings.Store
	db    *store.DB
	key   string
}

func newHub(t *testing.T, env map[string]string, spa fstest.MapFS) *hub {
	ctx := context.Background()
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.Open(ctx, filepath.Join(dir, "dockradar.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box := secrets.NewBox(dir, func(string) string { return "" })
	set := settings.New(settings.Options{
		Backend: store.SettingsBackend{DB: db}, Box: box,
		LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		Server:    map[string]any{"HOST": "0.0.0.0", "PORT": 8086, "LOG_FILE": "", "DATA_DIR": dir},
		Logger:    log,
	})
	if err := set.Load(); err != nil {
		t.Fatal(err)
	}
	cr := creds.New(db, box, log)
	cs := composestore.New(db, log)
	cs.UseSecrets(box)
	reg := registry.New(cr.Get, time.Hour, log)
	rs := fakeRegistry(t)
	reg.HubAPI, reg.BaseURL = rs.URL+"/hub/v2", func(string) string { return rs.URL }
	cr.OnChange(reg.CredentialsChanged)
	hosts := agents.NewManager(db, testHubKey, log)
	fa := &fakeAgent{cs: []protocol.Container{
		ctr("aaa", "web", "nginx:1.25", "sha256:n125"),
		ctr("bbb", "cache", "redis:latest", "sha256:r-old"),
		ctr("ccc", "pinned", "nginx:sha256:abc", ""),
	}}
	if err := hosts.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := hosts.AttachLocal(ctx, "", fa); err != nil {
		t.Fatal(err)
	}
	mail := notify.New(func() notify.Config { return notify.Config{} }, log)
	c := core.New(core.Deps{DB: db, Settings: set, Hosts: hosts, Registry: reg, Creds: cr, Compose: cs,
		Mail: mail, Sched: core.NewScheduler(log), Log: log})
	if err := c.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	hosts.SetEvents(agents.Events{Inventory: c.SetInventory, Online: c.HostOnline,
		Offline: c.HostOffline, Removed: c.ForgetHost})
	hosts.PingInterval, hosts.PingTimeout = 200*time.Millisecond, time.Second
	hooks := webhooks.New(db, log)
	if err := hooks.Load(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Server{Core: c, Settings: set, Creds: cr, Compose: cs, Registry: reg, Mail: mail, Hosts: hosts,
		Webhooks: hooks, Version: "14.0.0-test", Log: log}
	if spa != nil {
		s.SPA = spa
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(c.Wait)
	t.Cleanup(hosts.Close)
	return &hub{t: t, hosts: hosts, srv: srv, core: c, agent: fa, set: set, db: db, key: env["API_KEY"]}
}

type resp struct {
	status int
	body   []byte
	header http.Header
}

func (r resp) json(t *testing.T) any {
	var v any
	if err := json.Unmarshal(r.body, &v); err != nil {
		t.Fatalf("not JSON (%d): %s", r.status, r.body)
	}
	return v
}

func (r resp) obj(t *testing.T) map[string]any { return r.json(t).(map[string]any) }

func (h *hub) do(method, path string, body any, hdr ...string) resp {
	h.t.Helper()
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, _ := json.Marshal(b)
		rd, ctype = bytes.NewReader(data), "application/json"
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if h.key != "" {
		req.Header.Set("X-Api-Key", h.key)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, data, res.Header}
}

func (h *hub) containers() map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, c := range h.do("GET", "/api/containers", nil).json(h.t).([]any) {
		m := c.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func (h *hub) scan() {
	h.t.Helper()
	if r := h.do("POST", "/api/scan", nil); r.status != 200 {
		h.t.Fatalf("scan: %d %s", r.status, r.body)
	}
	h.core.Wait()
}

func wantDetail(t *testing.T, r resp, status int, want any) {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
	if got := r.obj(t)["detail"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("detail = %#v, want %#v", got, want)
	}
}

// ── tests ───────────────────────────────────────────────────────────────────

func TestAPIKeyGuard(t *testing.T) {
	h := newHub(t, map[string]string{"API_KEY": "s3cret"}, nil)
	h.key = ""
	if r := h.do("GET", "/api/health", nil); r.status != 200 || r.obj(t)["version"] != "14.0.0-test" {
		t.Fatalf("health: %d %s", r.status, r.body)
	}
	wantDetail(t, h.do("GET", "/api/containers", nil), 401, "Invalid or missing API key (X-Api-Key header).")
	wantDetail(t, h.do("GET", "/api/containers", nil, "X-Api-Key", "wrong"), 401, "Invalid or missing API key (X-Api-Key header).")
	if r := h.do("GET", "/api/scan/status", nil, "X-Api-Key", "s3cret"); r.status != 200 {
		t.Fatalf("with key: %d", r.status)
	}
	// Unknown API paths are guarded too, then 404.
	wantDetail(t, h.do("GET", "/api/nope", nil, "X-Api-Key", "s3cret"), 404, "Not Found")
}

func TestHealthAndHosts(t *testing.T) {
	h := newHub(t, nil, nil)
	r := h.do("GET", "/api/health", nil).obj(t)
	for k, want := range map[string]any{"status": "ok", "docker_connected": true, "compose_cli": true,
		"scheduler_running": false, "scan_interval_hours": float64(6), "email_configured": false,
		"hosts_total": float64(1), "hosts_online": float64(1), "smtp_auth": false, "last_scan": nil} {
		if !reflect.DeepEqual(r[k], want) {
			t.Errorf("health[%s] = %#v, want %#v", k, r[k], want)
		}
	}
	for _, k := range []string{"next_scan", "smtp_host", "smtp_port", "email_from", "email_to", "smtp_use_ssl", "smtp_starttls"} {
		if _, ok := r[k]; !ok {
			t.Errorf("health lacks %s", k)
		}
	}
	hosts := h.do("GET", "/api/hosts", nil).obj(t)["hosts"].([]any)
	if len(hosts) != 1 || hosts[0].(map[string]any)["id"] != "local" || hosts[0].(map[string]any)["name"] != "box" {
		t.Fatalf("hosts = %v", hosts)
	}
}

func TestScanFlow(t *testing.T) {
	h := newHub(t, nil, nil)
	before := h.containers()
	web := before["web"]
	if web["update_status"] != "unknown" || web["latest_tag"] != nil || web["host_id"] != "local" || web["short_id"] != "aaa000000000" {
		t.Fatalf("before scan: %v", web)
	}
	wantKeys := []string{"id", "short_id", "name", "image_name", "repository", "tag", "status", "latest_tag",
		"update_status", "local_digest", "digest_verified", "error_message", "compose", "host_id", "host_name", "host_online"}
	for _, k := range wantKeys {
		if _, ok := web[k]; !ok {
			t.Errorf("container lacks %q", k)
		}
	}

	h.scan()
	st := h.do("GET", "/api/scan/status", nil).obj(t)
	if st["scanning"] != false || st["container_count"] != float64(3) || st["outdated_count"] != float64(2) || st["last_scan"] == nil {
		t.Fatalf("status = %v", st)
	}
	prog := st["progress"].([]any)
	if prog[0] != "🔍 Discovering containers..." || prog[1] != "📦 Found 3 containers. Checking registries..." ||
		prog[len(prog)-1] != "✅ Scan complete - 3 containers, 2 update(s) available." || len(prog) != 6 {
		t.Fatalf("progress = %q", prog)
	}
	// The log carries the same lines with a time and a growing ID.
	lines := st["log"].([]any)
	if len(lines) != len(prog) {
		t.Fatalf("log has %d lines, progress %d", len(lines), len(prog))
	}
	lastID := 0.0
	for i, l := range lines {
		m := l.(map[string]any)
		if _, err := time.Parse(time.RFC3339Nano, m["time"].(string)); err != nil || m["message"] != prog[i] || m["id"].(float64) <= lastID {
			t.Fatalf("log line %d = %v", i, m)
		}
		lastID = m["id"].(float64)
	}
	if !strings.Contains(fmt.Sprint(prog), "pinned: unknown") || !strings.Contains(fmt.Sprint(prog), "web: update available") {
		t.Fatalf("per-container lines missing: %q", prog)
	}

	after := h.containers()
	if w := after["web"]; w["update_status"] != "update_available" || w["latest_tag"] != "1.27" {
		t.Fatalf("web = %v", w)
	}
	if c := after["cache"]; c["update_status"] != "update_available" || c["latest_tag"] != "latest" {
		t.Fatalf("cache (rebuilt latest) = %v", c)
	}
	if p := after["pinned"]; p["update_status"] != "unknown" || p["latest_tag"] != nil {
		t.Fatalf("pinned = %v", p)
	}

	// Single update: moves to the new tag and shows up to date right away.
	r := h.do("POST", "/api/containers/web/update", nil)
	if r.status != 200 {
		t.Fatalf("update: %d %s", r.status, r.body)
	}
	res := r.obj(t)
	if res["success"] != true || res["container"] != "web" || res["error"] != nil {
		t.Fatalf("update result = %v", res)
	}
	if u := h.agent.gotUpdates()[0]; u.Repository != "nginx" || u.Tag != "1.27" {
		t.Fatalf("agent got %+v", u)
	}
	if w := h.containers()["web"]; w["tag"] != "1.27" || w["update_status"] != "up_to_date" || w["digest_verified"] != true {
		t.Fatalf("after update: %v", w)
	}
	if prog := h.do("GET", "/api/scan/status", nil).obj(t)["progress"].([]any); len(prog) == 0 || !strings.Contains(prog[0].(string), "Starting update: web") {
		t.Fatalf("progress after single update = %v", prog)
	}

	// Results survive a restart of the core.
	c2 := h.do("GET", "/api/containers/cache", nil).obj(t)
	if c2["update_status"] != "update_available" {
		t.Fatalf("get one = %v", c2)
	}
	wantDetail(t, h.do("GET", "/api/containers/nope", nil), 404, "Container 'nope' not found.")
}

func TestBulkUpdates(t *testing.T) {
	h := newHub(t, nil, nil)
	r := h.do("POST", "/api/update/all", nil).obj(t)
	if r["message"] != "No outdated containers found. Run /api/scan first." || !reflect.DeepEqual(r["containers"], []any{}) {
		t.Fatalf("update/all before scan = %v", r)
	}
	wantDetail(t, h.do("POST", "/api/update/selected", map[string]any{"names": []string{"web", "nope", "a'b"}}), 404,
		`Containers not found in last scan: ["a'b", 'nope']. Run /api/scan first.`)
	wantDetail(t, h.do("POST", "/api/update/selected", map[string]any{"names": []string{}}), 400, "No valid containers specified.")

	h.scan()
	r = h.do("POST", "/api/update/selected", map[string]any{"ids": []string{h.containers()["cache"]["id"].(string)}}).obj(t)
	if r["message"] != "Update started for 1 container(s)." || !reflect.DeepEqual(r["containers"], []any{"cache"}) {
		t.Fatalf("selected by id = %v", r)
	}
	h.core.Wait()
	prog := h.do("GET", "/api/scan/status", nil).obj(t)["progress"].([]any)
	// The follow-up rescan preserves the update lines and appends the rescan lines.
	if len(prog) < 2 || !strings.Contains(prog[0].(string), "Starting update 1/1: cache") || prog[len(prog)-1] != "✅ Scan complete - 3 containers, 1 update(s) available." {
		t.Fatalf("progress after update = %q", prog)
	}
	if c := h.containers()["cache"]; c["update_status"] != "up_to_date" {
		t.Fatalf("cache = %v", c)
	}
	r = h.do("POST", "/api/update/all", nil).obj(t)
	if r["message"] != "Update started for 1 outdated container(s)." {
		t.Fatalf("update/all = %v", r)
	}
	h.core.Wait()
	if len(h.agent.gotUpdates()) != 2 || h.agent.gotUpdates()[1].Tag != "1.27" {
		t.Fatalf("updates = %+v", h.agent.gotUpdates())
	}
}

func TestBusyConflicts(t *testing.T) {
	h := newHub(t, nil, nil)
	h.containers() // prime the list so later reads don't block
	block := make(chan struct{})
	h.agent.mu.Lock()
	h.agent.block = block
	h.agent.mu.Unlock()
	if r := h.do("POST", "/api/scan", nil); r.status != 200 {
		t.Fatalf("scan: %d", r.status)
	}
	wantDetail(t, h.do("POST", "/api/scan", nil), 409, "A scan or update is already in progress.")
	wantDetail(t, h.do("POST", "/api/containers/web/scan", nil), 409, "A scan or update is already in progress.")
	wantDetail(t, h.do("POST", "/api/containers/web/update", nil), 409, "A scan or update is already running.")
	wantDetail(t, h.do("POST", "/api/update/all", nil), 409, "A scan or update is already running.")
	wantDetail(t, h.do("POST", "/api/containers/web/compose-update", nil), 409, "A scan or update is already running.")
	if st := h.do("GET", "/api/scan/status", nil).obj(t); st["scanning"] != true || st["hosts"].(map[string]any)["local"].(map[string]any)["scanning"] != true {
		t.Fatalf("status while scanning = %v", st)
	}
	h.agent.mu.Lock()
	h.agent.block = nil
	h.agent.mu.Unlock()
	close(block)
	h.core.Wait()
}

func TestDetailsAndRemove(t *testing.T) {
	h := newHub(t, nil, nil)
	d := h.do("GET", "/api/containers/web/details", nil).obj(t)
	if !reflect.DeepEqual(d["environment_keys"], []any{"A", "B"}) || d["compose"] != nil || d["image"] != "nginx:1.25" {
		t.Fatalf("details = %v", d)
	}
	for _, k := range []string{"ports", "volumes", "restart_policy", "network_mode", "networks", "labels", "command",
		"entrypoint", "hostname", "user", "working_dir", "latest_tag", "update_status", "local_digest", "short_id"} {
		if _, ok := d[k]; !ok {
			t.Errorf("details lacks %q", k)
		}
	}
	r := h.do("DELETE", "/api/containers/cache", nil).obj(t)
	if !reflect.DeepEqual(r, map[string]any{"container": "cache", "stopped": true, "removed": true, "success": true}) {
		t.Fatalf("delete = %v", r)
	}
	if _, ok := h.containers()["cache"]; ok {
		t.Fatal("removed container still listed")
	}
	wantDetail(t, h.do("DELETE", "/api/containers/cache", nil), 404, "Container 'cache' not found.")
}

func TestContainerLogs(t *testing.T) {
	h := newHub(t, nil, nil)
	wantDetail(t, h.do("GET", "/api/containers/nope/logs", nil), 404, "Container 'nope' not found.")
	r := h.do("GET", "/api/containers/web/logs?tail=50&follow=0", nil)
	if r.status != 200 {
		t.Fatalf("logs status = %d %s", r.status, r.body)
	}
	if !strings.Contains(string(r.body), `data: "2026-12-11T10:00:00Z started web"`) || !strings.Contains(string(r.body), "event: done") {
		t.Fatalf("logs body = %q", string(r.body))
	}

	// JSON polling mode
	jr := h.do("GET", "/api/containers/web/logs?tail=50&follow=0&format=json", nil).obj(t)
	lines, _ := jr["lines"].([]any)
	if len(lines) != 3 || lines[0] != "2026-12-11T10:00:00Z started web" ||
		lines[2] != "2026-12-11T10:00:02Z db postgres://app:[*****]@db/app api_key=[*****]" {
		t.Fatalf("json logs = %v", jr)
	}

	// WebSocket live mode
	wsURL := "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/api/containers/web/logs/ws?tail=50"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.CloseNow()
	var got []string
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		var msg map[string]any
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatalf("ws msg unmarshal: %v", err)
		}
		if msg["type"] == "line" {
			got = append(got, msg["line"].(string))
		} else if msg["type"] == "done" {
			break
		}
	}
	if len(got) != 3 || got[0] != "2026-12-11T10:00:00Z started web" || strings.Contains(got[2], "hunter22") {
		t.Fatalf("ws lines = %v", got)
	}
	if strings.Contains(string(r.body), "hunter22") || strings.Contains(string(r.body), "abcd1234efgh") {
		t.Fatalf("SSE logs leak a secret: %q", string(r.body))
	}
}

// The live-log socket takes the API key from Sec-WebSocket-Protocol, never
// from the URL, and never echoes it back.
func TestLogsSocketKeyInHeader(t *testing.T) {
	h := newHub(t, map[string]string{"API_KEY": "s3cret-key"}, nil)
	base := "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/api/containers/web/logs/ws?tail=50"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, res, err := websocket.Dial(ctx, base+"&api_key=s3cret-key", nil); err == nil || res == nil || res.StatusCode != 401 {
		t.Fatalf("key in URL must be refused, got err=%v res=%v", err, res)
	}
	keyProto := wsKeyPrefix + base64.RawURLEncoding.EncodeToString([]byte("s3cret-key"))
	conn, res, err := websocket.Dial(ctx, base, &websocket.DialOptions{Subprotocols: []string{wsProtocol, keyProto}})
	if err != nil {
		t.Fatalf("ws dial with key header: %v", err)
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != wsProtocol || strings.Contains(fmt.Sprint(res.Header), "s3cret") {
		t.Fatalf("subprotocol = %q, headers = %v", conn.Subprotocol(), res.Header)
	}
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read: %v", err)
	}
}

func TestAPIResponsesNotCached(t *testing.T) {
	h := newHub(t, nil, nil)
	r := h.do("GET", "/api/scan/status", nil)
	if got := r.header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func uploadBody(t *testing.T, name, content string) ([]byte, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = io.WriteString(fw, content)
	_ = mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func TestComposeStoredFlow(t *testing.T) {
	h := newHub(t, nil, nil)
	h.scan()
	upload := func(name, content string) resp {
		b, ct := uploadBody(t, name, content)
		return h.do("POST", "/api/compose", b, "Content-Type", ct)
	}
	wantDetail(t, upload("compose.txt", "x"), 400, "Only .yml / .yaml files are accepted.")
	wantDetail(t, upload("c.yml", "foo: 1\n"), 422, "File does not contain a 'services' key - is this a valid compose file?")
	wantDetail(t, upload("c.yml", "\xff\xfe"), 400, "Compose file must be UTF-8 encoded text.")
	wantDetail(t, upload("c.yml", "services: {}\n"+strings.Repeat("#", 1<<20)), 413, "Compose file too large (max 1 MiB).")

	content := "services:\n  web:\n    image: nginx:1.25 # pinned\n"
	r := upload("docker-compose.yml", content).obj(t)
	cf := r["compose_file"].(map[string]any)
	id := cf["file_id"].(string)
	if r["message"] != "Compose file saved." || !strings.HasPrefix(id, "web_") || cf["label"] != "docker-compose.yml" ||
		!reflect.DeepEqual(cf["services"], []any{"web"}) {
		t.Fatalf("upload = %v", r)
	}
	if l := h.do("GET", "/api/compose", nil).json(t).([]any); len(l) != 1 {
		t.Fatalf("list = %v", l)
	}
	wantDetail(t, h.do("POST", "/api/compose/associate", map[string]any{"container_name": "web", "file_id": id, "service_name": "db"}),
		404, fmt.Sprintf("File '%s' or service 'db' not found.", id))
	if r := h.do("POST", "/api/compose/associate", map[string]any{"container_name": "web", "file_id": id, "service_name": "web"}).obj(t); r["message"] != fmt.Sprintf("Associated 'web' with %s/web.", id) {
		t.Fatalf("associate = %v", r)
	}
	as := h.do("GET", "/api/compose/associations", nil).json(t).([]any)
	if len(as) != 1 || as[0].(map[string]any)["filename"] != "docker-compose.yml" {
		t.Fatalf("associations = %v", as)
	}
	if d := h.do("GET", "/api/containers/web/details", nil).obj(t); !reflect.DeepEqual(d["compose"], map[string]any{"filename": "docker-compose.yml", "service_name": "web",
		"label": "docker-compose.yml", "via": "manual"}) {
		t.Fatalf("details compose = %v", d["compose"])
	}

	diff := h.do("GET", "/api/containers/web/compose-diff", nil).obj(t)
	if diff["mode"] != "stored" || diff["editable"] != true || diff["has_change"] != true || diff["file_id"] != id ||
		diff["latest_image"] != "nginx:1.27" || diff["current_image"] != "nginx:1.25" ||
		diff["proposed_content"] != "services:\n  web:\n    image: nginx:1.27 # pinned\n" || diff["project"] != "docker-compose.yml" {
		t.Fatalf("diff = %v", diff)
	}
	// Save the proposal, then update.
	if r := h.do("PUT", "/api/compose/"+id, map[string]any{"content": diff["proposed_content"]}).obj(t); r["message"] != "Compose file updated." {
		t.Fatalf("put = %v", r)
	}
	r = h.do("POST", "/api/containers/web/compose-update", nil).obj(t)
	if r["message"] != "Compose update started for 'web'." || r["poll"] != "/api/scan/status" {
		t.Fatalf("compose-update = %v", r)
	}
	h.core.Wait()
	req := h.agent.gotCompose()[0]
	if req.Mode != "stored" || req.FileID != id || req.Service != "web" || !strings.Contains(req.Content, "nginx:1.27") || req.TimeoutSeconds != 300 {
		t.Fatalf("agent got %+v", req)
	}

	dl := h.do("GET", "/api/compose/"+id+"/download", nil)
	if string(dl.body) != diff["proposed_content"] || dl.header.Get("Content-Disposition") != `attachment; filename="docker-compose.yml"` {
		t.Fatalf("download: %q %v", dl.body, dl.header)
	}
	if c := h.do("GET", "/api/compose/"+id+"/content", nil).obj(t); c["filename"] != "docker-compose.yml" {
		t.Fatalf("content = %v", c)
	}
	if r := h.do("DELETE", "/api/compose/associate/web", nil).obj(t); r["message"] != "Association removed for 'web'." {
		t.Fatalf("disassociate = %v", r)
	}
	wantDetail(t, h.do("GET", "/api/containers/web/compose-diff", nil), 400, "No compose project found for 'web'. Upload its "+
		"compose file (Compose files), or ensure its compose file is readable by DockRadar.")
	if r := h.do("DELETE", "/api/compose/"+id, nil).obj(t); r["message"] != fmt.Sprintf("Compose file '%s' deleted.", id) {
		t.Fatalf("delete = %v", r)
	}
	wantDetail(t, h.do("DELETE", "/api/compose/"+id, nil), 404, fmt.Sprintf("Compose file '%s' not found.", id))
	wantDetail(t, h.do("PUT", "/api/compose/"+id, map[string]any{"content": content}), 422, fmt.Sprintf("Compose file '%s' not found.", id))
}

func TestComposeLabelMode(t *testing.T) {
	h := newHub(t, nil, nil)
	h.agent.mu.Lock()
	h.agent.cs[0].Compose = &protocol.ComposeLabels{Project: "app", Service: "web", ConfigFiles: []string{"/srv/app/compose.yml"},
		WorkingDir: "/srv/app", Reachable: true, Writable: true}
	h.agent.composeFile = "services:\n  web:\n    image: \"nginx:1.25\"\n"
	h.agent.mu.Unlock()
	h.scan()
	if c := h.containers()["web"]["compose"]; !reflect.DeepEqual(c, map[string]any{"project": "app", "service": "web", "reachable": true, "writable": true}) {
		t.Fatalf("compose summary = %v", c)
	}
	diff := h.do("GET", "/api/containers/web/compose-diff", nil).obj(t)
	if diff["mode"] != "labels" || diff["editable"] != false || diff["file_id"] != nil || diff["filename"] != "compose.yml" ||
		diff["project"] != "compose.yml (project app)" || diff["proposed_content"] != "services:\n  web:\n    image: \"nginx:1.27\"\n" {
		t.Fatalf("diff = %v", diff)
	}
	h.do("POST", "/api/containers/web/compose-update", nil)
	h.core.Wait()
	if req := h.agent.gotCompose()[0]; req.Mode != "labels" || req.TargetImage != "nginx:1.27" {
		t.Fatalf("agent got %+v", req)
	}
	src := h.containers()["web"]["compose_source"].(map[string]any)
	if src["mode"] != "labels" || src["via"] != "labels" || src["status"] != "ok" {
		t.Fatalf("compose_source = %v", src)
	}

	// An upload is matched to the project automatically, but the container's
	// own (readable) file still wins and the stack is listed as a candidate.
	b, ct := uploadBody(t, "compose.yml", "services:\n  web:\n    image: nginx:1.25\n")
	cf := h.do("POST", "/api/compose", b, "Content-Type", ct).obj(t)["compose_file"].(map[string]any)
	id := cf["file_id"].(string)
	if cf["project"] != "app" || cf["host_id"] != "local" || cf["project_dir"] != "/srv/app" {
		t.Fatalf("inferred stack = %v", cf)
	}
	src = h.containers()["web"]["compose_source"].(map[string]any)
	if src["mode"] != "labels" || len(src["candidates"].([]any)) != 1 {
		t.Fatalf("compose_source with a stack = %v", src)
	}
	// A manual link beats the container's own file.
	h.do("POST", "/api/compose/associate", map[string]any{"container_name": "web", "file_id": id, "service_name": "web"})
	if src := h.containers()["web"]["compose_source"].(map[string]any); src["mode"] != "stored" || src["via"] != "manual" {
		t.Fatalf("compose_source when linked = %v", src)
	}
	h.do("POST", "/api/containers/web/compose-update", nil)
	h.core.Wait()
	if req := h.agent.gotCompose()[1]; req.Mode != "stored" || req.FileID != id || req.Project != "app" || req.ProjectDir != "/srv/app" {
		t.Fatalf("agent got %+v", req)
	}
}

func TestComposeStacks(t *testing.T) {
	h := newHub(t, nil, nil)
	// web runs in project "app", but the agent can't read its compose file.
	h.agent.mu.Lock()
	h.agent.cs[0].Compose = &protocol.ComposeLabels{Project: "app", Service: "web", ConfigFiles: []string{"/srv/app/compose.yml"},
		WorkingDir: "/srv/app"}
	h.agent.mu.Unlock()
	h.scan()
	if src := h.containers()["web"]["compose_source"].(map[string]any); src["status"] != "none" {
		t.Fatalf("before upload = %v", src)
	}

	b, ct := uploadBody(t, "docker-compose.yml", "services:\n  web:\n    image: nginx:1.25\n    env_file: app.env\n  cache:\n    image: redis:7\n")
	cf := h.do("POST", "/api/compose", b, "Content-Type", ct).obj(t)["compose_file"].(map[string]any)
	id := cf["file_id"].(string)
	if cf["project"] != "app" {
		t.Fatalf("project not inferred: %v", cf)
	}
	// web is matched automatically; cache (redis, no labels) is suggested.
	if src := h.containers()["web"]["compose_source"].(map[string]any); src["mode"] != "stored" || src["via"] != "auto" || src["file_id"] != id {
		t.Fatalf("auto match = %v", src)
	}
	as := h.do("GET", "/api/compose/associations", nil).json(t).([]any)
	if len(as) != 1 || as[0].(map[string]any)["via"] != "auto" {
		t.Fatalf("associations = %v", as)
	}
	links := h.do("GET", "/api/compose/"+id+"/links", nil).obj(t)
	svcs := links["services"].([]any)
	if len(svcs) != 2 || len(svcs[0].(map[string]any)["containers"].([]any)) != 1 {
		t.Fatalf("links services = %v", svcs)
	}
	suggested := map[string]any{}
	for _, sg := range links["suggestions"].([]any) {
		suggested[sg.(map[string]any)["container_name"].(string)] = sg.(map[string]any)["service"]
	}
	if suggested["cache"] != "cache" || suggested["web"] != nil {
		t.Fatalf("suggestions = %v", links["suggestions"])
	}
	if l := h.do("GET", "/api/compose", nil).json(t).([]any); l[0].(map[string]any)["matched"] != float64(1) {
		t.Fatalf("list = %v", l)
	}

	// Unlinking an automatic match excludes it; reset brings it back.
	h.do("DELETE", "/api/compose/associate/web", nil)
	if src := h.containers()["web"]["compose_source"].(map[string]any); src["status"] != "excluded" {
		t.Fatalf("after unlink = %v", src)
	}
	h.do("POST", "/api/compose/associate/web/reset", nil)
	if src := h.containers()["web"]["compose_source"].(map[string]any); src["via"] != "auto" {
		t.Fatalf("after reset = %v", src)
	}

	// Stack settings.
	wantDetail(t, h.do("PATCH", "/api/compose/"+id, map[string]any{"project": "Bad Name"}), 400,
		"A project name may only contain lowercase letters, digits, '_' and '-', and must start with a letter or digit.")
	wantDetail(t, h.do("PATCH", "/api/compose/"+id, map[string]any{"project_dir": "srv/app"}), 400,
		"The project folder must be an absolute path on the host, e.g. /opt/stacks/app.")
	wantDetail(t, h.do("PATCH", "/api/compose/"+id, map[string]any{"host_id": "nope"}), 400, "Host 'nope' not found.")
	if r := h.do("PATCH", "/api/compose/"+id, map[string]any{"label": "My app", "project_dir": ""}).obj(t); r["compose_file"].(map[string]any)["label"] != "My app" {
		t.Fatalf("patch = %v", r)
	}

	// Companion files: stored encrypted, sent to the agent without a project folder.
	wantDetail(t, h.do("PUT", "/api/compose/"+id+"/companions", map[string]any{"path": "../x.env", "content": "A=1"}), 400,
		"The path must stay inside the project folder.")
	if r := h.do("PUT", "/api/compose/"+id+"/companions", map[string]any{"path": "app.env", "content": "SECRET=1\n"}).obj(t); !reflect.DeepEqual(r["compose_file"].(map[string]any)["companions"], []any{"app.env"}) {
		t.Fatalf("put companion = %v", r)
	}
	var stored string
	_ = h.db.QueryRow("SELECT content FROM compose_stack_files").Scan(&stored)
	if strings.Contains(stored, "SECRET") {
		t.Fatal("companion stored in plain text")
	}
	h.do("POST", "/api/containers/web/compose-update", nil)
	h.core.Wait()
	req := h.agent.gotCompose()[0]
	if req.Mode != "stored" || req.Project != "app" || req.ProjectDir != "" || len(req.Files) != 1 || req.Files[0].Content != "SECRET=1\n" {
		t.Fatalf("agent got %+v", req)
	}
	if chk := h.do("GET", "/api/compose/"+id+"/check", nil).obj(t); chk["ok"] != true {
		t.Fatalf("check = %v", chk)
	}
	if r := h.do("DELETE", "/api/compose/"+id+"/companions/app.env", nil).obj(t); r["message"] != "Removed app.env." {
		t.Fatalf("delete companion = %v", r)
	}

	// Editing out a linked service flags the link instead of dropping it.
	h.do("POST", "/api/compose/associate", map[string]any{"container_name": "cache", "file_id": id, "service_name": "cache"})
	r := h.do("PUT", "/api/compose/"+id, map[string]any{"content": "services:\n  web:\n    image: nginx:1.25\n"}).obj(t)
	if bl := r["broken_links"].([]any); len(bl) != 1 || bl[0].(map[string]any)["container_name"] != "cache" {
		t.Fatalf("broken_links = %v", r["broken_links"])
	}
	if src := h.containers()["cache"]["compose_source"].(map[string]any); src["status"] != "service_missing" {
		t.Fatalf("broken link source = %v", src)
	}
}

func TestAutoUpdate(t *testing.T) {
	h := newHub(t, nil, nil)
	if m := h.containers()["web"]["auto_update"]; m != "off" {
		t.Fatalf("default auto_update = %v", m)
	}
	put := func(name, mode string) resp {
		return h.do("PUT", "/api/containers/"+name+"/auto-update", map[string]any{"mode": mode})
	}
	wantDetail(t, put("web", "weekly"), 400, "mode must be 'off', 'pull' or 'compose'.")
	wantDetail(t, put("pinned", "pull"), 400, "'pinned' is pinned to a digest - there is no newer image to update it to.")
	wantDetail(t, put("cache", "compose"), 400,
		"No compose project found for 'cache' - associate a compose file first, or use mode 'pull'.")
	wantDetail(t, put("nope", "pull"), 404, "Container 'nope' not found.")
	if r := h.do("PUT", "/api/containers/web/auto-update", map[string]any{}); r.status == 200 {
		t.Fatalf("missing mode accepted: %s", r.body)
	}

	h.agent.mu.Lock()
	h.agent.cs[1].Compose = &protocol.ComposeLabels{Project: "app", Service: "cache", ConfigFiles: []string{"/srv/app/compose.yml"},
		WorkingDir: "/srv/app", Reachable: true, Writable: true}
	h.agent.mu.Unlock()
	h.core.SetInventory("local", func() []protocol.Container {
		h.agent.mu.Lock()
		defer h.agent.mu.Unlock()
		return append([]protocol.Container(nil), h.agent.cs...)
	}())
	if r := put("web", "pull"); r.status != 200 || r.obj(t)["auto_update"] != "pull" {
		t.Fatalf("set pull: %d %s", r.status, r.body)
	}
	if r := put("cache", "compose"); r.status != 200 || r.obj(t)["auto_update"] != "compose" {
		t.Fatalf("set compose: %d %s", r.status, r.body)
	}

	// A scan finds both outdated and updates them, each its own way.
	h.scan()
	if u := h.agent.gotUpdates(); len(u) != 1 || u[0].Name != "web" || u[0].Tag != "1.27" {
		t.Fatalf("pull updates = %+v", u)
	}
	if cr := h.agent.gotCompose(); len(cr) != 1 || cr[0].Service != "cache" || cr[0].Mode != "labels" {
		t.Fatalf("compose updates = %+v", cr)
	}
	cs := h.containers()
	if cs["web"]["update_status"] != "up_to_date" || cs["web"]["auto_update"] != "pull" {
		t.Fatalf("web after auto-update = %v", cs["web"])
	}
	// The fake compose update changes nothing, so cache stays outdated; the
	// rescan after the updates must not retry it in a loop - only the next
	// scan does.
	if cs["cache"]["update_status"] != "update_available" {
		t.Fatalf("cache = %v", cs["cache"])
	}
	h.scan()
	if cr := h.agent.gotCompose(); len(cr) != 2 {
		t.Fatalf("compose updates after second scan = %d", len(cr))
	}

	// Saved across restarts; off stops it.
	if err := h.core.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m := h.containers()["cache"]["auto_update"]; m != "compose" {
		t.Fatalf("after restore = %v", m)
	}
	if r := put("cache", "off"); r.status != 200 || r.obj(t)["auto_update"] != "off" {
		t.Fatalf("set off: %d %s", r.status, r.body)
	}
	h.scan()
	if cr := h.agent.gotCompose(); len(cr) != 2 {
		t.Fatalf("compose updates after turning off = %d", len(cr))
	}
}

func TestSettingsAndRegistries(t *testing.T) {
	h := newHub(t, nil, nil)
	r := h.do("PUT", "/api/settings", map[string]any{"values": map[string]any{"SCAN_INTERVAL_HOURS": 0}})
	if r.status != 422 || r.obj(t)["detail"].(map[string]any)["errors"].(map[string]any)["SCAN_INTERVAL_HOURS"] == nil {
		t.Fatalf("invalid settings: %d %s", r.status, r.body)
	}
	ok := h.do("PUT", "/api/settings", map[string]any{"values": map[string]any{"SCAN_INTERVAL_HOURS": 12, "HIDDEN_REPOSITORY": "redis"}}).obj(t)
	if !reflect.DeepEqual(ok["changed"], []any{"HIDDEN_REPOSITORY", "SCAN_INTERVAL_HOURS"}) || ok["settings"] == nil {
		t.Fatalf("settings = %v", ok)
	}
	if _, shown := h.containers()["cache"]; shown {
		t.Fatal("hidden repository still listed")
	}

	reg := h.do("PUT", "/api/registries/"+"GHCR.io", map[string]any{"username": "me", "password": "tok"}).obj(t)
	if reg["host"] != "ghcr.io" || len(reg["registries"].([]any)) != 1 {
		t.Fatalf("put registry = %v", reg)
	}
	e := h.do("PUT", "/api/registries/registry%3A5000", map[string]any{"username": "me"})
	if e.status != 422 || e.obj(t)["detail"].(map[string]any)["errors"].(map[string]any)["password"] != "A password or access token is required." {
		t.Fatalf("missing password: %d %s", e.status, e.body)
	}
	wantDetail(t, h.do("DELETE", "/api/registries/quay.io", nil), 404, "No credentials saved for quay.io")
	if r := h.do("DELETE", "/api/registries/ghcr.io", nil).obj(t); len(r["registries"].([]any)) != 0 {
		t.Fatalf("delete registry = %v", r)
	}
	te := h.do("POST", "/api/registries/test", map[string]any{"host": "ghcr.io", "username": "me"})
	if te.status != 422 {
		t.Fatalf("test without password: %d %s", te.status, te.body)
	}
	if r := h.do("POST", "/api/email/test", nil).obj(t); r["success"] != false || r["message"] != "Email is not configured - set SMTP_HOST and EMAIL_TO." {
		t.Fatalf("email test = %v", r)
	}
}

func TestErrorsCORSAndSPA(t *testing.T) {
	spa := fstest.MapFS{
		"index.html":           {Data: []byte("<html>app</html>")},
		"assets/index-abc.js":  {Data: []byte("console.log(1)")},
		"assets/favicon.svg":   {Data: []byte("<svg/>")},
		"assets/sub/other.css": {Data: []byte("x")},
	}
	h := newHub(t, nil, spa)
	wantDetail(t, h.do("GET", "/api/does-not-exist", nil), 404, "Not Found")
	wantDetail(t, h.do("PATCH", "/api/scan", nil), 405, "Method Not Allowed")
	bad := h.do("PUT", "/api/settings", []byte("{"), "Content-Type", "application/json")
	if bad.status != 422 {
		t.Fatalf("bad json: %d", bad.status)
	}
	if r := h.do("GET", "/some/client/route", nil); r.status != 200 || string(r.body) != "<html>app</html>" {
		t.Fatalf("spa fallback: %d %s", r.status, r.body)
	}
	if r := h.do("GET", "/assets/index-abc.js", nil); string(r.body) != "console.log(1)" || !strings.Contains(r.header.Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %s %v", r.body, r.header)
	}
	if r := h.do("GET", "/assets/missing.js", nil); r.status != 404 {
		t.Fatalf("missing asset: %d", r.status)
	}
	if r := h.do("GET", "/docs", nil); r.status != 404 {
		t.Fatalf("docs: %d", r.status)
	}

	pre := h.do("OPTIONS", "/api/containers", nil, "Origin", "http://localhost:5173", "Access-Control-Request-Method", "GET",
		"Access-Control-Request-Headers", "x-api-key")
	if pre.status != 200 || pre.header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" ||
		pre.header.Get("Access-Control-Allow-Headers") != "x-api-key" {
		t.Fatalf("preflight: %d %v", pre.status, pre.header)
	}
	if r := h.do("OPTIONS", "/api/containers", nil, "Origin", "https://evil.example", "Access-Control-Request-Method", "GET"); r.status != 400 {
		t.Fatalf("bad origin preflight: %d", r.status)
	}
	if r := h.do("GET", "/api/health", nil, "Origin", "https://evil.example"); r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS header for a foreign origin")
	}
}

func TestNoSPABuilt(t *testing.T) {
	h := newHub(t, nil, nil)
	if r := h.do("GET", "/", nil).obj(t); r["message"] != "DockRadar API is running." {
		t.Fatalf("root = %v", r)
	}
}
