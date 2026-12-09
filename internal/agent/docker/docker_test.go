package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestSplitImage(t *testing.T) {
	cases := map[string][2]string{
		"nginx":                              {"nginx", "latest"},
		"nginx:1.25":                         {"nginx", "1.25"},
		"ghcr.io/owner/app:v2":               {"ghcr.io/owner/app", "v2"},
		"registry:5000/app":                  {"registry:5000/app", "latest"},
		"registry:5000/app:1":                {"registry:5000/app", "1"},
		"nginx@sha256:abc":                   {"nginx", "sha256:abc"},
		"nginx:1.25@sha256:abc":              {"nginx", "1.25"},
		"localhost:5000/team/app:1.0-alpine": {"localhost:5000/team/app", "1.0-alpine"},
	}
	for in, want := range cases {
		if r, tag := SplitImage(in); r != want[0] || tag != want[1] {
			t.Errorf("SplitImage(%q) = %q, %q; want %v", in, r, tag, want)
		}
	}
}

func TestRegistryHostOf(t *testing.T) {
	for in, want := range map[string]string{
		"nginx": "docker.io", "library/nginx": "docker.io", "ghcr.io/o/a": "ghcr.io",
		"localhost/a": "localhost", "registry:5000/a": "registry:5000", "index.docker.io/x/y": "docker.io",
	} {
		if got := RegistryHostOf(in); got != want {
			t.Errorf("RegistryHostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInventory(t *testing.T) {
	f, e := newFakeDocker(t)
	dir := t.TempDir()
	composeFile := filepath.Join(dir, "docker-compose.yml")
	_ = os.WriteFile(composeFile, []byte("services: {web: {image: nginx:1.25}}\n"), 0o644)

	f.addImage("sha256:img1", []string{"nginx:1.25"}, []string{"docker.io/library/other@sha256:zzz", "nginx@sha256:aaa"}, nil)
	f.addImage("sha256:img2", []string{"ghcr.io/o/app:latest"}, nil, nil)
	f.addContainer("c1aaaaaaaaaaaaaa", "web", "running", map[string]any{
		"Image": "sha256:img1",
		"Config": map[string]any{
			"Image": "nginx:1.25", "Env": []any{"SECRET=hunter2", "A=1"},
			"Labels": map[string]any{
				labelProject: "demo", labelService: "web",
				labelConfigFiles: composeFile, labelWorkingDir: dir,
			},
		},
		"HostConfig":      map[string]any{"PortBindings": map[string]any{"80/tcp": []any{map[string]any{"HostIp": "", "HostPort": "8080"}}}, "NetworkMode": "demo_default"},
		"NetworkSettings": map[string]any{"Networks": map[string]any{"demo_default": map[string]any{}, "proxy": map[string]any{}}},
	})
	f.addContainer("c2bbbbbbbbbbbbbb", "app", "exited", map[string]any{
		"Image":  "sha256:img2",
		"Config": map[string]any{"Image": "sha256:img2"}, // created from an image ID
	})

	cs, err := e.Inventory(context.Background(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Name != "app" || cs[1].Name != "web" {
		t.Fatalf("inventory = %+v", cs)
	}
	app, web := cs[0], cs[1]
	if app.Image != "ghcr.io/o/app:latest" || app.Repository != "ghcr.io/o/app" || app.Tag != "latest" || app.State != "exited" {
		t.Fatalf("app = %+v", app)
	}
	if web.LocalDigest != "sha256:aaa" {
		t.Fatalf("digest should match the container's repository, got %q", web.LocalDigest)
	}
	if web.Compose == nil || web.Compose.Project != "demo" || !web.Compose.Reachable || web.Compose.ConfigFiles[0] != composeFile {
		t.Fatalf("compose = %+v", web.Compose)
	}
	if !reflect.DeepEqual(web.Details.EnvironmentKeys, []string{"A", "SECRET"}) {
		t.Fatalf("env keys = %v", web.Details.EnvironmentKeys)
	}
	data, _ := json.Marshal(web)
	if strings.Contains(string(data), "hunter2") {
		t.Fatal("environment values must never be reported")
	}
	if !reflect.DeepEqual(web.Details.Networks, []string{"demo_default", "proxy"}) || web.Details.NetworkMode != "demo_default" {
		t.Fatalf("networks = %v", web.Details.Networks)
	}
	if app.Details.Volumes == nil || app.Details.Ports == nil || app.Details.Labels == nil {
		t.Fatal("empty details must be [] / {} rather than null")
	}
}

// oldWeb is a container with two networks, an anonymous volume, an env
// default from its image and a user env value.
func setupUpdate(f *fakeDocker) {
	f.addImage("sha256:old", []string{"nginx:1.25"}, []string{"nginx@sha256:old"},
		map[string]any{"Env": []any{"PATH=/usr/bin", "NGINX_VERSION=1.25"}, "Cmd": []any{"nginx"}, "Labels": map[string]any{"maintainer": "x"}})
	f.addImage("sha256:new", []string{"nginx:1.27"}, []string{"nginx@sha256:new"},
		map[string]any{"Env": []any{"PATH=/usr/bin", "NGINX_VERSION=1.27"}, "Cmd": []any{"nginx"}})
	f.addContainer("oldid1234567890ab", "web", "running", map[string]any{
		"Image": "sha256:old",
		"Config": map[string]any{
			"Image": "nginx:1.25", "Hostname": "oldid1234567",
			"Env":    []any{"PATH=/usr/bin", "NGINX_VERSION=1.25", "MODE=prod"},
			"Cmd":    []any{"nginx"},
			"Labels": map[string]any{"maintainer": "x", "team": "web"},
		},
		"HostConfig": map[string]any{
			"NetworkMode": "front", "Binds": []any{"named:/data"}, "Memory": 268435456.0,
			"CapAdd": []any{"NET_ADMIN"}, "RestartPolicy": map[string]any{"Name": "always"},
		},
		"Mounts": []any{
			map[string]any{"Type": "volume", "Name": "named", "Destination": "/data", "RW": true},
			map[string]any{"Type": "volume", "Name": "anon123", "Destination": "/cache", "RW": true},
		},
		"NetworkSettings": map[string]any{"Networks": map[string]any{
			"front": map[string]any{"Aliases": []any{"web", "oldid1234567"}, "IPAMConfig": map[string]any{"IPv4Address": "10.0.0.5"}, "NetworkID": "n1", "IPAddress": "10.0.0.5"},
			"back":  map[string]any{"Aliases": []any{"api"}, "NetworkID": "n2"},
		}},
	})
}

func TestUpdateRecreatesWithFullConfig(t *testing.T) {
	f, e := newFakeDocker(t)
	setupUpdate(f)
	var lines []string
	res := e.Update(context.Background(), protocol.UpdateRequest{
		Name: "web", Repository: "nginx", Tag: "1.27",
		Auth: []protocol.RegistryAuth{{Host: "docker.io", Username: "u", Password: "p"}, {Host: "ghcr.io", Username: "g", Password: "q"}},
	}, func(s string) { lines = append(lines, s) })
	f.mu.Lock()
	defer f.mu.Unlock()

	if !res.Success || res.Error != "" {
		t.Fatalf("update failed: %+v\n%v", res, lines)
	}
	if f.pulled[0] != "nginx:1.27" {
		t.Fatalf("pulled %v", f.pulled)
	}
	auth, _ := base64.URLEncoding.DecodeString(f.pullAuth[0])
	if !strings.Contains(string(auth), `"username":"u"`) {
		t.Fatalf("pull auth = %s", auth)
	}
	body := f.created[0]
	if body["Image"] != "nginx:1.27" {
		t.Fatalf("image = %v", body["Image"])
	}
	if !reflect.DeepEqual(body["Env"], []any{"MODE=prod"}) {
		t.Fatalf("env should keep only the user's values, got %v", body["Env"])
	}
	if _, ok := body["Cmd"]; ok {
		t.Fatal("Cmd equal to the old image default should be dropped")
	}
	if _, ok := body["Hostname"]; ok {
		t.Fatal("generated hostname should be dropped")
	}
	if !reflect.DeepEqual(body["Labels"], map[string]any{"team": "web"}) {
		t.Fatalf("labels = %v", body["Labels"])
	}
	host := body["HostConfig"].(map[string]any)
	if host["Memory"] != 268435456.0 || !reflect.DeepEqual(host["CapAdd"], []any{"NET_ADMIN"}) {
		t.Fatalf("host config not kept: %v", host)
	}
	mounts := host["Mounts"].([]any)
	if len(mounts) != 1 || mounts[0].(map[string]any)["Source"] != "anon123" {
		t.Fatalf("anonymous volume not kept: %v", mounts)
	}
	eps := body["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)
	front := eps["front"].(map[string]any)
	if len(eps) != 1 || !reflect.DeepEqual(front["Aliases"], []any{"web"}) || front["IPAMConfig"] == nil || front["NetworkID"] != nil {
		t.Fatalf("primary endpoint = %v", eps)
	}
	if len(f.connected) != 1 || !strings.HasPrefix(f.connected[0], "back:new") {
		t.Fatalf("extra network not connected: %v", f.connected)
	}
	if f.find("oldid1234567890ab") != nil {
		t.Fatal("old container not removed")
	}
	if c := f.byName("web"); c == nil || c.state != "running" || !c.isNew {
		t.Fatalf("new container: %+v", c)
	}
	steps := []string{}
	for _, s := range res.Steps {
		steps = append(steps, s.Step)
	}
	want := []string{"Pull image", "Stop container", "Recreate container", "Verify running", "Remove old container"}
	if !reflect.DeepEqual(steps, want) {
		t.Fatalf("steps = %v", steps)
	}
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "✓ Container updated and running → nginx:1.27") {
		t.Fatalf("last line = %q", last)
	}
}

func TestUpdateRollsBackWhenNewContainerExits(t *testing.T) {
	f, e := newFakeDocker(t)
	setupUpdate(f)
	f.newState = "exited"
	f.logs = "boom: config error"
	var lines []string
	res := e.Update(context.Background(), protocol.UpdateRequest{Name: "web", Repository: "nginx", Tag: "1.27"},
		func(s string) { lines = append(lines, s) })
	f.mu.Lock()
	defer f.mu.Unlock()
	if res.Success || !strings.Contains(res.Error, "entered 'exited' state") || !strings.Contains(res.Error, "boom: config error") {
		t.Fatalf("result = %+v", res)
	}
	old := f.byName("web")
	if old == nil || old.id != "oldid1234567890ab" || old.state != "running" {
		t.Fatalf("old container not restored: %+v", old)
	}
	if len(f.containers) != 1 {
		t.Fatalf("new container not cleaned up: %d containers", len(f.containers))
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "↩ Restored 'web'") {
		t.Fatalf("no restore message in:\n%s", joined)
	}
}

func TestUpdatePullFailureChangesNothing(t *testing.T) {
	f, e := newFakeDocker(t)
	setupUpdate(f)
	f.pullErr = "manifest unknown"
	res := e.Update(context.Background(), protocol.UpdateRequest{Name: "web", Repository: "nginx", Tag: "9"}, nil)
	f.mu.Lock()
	defer f.mu.Unlock()
	if res.Success || !strings.Contains(res.Error, "Failed to pull image nginx:9: manifest unknown") {
		t.Fatalf("result = %+v", res)
	}
	if c := f.byName("web"); c == nil || c.state != "running" || len(f.created) != 0 {
		t.Fatal("container touched after a failed pull")
	}
}

func TestUpdateMissingContainer(t *testing.T) {
	_, e := newFakeDocker(t)
	res := e.Update(context.Background(), protocol.UpdateRequest{Name: "nope", Repository: "x", Tag: "1"}, nil)
	if res.Success || res.Error != "Container 'nope' not found." {
		t.Fatalf("result = %+v", res)
	}
}

func TestRemove(t *testing.T) {
	f, e := newFakeDocker(t)
	setupUpdate(f)
	if r := e.Remove(context.Background(), "nope"); r.Found {
		t.Fatal("found a missing container")
	}
	r := e.Remove(context.Background(), "web")
	f.mu.Lock()
	defer f.mu.Unlock()
	if !r.Found || !r.Stopped || !r.Removed || len(f.containers) != 0 {
		t.Fatalf("remove = %+v", r)
	}
}

func TestDemuxLogs(t *testing.T) {
	frame := func(stream byte, s string) []byte {
		n := len(s)
		return append([]byte{stream, 0, 0, 0, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}, s...)
	}
	data := append(frame(1, "out line\n"), frame(2, "err line\n")...)
	if got := demuxLogs(data); got != "out line\nerr line" {
		t.Fatalf("demux = %q", got)
	}
	if got := demuxLogs([]byte("tty text\n")); got != "tty text" {
		t.Fatalf("tty = %q", got)
	}
}
