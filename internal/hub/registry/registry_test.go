package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewerTag(t *testing.T) {
	tags := []string{"latest", "1.25", "1.25.3", "1.25.4", "1.26.0", "1.27", "1.27-alpine", "1.25-alpine",
		"v2.0.1", "v2.1.0", "2.2.0", "16-alpine", "17-alpine", "17", "stable", "2024.05.13", "2024.11.02"}
	cases := map[string]string{
		"latest":      "latest",      // floating: digest only
		"stable":      "stable",      // not a version
		"1.25":        "1.27",        // same depth
		"1.25.3":      "2.2.0",       // newest of the same shape (never latest or a date tag)
		"1.25-alpine": "1.27-alpine", // suffix kept
		"v2.0.1":      "v2.1.0",      // prefix kept (2.2.0 has no v)
		"16-alpine":   "17-alpine",
		"1.27":        "1.27", // already newest
		"2024.05.13":  "2024.11.02",
	}
	for cur, want := range cases {
		if got := NewerTag(tags, cur); got != want {
			t.Errorf("NewerTag(%q) = %q, want %q", cur, got, want)
		}
	}
	if NewerTag(nil, "1.0") != "unknown" {
		t.Error("no tags should be unknown")
	}
}

func TestNormalizeAndHostOf(t *testing.T) {
	for in, want := range map[string]string{"https://GHCR.io/": "ghcr.io", "index.docker.io": "docker.io",
		"registry-1.docker.io": "docker.io", "reg.local:5000/x": "reg.local:5000"} {
		if got := NormalizeHost(in); got != want {
			t.Errorf("NormalizeHost(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{"nginx": "docker.io", "user/app": "docker.io", "ghcr.io/o/a": "ghcr.io"} {
		if got := HostOf(in); got != want {
			t.Errorf("HostOf(%q) = %q", in, got)
		}
	}
}

// fakeRegistry serves a Docker Hub API, a token realm and a v2 registry.
type fakeRegistry struct {
	srv       *httptest.Server
	hubTags   map[string][]string // path → tags (Hub API)
	v2Tags    map[string][]string // name → tags (v2 API)
	digests   map[string]string   // name:tag → digest
	private   map[string]bool     // names needing credentials
	users     map[string]string   // user → password
	pageSize  int
	hubStatus int
	requests  atomic.Int32
}

func newFakeRegistry(t *testing.T) (*fakeRegistry, *Checker) {
	f := &fakeRegistry{hubTags: map[string][]string{}, v2Tags: map[string][]string{}, digests: map[string]string{},
		private: map[string]bool{}, users: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	c := New(nil, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.HubAPI = f.srv.URL + "/hub/v2"
	c.BaseURL = func(string) string { return f.srv.URL }
	return f, c
}

func (f *fakeRegistry) serve(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/hub/v2/repositories/"):
		if f.hubStatus != 0 {
			w.WriteHeader(f.hubStatus)
			return
		}
		path := strings.TrimSuffix(strings.TrimPrefix(p, "/hub/v2/repositories/"), "/tags")
		tags, ok := f.hubTags[path]
		if !ok {
			w.WriteHeader(404)
			return
		}
		var res []map[string]string
		for _, t := range tags {
			res = append(res, map[string]string{"name": t})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	case p == "/token":
		scope := r.URL.Query().Get("scope")
		name := strings.TrimSuffix(strings.TrimPrefix(scope, "repository:"), ":pull")
		user, pass, hasAuth := r.BasicAuth()
		if hasAuth && f.users[user] != pass {
			w.WriteHeader(401)
			return
		}
		tok := "anon:" + name
		if hasAuth {
			tok = "user:" + name
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": tok, "expires_in": 300})
	case strings.HasPrefix(p, "/v2/"):
		rest := strings.TrimPrefix(p, "/v2/")
		var name, kind, ref string
		if i := strings.Index(rest, "/tags/list"); i >= 0 {
			name, kind = rest[:i], "tags"
		} else if i := strings.Index(rest, "/manifests/"); i >= 0 {
			name, kind, ref = rest[:i], "manifest", rest[i+len("/manifests/"):]
		}
		auth := r.Header.Get("Authorization")
		okAuth := auth == "Bearer user:"+name || (!f.private[name] && auth == "Bearer anon:"+name)
		if !okAuth {
			w.Header().Set("WWW-Authenticate",
				fmt.Sprintf(`Bearer realm="%s/token",service="fake",scope="repository:%s:pull"`, f.srv.URL, name))
			w.WriteHeader(401)
			return
		}
		switch kind {
		case "tags":
			tags, ok := f.v2Tags[name]
			if !ok {
				w.WriteHeader(404)
				return
			}
			start := 0
			if s := r.URL.Query().Get("last"); s != "" {
				for i, t := range tags {
					if t == s {
						start = i + 1
					}
				}
			}
			end := len(tags)
			if f.pageSize > 0 && start+f.pageSize < end {
				end = start + f.pageSize
				w.Header().Set("Link", fmt.Sprintf(`</v2/%s/tags/list?last=%s>; rel="next"`, name, tags[end-1]))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": name, "tags": tags[start:end]})
		case "manifest":
			d, ok := f.digests[name+":"+ref]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Docker-Content-Digest", d)
		}
	default:
		w.WriteHeader(404)
	}
}

var ctx = context.Background()

func TestDockerHubTagAndDigest(t *testing.T) {
	f, c := newFakeRegistry(t)
	f.hubTags["library/nginx"] = []string{"latest", "1.25", "1.27"}
	f.digests["library/nginx:latest"] = "sha256:new"
	f.digests["library/nginx:1.27"] = "sha256:n127"

	if r := c.Check(ctx, "nginx", "1.25", "sha256:old"); r.Status != StatusUpdateAvailable || r.LatestTag != "1.27" {
		t.Fatalf("pinned: %+v", r)
	}
	if r := c.Check(ctx, "nginx", "latest", "sha256:old"); r.Status != StatusUpdateAvailable || r.LatestTag != "latest" || r.DigestVerified {
		t.Fatalf("rebuilt latest: %+v", r)
	}
	if r := c.Check(ctx, "nginx", "latest", "sha256:new"); r.Status != StatusUpToDate || !r.DigestVerified {
		t.Fatalf("current latest: %+v", r)
	}
	if r := c.Check(ctx, "docker.io/library/nginx", "1.27", "sha256:n127"); r.Status != StatusUpToDate || !r.DigestVerified {
		t.Fatalf("docker.io prefix: %+v", r)
	}
	// No local digest: tag match is trusted, but not "verified".
	if r := c.Check(ctx, "nginx", "1.27", ""); r.Status != StatusUpToDate || r.DigestVerified {
		t.Fatalf("no digest: %+v", r)
	}
}

func TestDockerHubErrors(t *testing.T) {
	f, c := newFakeRegistry(t)
	r := c.Check(ctx, "me/private", "1", "")
	if r.Status != StatusError || !strings.Contains(r.Error, "add credentials for docker.io") || r.LatestTag != "unknown" {
		t.Fatalf("missing repo: %+v", r)
	}
	f.hubTags["me/empty"] = nil
	if r := c.Check(ctx, "me/empty", "1", ""); !strings.Contains(r.Error, "No tags found") {
		t.Fatalf("no tags: %+v", r)
	}
	f.hubStatus = 429
	if r := c.Check(ctx, "me/other", "1", ""); r.Error != "Docker Hub returned HTTP 429" {
		t.Fatalf("rate limit: %+v", r)
	}
}

func TestDockerHubPrivateUsesRegistryWithCredentials(t *testing.T) {
	f, c := newFakeRegistry(t)
	f.private["me/app"] = true
	f.v2Tags["me/app"] = []string{"1.0", "1.1"}
	f.users["me"] = "tok"
	c.Creds = func(h string) (string, string, bool) { return "me", "tok", h == "docker.io" }
	if r := c.Check(ctx, "me/app", "1.0", ""); r.Status != StatusUpdateAvailable || r.LatestTag != "1.1" {
		t.Fatalf("private hub repo: %+v", r)
	}
}

func TestV2RegistryWithBearerAndPaging(t *testing.T) {
	f, c := newFakeRegistry(t)
	f.v2Tags["o/app"] = []string{"1.0.0", "1.0.1", "1.1.0", "1.2.0", "2.0.0-rc1", "latest"}
	f.pageSize = 2
	f.digests["o/app:1.2.0"] = "sha256:x"
	if r := c.Check(ctx, "ghcr.io/o/app", "1.0.0", ""); r.Status != StatusUpdateAvailable || r.LatestTag != "1.2.0" {
		t.Fatalf("paged tags: %+v", r)
	}
	if r := c.Check(ctx, "ghcr.io/o/app", "1.2.0", "sha256:x"); r.Status != StatusUpToDate || !r.DigestVerified {
		t.Fatalf("verified: %+v", r)
	}
}

func TestV2PrivateCredentials(t *testing.T) {
	f, c := newFakeRegistry(t)
	f.private["o/secret"] = true
	f.v2Tags["o/secret"] = []string{"1"}
	f.users["u"] = "right"

	r := c.Check(ctx, "ghcr.io/o/secret", "1", "")
	if r.Status != StatusError || !strings.Contains(r.Error, "add credentials for ghcr.io") {
		t.Fatalf("no creds: %+v", r)
	}
	// The error wording drives the UI's "Add credentials" flow.
	if !strings.Contains(strings.ToLower(r.Error), "authenticat") {
		t.Fatalf("error must mention authentication: %q", r.Error)
	}

	c.Creds = func(string) (string, string, bool) { return "u", "wrong", true }
	c.CredentialsChanged()
	r = c.Check(ctx, "ghcr.io/o/secret", "1", "")
	if !strings.Contains(r.Error, "Credentials for ghcr.io were rejected") || !strings.Contains(r.Error, "read:packages") {
		t.Fatalf("wrong creds: %+v", r)
	}

	c.Creds = func(string) (string, string, bool) { return "u", "right", true }
	c.CredentialsChanged()
	if r = c.Check(ctx, "ghcr.io/o/secret", "1", ""); r.Status != StatusUpToDate {
		t.Fatalf("right creds: %+v", r)
	}
}

func TestCacheAndInvalidate(t *testing.T) {
	f, c := newFakeRegistry(t)
	f.hubTags["library/redis"] = []string{"7", "8"}
	c.Check(ctx, "redis", "7", "")
	n := f.requests.Load()
	c.Check(ctx, "redis", "7", "")
	if f.requests.Load() != n {
		t.Fatal("cached result not used")
	}
	c.Invalidate("redis")
	c.Check(ctx, "redis", "7", "")
	if f.requests.Load() == n {
		t.Fatal("invalidate didn't drop the cache")
	}
	c.SetTTL(0)
	n = f.requests.Load()
	c.Check(ctx, "redis", "7", "")
	c.Check(ctx, "redis", "7", "")
	if f.requests.Load()-n != 2 {
		t.Fatal("TTL 0 should not cache")
	}
}

func TestNetworkError(t *testing.T) {
	_, c := newFakeRegistry(t)
	c.BaseURL = func(string) string { return "http://127.0.0.1:1" }
	if r := c.Check(ctx, "ghcr.io/o/x", "1", ""); r.Error != "Network error reaching registry" {
		t.Fatalf("got %+v", r)
	}
}

func TestTestCredentials(t *testing.T) {
	f, c := newFakeRegistry(t)
	f.private["o/secret"] = true
	f.v2Tags["o/secret"] = []string{"1"}
	f.users["u"] = "right"
	if ok, msg := c.TestCredentials(ctx, "ghcr.io", "u", "right", "ghcr.io/o/secret:1"); !ok || msg != "Signed in - o/secret can be read." {
		t.Fatalf("good: %v %q", ok, msg)
	}
	if ok, msg := c.TestCredentials(ctx, "ghcr.io", "u", "bad", "ghcr.io/o/secret"); ok || !strings.Contains(msg, "rejected the username or token") {
		t.Fatalf("bad: %v %q", ok, msg)
	}
	if ok, msg := c.TestCredentials(ctx, "ghcr.io", "u", "right", "o/missing"); ok || !strings.Contains(msg, "can't be read") && !strings.Contains(msg, "not found") {
		t.Fatalf("missing: %v %q", ok, msg)
	}
}
