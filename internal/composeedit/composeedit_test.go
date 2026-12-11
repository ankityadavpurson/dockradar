package composeedit

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const sample = `# My stack
name: demo
services:
  web:
    image: nginx:1.25   # pinned on purpose
    ports:
      - "8080:80"
  db:
    image: "postgres:16-alpine"
    environment:
      POSTGRES_PASSWORD: example
  cache:
    image: 'redis:7'
  worker:
    build: .
`

func TestSetServiceImageChangesOnlyTheValue(t *testing.T) {
	cases := []struct{ service, image, want string }{
		{"web", "nginx:1.27", "    image: nginx:1.27   # pinned on purpose\n"},
		{"db", "postgres:17-alpine", "    image: \"postgres:17-alpine\"\n"},
		{"cache", "redis:8", "    image: 'redis:8'\n"},
	}
	for _, c := range cases {
		out, changed := SetServiceImage(sample, c.service, c.image)
		if !changed {
			t.Fatalf("%s: not changed", c.service)
		}
		if !strings.Contains(out, c.want) {
			t.Fatalf("%s: line %q missing in\n%s", c.service, c.want, out)
		}
		if len(strings.Split(out, "\n")) != len(strings.Split(sample, "\n")) {
			t.Fatalf("%s: line count changed", c.service)
		}
		// Everything except that one line is identical.
		a, b := strings.Split(sample, "\n"), strings.Split(out, "\n")
		diff := 0
		for i := range a {
			if a[i] != b[i] {
				diff++
			}
		}
		if diff != 1 {
			t.Fatalf("%s: %d lines differ", c.service, diff)
		}
		if got := ServiceImage(out, c.service); got != c.image {
			t.Fatalf("%s: ServiceImage = %q", c.service, got)
		}
	}
}

func TestSetServiceImageNoChange(t *testing.T) {
	for _, c := range []struct{ service, image string }{
		{"web", "nginx:1.25"}, // already that image
		{"worker", "x:1"},     // no image key
		{"missing", "x:1"},    // no such service
	} {
		if out, changed := SetServiceImage(sample, c.service, c.image); changed || out != sample {
			t.Fatalf("%v: unexpected change", c)
		}
	}
	if _, changed := SetServiceImage("not: [valid", "web", "x"); changed {
		t.Fatal("changed invalid YAML")
	}
}

func TestCRLFAndFlowStyle(t *testing.T) {
	crlf := strings.ReplaceAll(sample, "\n", "\r\n")
	out, changed := SetServiceImage(crlf, "web", "nginx:1.27")
	if !changed || !strings.Contains(out, "image: nginx:1.27   # pinned on purpose\r\n") ||
		strings.Count(out, "\r\n") != strings.Count(crlf, "\r\n") {
		t.Fatalf("CRLF edit wrong:\n%q", out)
	}
	flow := "services: {web: {image: nginx:1.25, restart: always}}\n"
	out, changed = SetServiceImage(flow, "web", "nginx:1.27")
	if !changed || out != "services: {web: {image: nginx:1.27, restart: always}}\n" {
		t.Fatalf("flow edit = %q", out)
	}
}

func TestUnicodeBeforeValue(t *testing.T) {
	in := "services:\n  wéb: {image: a:1}\n"
	out, changed := SetServiceImage(in, "wéb", "a:2")
	if !changed || out != "services:\n  wéb: {image: a:2}\n" {
		t.Fatalf("got %q", out)
	}
}

func TestAnchorsAndBlockScalarsLeftAlone(t *testing.T) {
	block := "services:\n  web:\n    image: >\n      nginx:1.25\n"
	if _, changed := SetServiceImage(block, "web", "nginx:1.27"); changed {
		t.Fatal("block scalar edited")
	}
	alias := "x-img: &img nginx:1.25\nservices:\n  web:\n    image: *img\n"
	if _, changed := SetServiceImage(alias, "web", "nginx:1.27"); changed {
		t.Fatal("alias edited")
	}
}

func TestValidateAndServices(t *testing.T) {
	got, err := Validate(sample)
	if err != nil || !reflect.DeepEqual(got, []string{"web", "db", "cache", "worker"}) {
		t.Fatalf("Validate = %v, %v", got, err)
	}
	if _, err := Validate("version: '3'\n"); !errors.Is(err, ErrNoServices) {
		t.Fatalf("no services: %v", err)
	}
	if _, err := Validate("- a list\n"); !errors.Is(err, ErrNoServices) {
		t.Fatalf("list: %v", err)
	}
	if _, err := Validate("services: [unclosed\n"); err == nil || !strings.HasPrefix(err.Error(), "Invalid YAML:") {
		t.Fatalf("bad yaml: %v", err)
	}
}

func TestServiceContainerName(t *testing.T) {
	c := "services:\n  web:\n    image: nginx\n    container_name: my-web\n  db:\n    image: pg\n"
	if got := ServiceContainerName(c, "web"); got != "my-web" {
		t.Fatalf("web = %q", got)
	}
	if got := ServiceContainerName(c, "db"); got != "" {
		t.Fatalf("db = %q", got)
	}
}

func TestReferences(t *testing.T) {
	c := `include:
  - ./base.yml
  - path: [./a.yml, ./b.yml]
services:
  web:
    image: nginx:${TAG:-1.25}
    command: echo $$HOME
    env_file:
      - web.env
      - path: ./optional.env
        required: false
    volumes:
      - ./html:/usr/share/nginx/html:ro
      - /etc/ssl:/etc/ssl
      - named:/data
      - /anonymous
      - type: bind
        source: ./conf
        target: /conf
      - type: volume
        source: vol
        target: /v
  api:
    extends:
      file: common.yml
      service: base
    env_file: api.env
configs:
  app:
    file: ./app.conf
secrets:
  token:
    file: /run/token
`
	got := References(c)
	want := []Reference{
		{Kind: RefDotEnv, Path: ".env", Optional: true},
		{Kind: RefInclude, Path: "./base.yml"},
		{Kind: RefInclude, Path: "./a.yml"},
		{Kind: RefInclude, Path: "./b.yml"},
		{Kind: RefEnvFile, Path: "web.env", Service: "web"},
		{Kind: RefEnvFile, Path: "./optional.env", Service: "web", Optional: true},
		{Kind: RefBindMount, Path: "./html", Service: "web"},
		{Kind: RefBindMount, Path: "/etc/ssl", Service: "web"},
		{Kind: RefBindMount, Path: "./conf", Service: "web"},
		{Kind: RefEnvFile, Path: "api.env", Service: "api"},
		{Kind: RefExtends, Path: "common.yml", Service: "api"},
		{Kind: RefConfig, Path: "./app.conf"},
		{Kind: RefSecret, Path: "/run/token"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d refs: %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ref %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if v := Variables(c); len(v) != 1 || v[0] != "TAG" {
		t.Fatalf("variables = %v ($$ is an escape)", v)
	}
	if !got[4].IsRelative() || got[7].IsRelative() || IsRelativePath(`C:\data`) || IsRelativePath("~/x") {
		t.Fatal("IsRelative")
	}
}

func TestCleanRelPath(t *testing.T) {
	for in, want := range map[string]string{".env": ".env", `conf\app.env`: "conf/app.env", "./a/../b.env": "b.env"} {
		if got, err := CleanRelPath(in); err != nil || got != want {
			t.Errorf("%q = %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", ".", "/etc/passwd", "../x", "a/../../x", `C:\x`, "~/x", StoredFileName} {
		if _, err := CleanRelPath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
