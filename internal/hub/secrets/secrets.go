// Package secrets encrypts the secrets the hub stores (SMTP password, API
// key, registry tokens, the hub signing key).
//
// New values are written as "enc:v2:<base64url(nonce|ciphertext)>" using
// AES-256-GCM. Values written by DockRadar v13 ("enc:v1:<fernet token>")
// are still read, so an upgraded install keeps its secrets.
//
// Both formats come from the same 32-byte key material, taken from, in order:
//  1. DOCKRADAR_SECRET_KEY: a Fernet key, or any passphrase (the key is then
//     sha256(passphrase), exactly as v13 derived it).
//  2. <data folder>/secret.key: a Fernet key, created on first encrypt with
//     owner-only permissions.
//
// The v2 AES key is HKDF-SHA256 of that material, so the same secret.key /
// DOCKRADAR_SECRET_KEY keeps working across the upgrade.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/fsutil"
)

const (
	PrefixV1    = "enc:v1:"
	PrefixV2    = "enc:v2:"
	KeyEnv      = "DOCKRADAR_SECRET_KEY"
	KeyFilename = "secret.key"

	hkdfInfo = "dockradar secrets enc:v2"
)

// DecryptError means a stored secret can't be decrypted (wrong or lost key).
type DecryptError struct{ Err error }

func (e *DecryptError) Error() string {
	return "can't be decrypted - the encryption key changed or was lost " +
		"(set " + KeyEnv + " back, or restore " + KeyFilename + ", or enter it again)"
}

func (e *DecryptError) Unwrap() error { return e.Err }

// KeyError means the encryption key can't be read, so nothing can be saved.
type KeyError struct{ Err error }

func (e *KeyError) Error() string { return e.Err.Error() }
func (e *KeyError) Unwrap() error { return e.Err }

// IsEncrypted reports whether a stored value is an encrypted secret.
func IsEncrypted(v string) bool {
	return strings.HasPrefix(v, PrefixV1) || strings.HasPrefix(v, PrefixV2)
}

// Box encrypts and decrypts secrets with the data folder's key.
type Box struct {
	dataDir string
	getenv  func(string) string

	mu   sync.Mutex
	raw  []byte // 32-byte key material (also the v1 Fernet key)
	aead cipher.AEAD
}

// NewBox returns a Box for dataDir. getenv is os.Getenv in production; tests
// pass their own.
func NewBox(dataDir string, getenv func(string) string) *Box {
	if getenv == nil {
		getenv = os.Getenv
	}
	return &Box{dataDir: dataDir, getenv: getenv}
}

// KeySource is "env" when DOCKRADAR_SECRET_KEY is set, else "file".
func (b *Box) KeySource() string {
	if strings.TrimSpace(b.getenv(KeyEnv)) != "" {
		return "env"
	}
	return "file"
}

// KeyPath is the key file used when DOCKRADAR_SECRET_KEY isn't set.
func (b *Box) KeyPath() string { return filepath.Join(b.dataDir, KeyFilename) }

// keyFromEnv turns DOCKRADAR_SECRET_KEY into key material the way v13 did.
func keyFromEnv(raw string) []byte {
	raw = strings.TrimSpace(raw)
	if key, err := parseFernetKey(raw); err == nil {
		return key
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func (b *Box) loadKeyFile(create bool) ([]byte, error) {
	path := b.KeyPath()
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		key, perr := parseFernetKey(string(data))
		if perr != nil {
			// A corrupt key file is never overwritten: it may be fixable.
			return nil, &KeyError{fmt.Errorf("can't use the encryption key %s: %v", path, perr)}
		}
		return key, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, &KeyError{fmt.Errorf("can't use the encryption key %s: %v", path, err)}
	case !create:
		// Making a new key can't help decrypt anything.
		return nil, &KeyError{fmt.Errorf("%s is missing", path)}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// Same format as v13 (Fernet.generate_key), so a downgrade can still read it.
	enc := base64.URLEncoding.EncodeToString(key)
	if err := fsutil.WriteFileAtomic(path, []byte(enc), 0o600); err != nil {
		return nil, &KeyError{fmt.Errorf("can't create the encryption key %s: %v", path, err)}
	}
	return key, nil
}

func (b *Box) keys(create bool) ([]byte, cipher.AEAD, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.aead != nil {
		return b.raw, b.aead, nil
	}
	var raw []byte
	if env := b.getenv(KeyEnv); strings.TrimSpace(env) != "" {
		raw = keyFromEnv(env)
	} else {
		var err error
		if raw, err = b.loadKeyFile(create); err != nil {
			return nil, nil, err
		}
	}
	aesKey, err := hkdf.Key(sha256.New, raw, nil, hkdfInfo, 32)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	b.raw, b.aead = raw, aead
	return raw, aead, nil
}

// Encrypt encrypts a secret as enc:v2. Empty and already-encrypted values
// are returned unchanged. A *KeyError means no key could be read or created.
func (b *Box) Encrypt(value string) (string, error) {
	if value == "" || IsEncrypted(value) {
		return value, nil
	}
	_, aead, err := b.keys(true)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+len(value)+aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(value), nil)
	return PrefixV2 + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// EncryptV1 writes a v13-format (Fernet) value. Only for tests and tooling:
// the hub itself always writes enc:v2.
func (b *Box) EncryptV1(value string) (string, error) {
	raw, _, err := b.keys(true)
	if err != nil {
		return "", err
	}
	tok, err := fernetEncrypt(raw, []byte(value), time.Now())
	if err != nil {
		return "", err
	}
	return PrefixV1 + tok, nil
}

// Decrypt decrypts a stored value. Plain-text values (saved before
// encryption existed) pass through. Any failure is a *DecryptError.
func (b *Box) Decrypt(value string) (string, error) {
	if !IsEncrypted(value) {
		return value, nil
	}
	raw, aead, err := b.keys(false)
	if err != nil {
		return "", &DecryptError{err}
	}
	if tok, ok := strings.CutPrefix(value, PrefixV1); ok {
		plain, err := fernetDecrypt(raw, tok)
		if err != nil {
			return "", &DecryptError{err}
		}
		return string(plain), nil
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(value, PrefixV2))
	if err != nil || len(data) < aead.NonceSize() {
		return "", &DecryptError{errors.New("malformed enc:v2 value")}
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], nil)
	if err != nil {
		return "", &DecryptError{err}
	}
	return string(plain), nil
}
