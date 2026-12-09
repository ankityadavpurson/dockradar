package compose

import (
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
