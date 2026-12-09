package api

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ankityadavpurson/dockradar/internal/agent"
	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// remote runs an agent.Client against the hub until the test ends.
type remote struct {
	key    ed25519.PrivateKey
	cancel context.CancelFunc
	done   chan error
}

func (h *hub) enroll(name string) (hostID, token, hubKey string) {
	h.t.Helper()
	r := h.do("POST", "/api/hosts", map[string]any{"name": name})
	if r.status != 200 {
		h.t.Fatalf("add host: %d %s", r.status, r.body)
	}
	o := r.obj(h.t)
	return o["host"].(map[string]any)["id"].(string), o["token"].(string), o["hub_key"].(string)
}

func newKey(b byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte(strings.Repeat(string(rune(b)), ed25519.SeedSize)))
}

func (h *hub) startAgent(token, hubKey string, key ed25519.PrivateKey, fa agent.Backend) *remote {
	h.t.Helper()
	pub, err := protocol.DecodeKey(hubKey)
	if err != nil {
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &remote{key: key, cancel: cancel, done: make(chan error, 1)}
	c := &agent.Client{HubURL: h.srv.URL, Token: token, HubKey: pub, Key: key, Backend: fa,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), MinBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond}
	go func() { r.done <- c.Run(ctx) }()
	h.t.Cleanup(func() { cancel(); <-r.done })
	return r
}

