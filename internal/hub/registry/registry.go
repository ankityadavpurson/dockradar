// Package registry checks images against their registries: Docker Hub and
// any registry speaking the Docker Registry v2 API (ghcr.io, lscr.io,
// gcr.io, self-hosted ...). It compares tags and manifest digests, signs in
// with saved credentials, and caches results for REGISTRY_CACHE_TTL.
package registry

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/version"
)

// Update statuses.
const (
	StatusUpToDate        = "up_to_date"
	StatusUpdateAvailable = "update_available"
	StatusError           = "error"
	StatusUnknown         = "unknown"
)

const (
	DockerHub         = "docker.io"
	dockerHubRegistry = "registry-1.docker.io"
	maxTagPages       = 20
	manifestAccept    = "application/vnd.docker.distribution.manifest.v2+json," +
		"application/vnd.docker.distribution.manifest.list.v2+json," +
		"application/vnd.oci.image.manifest.v1+json," +
		"application/vnd.oci.image.index.v1+json"
)

var dockerHubAliases = map[string]bool{
	"docker.io": true, "index.docker.io": true, "registry-1.docker.io": true,
	"registry.hub.docker.com": true, "hub.docker.com": true,
}

var schemeRE = regexp.MustCompile(`^[a-z]+://`)

// NormalizeHost: 'https://GHCR.io/' → 'ghcr.io'; every Docker Hub alias → 'docker.io'.
func NormalizeHost(host string) string {
	h := schemeRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(host)), "")
	h, _, _ = strings.Cut(h, "/")
	if dockerHubAliases[h] {
		return DockerHub
	}
	return h
}

// HostOf is the registry host of a repository ('nginx' → 'docker.io').
func HostOf(repository string) string {
	first, _, ok := strings.Cut(repository, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return NormalizeHost(first)
	}
	return DockerHub
}

// CredentialLookup returns saved credentials for a normalized host.
type CredentialLookup func(host string) (username, password string, ok bool)

// Result of checking one image.
type Result struct {
	LatestTag string
	Status    string
	Error     string // why the check failed (Status == error), else ""
	// The local digest was compared with the registry's and matched.
	DigestVerified bool
}

// checkError is a failure with a message fit for the UI.
type checkError struct{ msg string }

func (e *checkError) Error() string { return e.msg }

func errorf(format string, a ...any) error { return &checkError{fmt.Sprintf(format, a...)} }

func authHint(host string) string {
	switch host {
	case "ghcr.io":
		return " (use a classic GitHub token with the read:packages scope)"
	case DockerHub:
		return " (use a Docker Hub access token with read access)"
	}
	return ""
}

type cacheEntry struct {
	at  time.Time
	res Result
}

// user + a hash of the password: a token earned with one password must not
// answer for another (e.g. when testing new credentials).
type tokenKey struct{ realm, service, scope, user string }

type tokenEntry struct {
	expires time.Time
	token   string
}

// Checker checks images. It is safe for concurrent use.
type Checker struct {
	HTTP  *http.Client
	Creds CredentialLookup
	Log   *slog.Logger
	// Endpoints, overridable in tests.
	HubAPI  string                   // https://hub.docker.com/v2
	BaseURL func(host string) string // "https://" + host

	mu    sync.Mutex
	ttl   time.Duration
	cache map[string]cacheEntry

	tokMu  sync.Mutex
	tokens map[tokenKey]tokenEntry
}

// New returns a Checker with the given cache TTL.
func New(creds CredentialLookup, ttl time.Duration, log *slog.Logger) *Checker {
	if log == nil {
		log = slog.Default()
	}
	if creds == nil {
		creds = func(string) (string, string, bool) { return "", "", false }
	}
	return &Checker{
		HTTP: &http.Client{Timeout: 10 * time.Second}, Creds: creds, Log: log,
		HubAPI:  "https://hub.docker.com/v2",
		BaseURL: func(host string) string { return "https://" + host },
		ttl:     ttl, cache: map[string]cacheEntry{}, tokens: map[tokenKey]tokenEntry{},
	}
}

