package settings

// Ported from backend/tests/test_settings.py and the settings half of
// backend/tests/test_secrets.py (DockRadar v13).

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
)

type env map[string]string

func (e env) lookup(k string) (string, bool) { v, ok := e[k]; return v, ok }

type fixture struct {
	t    *testing.T
	dir  string
	path string
	env  env
	box  *secrets.Box
}

func newFixture(t *testing.T) *fixture {
	dir := t.TempDir()
	return &fixture{t: t, dir: dir, path: filepath.Join(dir, "settings.json"), env: env{},
		box: secrets.NewBox(dir, func(string) string { return "" })}
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func (f *fixture) store() *Store {
	f.t.Helper()
	s := New(Options{
		Backend: FileBackend{Path: f.path, Logger: quiet}, Box: f.box, LookupEnv: f.env.lookup,
		Server:         map[string]any{"HOST": "0.0.0.0", "PORT": 8086, "LOG_FILE": "dockradar.log", "DATA_DIR": "/data"},
		ServerDefaults: map[string]any{"DATA_DIR": "/data"},
		Logger:         quiet,
	})
	if err := s.Load(); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) write(v map[string]any) {
	f.t.Helper()
	data, _ := json.Marshal(v)
	if err := os.WriteFile(f.path, data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) file() map[string]any {
	f.t.Helper()
	data, err := os.ReadFile(f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// foreign encrypts with a key from another folder (one this store can't read).
func (f *fixture) foreign(v string) string {
	f.t.Helper()
	enc, err := secrets.NewBox(filepath.Join(f.dir, "other"), func(string) string { return "" }).Encrypt(v)
	if err != nil {
		f.t.Fatal(err)
	}
	return enc
}

func item(s *Store, key string) map[string]any {
	for _, it := range s.View().Settings {
		if it["key"] == key {
			return it
		}
	}
	panic("no setting " + key)
}

func mustUpdate(t *testing.T, s *Store, values map[string]any, reset ...string) map[string]Change {
	t.Helper()
	ch, err := s.Update(values, reset)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

// ── Defaults and sources ──

func TestDefaultsWhenNothingSet(t *testing.T) {
	s := newFixture(t).store()
	it := item(s, "SCAN_INTERVAL_HOURS")
	if it["value"] != 6 || it["default"] != 6 || it["source"] != "default" {
		t.Fatalf("%v", it)
	}
}

func TestEnvSource(t *testing.T) {
	f := newFixture(t)
	f.env["SCAN_INTERVAL_HOURS"] = "12"
	it := item(f.store(), "SCAN_INTERVAL_HOURS")
	if it["value"] != 12 || it["default"] != 6 || it["source"] != "env" {
		t.Fatalf("%v", it)
	}
}

func TestBadEnvNumberUsesDefault(t *testing.T) {
	f := newFixture(t)
	f.env["SMTP_PORT"] = "abc"
	if got := f.store().Int("SMTP_PORT"); got != 587 {
		t.Fatalf("SMTP_PORT = %d", got)
	}
}

func TestReadOnlyServerSettings(t *testing.T) {
	s := newFixture(t).store()
	port := item(s, "PORT")
	if port["editable"] != false || port["value"] != 8086 {
		t.Fatalf("%v", port)
	}
	_, err := s.Update(map[string]any{"PORT": 9000}, nil)
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Errors["PORT"] == "" {
		t.Fatalf("want validation error on PORT, got %v", err)
	}
}

// ── Update ──

func TestSavedValueWinsAndPersists(t *testing.T) {
	f := newFixture(t)
	f.env["SCAN_INTERVAL_HOURS"] = "12"
	s := f.store()
	ch := mustUpdate(t, s, map[string]any{"SCAN_INTERVAL_HOURS": float64(2)})
	if !reflect.DeepEqual(ch, map[string]Change{"SCAN_INTERVAL_HOURS": {12, 2}}) {
		t.Fatalf("changed = %v", ch)
	}
	if s.Int("SCAN_INTERVAL_HOURS") != 2 || item(s, "SCAN_INTERVAL_HOURS")["source"] != "saved" {
		t.Fatal("saved value not applied")
	}
	if !reflect.DeepEqual(f.file(), map[string]any{"SCAN_INTERVAL_HOURS": float64(2)}) {
		t.Fatalf("file = %v", f.file())
	}
	if f.store().Int("SCAN_INTERVAL_HOURS") != 2 { // a restart loads it on top of env
		t.Fatal("saved value lost on reload")
	}
}

func TestResetFollowsEnvAgain(t *testing.T) {
	f := newFixture(t)
	f.env["SCAN_INTERVAL_HOURS"] = "12"
	s := f.store()
	mustUpdate(t, s, map[string]any{"SCAN_INTERVAL_HOURS": 2})
	mustUpdate(t, s, nil, "SCAN_INTERVAL_HOURS")
	if s.Int("SCAN_INTERVAL_HOURS") != 12 || item(s, "SCAN_INTERVAL_HOURS")["source"] != "env" {
		t.Fatal("reset didn't return to env value")
	}
}

func TestValueEqualToFallbackIsNotPinned(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustUpdate(t, s, map[string]any{"SCAN_INTERVAL_HOURS": 6})
	if item(s, "SCAN_INTERVAL_HOURS")["source"] != "default" || len(f.file()) != 0 {
		t.Fatalf("pinned: %v", f.file())
	}
}

func TestStringNumbersAccepted(t *testing.T) {
	s := newFixture(t).store()
	mustUpdate(t, s, map[string]any{"SMTP_PORT": "2525"})
	if s.Int("SMTP_PORT") != 2525 {
		t.Fatal("string number not accepted")
	}
}

func TestInvalidValuesRejected(t *testing.T) {
	cases := []struct {
		key   string
		value any
	}{
		{"SCAN_INTERVAL_HOURS", 0},
		{"SCAN_INTERVAL_HOURS", "abc"},
		{"SCAN_INTERVAL_HOURS", true},
		{"SCAN_INTERVAL_HOURS", 2.5},
		{"SCAN_INTERVAL_HOURS", nil},
		{"SMTP_PORT", 70000},
		{"EMAIL_TO", "not-an-email"},
		{"EMAIL_TO", "a@b@c"},
		{"EMAIL_FROM", ""},
		{"APP_URL", "ftp://host"},
		{"SMTP_HOST", "smtp example.com"},
		{"SMTP_STARTTLS", "yes"},
		{"API_KEY", "short"},
		{"API_KEY", "has a space"},
		{"SMTP_PASSWORD", "line1\nline2"},
		{"SMTP_USER", 5},
		{"NOT_A_SETTING", "x"},
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.store().Update(map[string]any{c.key: c.value}, nil)
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Errors[c.key] == "" {
				t.Fatalf("%v: want validation error, got %v", c.value, err)
			}
			if _, err := os.Stat(f.path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid update wrote the file")
			}
		})
	}
}

func TestInvalidBatchSavesNothing(t *testing.T) {
	s := newFixture(t).store()
	if _, err := s.Update(map[string]any{"SCAN_INTERVAL_HOURS": 3, "SMTP_PORT": 0}, nil); err == nil {
		t.Fatal("want error")
	}
	if s.Int("SCAN_INTERVAL_HOURS") != 6 {
		t.Fatal("part of an invalid batch was applied")
	}
}

func TestChangeAndResetSameKey(t *testing.T) {
	s := newFixture(t).store()
	_, err := s.Update(map[string]any{"SMTP_PORT": 25}, []string{"SMTP_PORT"})
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Errors["SMTP_PORT"] == "" {
		t.Fatalf("got %v", err)
	}
}

func TestNormalisesText(t *testing.T) {
	s := newFixture(t).store()
	mustUpdate(t, s, map[string]any{
		"HIDDEN_REPOSITORY": " Portainer ,, my-db \r\n\nsiam-backend-1\n",
		"APP_URL":           "http://10.0.0.5:8086/",
		"EMAIL_TO":          "  me@example.com ",
	})
	if got := s.String("HIDDEN_REPOSITORY"); got != "Portainer, my-db, siam-backend-1" {
		t.Fatalf("HIDDEN_REPOSITORY = %q", got)
	}
	if !s.IsHidden("PORTAINER") || !s.IsHidden("x", "my-db") || !s.IsHidden("siam-backend-1") || s.IsHidden("other") {
		t.Fatal("IsHidden wrong")
	}
	if s.String("APP_URL") != "http://10.0.0.5:8086" || s.String("EMAIL_TO") != "me@example.com" {
		t.Fatal("not normalised")
	}
}

// ── Secrets ──

func TestSecretNeverReturned(t *testing.T) {
	s := newFixture(t).store()
	mustUpdate(t, s, map[string]any{"SMTP_PASSWORD": "hunter2!", "API_KEY": "abcdefgh12"})
	for _, k := range []string{"SMTP_PASSWORD", "API_KEY"} {
		it := item(s, k)
		if it["value"] != nil || it["is_set"] != true {
			t.Fatalf("%s: %v", k, it)
		}
	}
	data, _ := json.Marshal(s.View())
	if strings.Contains(string(data), "hunter2") {
		t.Fatal("secret leaked into view")
	}
	if s.String("SMTP_PASSWORD") != "hunter2!" || s.APIKey() != "abcdefgh12" {
		t.Fatal("in-memory secret wrong")
	}
}

func TestSecretCanBeClearedOverEnv(t *testing.T) {
	f := newFixture(t)
	f.env["SMTP_PASSWORD"] = "from-env"
	s := f.store()
	mustUpdate(t, s, map[string]any{"SMTP_PASSWORD": ""})
	it := item(s, "SMTP_PASSWORD")
	if s.String("SMTP_PASSWORD") != "" || it["is_set"] != false || it["source"] != "saved" || it["fallback_is_set"] != true {
		t.Fatalf("%v", it)
	}
}

func TestFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	f := newFixture(t)
	mustUpdate(t, f.store(), map[string]any{"API_KEY": "abcdefgh12"})
	st, _ := os.Stat(f.path)
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestSecretsEncryptedInFile(t *testing.T) {
	f := newFixture(t)
	mustUpdate(t, f.store(), map[string]any{"SMTP_PASSWORD": "hunter2!", "API_KEY": "abcdefgh12", "SMTP_USER": "me@x.com"})
	raw := f.file()
	if !strings.HasPrefix(raw["SMTP_PASSWORD"].(string), secrets.PrefixV2) ||
		!strings.HasPrefix(raw["API_KEY"].(string), secrets.PrefixV2) || raw["SMTP_USER"] != "me@x.com" {
		t.Fatalf("file = %v", raw)
	}
	again := f.store()
	if again.String("SMTP_PASSWORD") != "hunter2!" || again.APIKey() != "abcdefgh12" {
		t.Fatal("secrets not read back")
	}
}

func TestPlaintextFileIsMigrated(t *testing.T) {
	f := newFixture(t)
	f.write(map[string]any{"SMTP_PASSWORD": "old-plain", "SCAN_INTERVAL_HOURS": 2})
	s := f.store()
	if s.String("SMTP_PASSWORD") != "old-plain" {
		t.Fatal("plaintext secret not read")
	}
	raw := f.file()
	if !secrets.IsEncrypted(raw["SMTP_PASSWORD"].(string)) || raw["SCAN_INTERVAL_HOURS"] != float64(2) {
		t.Fatalf("file = %v", raw)
	}
}

func TestV13EncryptedValuesRead(t *testing.T) {
	f := newFixture(t)
	v1, err := f.box.EncryptV1("from-v13")
	if err != nil {
		t.Fatal(err)
	}
	f.write(map[string]any{"SMTP_PASSWORD": v1})
	if got := f.store().String("SMTP_PASSWORD"); got != "from-v13" {
		t.Fatalf("SMTP_PASSWORD = %q", got)
	}
}

func TestUndecryptableSecretIsDroppedNotFatal(t *testing.T) {
	f := newFixture(t)
	f.write(map[string]any{"SMTP_PASSWORD": f.foreign("lost"), "SCAN_INTERVAL_HOURS": 3})
	s := f.store()
	if s.String("SMTP_PASSWORD") != "" || s.Int("SCAN_INTERVAL_HOURS") != 3 {
		t.Fatal("wrong values after unreadable secret")
	}
}

func TestUnreadableSecretSurvivesUnrelatedSaves(t *testing.T) {
	f := newFixture(t)
	foreign := f.foreign("lost")
	f.write(map[string]any{"SMTP_PASSWORD": foreign})
	s := f.store()
	mustUpdate(t, s, map[string]any{"SCAN_INTERVAL_HOURS": 3})
	if !reflect.DeepEqual(f.file(), map[string]any{"SMTP_PASSWORD": foreign, "SCAN_INTERVAL_HOURS": float64(3)}) {
		t.Fatalf("file = %v", f.file())
	}
	mustUpdate(t, s, map[string]any{"SMTP_PASSWORD": "new"})
	if f.file()["SMTP_PASSWORD"] == foreign || s.String("SMTP_PASSWORD") != "new" {
		t.Fatal("explicit change didn't replace the locked secret")
	}
}

func TestUnreadableSecretCanBeCleared(t *testing.T) {
	for name, change := range map[string]func(*Store) error{
		"empty value": func(s *Store) error { _, err := s.Update(map[string]any{"SMTP_PASSWORD": ""}, nil); return err },
		"reset":       func(s *Store) error { _, err := s.Update(nil, []string{"SMTP_PASSWORD"}); return err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.write(map[string]any{"SMTP_PASSWORD": f.foreign("lost")})
			if err := change(f.store()); err != nil {
				t.Fatal(err)
			}
			if len(f.file()) != 0 {
				t.Fatalf("file = %v", f.file())
			}
		})
	}
}

func TestUnreadableAPIKeyFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.write(map[string]any{"API_KEY": f.foreign("abcdefgh12")})
	s := f.store()
	if k := s.APIKey(); k == "" || k == "abcdefgh12" {
		t.Fatalf("APIKey = %q; want a random key", k)
	}
	mustUpdate(t, s, map[string]any{"SCAN_INTERVAL_HOURS": 3})
	if s.APIKey() == "" {
		t.Fatal("API opened after an unrelated save")
	}
}

func TestUnreadableAPIKeyFallsBackToEnv(t *testing.T) {
	f := newFixture(t)
	f.env["API_KEY"] = "from-the-env"
	f.write(map[string]any{"API_KEY": f.foreign("abcdefgh12")})
	if got := f.store().APIKey(); got != "from-the-env" {
		t.Fatalf("APIKey = %q", got)
	}
}

func TestCorruptKeyFileIsNotFatalOrOverwritten(t *testing.T) {
	f := newFixture(t)
	keyPath := filepath.Join(f.dir, secrets.KeyFilename)
	if err := os.WriteFile(keyPath, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	foreign := f.foreign("lost")
	f.write(map[string]any{"SMTP_PASSWORD": foreign})
	s := f.store()
	var ke *secrets.KeyError
	if _, err := s.Update(map[string]any{"SMTP_PASSWORD": "new"}, nil); !errors.As(err, &ke) {
		t.Fatalf("want KeyError, got %v", err)
	}
	if !reflect.DeepEqual(f.file(), map[string]any{"SMTP_PASSWORD": foreign}) {
		t.Fatalf("file = %v", f.file())
	}
	if data, _ := os.ReadFile(keyPath); string(data) != "garbage" {
		t.Fatal("key file overwritten")
	}
	// The failed save left the locked secret in place for later saves.
	mustUpdate(t, s, map[string]any{"SCAN_INTERVAL_HOURS": 3})
	if f.file()["SMTP_PASSWORD"] != foreign {
		t.Fatal("locked secret lost after a failed save")
	}
}

// ── SMTP SSL default ──

func TestSSLFollowsPortUntilSet(t *testing.T) {
	s := newFixture(t).store()
	mustUpdate(t, s, map[string]any{"SMTP_PORT": 465})
	if !s.Bool("SMTP_USE_SSL") || item(s, "SMTP_USE_SSL")["source"] != "default" {
		t.Fatal("SSL didn't follow port 465")
	}
	mustUpdate(t, s, map[string]any{"SMTP_USE_SSL": false})
	if s.Bool("SMTP_USE_SSL") || item(s, "SMTP_USE_SSL")["source"] != "saved" {
		t.Fatal("explicit SSL off not saved")
	}
}

func TestSSLMatchingPortDefaultNotPinned(t *testing.T) {
	s := newFixture(t).store()
	mustUpdate(t, s, map[string]any{"SMTP_PORT": 465, "SMTP_USE_SSL": true})
	if item(s, "SMTP_USE_SSL")["source"] != "default" {
		t.Fatal("SSL pinned although it matches the port default")
	}
}

func TestSSLEnvDefaultFollowsEnvPort(t *testing.T) {
	f := newFixture(t)
	f.env["SMTP_PORT"] = "465"
	if !f.store().Bool("SMTP_USE_SSL") {
		t.Fatal("SMTP_USE_SSL should default on for env port 465")
	}
}

// ── Load ──

func TestBadEntriesInFileAreIgnored(t *testing.T) {
	f := newFixture(t)
	f.write(map[string]any{"SCAN_INTERVAL_HOURS": 3, "SMTP_PORT": -1, "PORT": 1, "BOGUS": 1})
	s := f.store()
	if s.Int("SCAN_INTERVAL_HOURS") != 3 || s.Int("SMTP_PORT") != 587 || item(s, "PORT")["value"] != 8086 {
		t.Fatal("bad entries not ignored")
	}
}

func TestCorruptFileIgnored(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if item(f.store(), "SCAN_INTERVAL_HOURS")["value"] != 6 {
		t.Fatal("corrupt file not ignored")
	}
}

// ── View shape ──

func TestViewShape(t *testing.T) {
	f := newFixture(t)
	f.env["DOCKRADAR_ENV_FILE"] = "/etc/dockradar/dockradar.env"
	f.env["DOCKER_HOST"] = "unix:///var/run/docker.sock"
	v := f.store().View()
	if v.StorePath != f.path || v.EnvFile == nil || *v.EnvFile != "/etc/dockradar/dockradar.env" {
		t.Fatalf("view = %+v", v)
	}
	if len(v.Settings) != len(All) {
		t.Fatal("not every setting listed")
	}
	for _, it := range v.Settings {
		for _, k := range []string{"key", "label", "group", "kind", "help", "editable", "placeholder", "min", "max", "value", "default", "source"} {
			if _, ok := it[k]; !ok {
				t.Errorf("%s: missing %q", it["key"], k)
			}
		}
		if it["editable"] == true {
			if _, ok := it["fallback_source"]; !ok {
				t.Errorf("%s: missing fallback_source", it["key"])
			}
		}
	}
	if dh := item(f.store(), "DOCKER_HOST"); dh["value"] != "unix:///var/run/docker.sock" || dh["source"] != "env" {
		t.Fatalf("DOCKER_HOST = %v", dh)
	}
	if dd := item(f.store(), "DATA_DIR"); dd["value"] != "/data" || dd["source"] != "default" {
		t.Fatalf("DATA_DIR = %v", dd)
	}
}