// connectOnce runs a single connection attempt and returns its error.
func (h *hub) connectOnce(token string, hubKey ed25519.PublicKey, key ed25519.PrivateKey) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := &agent.Client{HubURL: h.srv.URL, Token: token, HubKey: hubKey, Key: key, Backend: &fakeAgent{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return c.Connect(ctx)
}

func (h *hub) host(id string) map[string]any {
	for _, x := range h.do("GET", "/api/hosts", nil).obj(h.t)["hosts"].([]any) {
		if m := x.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

func TestRemoteAgentEndToEnd(t *testing.T) {
	h := newHub(t, nil, nil)
	h.scan()
	id, token, hubKey := h.enroll("edge-1")
	if hubKey != protocol.EncodeKey(testHubKey.Public().(ed25519.PublicKey)) {
		t.Fatal("hub_key isn't the hub's public key")
	}
	if hs := h.host(id); hs["online"] != false || hs["key_pinned"] != false {
		t.Fatalf("new host: %v", hs)
	}

	fa := &fakeAgent{cs: []protocol.Container{ctr("ddd", "edge-web", "nginx:1.25", "sha256:n125")}}
	gate := make(chan struct{})
	h.startAgent(token, hubKey, newKey(1), &gatedAgent{fakeAgent: fa, name: "edge-cache", gate: gate})
	eventually(t, "the host to come online", func() bool { return h.host(id)["online"] == true })
	if hs := h.host(id); hs["key_pinned"] != true || hs["agent_version"] != "test" || hs["docker_version"] != "27.3.1" {
		t.Fatalf("online host: %v", hs)
	}

	// Its containers are listed (pushed on connect) and checked by the
	// scan that runs when it connects.
	eventually(t, "remote container checked", func() bool {
		c, ok := h.containers()["edge-web"]
		return ok && c["update_status"] == "update_available"
	})
	c := h.containers()["edge-web"]
	if c["host_id"] != id || c["host_name"] != "edge-1" || c["host_online"] != true || c["latest_tag"] != "1.27" {
		t.Fatalf("remote container: %v", c)
	}
	if lc := h.containers()["web"]; lc["host_id"] != "local" {
		t.Fatalf("local container lost: %v", lc)
	}

	// A pushed change shows up without a scan.
	fa.mu.Lock()
	fa.cs = append(fa.cs, ctr("eee", "edge-cache", "redis:latest", "sha256:r-old"))
	fa.mu.Unlock()
	inv, _ := fa.Inventory(context.Background())
	h.hosts.PushInventory(id, inv) // what a session does with an "inventory" event

	// Updates run on the agent, with progress lines relayed.
	r := h.do("POST", "/api/containers/edge-web/update?host="+id, nil)
	if r.status != 200 || r.obj(t)["success"] != true {
		t.Fatalf("remote update: %d %s", r.status, r.body)
	}
	if u := fa.gotUpdates(); len(u) != 1 || u[0].Name != "edge-web" || u[0].Tag != "1.27" {
		t.Fatalf("agent got %v", u)
	}
	// Bulk updates relay the agent's progress lines, prefixed with the host.
	cacheID := ctr("eee", "", "", "").ID
	if r := h.do("POST", "/api/update/selected", map[string]any{"ids": []string{cacheID}}); r.status != 200 {
		t.Fatalf("update selected: %d %s", r.status, r.body)
	}
	eventually(t, "bulk update progress", func() bool {
		prog := fmt.Sprint(h.do("GET", "/api/scan/status", nil).obj(t)["progress"])
		return strings.Contains(prog, "[edge-1/edge-cache] Starting update 1/1") &&
			strings.Contains(prog, "[edge-1/edge-cache] Waiting")
	})
	close(gate)
	eventually(t, "bulk update and rescan to finish", func() bool {
		st := h.do("GET", "/api/scan/status", nil).obj(t)
		return st["updating"] == false && st["scanning"] == false
	})

	// The agent reconnects when the connection drops.
	h.hosts.Close()
	eventually(t, "reconnect", func() bool { return h.host(id)["online"] == true })
	eventually(t, "the reconnect scan to finish", func() bool {
		return h.do("GET", "/api/scan/status", nil).obj(t)["scanning"] == false
	})

	// Hub-side read-only refuses changes.
	if r := h.do("PATCH", "/api/hosts/"+id, map[string]any{"readonly": true}); r.status != 200 {
		t.Fatalf("patch: %d %s", r.status, r.body)
	}
	if r := h.do("POST", "/api/containers/edge-cache/update?host="+id, nil); r.status != 403 {
		t.Fatalf("read-only update: %d %s", r.status, r.body)
	}
	h.do("PATCH", "/api/hosts/"+id, map[string]any{"readonly": false})

	// Another machine with the same token is refused: its key isn't pinned.
	pub, _ := protocol.DecodeKey(hubKey)
	var rej *agent.ErrRejected
	if err := h.connectOnce(token, pub, newKey(2)); !errors.As(err, &rej) || !strings.Contains(rej.Reason, "doesn't match") {
		t.Fatalf("unpinned key: %v", err)
	}

	// Rotating the token drops the agent; the old token stops working.
	r = h.do("POST", "/api/hosts/"+id+"/rotate-token", nil)
	if r.status != 200 {
		t.Fatalf("rotate: %d %s", r.status, r.body)
	}
	newToken := r.obj(t)["token"].(string)
	eventually(t, "the host to go offline", func() bool { return h.host(id)["online"] == false })
	if r := h.do("POST", "/api/containers/edge-web/update?host="+id, nil); r.status != 503 {
		t.Fatalf("offline update: %d %s", r.status, r.body)
	}
	if c := h.containers()["edge-web"]; c["host_online"] != false {
		t.Fatalf("offline container: %v", c)
	}
	if err := h.connectOnce(token, pub, newKey(1)); !errors.As(err, &rej) || !strings.Contains(rej.Reason, "TOKEN") {
		t.Fatalf("old token: %v", err)
	}
	// After rotation any key may enroll with the new token.
	h.startAgent(newToken, hubKey, newKey(3), fa)
	eventually(t, "re-enrolment", func() bool { return h.host(id)["online"] == true })

	// Removing the host disconnects it and drops its containers.
	if r := h.do("DELETE", "/api/hosts/"+id, nil); r.status != 200 {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	if _, ok := h.containers()["edge-web"]; ok {
		t.Fatal("removed host's containers still listed")
	}
	if h.host(id) != nil {
		t.Fatal("host still listed")
	}
}

func TestAgentRefusesWrongHubKey(t *testing.T) {
	h := newHub(t, nil, nil)
	_, token, _ := h.enroll("edge")
	other := newKey(9).Public().(ed25519.PublicKey)
	var rej *agent.ErrRejected
	if err := h.connectOnce(token, other, newKey(1)); !errors.As(err, &rej) || !strings.Contains(rej.Reason, "HUB_KEY") {
		t.Fatalf("wrong hub key: %v", err)
	}
	if err := h.connectOnce("drt_nope", testHubKey.Public().(ed25519.PublicKey), newKey(1)); !errors.As(err, &rej) {
		t.Fatalf("bad token: %v", err)
	}
}

func TestReadOnlyAgent(t *testing.T) {
	h := newHub(t, nil, nil)
	id, token, hubKey := h.enroll("ro")
	fa := &fakeAgent{cs: []protocol.Container{ctr("fff", "ro-web", "nginx:1.25", "sha256:n125")}}
	ro := &readOnlyAgent{fakeAgent: fa}
	pub, _ := protocol.DecodeKey(hubKey)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&agent.Client{HubURL: h.srv.URL, Token: token, HubKey: pub, Key: newKey(4), Backend: ro,
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	eventually(t, "online", func() bool { return h.host(id)["online"] == true })
	if h.host(id)["agent_readonly"] != true {
		t.Fatal("agent_readonly not reported")
	}
	eventually(t, "listed", func() bool { _, ok := h.containers()["ro-web"]; return ok })
	if r := h.do("POST", "/api/containers/ro-web/update", nil); r.status != 403 {
		t.Fatalf("update on read-only agent: %d %s", r.status, r.body)
	}
	// Bypassing the hub's check, the agent itself still refuses.
	a, _ := h.hosts.Agent(id)
	if _, err := a.Update(context.Background(), protocol.UpdateRequest{Name: "ro-web"}, nil); !errors.Is(err, agent.ErrReadOnly) {
		t.Fatalf("agent-side refusal: %v", err)
	}
}

type readOnlyAgent struct{ *fakeAgent }

func (r *readOnlyAgent) Info(ctx context.Context) protocol.AgentInfo {
	i := r.fakeAgent.Info(ctx)
	i.ReadOnly = true
	return i
}

func (r *readOnlyAgent) Update(context.Context, protocol.UpdateRequest, func(string)) (protocol.UpdateResult, error) {
	return protocol.UpdateResult{}, agent.ErrReadOnly
}

func TestHostsCRUDValidation(t *testing.T) {
	h := newHub(t, map[string]string{"APP_URL": "http://dockradar.lan:8080/"}, nil)
	r := h.do("POST", "/api/hosts", map[string]any{"name": "  "})
	if r.status != 422 {
		t.Fatalf("blank name: %d %s", r.status, r.body)
	}
	if r := h.do("POST", "/api/hosts", map[string]any{}); r.status != 422 {
		t.Fatalf("missing name: %d", r.status)
	}
	r = h.do("POST", "/api/hosts", map[string]any{"name": "nas"})
	o := r.obj(t)
	inst := o["install"].(map[string]any)
	if o["hub_url"] != "http://dockradar.lan:8080" || !strings.Contains(inst["docker_run"].(string), "HUB_URL='http://dockradar.lan:8080'") ||
		!strings.Contains(inst["compose_yaml"].(string), o["token"].(string)) || len(o["warnings"].([]any)) != 1 {
		t.Fatalf("enrolment: %v", o)
	}
	if r := h.do("POST", "/api/hosts", map[string]any{"name": "NAS"}); r.status != 422 {
		t.Fatalf("duplicate name: %d", r.status)
	}
	if r := h.do("DELETE", "/api/hosts/local", nil); r.status != 400 {
		t.Fatalf("delete local: %d", r.status)
	}
	if r := h.do("POST", "/api/hosts/nope/rotate-token", nil); r.status != 404 {
		t.Fatalf("rotate unknown: %d", r.status)
	}
	id := o["host"].(map[string]any)["id"].(string)
	if r := h.do("PATCH", "/api/hosts/"+id, map[string]any{"name": "storage"}); r.status != 200 || h.host(id)["name"] != "storage" {
		t.Fatalf("rename: %d %s", r.status, r.body)
	}
	// Without APP_URL the address the request came in on is used.
	h2 := newHub(t, nil, nil)
	if o := h2.do("POST", "/api/hosts", map[string]any{"name": "x"}).obj(t); o["hub_url"] != h2.srv.URL {
		t.Fatalf("hub_url without APP_URL = %v, want %s", o["hub_url"], h2.srv.URL)
	}
	// The token is never listed.
	if strings.Contains(string(h.do("GET", "/api/hosts", nil).body), o["token"].(string)) {
		t.Fatal("token leaked in host list")
	}
}

func TestDisconnectFailsPendingRequests(t *testing.T) {
	h := newHub(t, nil, nil)
	id, token, hubKey := h.enroll("slow")
	fa := &fakeAgent{}
	h.startAgent(token, hubKey, newKey(5), fa)
	eventually(t, "online", func() bool { return h.host(id)["online"] == true })
	a, err := h.hosts.Agent(id)
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	fa.mu.Lock()
	fa.block = block
	fa.mu.Unlock()
	defer close(block)
	errc := make(chan error, 1)
	go func() { _, err := a.Inventory(context.Background()); errc <- err }()
	time.Sleep(100 * time.Millisecond)
	if _, _, err := h.hosts.RotateToken(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, agents.ErrDisconnected) {
			t.Fatalf("pending request: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending request not released on disconnect")
	}
	// A request with a deadline gives up on its own.
	h2 := newHub(t, nil, nil)
	id2, token2, key2 := h2.enroll("slow2")
	fa2 := &fakeAgent{block: make(chan struct{})}
	defer close(fa2.block)
	h2.startAgent(token2, key2, newKey(6), fa2)
	eventually(t, "online", func() bool { return h2.host(id2)["online"] == true })
	a2, _ := h2.hosts.Agent(id2)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := a2.Inventory(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
}

// An agent that completes the handshake and then stops answering pings is
// marked offline.
func TestSilentAgentGoesOffline(t *testing.T) {
	h := newHub(t, nil, nil)
	id, token, _ := h.enroll("silent")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	u, _ := agent.WSURL(h.srv.URL)
	ws, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var env protocol.Envelope
	var ch protocol.Challenge
	_ = json.Unmarshal(data, &env)
	_ = json.Unmarshal(env.Payload, &ch)
	key := newKey(8)
	hello := protocol.Hello{Info: protocol.AgentInfo{ProtocolVersion: protocol.Version}, AgentKey: protocol.EncodeKey(key.Public().(ed25519.PublicKey)),
		AgentNonce: "bm9uY2U=", Signature: protocol.Sign(key, protocol.AgentProof(ch.HubNonce, "bm9uY2U="))}
	p, _ := json.Marshal(hello)
	out, _ := json.Marshal(protocol.Envelope{Type: protocol.TypeHello, Payload: p})
	if err := ws.Write(ctx, websocket.MessageText, out); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.Read(ctx); err != nil { // welcome
		t.Fatal(err)
	}
	eventually(t, "online", func() bool { return h.host(id)["online"] == true })
	// No more reads: pings go unanswered.
	eventually(t, "offline after missed pings", func() bool { return h.host(id)["online"] == false })
}

func TestOldProtocolRejected(t *testing.T) {
	h := newHub(t, nil, nil)
	_, token, _ := h.enroll("old")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u, _ := agent.WSURL(h.srv.URL)
	ws, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	_, data, _ := ws.Read(ctx)
	var env protocol.Envelope
	var ch protocol.Challenge
	_ = json.Unmarshal(data, &env)
	_ = json.Unmarshal(env.Payload, &ch)
	key := newKey(8)
	hello := protocol.Hello{Info: protocol.AgentInfo{ProtocolVersion: protocol.Version + 5}, AgentKey: protocol.EncodeKey(key.Public().(ed25519.PublicKey)),
		AgentNonce: "bg==", Signature: protocol.Sign(key, protocol.AgentProof(ch.HubNonce, "bg=="))}
	p, _ := json.Marshal(hello)
	out, _ := json.Marshal(protocol.Envelope{Type: protocol.TypeHello, Payload: p})
	_ = ws.Write(ctx, websocket.MessageText, out)
	_, data, err = ws.Read(ctx)
	if err != nil || !strings.Contains(string(data), "isn't supported") {
		t.Fatalf("expected a version reject, got %s %v", data, err)
	}
}

// gatedAgent holds one container's update until the test opens the gate,
// so the progress log can be read before the rescan replaces it.
type gatedAgent struct {
	*fakeAgent
	name string
	gate chan struct{}
}

func (g *gatedAgent) Update(ctx context.Context, req protocol.UpdateRequest, progress func(string)) (protocol.UpdateResult, error) {
	if req.Name == g.name {
		progress("Waiting")
		<-g.gate
	}
	return g.fakeAgent.Update(ctx, req, progress)
}