// SetTTL applies a new cache TTL; cached results are dropped.
func (c *Checker) SetTTL(ttl time.Duration) {
	c.mu.Lock()
	c.ttl, c.cache = ttl, map[string]cacheEntry{}
	c.mu.Unlock()
}

// Invalidate drops cached results for a repository.
func (c *Checker) Invalidate(repository string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.cache {
		if strings.HasPrefix(k, repository+":") {
			delete(c.cache, k)
		}
	}
}

// CredentialsChanged forgets cached results and tokens.
func (c *Checker) CredentialsChanged() {
	c.tokMu.Lock()
	c.tokens = map[tokenKey]tokenEntry{}
	c.tokMu.Unlock()
	c.mu.Lock()
	c.cache = map[string]cacheEntry{}
	c.mu.Unlock()
}

// lookup is the state of one check.
type lookup struct {
	creds    CredentialLookup
	rejected bool // saved credentials were refused
	verified bool // local digest matched the registry's
}

func (l *lookup) cred(host string) (string, string, bool) {
	return l.creds(NormalizeHost(host))
}

// Check compares repository:tag (running localDigest) with its registry.
func (c *Checker) Check(ctx context.Context, repository, tag, localDigest string) Result {
	// The digest is part of the key: containers on the same tag can run
	// different images.
	key := repository + ":" + tag + "@" + localDigest
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.at) < c.ttl {
		c.mu.Unlock()
		return e.res
	}
	c.mu.Unlock()

	l := &lookup{creds: c.Creds}
	latest, status, err := c.fetch(ctx, l, repository, tag, localDigest)
	res := Result{LatestTag: latest, Status: status}
	if err != nil {
		res = Result{LatestTag: "unknown", Status: StatusError, Error: c.describe(l, repository, err)}
	}
	res.DigestVerified = res.Status == StatusUpToDate && l.verified
	if c.ttl > 0 {
		c.mu.Lock()
		c.cache[key] = cacheEntry{at: time.Now(), res: res}
		c.mu.Unlock()
	}
	return res
}

