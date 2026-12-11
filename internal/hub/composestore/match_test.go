package composestore

import (
	"strings"
	"testing"
)

func strp(s string) *string { return &s }

func TestResolvePrecedence(t *testing.T) {
	s, _ := setup(t)
	f, _ := s.Save(ctx, "c.yml", twoSvcs)
	web := ContainerRef{HostID: "local", Name: "app-web-1", Repository: "docker.io/library/nginx", Project: "app", Service: "web"}

	// No project on the stack: no automatic matching (upgrades link nothing new).
	if src := s.ResolveOne(web); src.Status != StatusNone {
		t.Fatalf("unset project = %+v", src)
	}
	if _, err := s.SetMeta(ctx, f.FileID, Meta{Project: strp("app")}); err != nil {
		t.Fatal(err)
	}
	if src := s.ResolveOne(web); src.Mode != ModeStored || src.Via != ViaAuto || src.Service != "web" || !src.Usable() {
		t.Fatalf("auto = %+v", src)
	}
	// Another host when the stack is pinned to one.
	if _, err := s.SetMeta(ctx, f.FileID, Meta{HostID: strp("other")}); err != nil {
		t.Fatal(err)
	}
	if src := s.ResolveOne(web); src.Status != StatusNone {
		t.Fatalf("other host = %+v", src)
	}
	_, _ = s.SetMeta(ctx, f.FileID, Meta{HostID: strp("")})

	// The container's own readable file beats an automatic match...
	own := web
	own.LabelsReachable = true
	if src := s.ResolveOne(own); src.Mode != ModeLabels || len(src.Candidates) != 1 {
		t.Fatalf("labels = %+v", src)
	}
	// ...but a manual link beats both.
	if ok, _ := s.Associate(ctx, "local", "app-web-1", f.FileID, "db"); !ok {
		t.Fatal("associate")
	}
	if src := s.ResolveOne(own); src.Mode != ModeStored || src.Via != ViaManual || src.Service != "db" {
		t.Fatalf("manual = %+v", src)
	}
	// A link to a service that's gone is reported, not used.
	_, broken, _ := s.Update(ctx, f.FileID, "services:\n  web:\n    image: nginx:1.27\n")
	if len(broken) != 1 {
		t.Fatalf("broken = %+v", broken)
	}
	if src := s.ResolveOne(own); src.Status != StatusServiceMissing || src.Usable() {
		t.Fatalf("broken link = %+v", src)
	}
	// Excluding turns the automatic match off; Disassociate restores it.
	if err := s.Exclude(ctx, "local", "app-web-1", f.FileID); err != nil {
		t.Fatal(err)
	}
	if src := s.ResolveOne(web); src.Status != StatusExcluded {
		t.Fatalf("excluded = %+v", src)
	}
	if _, ok := s.Association("local", "app-web-1"); ok {
		t.Fatal("an exclusion counts as a link")
	}
	_ = s.Disassociate(ctx, "local", "app-web-1")
	if src := s.ResolveOne(web); src.Via != ViaAuto {
		t.Fatalf("after reset = %+v", src)
	}
}

func TestResolveContainerNameConflictAndManaged(t *testing.T) {
	s, _ := setup(t)
	a, _ := s.Save(ctx, "a.yml", "services:\n  web:\n    image: nginx\n    container_name: site\n")
	b, _ := s.Save(ctx, "b.yml", "services:\n  front:\n    image: nginx\n    container_name: site\n")
	site := ContainerRef{HostID: "local", Name: "site"}
	_, _ = s.SetMeta(ctx, a.FileID, Meta{Project: strp("a")})
	if src := s.ResolveOne(site); src.FileID != a.FileID || src.Service != "web" {
		t.Fatalf("container_name match = %+v", src)
	}
	_, _ = s.SetMeta(ctx, b.FileID, Meta{Project: strp("b")})
	src := s.ResolveOne(site)
	if src.Status != StatusConflict || len(src.Candidates) != 2 || src.Usable() {
		t.Fatalf("conflict = %+v", src)
	}
	// Excluding one stack settles it.
	_ = s.Exclude(ctx, "local", "site", b.FileID)
	if src := s.ResolveOne(site); src.FileID != a.FileID {
		t.Fatalf("after exclude = %+v", src)
	}

	// A container created from a stack belongs to it even without a project.
	c, _ := s.Save(ctx, "c.yml", twoSvcs)
	managed := ContainerRef{HostID: "local", Name: "x-db-1", Project: "x", Service: "db", ManagedFileID: c.FileID}
	if src := s.ResolveOne(managed); src.FileID != c.FileID || src.Service != "db" || src.Via != ViaAuto {
		t.Fatalf("managed = %+v", src)
	}
}

