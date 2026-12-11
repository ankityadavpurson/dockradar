package agent

import (
	"reflect"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
	"github.com/ankityadavpurson/dockradar/internal/redact"
)

func TestDotenvLines(t *testing.T) {
	got := dotenvLines("# comment\r\nexport DB_PASSWORD=\"p@ss w0rd\"\n\nAPI_TOKEN='tok-12345'\nPORT=8080\nnot a pair\n")
	want := []string{"DB_PASSWORD=p@ss w0rd", "API_TOKEN=tok-12345", "PORT=8080"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRedactorMasksCompanionAndAuthSecrets(t *testing.T) {
	r := redact.New()
	for _, a := range []protocol.RegistryAuth{{Host: "ghcr.io", Username: "me", Password: "reg-pass-77"}} {
		r.Add(a.Password)
	}
	r.AddEnv(dotenvLines("DB_PASSWORD=\"p@ss w0rd\"\nPORT=8080"))
	got := r.String(`error: login reg-pass-77 failed; dsn uses p@ss w0rd on 8080`)
	want := `error: login [*****] failed; dsn uses [*****] on 8080`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