func (c *Checker) describe(l *lookup, repository string, err error) string {
	var ce *checkError
	msg := ""
	switch {
	case errors.As(err, &ce):
		msg = ce.msg
		if l.rejected {
			host := NormalizeHost(splitRegistry(normalizeRepo(repository)).host)
			msg = fmt.Sprintf("Credentials for %s were rejected - check the username and token%s", host, authHint(host))
		}
		c.Log.Warn("registry check failed", "repository", repository, "error", msg)
	case isNetErr(err):
		c.Log.Warn("network error checking registry", "repository", repository, "error", err)
		msg = "Network error reaching registry"
	default:
		c.Log.Warn("registry check failed", "repository", repository, "error", err)
		msg = "Check failed: " + err.Error()
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

func isNetErr(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}

func normalizeRepo(repo string) string {
	for _, p := range []string{"docker.io/", "index.docker.io/"} {
		if strings.HasPrefix(repo, p) {
			return repo[len(p):]
		}
	}
	return repo
}

func isDockerHub(repo string) bool {
	if strings.HasPrefix(repo, "docker.io/") || strings.HasPrefix(repo, "index.docker.io/") {
		return true
	}
	parts := strings.Split(repo, "/")
	return len(parts) == 1 || (len(parts) == 2 && !strings.ContainsAny(parts[0], ".:"))
}

type regName struct{ host, name string }

func splitRegistry(repo string) regName {
	first, rest, ok := strings.Cut(repo, "/")
	if ok && strings.ContainsAny(first, ".:") {
		return regName{first, rest}
	}
	return regName{dockerHubRegistry, repo}
}

func (c *Checker) fetch(ctx context.Context, l *lookup, repository, tag, localDigest string) (string, string, error) {
	if isDockerHub(repository) {
		repo := normalizeRepo(repository)
		path := repo
		if !strings.Contains(repo, "/") {
			path = "library/" + repo
		}
		return c.checkDockerHub(ctx, l, path, tag, localDigest)
	}
	return c.checkV2(ctx, l, repository, tag, localDigest)
}

func (c *Checker) get(ctx context.Context, method, u string, header http.Header, user, pass string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", "DockRadar/"+version.Version)
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	return c.HTTP.Do(req)
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
}

func (c *Checker) checkDockerHub(ctx context.Context, l *lookup, path, tag, localDigest string) (string, string, error) {
	u := fmt.Sprintf("%s/repositories/%s/tags?page_size=100&ordering=last_updated", c.HubAPI, path)
	resp, err := c.get(ctx, http.MethodGet, u, nil, "", "")
	if err != nil {
		return "", "", err
	}
	defer drain(resp)
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
		if _, _, ok := l.cred(DockerHub); ok {
			// Private repositories are hidden from the anonymous Hub API; the
			// registry API accepts the saved credentials.
			return c.checkV2(ctx, l, dockerHubRegistry+"/"+path, tag, localDigest)
		}
	}
	if resp.StatusCode == 404 {
		return "", "", errorf("Repository not found on Docker Hub - if it is private, " +
			"add credentials for docker.io in Settings → Registries")
	}
	if resp.StatusCode != 200 {
		return "", "", errorf("Docker Hub returned HTTP %d", resp.StatusCode)
	}
	var data struct {
		Results []struct{ Name string } `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", "", err
	}
	if len(data.Results) == 0 {
		return "", "", errorf("No tags found in registry")
	}
	tags := make([]string, len(data.Results))
	for i, r := range data.Results {
		tags[i] = r.Name
	}
	return c.compare(ctx, l, dockerHubRegistry, path, tag, localDigest, NewerTag(tags, tag))
}

// compare turns the newest tag into a status, comparing digests when the
// tag stays the same (catches rebuilds of floating tags like latest).
func (c *Checker) compare(ctx context.Context, l *lookup, host, name, tag, localDigest, latest string) (string, string, error) {
	if latest == "unknown" {
		return "", "", errorf("No tag comparable to '%s' found in registry", tag)
	}
	if latest != tag {
		return latest, StatusUpdateAvailable, nil
	}
	if localDigest != "" {
		if remote := c.remoteDigest(ctx, l, host, name, tag); remote != "" {
			if remote != localDigest {
				return tag, StatusUpdateAvailable, nil
			}
			l.verified = true
		}
	}
	return tag, StatusUpToDate, nil
}

func (c *Checker) checkV2(ctx context.Context, l *lookup, repository, tag, localDigest string) (string, string, error) {
	r := splitRegistry(repository)
	resp, auth, err := c.getWithAuth(ctx, l, http.MethodGet, c.BaseURL(r.host)+"/v2/"+r.name+"/tags/list", r.host, r.name, nil)
	if err != nil {
		return "", "", err
	}
	defer drain(resp)
	if resp.StatusCode == 200 {
		tags, err := c.readAllTags(ctx, resp, auth)
		if err != nil {
			return "", "", err
		}
		return c.compare(ctx, l, r.host, r.name, tag, localDigest, NewerTag(tags, tag))
	}
	// Tag listing refused: many registries still serve manifests.
	if (resp.StatusCode == 401 || resp.StatusCode == 403) && localDigest != "" {
		if remote := c.remoteDigest(ctx, l, r.host, r.name, tag); remote != "" {
			if remote != localDigest {
				return tag, StatusUpdateAvailable, nil
			}
			l.verified = true
			return tag, StatusUpToDate, nil
		}
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		host := NormalizeHost(r.host)
		if _, _, ok := l.cred(host); ok {
			return "", "", errorf("Credentials for %s were rejected or can't read this image - "+
				"check the username and token%s", host, authHint(host))
		}
		return "", "", errorf("Registry requires authentication to read tags - "+
			"add credentials for %s in Settings → Registries", host)
	}
	return "", "", errorf("Registry returned HTTP %d", resp.StatusCode)
}

func (c *Checker) remoteDigest(ctx context.Context, l *lookup, host, name, tag string) string {
	h := http.Header{"Accept": {manifestAccept}}
	resp, _, err := c.getWithAuth(ctx, l, http.MethodHead, c.BaseURL(host)+"/v2/"+name+"/manifests/"+tag, host, name, h)
	if err != nil {
		c.Log.Debug("could not fetch remote digest", "image", host+"/"+name+":"+tag, "error", err)
		return ""
	}
	defer drain(resp)
	if resp.StatusCode != 200 {
		return ""
	}
	return resp.Header.Get("Docker-Content-Digest")
}

// getWithAuth requests u, answering a 401 challenge (Bearer token or Basic)
// with an anonymous token or the saved credentials. It returns the
// Authorization header used ("" if none).
func (c *Checker) getWithAuth(ctx context.Context, l *lookup, method, u, host, name string, h http.Header) (*http.Response, string, error) {
	resp, err := c.get(ctx, method, u, h, "", "")
	if err != nil || resp.StatusCode != 401 {
		return resp, "", err
	}
	auth := c.authorizationFor(ctx, l, resp.Header.Get("WWW-Authenticate"), host, name)
	if auth == "" {
		return resp, "", nil
	}
	drain(resp)
	h2 := http.Header{}
	for k, v := range h {
		h2[k] = v
	}
	h2.Set("Authorization", auth)
	resp, err = c.get(ctx, method, u, h2, "", "")
	return resp, auth, err
}

var (
	realmRE   = regexp.MustCompile(`realm="([^"]+)"`)
	serviceRE = regexp.MustCompile(`service="([^"]+)"`)
	scopeRE   = regexp.MustCompile(`scope="([^"]+)"`)
)

