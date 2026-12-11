// Package redact masks secrets in text that DockRadar shows or sends:
// container log lines, update and compose progress, and error messages.
//
// Two layers work together:
//   - String masks secrets recognisable by their shape (KEY=value pairs with
//     a sensitive key, credentials in URLs, bearer tokens, well-known token
//     formats, private-key blocks). It needs no context, so the hub uses it
//     on everything that reaches the UI or an API.
//   - A Redactor also masks known secret values (a container's sensitive
//     environment values, registry passwords), wherever they appear. The
//     agent builds one per command because only it can see those values.
//
// Redaction is idempotent: masking masked text changes nothing.
package redact

import (
	"regexp"
	"sort"
	"strings"
)

// Mask replaces every secret.
const Mask = "[*****]"

// minValueLen is the shortest known value a Redactor masks: shorter ones
// ("1", "on", "dev") would mask ordinary words all over the output.
const minValueLen = 4

// sensitiveKey matches names of keys that hold secrets.
var sensitiveKey = regexp.MustCompile(`(?i)(passw(or)?d|passphrase|secret|token|api[_.-]?key|apikey|access[_.-]?key|private[_.-]?key|signing[_.-]?key|encryption[_.-]?key|master[_.-]?key|credential|auth|cookie|session[_.-]?(id|key)|dsn|connection[_.-]?string|conn[_.-]?str|license[_.-]?key|webhook[_.-]?url|salt)`)

// IsSensitiveKey reports whether an environment variable or config key
// name looks like it holds a secret.
func IsSensitiveKey(key string) bool { return sensitiveKey.MatchString(key) }

type rule struct {
	re   *regexp.Regexp
	repl func(m []string) string
}

var rules = []rule{
	// PEM private keys: mask from the BEGIN marker to the END marker, or to
	// the end of the text when the block is split across log lines.
	{regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?s:.*?)(-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`),
		func([]string) string { return Mask }},
	// Credentials in URLs: scheme://user:password@host
	{regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)([^/\s:@'"]*):([^/\s@'"]+)@`),
		func(m []string) string { return m[1] + m[2] + ":" + Mask + "@" }},
	// Secrets carried in well-known webhook / bot URLs.
	{regexp.MustCompile(`(api\.telegram\.org/bot)[^/\s"']+`),
		func(m []string) string { return m[1] + Mask }},
	{regexp.MustCompile(`(hooks\.slack\.com/(?:services|workflows|triggers)/)[^\s"'?]+`),
		func(m []string) string { return m[1] + Mask }},
	{regexp.MustCompile(`(discord(?:app)?\.com/api/webhooks/[0-9]+/)[^\s"'/?]+`),
		func(m []string) string { return m[1] + Mask }},
	// Command-line flags: --password xyz, --token 'xyz', --hub-key xyz.
	{regexp.MustCompile(`(?i)(--[a-z0-9\-]*(?:passw(?:or)?d|token|secret|api-?key|access-key|hub-key|private-key)[a-z0-9\-]*)(\s+)('[^']*'|"[^"]*"|[^\s'"-][^\s'"]*)`),
		func(m []string) string {
			if !looksSecret(strings.Trim(m[3], `"'`)) {
				return m[0]
			}
			return m[1] + m[2] + Mask
		}},
	// Authorization headers and bare bearer/basic tokens.
	// The token must hold a digit, so prose ("basic authentication") stays.
	{regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)([A-Za-z0-9._~+/=\-]{8,})`),
		func(m []string) string {
			if strings.IndexAny(m[3], "0123456789") < 0 {
				return m[0]
			}
			return m[1] + m[2] + Mask
		}},
	// Well-known token formats.
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`), // JWT
		func([]string) string { return Mask }},
	{regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}|glpat-[A-Za-z0-9_\-]{20,}|dckr_pat_[A-Za-z0-9_\-]{20,}|xox[abprs]-[A-Za-z0-9\-]{10,}|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}|AIza[0-9A-Za-z_\-]{35}|sk_(live|test)_[0-9A-Za-z]{16,}|rk_(live|test)_[0-9A-Za-z]{16,}|sk-(ant-)?[A-Za-z0-9_\-]{20,}|npm_[A-Za-z0-9]{36})`),
		func([]string) string { return Mask }},
	// KEY=value, KEY: value, "key": "value" where the key looks sensitive.
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:passw(?:or)?d|passphrase|secret|token|api[_.\-]?key|apikey|access[_.\-]?key|private[_.\-]?key|signing[_.\-]?key|encryption[_.\-]?key|master[_.\-]?key|credentials?|auth(?:orization)?|cookie|session[_.\-]?(?:id|key)|dsn|connection[_.\-]?string|license[_.\-]?key|signature|sig|x-amz-security-token|x-goog-signature)[A-Za-z0-9_.\-]*)(["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&"'}\]]+)`),
		func(m []string) string {
			v := m[3]
			inner := strings.Trim(v, `"'`)
			if !looksSecret(inner) {
				return m[0]
			}
			q := ""
			if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
				q = v[:1]
			}
			return m[1] + m[2] + q + Mask + q
		}},
}

