package webhooks

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

var ctx = context.Background()

func setup(t *testing.T) (*Store, *store.DB) {
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "dockradar.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := New(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func TestCreateAuthenticateRotateDelete(t *testing.T) {
	s, db := setup(t)
	w, token, err := s.Create(ctx, " Deploy app ", "GHCR.io/me/app:main")
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "Deploy app" || w.Image != "ghcr.io/me/app" || w.Tag != "main" {
		t.Fatalf("created %+v", w)
	}
	if !strings.HasPrefix(token, TokenPrefix) || len(token) < 40 {
		t.Fatalf("token %q", token)
	}
	var stored string
	if err := db.QueryRowContext(ctx, "SELECT token_hash FROM webhooks WHERE id = ?", w.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == "" || strings.Contains(stored, token) {
		t.Fatalf("token stored in clear: %q", stored)
	}
	if got, ok := s.Authenticate(token); !ok || got.ID != w.ID {
		t.Fatalf("authenticate = %+v, %v", got, ok)
	}
	for _, bad := range []string{"", "drw_nope", token + "x", strings.TrimPrefix(token, TokenPrefix)} {
		if _, ok := s.Authenticate(bad); ok {
			t.Errorf("authenticated %q", bad)
		}
	}

	// Survives a reload.
	s2 := New(db, nil)
	if err := s2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Authenticate(token); !ok {
		t.Fatal("token lost on reload")
	}

	_, token2, err := s.RotateToken(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Authenticate(token); ok {
		t.Fatal("old token still works after rotate")
	}
	if _, ok := s.Authenticate(token2); !ok {
		t.Fatal("new token refused")
	}

	s.RecordTrigger(ctx, w.ID, ResultOK)
	if got, _ := s.Get(w.ID); got.LastResult != ResultOK || got.LastTriggeredAt.IsZero() {
		t.Fatalf("trigger not recorded: %+v", got)
	}

	if _, err := s.Delete(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Authenticate(token2); ok {
		t.Fatal("deleted webhook still authenticates")
	}
	if _, err := s.Delete(ctx, w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again = %v", err)
	}
	if _, _, err := s.RotateToken(ctx, w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rotate deleted = %v", err)
	}
}

func TestValidation(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.Create(ctx, "app", "nginx"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, image, field string }{
		{"APP", "nginx", "name"},
		{"", "nginx", "name"},
		{"x\ny", "nginx", "name"},
		{"other", "", "image"},
		{"other", "nginx@sha256:abc", "image"},
		{"other", "Not An Image", "image"},
	} {
		_, _, err := s.Create(ctx, c.name, c.image)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Errors[c.field] == "" {
			t.Errorf("Create(%q, %q) = %v, want a %s error", c.name, c.image, err, c.field)
		}
	}
	if n := len(s.List()); n != 1 {
		t.Fatalf("%d webhooks after failed creates", n)
	}
}
