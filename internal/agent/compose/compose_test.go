package compose

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

func TestIsNameConflict(t *testing.T) {
	yes := []string{
		`Error response from daemon: Conflict. The container name "/web" is already in use by container "abc"`,
		"conflict: container name already taken",
	}
	for _, s := range yes {
		if !isNameConflict(s) {
			t.Errorf("not detected: %q", s)
		}
	}
	if isNameConflict("pull access denied") {
		t.Error("false positive")
	}
}

func TestApplyImageEditKeepsBackup(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "compose.yml")
	override := filepath.Join(dir, "compose.override.yml")
	orig := "services:\n  web:\n    image: nginx:1.25 # pinned\n"
	_ = os.WriteFile(base, []byte("services:\n  web:\n    ports: ['80:80']\n"), 0o644)
	_ = os.WriteFile(override, []byte(orig), 0o644)
	var lines []string
	if err := applyImageEdit([]string{base, override}, "web", "nginx:1.27", func(s string) { lines = append(lines, s) }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(override)
	if string(got) != "services:\n  web:\n    image: nginx:1.27 # pinned\n" {
		t.Fatalf("edited = %q", got)
	}
	bak, _ := os.ReadFile(override + ".bak")
	if string(bak) != orig {
		t.Fatal("backup missing or wrong")
	}
	if _, err := os.Stat(base + ".bak"); err == nil {
		t.Fatal("file without the image was touched")
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "compose.override.yml (backup: compose.override.yml.bak)") {
		t.Fatalf("lines = %v", lines)
	}
}

func TestDockerConfigEnv(t *testing.T) {
	src := t.TempDir()
	t.Setenv("DOCKER_CONFIG", src)
	_ = os.WriteFile(filepath.Join(src, "config.json"), []byte(`{
		"auths": {"other.io": {"auth": "eDp5"}},
		"credsStore": "desktop",
		"credHelpers": {"ghcr.io": "gh", "gcr.io": "gcloud"},
		"psFormat": "table"}`), 0o600)

	env, cleanup, err := dockerConfigEnv([]protocol.RegistryAuth{
		{Host: "ghcr.io", Username: "u", Password: "p"},
		{Host: "docker.io", Username: "d", Password: "q"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var dir string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DOCKER_CONFIG="); ok {
			dir = v
		}
	}
	if dir == "" || dir == src {
		t.Fatalf("DOCKER_CONFIG not replaced: %q", dir)
	}
	var cfg map[string]any
	data, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	_ = json.Unmarshal(data, &cfg)
	auths := cfg["auths"].(map[string]any)
	want := base64.StdEncoding.EncodeToString([]byte("u:p"))
	if auths["ghcr.io"].(map[string]any)["auth"] != want || auths["other.io"] == nil || auths["https://index.docker.io/v1/"] == nil {
		t.Fatalf("auths = %v", auths)
	}
	if _, ok := cfg["credsStore"]; ok {
		t.Fatal("credsStore must be removed")
	}
	if h := cfg["credHelpers"].(map[string]any); h["ghcr.io"] != nil || h["gcr.io"] != "gcloud" {
		t.Fatalf("credHelpers = %v", h)
	}
	if cfg["psFormat"] != "table" {
		t.Fatal("user config not kept")
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("temp DOCKER_CONFIG not removed")
	}

	// No credentials: the environment is passed through unchanged.
	env, cleanup, _ = dockerConfigEnv(nil)
	defer cleanup()
	found := false
	for _, kv := range env {
		found = found || kv == "DOCKER_CONFIG="+src
	}
	if !found {
		t.Fatal("DOCKER_CONFIG changed without credentials")
	}
}

// noCLIRunner is a Runner that finds no compose CLI, so checks skip
// `docker compose config`.
func noCLIRunner(t *testing.T) *Runner {
	r := &Runner{DataDir: t.TempDir()}
	r.binOnce.Do(func() {})
	return r
}

func TestStoredTargetWritesStackFolder(t *testing.T) {
	r := noCLIRunner(t)
	req := protocol.ComposeUpdateRequest{Mode: protocol.ComposeModeStored, FileID: "web_1", Service: "web", Project: "app",
		Content: "services:\n  web:\n    image: nginx\n",
		Files:   []protocol.CompanionFile{{Path: ".env", Content: "A=1\n"}, {Path: "conf/app.env", Content: "B=2\n"}}}
	tg, err := r.storedTarget(req, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.DataDir, "compose_files", "web_1")
	if tg.projectDir != dir {
		t.Fatalf("project dir = %q", tg.projectDir)
	}
	want := []string{"-p", "app", "--project-directory", dir, "-f", filepath.Join(dir, ".dockradar-compose.yml")}
	if strings.Join(tg.flags, " ") != strings.Join(want, " ") {
		t.Fatalf("flags = %v", tg.flags)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "conf", "app.env")); string(b) != "B=2\n" {
		t.Fatalf("companion = %q", b)
	}
	// A companion removed on the hub is removed here on the next write.
	req.Files = req.Files[:1]
	if _, err := r.storedTarget(req, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "conf", "app.env")); !os.IsNotExist(err) {
		t.Fatal("stale companion kept")
	}
	// Paths can't leave the stack folder.
	req.Files = []protocol.CompanionFile{{Path: "../escape.env", Content: "x"}}
	if _, err := r.storedTarget(req, nil); err == nil {
		t.Fatal("../ path accepted")
	}
	// Labels win for -p; a project folder replaces the stack folder and
	// companions aren't written.
	req.Files, req.ProjectDir = []protocol.CompanionFile{{Path: "other.env", Content: "x"}}, t.TempDir()
	tg, err = r.storedTarget(req, &protocol.ComposeLabels{Project: "real"})
	if err != nil {
		t.Fatal(err)
	}
	if tg.flags[1] != "real" || tg.flags[3] != req.ProjectDir || tg.projectDir != req.ProjectDir {
		t.Fatalf("flags = %v", tg.flags)
	}
	if _, err := os.Stat(filepath.Join(dir, "other.env")); !os.IsNotExist(err) {
		t.Fatal("companion written although a project folder is set")
	}
}

