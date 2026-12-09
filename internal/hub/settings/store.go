// Package settings owns the settings editable from the UI.
//
// Precedence for every editable setting:
//
//	saved in the UI  >  environment / env file  >  built-in default
//
// "Reset" deletes the saved value so the setting follows the env file (or
// default) again. Saved secrets are encrypted (see package secrets); a saved
// secret that can't be decrypted is kept as stored ("locked") so restoring
// the key recovers it, and an unreadable API key fails closed.
package settings

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
)

// Backend persists saved values. Values are JSON-compatible: numbers (as
// float64 or int), bools and strings; secrets arrive already encrypted.
type Backend interface {
	Load() (map[string]any, error)
	Save(map[string]any) error
	Location() string // shown on the Settings page as store_path
}

// ValidationError carries a message per invalid setting key.
type ValidationError struct{ Errors map[string]string }

func (e *ValidationError) Error() string {
	keys := make([]string, 0, len(e.Errors))
	for k := range e.Errors {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + ": " + e.Errors[k]
	}
	return strings.Join(parts, "; ")
}

// Change is a setting whose effective value changed.
type Change struct{ Old, New any }

// Options configures a Store.
type Options struct {
	Backend Backend
	Box     *secrets.Box
	// LookupEnv is os.LookupEnv in production.
	LookupEnv func(string) (string, bool)
	// Server holds the read-only values (HOST, PORT, LOG_FILE, DATA_DIR) as
	// the server actually uses them; ServerDefaults their defaults where
	// they aren't fixed in the table (DATA_DIR).
	Server         map[string]any
	ServerDefaults map[string]any
	Logger         *slog.Logger
}

// Store holds the effective settings.
type Store struct {
	opts Options
	log  *slog.Logger

	mu        sync.RWMutex
	base      map[string]any      // env value or default, per editable key
	fromEnv   map[string]bool     // editable keys set in the environment
	overrides map[string]any      // saved values (decrypted)
	locked    map[string]string   // saved secrets that can't be decrypted, as stored
	effective map[string]any      // resolved values
	hidden    map[string]struct{} // parsed HIDDEN_REPOSITORY
	closedKey string              // random API key used when the saved one is unreadable
}

// New builds a Store from the environment. Call Load to apply saved values.
func New(opts Options) *Store {
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.LookupEnv
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	s := &Store{opts: opts, log: opts.Logger}
	s.base, s.fromEnv = s.readEnv()
	s.overrides = map[string]any{}
	s.locked = map[string]string{}
	s.apply()
	return s
}

func (s *Store) getenv(key string) (string, bool) { return s.opts.LookupEnv(key) }

// readEnv mirrors v13's config.py: what the environment gives for each
// editable setting, falling back to the default.
func (s *Store) readEnv() (map[string]any, map[string]bool) {
	base := map[string]any{}
	fromEnv := map[string]bool{}
	for i := range All {
		st := &All[i]
		if !st.Editable {
			continue
		}
		raw, set := s.getenv(st.Key)
		// Numbers and switches fall back to the default when blank; text
		// settings take a blank env value literally.
		if set && (strings.TrimSpace(raw) != "" || (st.Kind != KindInt && st.Kind != KindBool)) {
			fromEnv[st.Key] = true
		}
		switch st.Kind {
		case KindInt:
			base[st.Key] = st.Default
			if v := strings.TrimSpace(raw); v != "" {
				if n, err := strconv.Atoi(v); err == nil {
					base[st.Key] = n
				} else {
					s.log.Warn("invalid env value, using default", "key", st.Key, "value", raw, "default", st.Default)
				}
			}
		case KindBool:
			def := st.Default
			if st.Key == "SMTP_USE_SSL" {
				def = base["SMTP_PORT"] == 465
			}
			base[st.Key] = def
			if v := strings.ToLower(strings.TrimSpace(raw)); v != "" {
				base[st.Key] = v == "1" || v == "true" || v == "yes" || v == "on"
			}
		default:
			if set {
				if st.Key == "APP_URL" {
					raw = strings.TrimRight(raw, "/")
				}
				base[st.Key] = raw
			} else {
				base[st.Key] = st.Default
			}
		}
	}
	return base, fromEnv
}