func match(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

func (c *Checker) authorizationFor(ctx context.Context, l *lookup, challenge, host, name string) string {
	scheme, _, _ := strings.Cut(challenge, " ")
	switch strings.ToLower(scheme) {
	case "basic":
		user, pass, ok := l.cred(host)
		if !ok {
			return ""
		}
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	case "bearer":
		realm := match(realmRE, challenge)
		if realm == "" {
			return ""
		}
		scope := match(scopeRE, challenge)
		if scope == "" {
			scope = "repository:" + name + ":pull"
		}
		if tok := c.fetchToken(ctx, l, realm, match(serviceRE, challenge), scope, host); tok != "" {
			return "Bearer " + tok
		}
	}
	return ""
}

// fetchToken gets (and briefly caches) a token from a registry token realm,
// signed in with the saved credentials when there are any.
func (c *Checker) fetchToken(ctx context.Context, l *lookup, realm, service, scope, host string) string {
	user, pass, ok := l.cred(host)
	if !ok {
		user, pass = "", ""
	}
	id := ""
	if user != "" {
		sum := sha256.Sum256([]byte(user + ":" + pass))
		id = hex.EncodeToString(sum[:8])
	}
	key := tokenKey{realm, service, scope, id}
	c.tokMu.Lock()
	if e, ok := c.tokens[key]; ok && time.Now().Before(e.expires) {
		c.tokMu.Unlock()
		return e.token
	}
	c.tokMu.Unlock()

	q := url.Values{}
	if service != "" {
		q.Set("service", service)
	}
	if scope != "" {
		q.Set("scope", scope)
	}
	u := realm
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + q.Encode()
	}
	resp, err := c.get(ctx, http.MethodGet, u, nil, user, pass)
	if err != nil {
		c.Log.Debug("could not get registry token", "host", host, "error", err)
		return ""
	}
	defer drain(resp)
	if user != "" && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		c.Log.Warn("registry rejected the saved credentials", "host", NormalizeHost(host), "status", resp.StatusCode)
		l.rejected = true
		return ""
	}
	if resp.StatusCode != 200 {
		return ""
	}
	var data struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
		ExpiresIn   any    `json:"expires_in"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return ""
	}
	tok := data.Token
	if tok == "" {
		tok = data.AccessToken
	}
	if tok == "" {
		return ""
	}
	ttl := 60
	if f, ok := data.ExpiresIn.(float64); ok && f > 0 {
		ttl = int(f)
	}
	c.tokMu.Lock()
	c.tokens[key] = tokenEntry{expires: time.Now().Add(time.Duration(max(10, ttl-10)) * time.Second), token: tok}
	c.tokMu.Unlock()
	return tok
}

var nextLinkRE = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="?next"?`)