func TestSuggestionsAndInferProject(t *testing.T) {
	s, _ := setup(t)
	f, _ := s.Save(ctx, "c.yml", twoSvcs)
	refs := []ContainerRef{
		{HostID: "local", Name: "app-web-1", Repository: "docker.io/library/nginx", Project: "app", Service: "web", WorkingDir: "/srv/app"},
		{HostID: "local", Name: "app-db-1", Repository: "docker.io/library/postgres", Project: "app", Service: "db"},
		{HostID: "local", Name: "old-web-1", Repository: "docker.io/library/nginx", Project: "old", Service: "web"},
		{HostID: "local", Name: "pg", Repository: "postgres"},
		{HostID: "local", Name: "redis", Repository: "redis"},
	}
	inf, ok := InferProject(f, refs)
	if !ok || inf.Project != "app" || inf.HostID != "local" || inf.ProjectDir != "/srv/app" || inf.Matches != 2 {
		t.Fatalf("infer = %+v %v", inf, ok)
	}
	// A tie is no answer.
	if _, ok := InferProject(f, refs[2:3]); !ok {
		t.Fatal("single project not inferred")
	}
	if _, ok := InferProject(f, []ContainerRef{refs[1], refs[2]}); ok {
		t.Fatal("tie inferred")
	}

	_, _ = s.SetMeta(ctx, f.FileID, Meta{Project: strp("app")})
	sg := s.Suggestions(f.FileID, refs, s.Resolve(refs))
	if len(sg) != 2 || sg[0].ContainerName != "old-web-1" || sg[1].ContainerName != "pg" || sg[1].Service != "db" {
		t.Fatalf("suggestions = %+v", sg)
	}
}

func TestMetaValidationAndCompanions(t *testing.T) {
	s, db := setup(t)
	f, _ := s.Save(ctx, "c.yml", twoSvcs)
	if _, err := s.SetMeta(ctx, f.FileID, Meta{Project: strp("My App")}); err == nil {
		t.Fatal("bad project accepted")
	}
	if _, err := s.SetMeta(ctx, f.FileID, Meta{Label: strp("")}); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Get(f.FileID); g.Label != "c.yml" {
		t.Fatalf("empty label = %q", g.Label)
	}
	if _, err := s.SetCompanion(ctx, f.FileID, ".env", "A=1"); err == nil {
		t.Fatal("companion stored without a secrets box")
	}
	s.UseSecrets(fakeBox{})
	if p, err := s.SetCompanion(ctx, f.FileID, `conf\.env`, "TOKEN=secret"); err != nil || p != "conf/.env" {
		t.Fatalf("set = %q %v", p, err)
	}
	var raw string
	_ = db.QueryRow("SELECT content FROM compose_stack_files").Scan(&raw)
	if raw != "enc:TOKEN=secret" {
		t.Fatalf("stored = %q", raw)
	}
	again := New(db, nil)
	again.UseSecrets(fakeBox{})
	if err := again.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if g, _ := again.Get(f.FileID); len(g.Companions) != 1 || g.Companions[0] != "conf/.env" {
		t.Fatalf("reloaded companions = %v", g.Companions)
	}
	cs, err := again.Companions(ctx, f.FileID)
	if err != nil || len(cs) != 1 || cs[0].Content != "TOKEN=secret" {
		t.Fatalf("companions = %+v %v", cs, err)
	}
	if ok, _ := again.DeleteCompanion(ctx, f.FileID, "conf/.env"); !ok {
		t.Fatal("delete companion")
	}
	if ok, _ := again.Delete(ctx, f.FileID); !ok {
		t.Fatal("delete file")
	}
}

type fakeBox struct{}

func (fakeBox) Encrypt(s string) (string, error) { return "enc:" + s, nil }
func (fakeBox) Decrypt(s string) (string, error) { return strings.TrimPrefix(s, "enc:"), nil }
