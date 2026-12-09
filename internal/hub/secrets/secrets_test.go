package secrets

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func envWith(key string) func(string) string {
	return func(k string) string {
		if k == KeyEnv {
			return key
		}
		return ""
	}
}

func mustEncrypt(t *testing.T, b *Box, v string) string {
	t.Helper()
	enc, err := b.Encrypt(v)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestRoundTripAndPrefix(t *testing.T) {
	b := NewBox(t.TempDir(), noEnv)
	enc := mustEncrypt(t, b, "ghp_secret")
	if !strings.HasPrefix(enc, PrefixV2) || strings.Contains(enc, "ghp_secret") {
		t.Fatalf("bad ciphertext %q", enc)
	}
	if got, err := b.Decrypt(enc); err != nil || got != "ghp_secret" {
		t.Fatalf("Decrypt = %q, %v", got, err)
	}
	if again := mustEncrypt(t, b, "ghp_secret"); again == enc {
		t.Fatal("two encryptions of the same value must differ (random nonce)")
	}
}

func TestEmptyEncryptedAndPlaintextPassThrough(t *testing.T) {
	b := NewBox(t.TempDir(), noEnv)
	if got := mustEncrypt(t, b, ""); got != "" {
		t.Fatalf("Encrypt(\"\") = %q", got)
	}
	enc := mustEncrypt(t, b, "x")
	if got := mustEncrypt(t, b, enc); got != enc {
		t.Fatal("already-encrypted value was encrypted again")
	}
	if got, err := b.Decrypt("legacy-plain"); err != nil || got != "legacy-plain" {
		t.Fatalf("Decrypt(plain) = %q, %v", got, err)
	}
}

func TestKeyFileCreatedPrivateAndReused(t *testing.T) {
	dir := t.TempDir()
	enc := mustEncrypt(t, NewBox(dir, noEnv), "x")
	st, err := os.Stat(filepath.Join(dir, KeyFilename))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v", st.Mode().Perm())
	}
	if got, err := NewBox(dir, noEnv).Decrypt(enc); err != nil || got != "x" {
		t.Fatalf("new box, same key: %q, %v", got, err)
	}
}

func TestDecryptDoesNotCreateKey(t *testing.T) {
	dir := t.TempDir()
	foreign := mustEncrypt(t, NewBox(t.TempDir(), noEnv), "lost")
	_, err := NewBox(dir, noEnv).Decrypt(foreign)
	var de *DecryptError
	if !errors.As(err, &de) {
		t.Fatalf("want DecryptError, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("decrypting must not create a key file")
	}
}

func TestWrongKeyFails(t *testing.T) {
	enc := mustEncrypt(t, NewBox(t.TempDir(), noEnv), "x")
	other := NewBox(t.TempDir(), noEnv)
	mustEncrypt(t, other, "make a key")
	var de *DecryptError
	if _, err := other.Decrypt(enc); !errors.As(err, &de) {
		t.Fatalf("want DecryptError, got %v", err)
	}
}

func TestTamperedValueFails(t *testing.T) {
	b := NewBox(t.TempDir(), noEnv)
	enc := mustEncrypt(t, b, "secret")
	bad := enc[:len(enc)-2] + "AA"
	if bad == enc {
		bad = enc[:len(enc)-2] + "BB"
	}
	if _, err := b.Decrypt(bad); err == nil {
		t.Fatal("tampered value decrypted")
	}
}

func TestEnvKeyUsedInsteadOfFile(t *testing.T) {
	dir := t.TempDir()
	env := envWith("a long passphrase from the environment")
	enc := mustEncrypt(t, NewBox(dir, env), "x")
	if _, err := os.Stat(filepath.Join(dir, KeyFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("key file created although the env key is set")
	}
	if got, err := NewBox(t.TempDir(), env).Decrypt(enc); err != nil || got != "x" {
		t.Fatalf("other folder, same env key: %q, %v", got, err)
	}
	if NewBox(dir, env).KeySource() != "env" || NewBox(dir, noEnv).KeySource() != "file" {
		t.Fatal("KeySource wrong")
	}
}

func TestCorruptKeyFileNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, KeyFilename)
	if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ke *KeyError
	if _, err := NewBox(dir, noEnv).Encrypt("x"); !errors.As(err, &ke) {
		t.Fatalf("want KeyError, got %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "garbage" {
		t.Fatal("corrupt key file was overwritten")
	}
}

func TestV1RoundTripInGo(t *testing.T) {
	b := NewBox(t.TempDir(), noEnv)
	enc, err := b.EncryptV1("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Decrypt(enc); err != nil || got != "legacy" {
		t.Fatalf("Decrypt(v1) = %q, %v", got, err)
	}
}

// v1_vectors.json was produced by v13's Python SecretBox
// (testdata/gen_v1_vectors.py). Every value must decrypt in Go.
func TestDecryptsV13Values(t *testing.T) {
	raw, err := os.ReadFile("testdata/v1_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	type vec struct{ Plain, Enc string }
	var v struct {
		KeyFile struct {
			SecretKey string `json:"secret_key"`
			Values    []vec
		} `json:"key_file"`
		EnvPassphrase struct {
			Env    string
			Values []vec
		} `json:"env_passphrase"`
		EnvFernetKey struct {
			Env    string
			Values []vec
		} `json:"env_fernet_key"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}

	check := func(name string, b *Box, vals []vec) {
		t.Helper()
		if len(vals) == 0 {
			t.Fatalf("%s: no vectors", name)
		}
		for _, x := range vals {
			got, err := b.Decrypt(x.Enc)
			if err != nil || got != x.Plain {
				t.Errorf("%s: Decrypt(%q) = %q, %v; want %q", name, x.Enc, got, err, x.Plain)
			}
		}
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, KeyFilename), []byte(v.KeyFile.SecretKey), 0o600); err != nil {
		t.Fatal(err)
	}
	fileBox := NewBox(dir, noEnv)
	check("key file", fileBox, v.KeyFile.Values)
	check("env passphrase", NewBox(t.TempDir(), envWith(v.EnvPassphrase.Env)), v.EnvPassphrase.Values)
	check("env fernet key", NewBox(t.TempDir(), envWith(v.EnvFernetKey.Env)), v.EnvFernetKey.Values)

	// After the upgrade the same key file encrypts new (v2) values.
	enc := mustEncrypt(t, fileBox, "new")
	if got, err := NewBox(dir, noEnv).Decrypt(enc); err != nil || got != "new" {
		t.Fatalf("v2 with v13 key file: %q, %v", got, err)
	}
}