func TestCheck(t *testing.T) {
	r := noCLIRunner(t)
	content := "services:\n  db:\n    image: postgres:${PG:-16}\n    env_file: db.env\n    volumes:\n      - ./data:/var/lib/postgresql/data\n      - named:/x\n"
	req := protocol.ComposeCheckRequest{FileID: "db_1", Service: "db", Content: content}

	// No project folder: the relative mount is blocked, db.env is missing.
	res := r.Check(ctx(), req)
	if res.OK || len(res.Errors) != 2 {
		t.Fatalf("check = %+v", res)
	}
	states := map[string]string{}
	for _, it := range res.Items {
		states[it.Kind+" "+it.Path] = it.State
	}
	if states["bind_mount ./data"] != protocol.CheckBlocked || states["env_file db.env"] != protocol.CheckMissing ||
		states["dotenv .env"] != protocol.CheckMissing || len(states) != 3 {
		t.Fatalf("items = %v", states)
	}

	// A project folder with the files: OK, the missing .env is a warning.
	proj := t.TempDir()
	_ = os.WriteFile(filepath.Join(proj, "db.env"), []byte("X=1\n"), 0o600)
	_ = os.Mkdir(filepath.Join(proj, "data"), 0o700)
	req.ProjectDir = proj
	res = r.Check(ctx(), req)
	if !res.OK || res.ProjectDir != proj {
		t.Fatalf("check with folder = %+v", res)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "No .env in") {
		t.Fatalf("warnings = %v", res.Warnings)
	}

	// A project folder that doesn't exist.
	req.ProjectDir = filepath.Join(proj, "nope")
	if res := r.Check(ctx(), req); res.OK || !strings.Contains(res.Errors[0], "doesn't exist on this host") {
		t.Fatalf("missing folder = %+v", res)
	}

	// Uploaded companions instead of a folder, and no relative mounts.
	req.ProjectDir = ""
	req.Content = "services:\n  db:\n    image: postgres\n    env_file: db.env\n"
	req.Files = []protocol.CompanionFile{{Path: "db.env", Content: "X=1\n"}}
	if res := r.Check(ctx(), req); !res.OK {
		t.Fatalf("with companions = %+v", res)
	}
}

func ctx() context.Context { return context.Background() }
