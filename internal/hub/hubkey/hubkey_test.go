package hubkey

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

func TestLoadCreatesKeepsAndRecovers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	env := func(string) string { return "" }
	k1, err := Load(ctx, db, secrets.NewBox(dir, env), nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, _, _ := db.GetMeta(ctx, metaKey)
	if !strings.HasPrefix(stored, secrets.PrefixV2) {
		t.Fatalf("key stored unencrypted: %q", stored[:10])
	}
	k2, _ := Load(ctx, db, secrets.NewBox(dir, env), nil)
	if !k1.Equal(k2) {
		t.Fatal("key changed between loads")
	}
	// Another secret key can't read it: a new key, the old one kept aside.
	k3, err := Load(ctx, db, secrets.NewBox(filepath.Join(dir, "other"), env), nil)
	if err != nil || k3.Equal(k1) {
		t.Fatalf("recovery: %v", err)
	}
	if old, ok, _ := db.GetMeta(ctx, metaKey+".locked"); !ok || old != stored {
		t.Fatal("old key not kept")
	}
}
