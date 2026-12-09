package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func open(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOpenMigratesAndReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "dockradar.db")
	db := open(t, path)
	v, err := db.SchemaVersion(context.Background())
	if err != nil || v < 1 {
		t.Fatalf("schema version = %d, %v", v, err)
	}
	if err := db.SetMeta(context.Background(), "k", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMeta(context.Background(), "k", "v2"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	again := open(t, path) // migrations already applied: no error
	got, ok, err := again.GetMeta(context.Background(), "k")
	if err != nil || !ok || got != "v2" {
		t.Fatalf("GetMeta = %q, %v, %v", got, ok, err)
	}
	if _, ok, _ := again.GetMeta(context.Background(), "missing"); ok {
		t.Fatal("missing meta key reported present")
	}
}

func TestRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dockradar.db")
	db := open(t, path)
	if _, err := db.Exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := Open(context.Background(), path); err == nil {
		t.Fatal("opened a database from a newer DockRadar")
	}
}

func TestForeignKeysEnforced(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "dockradar.db"))
	_, err := db.Exec(`INSERT INTO containers(host_id, container_id, name, image, repository, tag, state, updated_at)
		VALUES('nope', 'c1', 'n', 'i', 'r', 't', 'running', 'now')`)
	if err == nil {
		t.Fatal("foreign key on containers.host_id not enforced")
	}
}

func TestSettingsBackendRoundTrip(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "dockradar.db"))
	b := SettingsBackend{db}
	in := map[string]any{"SCAN_INTERVAL_HOURS": 3, "SMTP_STARTTLS": false, "API_KEY": "enc:v2:abc"}
	if err := b.Save(in); err != nil {
		t.Fatal(err)
	}
	got, err := b.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"SCAN_INTERVAL_HOURS": float64(3), "SMTP_STARTTLS": false, "API_KEY": "enc:v2:abc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %#v", got)
	}
	if err := b.Save(map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Load(); len(got) != 0 {
		t.Fatalf("Save(empty) left %v", got)
	}
}