// looksSecret tells a value worth masking from an obvious non-secret
// (empty, a flag, a small number, a placeholder, or already masked).
func looksSecret(v string) bool {
	if v == "" || strings.Contains(v, "[*****") {
		return false
	}
	switch strings.ToLower(v) {
	case "bearer", "basic", "true", "false", "yes", "no", "on", "off", "null", "nil", "none", "<nil>", "required", "missing", "invalid", "set", "unset", "***", "****", "*****":
		return false
	}
	if len(v) <= 4 && strings.Trim(v, "0123456789") == "" {
		return false
	}
	return true
}

// String masks secrets recognisable by their shape.
func String(s string) string {
	if s == "" {
		return s
	}
	for _, r := range rules {
		s = r.re.ReplaceAllStringFunc(s, func(match string) string {
			return r.repl(r.re.FindStringSubmatch(match))
		})
	}
	return s
}

// Redactor masks known secret values as well as secret shapes.
// The zero value and nil are usable and behave like String.
type Redactor struct {
	values []string // longest first, so a value inside another is masked whole
}

// New returns a Redactor for the given secret values. Values shorter than
// four characters are ignored.
func New(values ...string) *Redactor {
	r := &Redactor{}
	r.Add(values...)
	return r
}

// Add registers more secret values.
func (r *Redactor) Add(values ...string) {
	seen := make(map[string]bool, len(r.values))
	for _, v := range r.values {
		seen[v] = true
	}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < minValueLen || seen[v] || !looksSecret(v) {
			continue
		}
		seen[v] = true
		r.values = append(r.values, v)
	}
	sort.Slice(r.values, func(i, j int) bool { return len(r.values[i]) > len(r.values[j]) })
}

// AddEnv registers the values of the sensitive variables in a container's
// environment ("KEY=value" entries).
func (r *Redactor) AddEnv(env []string) {
	for _, e := range env {
		k, v, ok := strings.Cut(e, "=")
		if ok && IsSensitiveKey(k) {
			r.Add(v)
		}
	}
}

// String masks the known values, then secret shapes.
func (r *Redactor) String(s string) string {
	if r != nil {
		for _, v := range r.values {
			if strings.Contains(s, v) {
				s = strings.ReplaceAll(s, v, Mask)
			}
		}
	}
	return String(s)
}

// Func wraps a line callback so every line is masked before it is passed on.
func (r *Redactor) Func(fn func(string)) func(string) {
	if fn == nil {
		return nil
	}
	return func(s string) { fn(r.String(s)) }
}

// Func wraps a line callback with shape-based masking.
func Func(fn func(string)) func(string) { return (*Redactor)(nil).Func(fn) }
