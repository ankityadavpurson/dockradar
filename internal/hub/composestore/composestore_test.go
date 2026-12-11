package composestore

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/composeedit"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

var ctx = context.Background()

const twoSvcs = "services:\n  web:\n    image: nginx:1.25\n  db:\n    image: postgres:16\n"

func setup(t *testing.T) (*Store, *store.DB) {
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO hosts(id, name, created_at) VALUES('local', 'local', 'x')`); err != nil {
		t.Fatal(err)
	}
	s := New(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.now = func() time.Time { return time.Unix(1776793871, 0) }
	return s, db
}

func TestSaveListAndReload(t *testing.T) {
	s, db := setup(t)
	f, err := s.Save(ctx, "docker-compose.yml", twoSvcs)
	if err != nil || f.FileID != "web_db_1776793871" {
		t.Fatalf("Save = %+v %v", f, err)
	}
	g, _ := s.Save(ctx, "docker-compose.yml", twoSvcs)
	if g.FileID != "web_db_1776793871_1" {
		t.Fatalf("second id = %q", g.FileID)
	}
	want := []Info{
		{FileID: "web_db_1776793871", Filename: "docker-compose.yml", Services: []string{"web", "db"}, Label: "docker-compose.yml", Companions: []string{}},
		{FileID: "web_db_1776793871_1", Filename: "docker-compose.yml", Services: []string{"web", "db"}, Label: "docker-compose.yml", Companions: []string{}},
	}
	if got := s.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("List = %+v", got)
	}
	again := New(db, nil)
	if err := again.Load(ctx); err != nil || !reflect.DeepEqual(again.List(), want) {
		t.Fatalf("reload = %+v %v", again.List(), err)
	}
	if got, _ := again.Get(f.FileID); got.Content != twoSvcs {
		t.Fatal("content lost")
	}
}

func TestValidation(t *testing.T) {
	s, _ := setup(t)
	if _, err := s.Save(ctx, "x.yml", "foo: bar\n"); !errors.Is(err, composeedit.ErrNoServices) {
		t.Fatalf("no services: %v", err)
	}
	if _, err := s.Save(ctx, "x.yml", "services: [\n"); err == nil || !strings.HasPrefix(err.Error(), "Invalid YAML: ") {
		t.Fatalf("bad yaml: %v", err)
	}
	if _, _, err := s.Update(ctx, "nope", twoSvcs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
}

func TestAssociationsFollowFiles(t *testing.T) {
	s, db := setup(t)
	f, _ := s.Save(ctx, "c.yml", twoSvcs)
	if ok, _ := s.Associate(ctx, "local", "web-1", f.FileID, "nope"); ok {
		t.Fatal("associated a missing service")
	}
	if ok, err := s.Associate(ctx, "local", "web-1", f.FileID, "web"); !ok || err != nil {
		t.Fatalf("associate: %v %v", ok, err)
	}
	if ok, _ := s.Associate(ctx, "local", "web-1", f.FileID, "db"); !ok {
		t.Fatal("re-associate")
	}
	if a, ok := s.Association("local", "web-1"); !ok || a.ServiceName != "db" {
		t.Fatalf("association = %+v", a)
	}
	// An update that drops a service keeps the file but services refresh.
	u, broken, err := s.Update(ctx, f.FileID, "services:\n  web:\n    image: nginx:1.27\n")
	if err != nil || !reflect.DeepEqual(u.Services, []string{"web"}) {
		t.Fatalf("update: %+v %v", u, err)
	}
	if len(broken) != 1 || broken[0].ContainerName != "web-1" || broken[0].ServiceName != "db" {
		t.Fatalf("broken links = %+v", broken)
	}
	if ok, _ := s.Delete(ctx, f.FileID); !ok {
		t.Fatal("delete")
	}
	if _, ok := s.Association("local", "web-1"); ok {
		t.Fatal("association survived its file")
	}
	var n int
	_ = db.QueryRow("SELECT COUNT(*) FROM compose_associations").Scan(&n)
	if n != 0 {
		t.Fatal("association row survived its file")
	}
	if ok, _ := s.Delete(ctx, f.FileID); ok {
		t.Fatal("deleted twice")
	}
}

func TestLinksBeforeStacksStayManual(t *testing.T) {
	s, db := setup(t)
	f, _ := s.Save(ctx, "c.yml", twoSvcs)
	// A row written the way schema 3 did (no kind column given).
	if _, err := db.Exec("INSERT INTO compose_associations(host_id, container_name, file_id, service_name) VALUES('local', 'web-1', ?, 'web')", f.FileID); err != nil {
		t.Fatal(err)
	}
	again := New(db, nil)
	if err := again.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if a, ok := again.Association("local", "web-1"); !ok || a.Kind != KindLink {
		t.Fatalf("association = %+v %v", a, ok)
	}
	if src := again.ResolveOne(ContainerRef{HostID: "local", Name: "web-1"}); src.Via != ViaManual || !src.Usable() {
		t.Fatalf("source = %+v", src)
	}
}
