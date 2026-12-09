package creds

// Ported from the registry halves of backend/tests/test_registry_auth.py
// and test_secrets.py (DockRadar v13).

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

var ctx = context.Background()

func setup(t *testing.T) (*Store, *store.DB, string) {
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "dockradar.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := New(db, secrets.NewBox(dir, func(string) string { return "" }), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return s, db, dir
}

func ptr(s string) *string { return &s }

func stored(t *testing.T, db *store.DB) map[string][2]string {
	rows, err := db.Query("SELECT host, username, password FROM registry_credentials")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][2]string{}
	for rows.Next() {
		var h, u, p string
		_ = rows.Scan(&h, &u, &p)
		out[h] = [2]string{u, p}
	}
	return out
}

func TestUpsertEncryptsAndReloads(t *testing.T) {
	s, db, dir := setup(t)
	h, err := s.Upsert(ctx, "https://GHCR.io/", " lokixed ", ptr("ghp_secret"))
	if err != nil || h != "ghcr.io" {
		t.Fatalf("Upsert = %q, %v", h, err)
	}
	row := stored(t, db)["ghcr.io"]
	if row[0] != "lokixed" || !strings.HasPrefix(row[1], secrets.PrefixV2) || strings.Contains(row[1], "ghp_secret") {
		t.Fatalf("stored = %v", row)
	}
	again := New(db, secrets.NewBox(dir, func(string) string { return "" }), nil)
	_ = again.Load(ctx)
	if u, p, ok := again.Get("ghcr.io"); !ok || u != "lokixed" || p != "ghp_secret" {
		t.Fatalf("reloaded = %q %q %v", u, p, ok)
	}
}

func TestBlankPasswordKeepsSaved(t *testing.T) {
	s, _, _ := setup(t)
	_, _ = s.Upsert(ctx, "ghcr.io", "a", ptr("tok"))
	if _, err := s.Upsert(ctx, "ghcr.io", "b", nil); err != nil {
		t.Fatal(err)
	}
	if u, p, _ := s.Get("ghcr.io"); u != "b" || p != "tok" {
		t.Fatalf("got %q %q", u, p)
	}
	if _, err := s.Upsert(ctx, "quay.io", "b", ptr("")); err == nil {
		t.Fatal("new host without password accepted")
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		host, user string
		pw         *string
		field      string
	}{
		{"", "u", ptr("p"), "host"},
		{"bad host!", "u", ptr("p"), "host"},
		{"ghcr.io", " ", ptr("p"), "username"},
		{"ghcr.io", "a:b", ptr("p"), "username"},
		{"ghcr.io", "u", ptr("a\nb"), "password"},
		{"ghcr.io", "u", nil, "password"},
	}
	for _, c := range cases {
		_, err := Validate(c.host, c.user, c.pw, true)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Errors[c.field] == "" {
			t.Errorf("%+v: want error on %s, got %v", c, c.field, err)
		}
	}
	if h, err := Validate("registry.example.com:5000", "u", ptr("p"), true); err != nil || h != "registry.example.com:5000" {
		t.Fatalf("valid: %q %v", h, err)
	}
}

func TestListNeverReturnsPasswordsAndDockerHubAliases(t *testing.T) {
	s, _, _ := setup(t)
	_, _ = s.Upsert(ctx, "index.docker.io", "d", ptr("x"))
	_, _ = s.Upsert(ctx, "ghcr.io", "g", ptr("y"))
	want := []Entry{{"docker.io", "d", true, false}, {"ghcr.io", "g", true, false}}
	if got := s.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("List = %+v", got)
	}
	if _, _, ok := s.Get("registry-1.docker.io"); !ok {
		t.Fatal("Docker Hub alias not resolved")
	}
	auth := s.AuthFor("nginx", "ghcr.io/o/a", "quay.io/x/y", "library/redis")
	if len(auth) != 2 || auth[0].Host != "docker.io" || auth[1].Host != "ghcr.io" {
		t.Fatalf("AuthFor = %+v", auth)
	}
}

func TestDeleteAndOnChange(t *testing.T) {
	s, db, _ := setup(t)
	calls := 0
	s.OnChange(func() { calls++ })
	_, _ = s.Upsert(ctx, "ghcr.io", "u", ptr("p"))
	if ok, _ := s.Delete(ctx, "nope.io"); ok {
		t.Fatal("deleted a missing host")
	}
	if ok, err := s.Delete(ctx, "GHCR.io"); !ok || err != nil {
		t.Fatalf("Delete = %v %v", ok, err)
	}
	if calls != 2 || len(stored(t, db)) != 0 {
		t.Fatalf("calls = %d, rows = %v", calls, stored(t, db))
	}
}

func TestUnreadableEntrySurvivesSaves(t *testing.T) {
	s, db, dir := setup(t)
	foreign, _ := secrets.NewBox(filepath.Join(dir, "other"), func(string) string { return "" }).Encrypt("lost")
	if err := s.Import(ctx, map[string][2]string{"ghcr.io": {"u", foreign}}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.Upsert(ctx, "docker.io", "d", ptr("x"))
	_, _ = s.Delete(ctx, "docker.io")
	if got := stored(t, db); !reflect.DeepEqual(got, map[string][2]string{"ghcr.io": {"u", foreign}}) {
		t.Fatalf("stored = %v", got)
	}
	if got := s.List(); !reflect.DeepEqual(got, []Entry{{"ghcr.io", "u", false, true}}) {
		t.Fatalf("List = %+v", got)
	}
	if _, err := s.Upsert(ctx, "ghcr.io", "u", ptr("")); err == nil {
		t.Fatal("locked entry kept with no usable password")
	}
	if _, err := s.Upsert(ctx, "ghcr.io", "u", ptr("new")); err != nil {
		t.Fatal(err)
	}
	if _, p, ok := s.Get("ghcr.io"); !ok || p != "new" || s.List()[0].Locked {
		t.Fatal("re-entering the token didn't unlock the entry")
	}
}

func TestImportPlainAndV1(t *testing.T) {
	s, db, dir := setup(t)
	v1, _ := secrets.NewBox(dir, func(string) string { return "" }).EncryptV1("from-v13")
	if err := s.Import(ctx, map[string][2]string{"ghcr.io": {"u", "plain"}, "quay.io": {"q", v1}, "bad host": {"x", "y"}}); err != nil {
		t.Fatal(err)
	}
	if _, p, _ := s.Get("ghcr.io"); p != "plain" {
		t.Fatal("plain import")
	}
	if _, p, _ := s.Get("quay.io"); p != "from-v13" {
		t.Fatal("v1 import")
	}
	for h, row := range stored(t, db) {
		if !strings.HasPrefix(row[1], secrets.PrefixV2) {
			t.Fatalf("%s not re-encrypted as v2: %q", h, row[1])
		}
	}
	if len(stored(t, db)) != 2 {
		t.Fatal("invalid host imported")
	}
}
