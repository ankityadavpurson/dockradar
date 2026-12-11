package importv13

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/settings"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

func write(t *testing.T, dir, name string, v any) {
	t.Helper()
	var data []byte
	if s, ok := v.(string); ok {
		data = []byte(s)
	} else {
		data, _ = json.Marshal(v)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

type localAgent struct{}

func (localAgent) Info(context.Context) protocol.AgentInfo {
	return protocol.AgentInfo{Hostname: "box"}
}
func (localAgent) Inventory(context.Context) (protocol.Inventory, error) {
	return protocol.Inventory{}, nil
}
func (localAgent) Update(context.Context, protocol.UpdateRequest, func(string)) (protocol.UpdateResult, error) {
	return protocol.UpdateResult{}, nil
}
func (localAgent) Remove(context.Context, protocol.RemoveRequest) (protocol.RemoveResult, error) {
	return protocol.RemoveResult{}, nil
}
func (localAgent) StreamLogs(context.Context, protocol.LogsRequest, func(string)) error {
	return nil
}
func (localAgent) ComposeRead(context.Context, protocol.ComposeReadRequest) (protocol.ComposeFile, error) {
	return protocol.ComposeFile{}, nil
}
func (localAgent) ComposeCheck(context.Context, protocol.ComposeCheckRequest) (protocol.ComposeCheckResult, error) {
	return protocol.ComposeCheckResult{OK: true}, nil
}

func (localAgent) ComposeUpdate(context.Context, protocol.ComposeUpdateRequest, func(string)) (protocol.ComposeUpdateResult, error) {
	return protocol.ComposeUpdateResult{}, nil
}

const composeYAML = "services:\n  app:\n    image: ghcr.io/me/app:1.0\n"

func TestImportFromAnotherFolder(t *testing.T) {
	ctx := context.Background()
	noEnv := func(string) string { return "" }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// A v13 folder, with secrets encrypted the v13 way (Fernet, enc:v1).
	src := t.TempDir()
	old := secrets.NewBox(src, noEnv)
	smtpPass, err := old.EncryptV1("smtp-secret")
	if err != nil {
		t.Fatal(err)
	}
	regPass, _ := old.EncryptV1("ghp_token")
	write(t, src, settingsFile, map[string]any{"SCAN_INTERVAL_HOURS": 12, "SMTP_PASSWORD": smtpPass, "SMTP_HOST": "smtp.example.com"})
	write(t, src, registriesFile, map[string]any{"ghcr.io": map[string]string{"username": "me", "password": regPass}})
	write(t, src, metadataFile, map[string]string{"app_1776794893": "app-compose.yml", "gone_1776794999": "gone.yml"})
	write(t, src, "app_1776794893.yml", composeYAML)
	write(t, src, associationsFile, map[string]any{
		"app":   map[string]string{"file_id": "app_1776794893", "service_name": "app"},
		"stale": map[string]string{"file_id": "gone_1776794999", "service_name": "x"},
	})
	write(t, src, notifiedFile, []string{"app:1.1"})
	write(t, src, scanFile, `{"last_scan": null, "results": {}}`)

	// The hub, in a new folder.
	dataDir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dataDir, "dockradar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	found, err := Find(ctx, db, Sources(dataDir, func(k string) string {
		if k == "V13_DATA_DIR" {
			return src
		}
		return ""
	}))
	if err != nil || found != src {
		t.Fatalf("Find = %q, %v", found, err)
	}
	if copied, err := PrepareKey(found, dataDir, noEnv); err != nil || !copied {
		t.Fatalf("PrepareKey = %v, %v", copied, err)
	}
	box := secrets.NewBox(dataDir, noEnv)
	cr := creds.New(db, box, log)
	cs := composestore.New(db, log)
	hosts := agents.NewManager(db, ed25519.NewKeyFromSeed(make([]byte, 32)), log)
	if err := hosts.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := hosts.AttachLocal(ctx, "", localAgent{}); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(ctx, found, Deps{DB: db, Settings: store.SettingsBackend{DB: db}, Creds: cr, Compose: cs, Hosts: hosts, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Settings != 3 || rep.Registries != 1 || rep.ComposeFiles != 1 || rep.Associations != 1 || rep.Notified != 1 || len(rep.Skipped) != 2 {
		t.Fatalf("report: %+v", rep)
	}

	// Secrets read with the copied key, credentials usable.
	set := settings.New(settings.Options{Backend: store.SettingsBackend{DB: db}, Box: box,
		LookupEnv: func(string) (string, bool) { return "", false },
		Server:    map[string]any{"HOST": "0.0.0.0", "PORT": 8086, "LOG_FILE": "", "DATA_DIR": dataDir}, Logger: log})
	if err := set.Load(); err != nil {
		t.Fatal(err)
	}
	if set.String("SMTP_PASSWORD") != "smtp-secret" || set.Int("SCAN_INTERVAL_HOURS") != 12 || set.String("SMTP_HOST") != "smtp.example.com" {
		t.Fatalf("settings: %q %d", set.String("SMTP_PASSWORD"), set.Int("SCAN_INTERVAL_HOURS"))
	}
	if u, p, ok := cr.Get("ghcr.io"); !ok || u != "me" || p != "ghp_token" {
		t.Fatalf("credentials: %q %q %v", u, p, ok)
	}
	if f, ok := cs.Get("app_1776794893"); !ok || f.Filename != "app-compose.yml" || f.Content != composeYAML || f.Created.Unix() != 1776794893 {
		t.Fatalf("compose file: %+v", f)
	}
	if a, ok := cs.Association(agents.LocalID, "app"); !ok || a.ServiceName != "app" {
		t.Fatalf("association: %+v %v", a, ok)
	}
	var n int
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM notified_updates WHERE host_id='local' AND container_name='app' AND latest_tag='1.1'").Scan(&n)
	if n != 1 {
		t.Fatal("notified update not imported")
	}

	// Old files kept as .v13.bak; the secret key stays where it was.
	for _, f := range []string{settingsFile, registriesFile, metadataFile, associationsFile, notifiedFile, scanFile} {
		if _, err := os.Stat(filepath.Join(src, f+".v13.bak")); err != nil {
			t.Errorf("%s not kept as .v13.bak", f)
		}
	}
	if _, err := os.Stat(filepath.Join(src, secrets.KeyFilename)); err != nil {
		t.Error("v13 secret key moved")
	}
	// Only once.
	if again, _ := Find(ctx, db, []string{src, dataDir}); again != "" {
		t.Fatalf("import would run again from %q", again)
	}
}

func TestImportInPlaceAndNothingToImport(t *testing.T) {
	ctx := context.Background()
	noEnv := func(string) string { return "" }
	dir := t.TempDir()
	write(t, dir, notifiedFile, []string{})
	db, err := store.Open(ctx, filepath.Join(dir, "dockradar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src, _ := Find(ctx, db, Sources(dir, noEnv))
	if src != dir {
		t.Fatalf("in-place source = %q", src)
	}
	if copied, _ := PrepareKey(src, dir, noEnv); copied {
		t.Fatal("copied a key onto itself")
	}

	empty := t.TempDir()
	db2, _ := store.Open(ctx, filepath.Join(empty, "d.db"))
	defer db2.Close()
	if src, _ := Find(ctx, db2, []string{empty}); src != "" {
		t.Fatalf("found v13 data in an empty folder: %q", src)
	}
	if err := MarkNone(ctx, db2); err != nil {
		t.Fatal(err)
	}
	write(t, empty, settingsFile, map[string]any{"SMTP_HOST": "late"})
	if src, _ := Find(ctx, db2, []string{empty}); src != "" {
		t.Fatal("looked again after a boot with nothing to import")
	}
}