// readAllTags reads a tag list, following `Link: <...>; rel="next"` pages.
func (c *Checker) readAllTags(ctx context.Context, first *http.Response, auth string) ([]string, error) {
	var page struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(first.Body).Decode(&page); err != nil {
		return nil, err
	}
	tags := page.Tags
	resp := first
	for i := 1; i < maxTagPages; i++ {
		m := nextLinkRE.FindStringSubmatch(resp.Header.Get("Link"))
		if m == nil {
			break
		}
		next, err := resp.Request.URL.Parse(m[1])
		if err != nil {
			break
		}
		h := http.Header{}
		if auth != "" {
			h.Set("Authorization", auth)
		}
		r, err := c.get(ctx, http.MethodGet, next.String(), h, "", "")
		if err != nil {
			break
		}
		if r.StatusCode != 200 {
			drain(r)
			break
		}
		page.Tags = nil
		err = json.NewDecoder(r.Body).Decode(&page)
		drain(r)
		if err != nil {
			break
		}
		tags = append(tags, page.Tags...)
		resp = r
	}
	return tags, nil
}

// TestCredentials tries signing in to a registry and, when a repository is
// given, reading its tags. It returns whether it worked and a message.
func (c *Checker) TestCredentials(ctx context.Context, host, username, password, repository string) (bool, string) {
	host = NormalizeHost(host)
	apiHost := host
	if host == DockerHub {
		apiHost = dockerHubRegistry
	}
	name := strings.TrimSpace(repository)
	if name != "" {
		for _, p := range []string{host + "/", apiHost + "/", "docker.io/", "index.docker.io/"} {
			if strings.HasPrefix(name, p) {
				name = name[len(p):]
				break
			}
		}
		name, _, _ = strings.Cut(name, "@")
		if last := name[strings.LastIndex(name, "/")+1:]; strings.Contains(last, ":") {
			name = name[:strings.LastIndex(name, ":")]
		}
		if host == DockerHub && !strings.Contains(name, "/") {
			name = "library/" + name
		}
	}
	l := &lookup{creds: func(string) (string, string, bool) { return username, password, true }}
	u := c.BaseURL(apiHost) + "/v2/"
	if name != "" {
		u = c.BaseURL(apiHost) + "/v2/" + name + "/tags/list?n=1"
	}
	resp, _, err := c.getWithAuth(ctx, l, http.MethodGet, u, apiHost, name, nil)
	if err != nil {
		return false, fmt.Sprintf("Could not reach %s (%v).", apiHost, err)
	}
	defer drain(resp)
	if name == "" && resp.StatusCode == 401 && !l.rejected {
		// /v2/ asks for a token without a scope on some registries: fetch
		// one anyway to check the login itself.
		ch := resp.Header.Get("WWW-Authenticate")
		if realm := match(realmRE, ch); realm != "" && c.fetchToken(ctx, l, realm, match(serviceRE, ch), "", apiHost) != "" {
			return true, fmt.Sprintf("Signed in to %s.", host)
		}
	}
	switch {
	case l.rejected:
		return false, fmt.Sprintf("%s rejected the username or token%s.", host, authHint(host))
	case resp.StatusCode == 200 && name != "":
		return true, fmt.Sprintf("Signed in - %s can be read.", name)
	case resp.StatusCode == 200:
		return true, fmt.Sprintf("Signed in to %s.", host)
	case (resp.StatusCode == 401 || resp.StatusCode == 403) && name != "":
		return false, fmt.Sprintf("%s can't be read with these credentials%s.", name, authHint(host))
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return false, fmt.Sprintf("%s rejected the username or token%s.", host, authHint(host))
	case resp.StatusCode == 404 && name != "":
		return false, fmt.Sprintf("%s was not found on %s.", name, host)
	}
	return false, fmt.Sprintf("%s returned HTTP %d.", apiHost, resp.StatusCode)
}
