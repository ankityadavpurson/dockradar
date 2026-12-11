package api

import (
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// createHook adds a webhook (with the API key) and returns its id and token.
func (h *hub) createHook(name, image string) (string, string) {
	h.t.Helper()
	r := h.do("POST", "/api/webhooks", map[string]any{"name": name, "image": image})
	if r.status != 200 {
		h.t.Fatalf("create webhook: %d %s", r.status, r.body)
	}
	o := r.obj(h.t)
	return o["webhook"].(map[string]any)["id"].(string), o["token"].(string)
}

// fire triggers a webhook as a CI job would: the token as a Bearer header,
// no API key. query is appended to the trigger path ("?wait=true").
func (h *hub) fire(token, query string, body any) resp {
	h.t.Helper()
	return h.trigger("/api/hooks/update"+query, body, "Authorization", "Bearer "+token)
}

// trigger calls a trigger path with no API key.
func (h *hub) trigger(path string, body any, hdr ...string) resp {
	h.t.Helper()
	key := h.key
	h.key = ""
	defer func() { h.key = key }()
	return h.do("POST", path, body, hdr...)
}

func (h *hub) hook(id string) map[string]any {
	for _, w := range h.do("GET", "/api/webhooks", nil).obj(h.t)["webhooks"].([]any) {
		if m := w.(map[string]any); m["id"] == id {
			return m
		}
	}
	h.t.Fatalf("webhook %s not listed", id)
	return nil
}

func TestWebhookCRUD(t *testing.T) {
	h := newHub(t, map[string]string{"API_KEY": "k"}, nil)
	h.key = ""
	wantDetail(t, h.do("GET", "/api/webhooks", nil), 401, "Invalid or missing API key (X-Api-Key header).")
	wantDetail(t, h.do("POST", "/api/webhooks", map[string]any{"name": "x", "image": "nginx"}), 401,
		"Invalid or missing API key (X-Api-Key header).")
	h.key = "k"

	r := h.do("POST", "/api/webhooks", map[string]any{"name": "Web", "image": "docker.io/library/nginx:1.25"})
	if r.status != 200 {
		t.Fatalf("create: %d %s", r.status, r.body)
	}
	o := r.obj(t)
	token := o["token"].(string)
	w := o["webhook"].(map[string]any)
	if w["name"] != "Web" || w["image"] != "nginx" || w["tag"] != "1.25" || w["last_triggered_at"] != nil ||
		!strings.HasPrefix(token, "drw_") {
		t.Fatalf("created = %v", o)
	}
	if !strings.HasSuffix(o["trigger_url"].(string), "/api/hooks/update") || o["token_url"] != nil {
		t.Fatalf("urls = %v", o)
	}
	ex := o["examples"].(map[string]any)
	if !strings.Contains(ex["curl"].(string), "Bearer "+token) ||
		!strings.Contains(ex["github_actions"].(string), "secrets.DOCKRADAR_WEBHOOK_TOKEN") {
		t.Fatalf("examples = %v", ex)
	}
	if strings.Contains(string(h.do("GET", "/api/webhooks", nil).body), token) {
		t.Fatal("token listed")
	}

	if r := h.do("POST", "/api/webhooks", map[string]any{"name": "web", "image": "nginx@sha256:abc"}); r.status != 422 ||
		!strings.Contains(string(r.body), "Another webhook already has this name.") || !strings.Contains(string(r.body), "digest") {
		t.Fatalf("invalid create: %d %s", r.status, r.body)
	}

	id := w["id"].(string)
	rot := h.do("POST", "/api/webhooks/"+id+"/rotate-token", nil).obj(t)
	token2 := rot["token"].(string)
	if token2 == token {
		t.Fatal("rotate kept the token")
	}
	wantDetail(t, h.fire(token, "", nil), 401, "Invalid or missing webhook token.")

	wantDetail(t, h.do("DELETE", "/api/webhooks/nope", nil), 404, "Webhook not found.")
	if r := h.do("DELETE", "/api/webhooks/"+id, nil); r.status != 200 {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	wantDetail(t, h.fire(token2, "", nil), 401, "Invalid or missing webhook token.")
}

func TestWebhookTrigger(t *testing.T) {
	h := newHub(t, map[string]string{"API_KEY": "k"}, nil)
	h.scan() // web: nginx:1.25, and the registry has 1.27
	id, token := h.createHook("nginx", "nginx")

	wantDetail(t, h.trigger("/api/hooks/update", nil), 401, "Invalid or missing webhook token.")
	wantDetail(t, h.trigger("/api/hooks/update", nil, "Authorization", "Bearer drw_wrong"), 401, "Invalid or missing webhook token.")
	wantDetail(t, h.trigger("/api/hooks/update", nil, "X-Api-Key", "k"), 401, "Invalid or missing webhook token.")
	// The token is only taken from the header: never from the URL, where
	// proxies and access logs would record it.
	wantDetail(t, h.trigger("/api/hooks/update/"+token, nil), 401, "Invalid or missing API key (X-Api-Key header).")
	wantDetail(t, h.trigger("/api/hooks/update?token="+token, nil), 401, "Invalid or missing webhook token.")
	wantDetail(t, h.trigger("/api/hooks/update", nil, "Authorization", token), 401, "Invalid or missing webhook token.")
	if m := h.hook(id); m["last_triggered_at"] != nil {
		t.Fatalf("refused calls recorded as triggers: %v", m)
	}
	if r := h.do("GET", "/api/hooks/update", nil); r.status != 405 {
		t.Fatalf("GET trigger: %d", r.status)
	}

	// Waits, re-pulls the tag the container runs (not 1.27), skips the
	// container pinned to a digest.
	before := len(h.agent.gotUpdates())
	r := h.trigger("/api/hooks/update?wait=true", nil, "Authorization", "Bearer "+token)
	if r.status != 200 {
		t.Fatalf("trigger: %d %s", r.status, r.body)
	}
	o := r.obj(t)
	res := o["results"].([]any)
	if o["success"] != true || o["image"] != "nginx" || len(res) != 1 || res[0].(map[string]any)["container"] != "web" ||
		res[0].(map[string]any)["mode"] != "pull" {
		t.Fatalf("result = %v", o)
	}
	if sk := o["skipped"].([]any); len(sk) != 1 || sk[0].(map[string]any)["container"] != "pinned" {
		t.Fatalf("skipped = %v", o["skipped"])
	}
	u := h.agent.gotUpdates()
	if len(u) != before+1 || u[len(u)-1].Name != "web" || u[len(u)-1].Tag != "1.25" {
		t.Fatalf("agent updates = %+v", u)
	}
	h.core.Wait()
	if m := h.hook(id); m["last_result"] != "ok" || m["last_triggered_at"] == nil {
		t.Fatalf("webhook after trigger = %v", m)
	}

	// In the background by default.
	r = h.fire(token, "", map[string]any{"tag": "1.25"})
	if r.status != 202 || r.obj(t)["poll"] != "/api/scan/status" {
		t.Fatalf("background trigger: %d %s", r.status, r.body)
	}
	h.core.Wait()
	if m := h.hook(id); m["last_result"] != "started" {
		t.Fatalf("last_result = %v", m["last_result"])
	}

	// A tag no container runs.
	wantDetail(t, h.fire(token, "", map[string]any{"tag": "dev"}),
		404, "No container runs nginx:dev.")
	if m := h.hook(id); m["last_result"] != "no containers" {
		t.Fatalf("last_result = %v", m["last_result"])
	}
	_, redis := h.createHook("redis 7", "redis:7")
	wantDetail(t, h.fire(redis, "", nil), 404, "No container runs redis:7.")
	wantDetail(t, h.fire(redis, "?tag=latest", nil), 422, "This webhook only updates tag '7', not 'latest'.")
	_, other := h.createHook("other", "ghcr.io/me/nginx")
	wantDetail(t, h.fire(other, "", nil), 404, "No container runs ghcr.io/me/nginx.")
}

func TestWebhookCompose(t *testing.T) {
	h := newHub(t, nil, nil)
	h.agent.mu.Lock()
	h.agent.cs[0].Compose = &protocol.ComposeLabels{Project: "app", Service: "web", ConfigFiles: []string{"/srv/app/compose.yml"},
		WorkingDir: "/srv/app", Reachable: true, Writable: true}
	h.agent.mu.Unlock()
	h.scan()
	_, token := h.createHook("web", "nginx:1.25")
	r := h.fire(token, "?wait=1", nil)
	if r.status != 200 || r.obj(t)["results"].([]any)[0].(map[string]any)["mode"] != "compose" {
		t.Fatalf("trigger: %d %s", r.status, r.body)
	}
	h.core.Wait()
	cr := h.agent.gotCompose()
	if len(cr) != 1 || cr[0].Service != "web" || cr[0].Mode != "labels" || cr[0].TargetImage != "" {
		t.Fatalf("compose requests = %+v", cr)
	}
	if len(h.agent.gotUpdates()) != 0 {
		t.Fatal("compose container was pulled and recreated")
	}
}

func TestWebhookBusyAndReadOnly(t *testing.T) {
	h := newHub(t, nil, nil)
	h.containers()
	id, token := h.createHook("cache", "redis")

	block := make(chan struct{})
	h.agent.mu.Lock()
	h.agent.block = block
	h.agent.mu.Unlock()
	if r := h.do("POST", "/api/scan", nil); r.status != 200 {
		t.Fatalf("scan: %d", r.status)
	}
	wantDetail(t, h.fire(token, "", nil), 409, "A scan or update is already running.")
	if m := h.hook(id); m["last_result"] != "busy" {
		t.Fatalf("last_result = %v", m["last_result"])
	}
	h.agent.mu.Lock()
	h.agent.block = nil
	h.agent.mu.Unlock()
	close(block)
	h.core.Wait()

	if r := h.do("PATCH", "/api/hosts/local", map[string]any{"readonly": true}); r.status != 200 {
		t.Fatalf("read-only: %d %s", r.status, r.body)
	}
	r := h.fire(token, "", nil)
	if r.status != 422 || !strings.Contains(string(r.body), "is read-only") {
		t.Fatalf("read-only trigger: %d %s", r.status, r.body)
	}
	if len(h.agent.gotUpdates()) != 0 {
		t.Fatal("updated a container on a read-only host")
	}
}