// Load reads the saved values, drops invalid entries, and applies them.
// Saved secrets still in plain text (older installs) are re-saved encrypted.
func (s *Store) Load() error {
	data, err := s.opts.Backend.Load()
	if err != nil {
		return err
	}
	overrides := map[string]any{}
	locked := map[string]string{}
	plaintext := false
	for key, value := range data {
		st, ok := Lookup(key)
		if !ok || !st.Editable {
			s.log.Warn("ignoring unknown or read-only saved setting", "key", key)
			continue
		}
		if str, isStr := value.(string); st.Kind == KindSecret && isStr {
			if str != "" && !secrets.IsEncrypted(str) {
				plaintext = true // saved before encryption existed
			}
			plain, err := s.opts.Box.Decrypt(str)
			if err != nil {
				locked[key] = str
				s.log.Warn("saved secret is kept but can't be used", "key", key, "error", err)
				continue
			}
			value = plain
		}
		v, err := Coerce(st, value)
		if err != nil {
			s.log.Warn("ignoring invalid saved setting", "key", key, "error", err)
			continue
		}
		overrides[key] = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overrides, s.locked = overrides, locked
	s.apply()
	if plaintext {
		if err := s.write(); err != nil {
			s.log.Warn("could not re-save settings with encrypted secrets", "error", err)
		} else {
			s.log.Info("encrypted the secrets stored in settings")
		}
	}
	if len(overrides) > 0 {
		s.log.Info("applied settings saved from the UI", "keys", sortedKeys(overrides))
	}
	return nil
}

// fallback is what key is when nothing is saved for it: the env value, else
// the default (SMTP_USE_SSL's default follows the effective port).
func (s *Store) fallback(key string, overrides map[string]any) any {
	if key == "SMTP_USE_SSL" && !s.fromEnv[key] {
		return resolve(s, "SMTP_PORT", overrides) == 465
	}
	return s.base[key]
}

func resolve(s *Store, key string, overrides map[string]any) any {
	if v, ok := overrides[key]; ok {
		return v
	}
	return s.fallback(key, overrides)
}

// Source tells where a setting's value comes from: "saved", "env" or
// "default".
func (s *Store) Source(key string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.source(key)
}

func (s *Store) source(key string) string {
	if _, ok := s.overrides[key]; ok {
		return "saved"
	}
	if s.fromEnv[key] {
		return "env"
	}
	return "default"
}

// apply recomputes the effective values. Callers hold mu (or own s).
func (s *Store) apply() {
	eff := map[string]any{}
	for i := range All {
		if All[i].Editable {
			eff[All[i].Key] = resolve(s, All[i].Key, s.overrides)
		}
	}
	s.effective = eff
	s.hidden = ParseHidden(eff["HIDDEN_REPOSITORY"].(string))
	s.closedKey = ""
	if _, lockedKey := s.locked["API_KEY"]; lockedKey && eff["API_KEY"] == "" {
		// A key was set but can't be read. Treating it as "no key" would
		// silently open the API to everyone, so refuse all requests instead.
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		s.closedKey = base64.RawURLEncoding.EncodeToString(b)
		s.log.Error("the saved API key can't be decrypted, so API requests are refused; " +
			"restore the encryption key, or set API_KEY in the environment, and restart")
	}
}

func (s *Store) write() error {
	stored := map[string]any{}
	for k, v := range s.locked {
		stored[k] = v
	}
	for k, v := range s.overrides {
		if st, _ := Lookup(k); st.Kind == KindSecret {
			enc, err := s.opts.Box.Encrypt(v.(string))
			if err != nil {
				return err
			}
			v = enc
		}
		stored[k] = v
	}
	return s.opts.Backend.Save(stored)
}

// Update validates, saves and applies values and resets. It returns the
// settings whose effective value changed. Invalid input is a
// *ValidationError and changes nothing.
func (s *Store) Update(values map[string]any, reset []string) (map[string]Change, error) {
	errs := map[string]string{}
	clean := map[string]any{}
	for key, value := range values {
		st, ok := Lookup(key)
		switch {
		case !ok:
			errs[key] = "Unknown setting."
		case !st.Editable:
			errs[key] = "Set this in the env file or docker-compose.yml, then restart."
		default:
			v, err := Coerce(st, value)
			if err != nil {
				errs[key] = err.Error()
			} else {
				clean[key] = v
			}
		}
	}
	for _, key := range reset {
		st, ok := Lookup(key)
		if !ok || !st.Editable {
			errs[key] = "Unknown or read-only setting."
		} else if _, both := values[key]; both {
			errs[key] = "Can't change and reset a setting at the same time."
		}
	}
	if len(errs) > 0 {
		return nil, &ValidationError{errs}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.effective

	overrides := map[string]any{}
	for k, v := range s.overrides {
		overrides[k] = v
	}
	for _, k := range reset {
		delete(overrides, k)
	}
	for k, v := range clean {
		overrides[k] = v
	}
	// A value equal to what the env file / default gives is not pinned: the
	// setting keeps following the env file.
	for k := range clean {
		if overrides[k] == s.fallback(k, overrides) {
			delete(overrides, k)
		}
	}

	prevOverrides, prevLocked := s.overrides, s.locked
	s.overrides = overrides
	// Only an explicit change or reset replaces an unreadable secret.
	locked := map[string]string{}
	resetSet := map[string]bool{}
	for _, k := range reset {
		resetSet[k] = true
	}
	for k, v := range s.locked {
		if _, changed := clean[k]; !changed && !resetSet[k] {
			locked[k] = v
		}
	}
	s.locked = locked
	if err := s.write(); err != nil {
		s.overrides, s.locked = prevOverrides, prevLocked
		return nil, err
	}
	s.apply()

	changed := map[string]Change{}
	for k, after := range s.effective {
		if before[k] != after {
			changed[k] = Change{Old: before[k], New: after}
		}
	}
	if len(changed) > 0 {
		s.log.Info("settings changed from the UI", "keys", sortedKeys(changed))
	}
	return changed, nil
}

// ── Effective values ──────────────────────────────────────────────────────

func (s *Store) get(key string) any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.effective[key]
	if !ok {
		panic(fmt.Sprintf("settings: %s is not an editable setting", key))
	}
	return v
}

// Int returns an int setting's effective value.
func (s *Store) Int(key string) int { return s.get(key).(int) }

// Bool returns a bool setting's effective value.
func (s *Store) Bool(key string) bool { return s.get(key).(bool) }

// String returns a text or secret setting's effective (decrypted) value.
func (s *Store) String(key string) string { return s.get(key).(string) }

// APIKey is the key /api requests must present, or "" when none is set.
// If the saved key can't be decrypted it is a random key nobody knows, so
// every request is refused rather than the API being left open.
func (s *Store) APIKey() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closedKey != "" {
		return s.closedKey
	}
	return s.effective["API_KEY"].(string)
}

