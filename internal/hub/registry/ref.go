package registry

import (
	"errors"
	"regexp"
	"strings"
)

// CanonicalRepo is the full name of an image repository, so names that
// refer to the same image compare equal: 'nginx', 'library/nginx' and
// 'docker.io/library/nginx' are all 'docker.io/library/nginx';
// 'GHCR.io/Me/App' is 'ghcr.io/me/app'. A tag or digest is dropped.
func CanonicalRepo(ref string) string {
	repo, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(ref)), "@")
	repo = schemeRE.ReplaceAllString(repo, "")
	repo = strings.Trim(repo, "/")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i] // a tag, not a registry port
	}
	first, rest, ok := strings.Cut(repo, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host := NormalizeHost(first)
		if host != DockerHub {
			return host + "/" + rest
		}
		repo = rest
	}
	if repo != "" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	return DockerHub + "/" + repo
}

var (
	repoPathRE = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	regHostRE  = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:\d{1,5})?$`)
	tagRE      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// SplitRef splits an image reference into its canonical repository and its
// tag (” when it has none), refusing digests and malformed names.
func SplitRef(ref string) (repo, tag string, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", errors.New("An image is required.")
	}
	if strings.Contains(ref, "@") {
		return "", "", errors.New("Use an image name with an optional tag, not a digest.")
	}
	name := ref
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		name, tag = ref[:i], ref[i+1:]
		if !tagRE.MatchString(tag) {
			return "", "", errors.New("The tag is not valid.")
		}
	}
	if !validName(strings.ToLower(name)) {
		return "", "", errors.New("Not a valid image name, e.g. nginx or ghcr.io/owner/app.")
	}
	return CanonicalRepo(name), tag, nil
}

// ShortRepo is how an image is usually written: Docker Hub names without
// 'docker.io/' (and official images without 'library/').
func ShortRepo(canonical string) string {
	s := strings.TrimPrefix(canonical, DockerHub+"/")
	if s != canonical {
		s = strings.TrimPrefix(s, "library/")
	}
	return s
}

// validName checks an image name without its tag: an optional registry
// host, then the repository path.
func validName(name string) bool {
	first, rest, ok := strings.Cut(name, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return regHostRE.MatchString(first) && repoPathRE.MatchString(rest)
	}
	return repoPathRE.MatchString(name)
}
