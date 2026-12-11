package redact

import (
	"fmt"
	"log/slog"
)

// ReplaceAttr is a slog.HandlerOptions.ReplaceAttr that masks secrets in
// every log record: the message, attributes whose key looks sensitive
// (their whole value), and secret shapes inside any string or error value.
// Use it for every logger so the server's own log output (console and log
// file) never holds tokens, passwords or API keys.
func ReplaceAttr(_ []string, a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		s := v.String()
		if a.Key != slog.MessageKey && IsSensitiveKey(a.Key) && looksSecret(s) {
			return slog.String(a.Key, Mask)
		}
		if r := String(s); r != s {
			return slog.String(a.Key, r)
		}
	case slog.KindAny:
		var s string
		switch x := v.Any().(type) {
		case error:
			s = x.Error()
		case fmt.Stringer:
			s = x.String()
		case []byte:
			s = string(x)
		default:
			return a
		}
		if IsSensitiveKey(a.Key) && looksSecret(s) {
			return slog.String(a.Key, Mask)
		}
		if r := String(s); r != s {
			return slog.String(a.Key, r)
		}
	}
	return a
}