// IsHidden reports whether a container or repository name is hidden.
func (s *Store) IsHidden(names ...string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, n := range names {
		if _, ok := s.hidden[strings.ToLower(n)]; ok {
			return true
		}
	}
	return false
}

// EmailConfigured: email is usable with a server and a recipient. Auth is
// optional (some relays don't need it).
func (s *Store) EmailConfigured() bool {
	return s.String("SMTP_HOST") != "" && s.String("EMAIL_TO") != ""
}

// ── View for GET /api/settings ────────────────────────────────────────────

// View is the GET /api/settings body.
type View struct {
	Settings  []map[string]any `json:"settings"`
	StorePath string           `json:"store_path"`
	EnvFile   *string          `json:"env_file"`
}

func intOrNil(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// View lists every setting with its value, default and source. Secrets are
// never returned, only whether they are set.
func (s *Store) View() View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]map[string]any, 0, len(All))
	for i := range All {
		st := &All[i]
		item := map[string]any{
			"key": st.Key, "label": st.Label, "group": st.Group, "kind": string(st.Kind),
			"help": st.Help, "editable": st.Editable, "placeholder": st.Placeholder,
			"min": intOrNil(st.Min), "max": intOrNil(st.Max),
		}
		if st.Editable {
			item["source"] = s.source(st.Key)
			// What "Reset" would give back: the env value or the default.
			item["fallback_source"] = "default"
			if s.fromEnv[st.Key] {
				item["fallback_source"] = "env"
			}
			fb := s.fallback(st.Key, s.overrides)
			if st.Kind == KindSecret {
				item["value"], item["default"], item["fallback"] = nil, nil, nil
				item["is_set"] = s.effective[st.Key] != ""
				item["fallback_is_set"] = fb != ""
			} else {
				def := st.Default
				if st.Key == "SMTP_USE_SSL" {
					def = s.effective["SMTP_PORT"] == 465
				}
				item["value"], item["default"], item["fallback"] = s.effective[st.Key], def, fb
			}
		} else {
			var value any = s.opts.Server[st.Key]
			if st.Key == "DOCKER_HOST" {
				value = nil
				if v, _ := s.getenv("DOCKER_HOST"); v != "" {
					value = v
				}
			}
			def := st.Default
			if d, ok := s.opts.ServerDefaults[st.Key]; ok {
				def = d
			}
			source := "default"
			if v, _ := s.getenv(st.Key); v != "" {
				source = "env"
			} else if st.Key == "DATA_DIR" {
				if v, _ := s.getenv("COMPOSE_DIR"); v != "" {
					source = "env"
				}
			}
			item["value"], item["default"], item["source"] = value, def, source
		}
		items = append(items, item)
	}
	v := View{Settings: items, StorePath: s.opts.Backend.Location()}
	if f, _ := s.getenv("DOCKRADAR_ENV_FILE"); f != "" {
		v.EnvFile = &f
	}
	return v
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
