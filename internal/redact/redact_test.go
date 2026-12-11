package redact

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	cases := []struct{ in, want string }{
		{"DB_PASSWORD=hunter22 started", "DB_PASSWORD=[*****] started"},
		{`{"password": "s3cr3t!", "user": "bob"}`, `{"password": "[*****]", "user": "bob"}`},
		{"api_key: abcdef123456", "api_key: [*****]"}, // gitleaks:allow (fake test secret)
		{"connecting to postgres://app:pa55word@db:5432/app", "connecting to postgres://app:[*****]@db:5432/app"},
		{"Authorization: Bearer abc123def456ghi", "Authorization: Bearer [*****]"},
		{"token ghp_abcdefghijklmnopqrstuvwxyz0123456789 used", "token [*****] used"},
		{"key AKIAABCDEFGHIJKLMNOP", "key [*****]"},                                                                         // gitleaks:allow (fake test secret)
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "jwt [*****]"}, // gitleaks:allow (fake test secret)
		{"agent --hub-url https://hub --token 'tok_abc123' --hub-key AAAAC3Nz", "agent --hub-url https://hub --token [*****] --hub-key [*****]"},
		{"docker login --password s3cr3tpw ghcr.io", "docker login --password [*****] ghcr.io"},
		{"-----BEGIN RSA PRIVATE KEY-----MIIEowIBAAKCAQEA", "[*****]"},
		// Left alone: no secrets.
		{"Pulling image nginx:1.25 ...", "Pulling image nginx:1.25 ..."},
		{"AUTH_ENABLED=true", "AUTH_ENABLED=true"},
		{"retry_tokens=3", "retry_tokens=3"},
		{"using basic authentication", "using basic authentication"},
		{"https://registry-1.docker.io/v2/", "https://registry-1.docker.io/v2/"},
	}
	for _, c := range cases {
		got := String(c.in)
		if got != c.want {
			t.Errorf("String(%q)\n got  %q\n want %q", c.in, got, c.want)
		}
		if again := String(got); again != got {
			t.Errorf("not idempotent: %q -> %q", got, again)
		}
	}
}

func TestRedactorValues(t *testing.T) {
	r := New("regpass99", "ab") // "ab" is too short to mask
	r.AddEnv([]string{"SECRET=hunter2-xyz", "MODE=production", "API_TOKEN=tok-998877", "PWD=/app"})
	got := r.String("login with regpass99; seen hunter2-xyz and tok-998877 in production at /app; ab")
	for _, leaked := range []string{"regpass99", "hunter2-xyz", "tok-998877"} {
		if strings.Contains(got, leaked) {
			t.Errorf("value %q leaked: %q", leaked, got)
		}
	}
	for _, kept := range []string{"production", "/app", "ab"} {
		if !strings.Contains(got, kept) {
			t.Errorf("non-secret %q was masked: %q", kept, got)
		}
	}
	var lines []string
	r.Func(func(s string) { lines = append(lines, s) })("pw=regpass99")
	if lines[0] != "pw=[*****]" {
		t.Errorf("Func: %q", lines[0])
	}
	if (*Redactor)(nil).String("password=abcd1234") != "password=[*****]" {
		t.Error("nil Redactor must still mask shapes")
	}
}

func TestIsSensitiveKey(t *testing.T) {
	for _, k := range []string{"POSTGRES_PASSWORD", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY", "STRIPE_API_KEY", "SESSION_KEY"} {
		if !IsSensitiveKey(k) {
			t.Errorf("%s should be sensitive", k)
		}
	}
	for _, k := range []string{"PATH", "TZ", "PWD", "LANG", "PORT"} {
		if IsSensitiveKey(k) {
			t.Errorf("%s should not be sensitive", k)
		}
	}
}

func TestWebhookURLs(t *testing.T) {
	cases := map[string]string{
		`Post "https://api.telegram.org/bot123456:ABCdefGhIJK/sendMessage": timeout`:      `Post "https://api.telegram.org/bot[*****]/sendMessage": timeout`,
		"https://hooks.slack.com/services/T000/B000/XXXXXXXXXXXXXXXX":                     "https://hooks.slack.com/services/[*****]",
		"https://discord.com/api/webhooks/123456789/abcDEF-ghi_jkl":                       "https://discord.com/api/webhooks/123456789/[*****]",
		"GET /api/containers/web/logs/ws?api_key=k3y-abcdef&tail=200":                     "GET /api/containers/web/logs/ws?api_key=[*****]&tail=200",
		"https://bucket.s3.amazonaws.com/x?X-Amz-Signature=abcdef0123456789&X-Amz-Date=1": "https://bucket.s3.amazonaws.com/x?X-Amz-Signature=[*****]&X-Amz-Date=1",
	}
	for in, want := range cases {
		if got := String(in); got != want {
			t.Errorf("String(%q)\n got  %q\n want %q", in, got, want)
		}
	}
}

func TestSlogReplaceAttr(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: ReplaceAttr}))
	log.Info("login with password=hunter22", "token", "abc123xyz", "error", errors.New("auth failed: Bearer eyJabc12345.payload1234.sig123456"), "host", "web-1", "secret_count", 0)
	out := buf.String()
	for _, leaked := range []string{"hunter22", "abc123xyz", "eyJabc12345"} {
		if strings.Contains(out, leaked) {
			t.Errorf("%q leaked into log: %s", leaked, out)
		}
	}
	if !strings.Contains(out, "host=web-1") || !strings.Contains(out, "secret_count=0") {
		t.Errorf("non-secret attrs lost: %s", out)
	}
}
