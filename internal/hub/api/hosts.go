package api

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
)

func hostJSON(h agents.Host) map[string]any {
	var started *string
	if h.Online && !h.Info.StartedAt.IsZero() {
		v := h.Info.StartedAt.UTC().Format(time.RFC3339)
		started = &v
	}
	var seen *string
	if !h.LastSeen.IsZero() {
		v := h.LastSeen.UTC().Format(time.RFC3339)
		seen = &v
	}
	return map[string]any{
		"id": h.ID, "name": h.Name, "is_local": h.IsLocal, "readonly": h.ReadOnly,
		"agent_readonly": h.Info.ReadOnly, "online": h.Online, "last_seen": seen,
		"created_at": h.CreatedAt.UTC().Format(time.RFC3339), "key_pinned": h.KeyPinned,
		"agent_version": h.Info.AgentVersion, "docker_version": h.Info.DockerVersion, "os_arch": h.Info.OSArch,
		"agent_started_at": started, "compose_cli": h.Info.ComposeCLI, "docker_connected": h.Online && h.Info.DockerConnected,
	}
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	for _, h := range s.Hosts.Hosts() {
		out = append(out, hostJSON(h))
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": out, "hub_key": s.Hosts.HubKey()})
}

func (s *Server) hostErr(w http.ResponseWriter, err error) {
	var ve *agents.ValidationError
	switch {
	case errors.As(err, &ve):
		writeJSON(w, http.StatusUnprocessableEntity, detail(map[string]any{"errors": ve.Errors}))
	case errors.Is(err, agents.ErrNotFound):
		writeJSON(w, http.StatusNotFound, detail("Host not found."))
	case errors.Is(err, agents.ErrIsLocal):
		writeJSON(w, http.StatusBadRequest, detail("The local host is managed by the hub itself - set LOCAL_AGENT=false to drop it."))
	default:
		s.fail(w, err)
	}
}

// hubURL is the address agents should dial: APP_URL when it has been set,
// else what the browser used to reach the hub (the default APP_URL is only
// a placeholder).
func (s *Server) hubURL(r *http.Request) string {
	if s.Settings.Source("APP_URL") != "default" {
		if u := strings.TrimRight(s.Settings.String("APP_URL"), "/"); u != "" {
			return u
		}
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
		host = strings.TrimSpace(strings.Split(fh, ",")[0])
	}
	return scheme + "://" + host
}

func isLoopback(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

var releaseRE = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// enrolment is the answer to adding a host or rotating its token: the
// token (shown once) and ready-to-paste install commands.
func (s *Server) enrolment(r *http.Request, h agents.Host, token string) map[string]any {
	hub := s.hubURL(r)
	key := s.Hosts.HubKey()
	tag := "latest"
	if releaseRE.MatchString(s.Version) {
		tag = strings.TrimPrefix(s.Version, "v")
	}
	image := "ankityadavpurson/dockradar-agent:" + tag
	dockerRun := strings.Join([]string{
		"docker run -d --name dockradar-agent --restart unless-stopped",
		"  -v /var/run/docker.sock:/var/run/docker.sock",
		"  -v dockradar-agent:/data",
		"  -e HUB_URL=" + shellQuote(hub),
		"  -e TOKEN=" + shellQuote(token),
		"  -e HUB_KEY=" + shellQuote(key),
		"  " + image,
	}, " \\\n")
	compose := fmt.Sprintf(`services:
  dockradar-agent:
    image: %s
    container_name: dockradar-agent
    restart: unless-stopped
    environment:
      HUB_URL: "%s"
      TOKEN: "%s"
      HUB_KEY: "%s"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - dockradar-agent:/data
      # For compose updates, mount your stack folders at the same paths:
      # - /srv/stacks:/srv/stacks

volumes:
  dockradar-agent:
`, image, hub, token, key)
	// The agent from the same release as the hub (the latest one for dev builds).
	installer, pin := "https://github.com/ankityadavpurson/dockradar/releases/latest/download/install.sh", ""
	if tag != "latest" {
		installer = "https://github.com/ankityadavpurson/dockradar/releases/download/v" + tag + "/install.sh"
		pin = " --version " + tag
	}
	native := fmt.Sprintf("curl -fsSL %s | sudo bash -s -- --agent%s --hub-url %s --token %s --hub-key %s",
		installer, pin, shellQuote(hub), shellQuote(token), shellQuote(key))

	warnings := []string{}
	if u, err := url.Parse(hub); err == nil && u.Scheme == "http" && !isLoopback(u.Host) {
		warnings = append(warnings, "The hub is reached over plain HTTP: the agent's traffic (including registry "+
			"credentials sent with updates) isn't encrypted. Put the hub behind HTTPS and set APP_URL to its https:// address.")
	}
	return map[string]any{
		"host": hostJSON(h), "token": token, "hub_key": key, "hub_url": hub,
		"install":  map[string]any{"docker_run": dockerRun, "compose_yaml": compose, "native": native},
		"warnings": warnings,
	}
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name *string `json:"name"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Name == nil {
		bodyError(w, "name: Field required")
		return
	}
	h, token, err := s.Hosts.Create(r.Context(), *body.Name)
	if err != nil {
		s.hostErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.enrolment(r, h, token))
}

func (s *Server) patchHost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     *string `json:"name"`
		ReadOnly *bool   `json:"readonly"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	h, err := s.Hosts.Update(r.Context(), r.PathValue("id"), body.Name, body.ReadOnly)
	if err != nil {
		s.hostErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"host": hostJSON(h)})
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, _, ok := s.Hosts.Get(id)
	if err := s.Hosts.Delete(r.Context(), id); err != nil {
		s.hostErr(w, err)
		return
	}
	name := id
	if ok {
		name = h.Name
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Host '%s' removed.", name)})
}

func (s *Server) rotateHostToken(w http.ResponseWriter, r *http.Request) {
	h, token, err := s.Hosts.RotateToken(r.Context(), r.PathValue("id"))
	if err != nil {
		s.hostErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.enrolment(r, h, token))
}
