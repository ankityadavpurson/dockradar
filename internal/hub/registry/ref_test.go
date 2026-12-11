package registry

import "testing"

func TestCanonicalRepo(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":                          "docker.io/library/nginx",
		"library/nginx":                  "docker.io/library/nginx",
		"docker.io/library/nginx":        "docker.io/library/nginx",
		"index.docker.io/library/nginx":  "docker.io/library/nginx",
		"nginx:1.25":                     "docker.io/library/nginx",
		"me/app":                         "docker.io/me/app",
		"GHCR.io/Me/App:main":            "ghcr.io/me/app",
		"localhost:5000/app":             "localhost:5000/app",
		"localhost:5000/app:dev":         "localhost:5000/app",
		"registry.example.com:443/a/b/c": "registry.example.com:443/a/b/c",
		"nginx@sha256:abc":               "docker.io/library/nginx",
	} {
		if got := CanonicalRepo(in); got != want {
			t.Errorf("CanonicalRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitRef(t *testing.T) {
	ok := []struct{ in, repo, tag string }{
		{"nginx", "docker.io/library/nginx", ""},
		{"nginx:latest", "docker.io/library/nginx", "latest"},
		{"ghcr.io/me/app:main", "ghcr.io/me/app", "main"},
		{"localhost:5000/app", "localhost:5000/app", ""},
		{" localhost:5000/app:v1.2 ", "localhost:5000/app", "v1.2"},
	}
	for _, c := range ok {
		repo, tag, err := SplitRef(c.in)
		if err != nil || repo != c.repo || tag != c.tag {
			t.Errorf("SplitRef(%q) = %q, %q, %v; want %q, %q", c.in, repo, tag, err, c.repo, c.tag)
		}
	}
	for _, in := range []string{"", "nginx@sha256:abc", "nginx:", "bad image", "ghcr.io/", "a:b:c/d", "nginx:bad tag"} {
		if _, _, err := SplitRef(in); err == nil {
			t.Errorf("SplitRef(%q): want an error", in)
		}
	}
}

func TestShortRepo(t *testing.T) {
	for in, want := range map[string]string{
		"docker.io/library/nginx": "nginx", "docker.io/me/app": "me/app", "ghcr.io/library/x": "ghcr.io/library/x",
	} {
		if got := ShortRepo(in); got != want {
			t.Errorf("ShortRepo(%q) = %q, want %q", in, got, want)
		}
	}
}
