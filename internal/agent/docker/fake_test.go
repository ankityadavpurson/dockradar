package docker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocker is a tiny in-memory Docker Engine API for tests.
type fakeDocker struct {
	t  *testing.T
	mu sync.Mutex

	containers map[string]*fakeContainer // by ID
	images     map[string]map[string]any // inspect JSON by ID and by ref
	created    []map[string]any          // create bodies
	connected  []string                  // "network:container"
	pullErr    string
	pulled     []string
	pullAuth   []string
	newState   string // state newly created containers reach on start
	logs       string
	n          int
}

type fakeContainer struct {
	id, name, state string
	isNew           bool
	inspect         map[string]any
}

func newFakeDocker(t *testing.T) (*fakeDocker, *Engine) {
	f := &fakeDocker{t: t, containers: map[string]*fakeContainer{}, images: map[string]map[string]any{}, newState: "running"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e, err := NewEngine(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	VerifyWait, VerifySettle, VerifyPoll = 500*time.Millisecond, 50*time.Millisecond, 10*time.Millisecond
	return f, e
}

func (f *fakeDocker) addImage(id string, refs []string, digests []string, cfg map[string]any) {
	img := map[string]any{"Id": id, "RepoTags": refs, "RepoDigests": digests, "Config": cfg}
	f.images[id] = img
	for _, r := range refs {
		f.images[r] = img
	}
}

func (f *fakeDocker) addContainer(id, name, state string, inspect map[string]any) {
	inspect["Id"], inspect["Name"] = id, "/"+name
	f.containers[id] = &fakeContainer{id: id, name: name, state: state, inspect: inspect}
}

func (f *fakeDocker) find(ref string) *fakeContainer {
	if c, ok := f.containers[ref]; ok {
		return c
	}
	for _, c := range f.containers {
		if c.name == ref {
			return c
		}
	}
	return nil
}

func (f *fakeDocker) byName(name string) *fakeContainer { return f.find(name) }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter, what string) {
	w.WriteHeader(404)
	writeJSON(w, map[string]string{"message": "No such " + what})
}

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	parts := strings.Split(strings.Trim(p, "/"), "/")
	switch {
	case p == "/_ping":
		_, _ = w.Write([]byte("OK"))
	case p == "/version":
		writeJSON(w, map[string]string{"Version": "27.3.1", "ApiVersion": "1.47", "Os": "linux", "Arch": "amd64"})
	case p == "/containers/json":
		var out []map[string]any
		for _, c := range f.containers {
			out = append(out, map[string]any{"Id": c.id, "Names": []string{"/" + c.name}, "State": c.state})
		}
		writeJSON(w, out)
	case p == "/containers/create" && r.Method == http.MethodPost:
		name := r.URL.Query().Get("name")
		if f.find(name) != nil {
			w.WriteHeader(409)
			writeJSON(w, map[string]string{"message": "Conflict. The container name is already in use"})
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.created = append(f.created, body)
		f.n++
		id := fmt.Sprintf("new%061d", f.n)
		cfg := map[string]any{}
		for k, v := range body {
			if k != "HostConfig" && k != "NetworkingConfig" {
				cfg[k] = v
			}
		}
		imgID := ""
		if img := f.images[fmt.Sprint(body["Image"])]; img != nil {
			imgID = img["Id"].(string)
		}
		f.addContainer(id, name, "created", map[string]any{"Image": imgID, "Config": cfg, "HostConfig": body["HostConfig"]})
		f.containers[id].isNew = true
		writeJSON(w, map[string]any{"Id": id, "Warnings": []string{}})
	case parts[0] == "containers" && len(parts) >= 2:
		c := f.find(parts[1])
		if c == nil {
			notFound(w, "container: "+parts[1])
			return
		}
		action := ""
		if len(parts) > 2 {
			action = parts[2]
		}
		switch {
		case action == "json":
			ins := map[string]any{}
			for k, v := range c.inspect {
				ins[k] = v
			}
			ins["Name"] = "/" + c.name
			ins["State"] = map[string]any{"Status": c.state, "Running": c.state == "running", "Restarting": c.state == "restarting"}
			writeJSON(w, ins)
		case action == "stop":
			if c.state != "running" {
				w.WriteHeader(304)
				return
			}
			c.state = "exited"
			w.WriteHeader(204)
		case action == "start":
			if c.isNew {
				c.state = f.newState
			} else {
				c.state = "running"
			}
			w.WriteHeader(204)
		case action == "rename":
			c.name = r.URL.Query().Get("name")
			w.WriteHeader(204)
		case action == "logs":
			_, _ = w.Write([]byte(f.logs))
		case action == "" && r.Method == http.MethodDelete:
			if c.state == "running" && r.URL.Query().Get("force") != "1" {
				w.WriteHeader(409)
				writeJSON(w, map[string]string{"message": "container is running"})
				return
			}
			delete(f.containers, c.id)
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	case parts[0] == "networks" && len(parts) == 3 && parts[2] == "connect":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.connected = append(f.connected, parts[1]+":"+fmt.Sprint(body["Container"]))
		w.WriteHeader(200)
	case p == "/images/create":
		ref := r.URL.Query().Get("fromImage") + ":" + r.URL.Query().Get("tag")
		f.pulled = append(f.pulled, ref)
		f.pullAuth = append(f.pullAuth, r.Header.Get("X-Registry-Auth"))
		if f.pullErr != "" {
			writeJSON(w, map[string]any{"error": f.pullErr, "errorDetail": map[string]string{"message": f.pullErr}})
			return
		}
		writeJSON(w, map[string]string{"status": "Pulling from " + ref})
		writeJSON(w, map[string]string{"status": "Downloaded newer image for " + ref})
	case strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
		ref := strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json")
		if img, ok := f.images[ref]; ok {
			writeJSON(w, img)
			return
		}
		notFound(w, "image: "+ref)
	default:
		f.t.Logf("fake docker: unhandled %s %s", r.Method, p)
		w.WriteHeader(404)
	}
}
