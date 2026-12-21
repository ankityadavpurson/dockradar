package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/ankityadavpurson/dockradar/internal/composeedit"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/settings"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

const maxComposeFileSize = 1 << 20 // 1 MiB

func (s *Server) routes(mux *http.ServeMux) {
	h := mux.HandleFunc
	h("GET /api/health", s.health)
	h("GET /api/about", s.about)
	h("POST /api/email/test", s.emailTest)
	h("GET /api/settings", s.getSettings)
	h("PUT /api/settings", s.putSettings)

	h("GET /api/registries", s.listRegistries)
	h("PUT /api/registries/{host...}", s.putRegistry)
	h("DELETE /api/registries/{host...}", s.deleteRegistry)
	h("POST /api/registries/test", s.testRegistry)

	h("GET /api/hosts", s.listHosts)
	h("POST /api/hosts", s.createHost)
	h("PATCH /api/hosts/{id}", s.patchHost)
	h("DELETE /api/hosts/{id}", s.deleteHost)
	h("POST /api/hosts/{id}/rotate-token", s.rotateHostToken)
	h("GET /api/agent/ws", s.Hosts.ServeWS)

	h("GET /api/containers", s.listContainers)
	h("GET /api/containers/{name}", s.getContainer)
	h("DELETE /api/containers/{name}", s.deleteContainer)
	h("GET /api/containers/{name}/details", s.containerDetails)
	h("GET /api/containers/{name}/logs", s.containerLogs)
	h("GET /api/containers/{name}/logs/ws", s.containerLogsWS)
	h("POST /api/containers/{name}/scan", s.scanContainer)
	h("POST /api/containers/{name}/update", s.updateContainer)
	h("GET /api/containers/{name}/compose-diff", s.composeDiff)
	h("POST /api/containers/{name}/compose-update", s.composeUpdate)
	h("PUT /api/containers/{name}/auto-update", s.autoUpdate)

	h("POST /api/scan", s.scan)
	h("GET /api/scan/status", s.scanStatus)
	h("POST /api/update/selected", s.updateSelected)
	h("POST /api/update/all", s.updateAll)

	h("GET /api/webhooks", s.listWebhooks)
	h("POST /api/webhooks", s.createWebhook)
	h("DELETE /api/webhooks/{id}", s.deleteWebhook)
	h("POST /api/webhooks/{id}/rotate-token", s.rotateWebhookToken)
	h("POST "+hookPath, s.triggerWebhook)

	h("POST /api/compose", s.uploadCompose)
	h("GET /api/compose", s.listCompose)
	h("GET /api/compose/associations", s.listAssociations)
	h("POST /api/compose/associate", s.associate)
	h("DELETE /api/compose/associate/{name}", s.disassociate)
	h("POST /api/compose/associate/{name}/reset", s.resetAssociation)
	h("DELETE /api/compose/{file_id}", s.deleteCompose)
	h("GET /api/compose/{file_id}/content", s.composeContent)
	h("PUT /api/compose/{file_id}", s.putCompose)
	h("PATCH /api/compose/{file_id}", s.patchCompose)
	h("GET /api/compose/{file_id}/links", s.stackLinks)
	h("GET /api/compose/{file_id}/check", s.checkCompose)
	h("PUT /api/compose/{file_id}/companions", s.putCompanion)
	h("DELETE /api/compose/{file_id}/companions/{path...}", s.deleteCompanion)
	h("GET /api/compose/{file_id}/download", s.downloadCompose)
}

// ── health, email, settings ─────────────────────────────────────────────────

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Core.Health(r.Context(), s.Version))
}

var startedAt = time.Now()

// about reports what this build is: versions, platform and uptime.
func (s *Server) about(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"version": s.Version, "go_version": runtime.Version(),
		"os_arch": runtime.GOOS + "/" + runtime.GOARCH, "protocol_version": protocol.Version,
		"started_at": startedAt.UTC().Format(time.RFC3339),
		"repository": "https://github.com/ankityadavpurson/dockradar", "license": "MIT",
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			switch kv.Key {
			case "vcs.revision":
				if len(kv.Value) > 7 {
					kv.Value = kv.Value[:7]
				}
				out["commit"] = kv.Value
			case "vcs.time":
				out["commit_time"] = kv.Value
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) emailTest(w http.ResponseWriter, r *http.Request) {
	ok, msg := s.Mail.SendTest()
	writeJSON(w, http.StatusOK, map[string]any{"success": ok, "message": msg})
}

func (s *Server) settingsView(extra map[string]any) map[string]any {
	data, _ := json.Marshal(s.Settings.View())
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsView(nil))
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Values map[string]any `json:"values"`
		Reset  []string       `json:"reset"`
	}
	if !readJSON(w, r, &body, true) {
		return
	}
	changed, err := s.Settings.Update(body.Values, body.Reset)
	var ve *settings.ValidationError
	switch {
	case errors.As(err, &ve):
		writeJSON(w, http.StatusUnprocessableEntity, detail(map[string]any{"errors": ve.Errors}))
		return
	case err != nil:
		s.Log.Error("could not save settings", "error", err)
		writeJSON(w, http.StatusInternalServerError, detail(fmt.Sprintf("Could not save settings: %v", err)))
		return
	}
	keys := make([]string, 0, len(changed))
	for k := range changed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s.Core.SettingsChanged(keys)
	writeJSON(w, http.StatusOK, s.settingsView(map[string]any{"changed": keys}))
}

// ── registries ──────────────────────────────────────────────────────────────

func (s *Server) registriesView(extra map[string]any) map[string]any {
	out := map[string]any{"registries": s.Creds.List()}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (s *Server) listRegistries(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.registriesView(nil))
}

func credErr(w http.ResponseWriter, err error) bool {
	var ve *creds.ValidationError
	if errors.As(err, &ve) {
		writeJSON(w, http.StatusUnprocessableEntity, detail(map[string]any{"errors": ve.Errors}))
		return true
	}
	return false
}

func (s *Server) putRegistry(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username *string `json:"username"`
		Password *string `json:"password"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Username == nil {
		bodyError(w, "username: Field required")
		return
	}
	host, err := s.Creds.Upsert(r.Context(), r.PathValue("host"), *body.Username, body.Password)
	if err != nil {
		if !credErr(w, err) {
			s.Log.Error("could not save registry credentials", "error", err)
			writeJSON(w, http.StatusInternalServerError, detail(fmt.Sprintf("Could not save registry credentials: %v", err)))
		}
		return
	}
	writeJSON(w, http.StatusOK, s.registriesView(map[string]any{"host": host}))
}

func (s *Server) deleteRegistry(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	removed, err := s.Creds.Delete(r.Context(), host)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detail(fmt.Sprintf("Could not save registry credentials: %v", err)))
		return
	}
	if !removed {
		writeJSON(w, http.StatusNotFound, detail("No credentials saved for "+registry.NormalizeHost(host)))
		return
	}
	writeJSON(w, http.StatusOK, s.registriesView(nil))
}

func (s *Server) testRegistry(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Host     *string `json:"host"`
		Username *string `json:"username"`
		Password *string `json:"password"`
		Image    *string `json:"image"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Host == nil {
		bodyError(w, "host: Field required")
		return
	}
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	username, password := strings.TrimSpace(deref(body.Username)), deref(body.Password)
	if password == "" {
		if u, p, ok := s.Creds.Get(*body.Host); ok {
			password = p
			if username == "" {
				username = u
			}
		}
	}
	if _, err := creds.Validate(*body.Host, username, &password, true); err != nil {
		credErr(w, err)
		return
	}
	ok, msg := s.Registry.TestCredentials(r.Context(), *body.Host, username, password, deref(body.Image))
	writeJSON(w, http.StatusOK, map[string]any{"success": ok, "message": msg})
}

// ── containers ──────────────────────────────────────────────────────────────

func hostParam(r *http.Request) string { return r.URL.Query().Get("host") }

func (s *Server) listContainers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Core.Containers(r.Context()))
}

func (s *Server) getContainer(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.Container(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

func (s *Server) deleteContainer(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.Remove(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

func (s *Server) containerDetails(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.Details(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

func (s *Server) scanContainer(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.ScanOne(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

func (s *Server) containerLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tail := 200
	if raw := q.Get("tail"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			tail = n
		}
	}
	if q.Get("format") == "json" {
		lines := []string{}
		err := s.Core.StreamLogs(r.Context(), r.PathValue("name"), hostParam(r), tail, false, nil, func(line string) {
			lines = append(lines, line)
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
		return
	}
	follow := q.Get("follow") != "0" && q.Get("follow") != "false"
	flusher, _ := w.(http.Flusher)
	started := false
	err := s.Core.StreamLogs(r.Context(), r.PathValue("name"), hostParam(r), tail, follow, func() {
		started = true
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		if flusher != nil {
			flusher.Flush()
		}
	}, func(line string) {
		b, _ := json.Marshal(line)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	})
	if err != nil {
		if !started {
			s.fail(w, err)
			return
		}
		if r.Context().Err() == nil {
			b, _ := json.Marshal(err.Error())
			_, _ = fmt.Fprintf(w, "event: log_error\ndata: %s\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}
		}
		return
	}
	if started {
		_, _ = io.WriteString(w, "event: done\ndata: {}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func (s *Server) containerLogsWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tail := 200
	if raw := q.Get("tail"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			tail = n
		}
	}
	// Pick our own subprotocol so the one carrying the API key is never
	// echoed back in the response headers.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wsProtocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx := conn.CloseRead(r.Context())
	writeMsg := func(msg map[string]any) {
		data, _ := json.Marshal(msg)
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_ = conn.Write(wctx, websocket.MessageText, data)
	}
	err = s.Core.StreamLogs(ctx, r.PathValue("name"), hostParam(r), tail, true, nil, func(line string) {
		writeMsg(map[string]any{"type": "line", "line": line})
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		writeMsg(map[string]any{"type": "error", "error": err.Error()})
	} else {
		writeMsg(map[string]any{"type": "done"})
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func (s *Server) updateContainer(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.UpdateOne(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

func (s *Server) composeDiff(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.ComposeDiff(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

func (s *Server) composeUpdate(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.ComposeUpdate(r.Context(), r.PathValue("name"), hostParam(r))
	s.result(w, v, err)
}

// autoUpdate sets a container's auto-update mode: {"mode": "off" | "pull" | "compose"}.
func (s *Server) autoUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode *string `json:"mode"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Mode == nil {
		bodyError(w, "mode: Field required")
		return
	}
	v, err := s.Core.SetAutoUpdate(r.Context(), r.PathValue("name"), hostParam(r), *body.Mode)
	s.result(w, v, err)
}

// ── scan & update ───────────────────────────────────────────────────────────

func (s *Server) scan(w http.ResponseWriter, r *http.Request) {
	if err := s.Core.StartScan(); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": "Scan started.", "poll": "/api/scan/status"})
}

func (s *Server) scanStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Core.Status())
}

func (s *Server) updateSelected(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Names []string `json:"names"`
		IDs   []string `json:"ids"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Names == nil && body.IDs == nil {
		bodyError(w, "names: Field required")
		return
	}
	v, err := s.Core.UpdateSelected(r.Context(), body.IDs, body.Names)
	s.result(w, v, err)
}

func (s *Server) updateAll(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.UpdateAll(r.Context())
	s.result(w, v, err)
}

// ── compose files ───────────────────────────────────────────────────────────

func (s *Server) uploadCompose(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxComposeFileSize+64<<10)
	file, hdr, err := r.FormFile("file")
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeJSON(w, http.StatusRequestEntityTooLarge, detail("Compose file too large (max 1 MiB)."))
			return
		}
		bodyError(w, "file: Field required")
		return
	}
	defer file.Close()
	if hdr.Filename == "" || !(strings.HasSuffix(hdr.Filename, ".yml") || strings.HasSuffix(hdr.Filename, ".yaml")) {
		writeJSON(w, http.StatusBadRequest, detail("Only .yml / .yaml files are accepted."))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxComposeFileSize+1))
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(raw) > maxComposeFileSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, detail("Compose file too large (max 1 MiB)."))
		return
	}
	if !utf8.Valid(raw) {
		writeJSON(w, http.StatusBadRequest, detail("Compose file must be UTF-8 encoded text."))
		return
	}
	content := strings.TrimPrefix(string(raw), "\uFEFF")
	f, err := s.Compose.Save(r.Context(), hdr.Filename, content)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, detail(err.Error()))
		return
	}
	// Link it to its running containers right away when one project
	// clearly runs it.
	if g, err := s.Core.InferStack(r.Context(), f.FileID); err == nil {
		f = g
	} else {
		s.Log.Warn("could not infer the compose stack's project", "file_id", f.FileID, "error", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": "Compose file saved.", "compose_file": f.Info()})
}

func (s *Server) listCompose(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Core.Stacks())
}

// patchCompose changes a stack's settings: {label?, project?, host_id?, project_dir?}.
func (s *Server) patchCompose(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("file_id")
	var body composestore.Meta
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.HostID != nil && *body.HostID != "" {
		if _, _, ok := s.Hosts.Get(*body.HostID); !ok {
			writeJSON(w, http.StatusBadRequest, detail(fmt.Sprintf("Host '%s' not found.", *body.HostID)))
			return
		}
	}
	if body.ProjectDir != nil && *body.ProjectDir != "" && composeedit.IsRelativePath(*body.ProjectDir) {
		writeJSON(w, http.StatusBadRequest, detail("The project folder must be an absolute path on the host, e.g. /opt/stacks/app."))
		return
	}
	f, err := s.Compose.SetMeta(r.Context(), id, body)
	switch {
	case errors.Is(err, composestore.ErrNotFound):
		notFoundFile(w, id)
	case err != nil:
		writeJSON(w, http.StatusBadRequest, detail(err.Error()))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"message": "Compose stack updated.", "compose_file": f.Info()})
	}
}

func (s *Server) stackLinks(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.StackLinks(r.PathValue("file_id"))
	s.result(w, v, err)
}

func (s *Server) checkCompose(w http.ResponseWriter, r *http.Request) {
	v, err := s.Core.ComposeCheck(r.Context(), r.PathValue("file_id"), hostParam(r))
	s.result(w, v, err)
}

// maxCompanionSize caps one companion file (.env, env_file, config).
const maxCompanionSize = 256 << 10

// putCompanion adds or replaces a companion file: {path, content}. Its
// content is stored encrypted and never returned.
func (s *Server) putCompanion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("file_id")
	var body struct {
		Path    *string `json:"path"`
		Content *string `json:"content"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Path == nil || body.Content == nil {
		bodyError(w, "path and content are required")
		return
	}
	if len(*body.Content) > maxCompanionSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, detail("File too large (max 256 KiB)."))
		return
	}
	if !utf8.ValidString(*body.Content) {
		writeJSON(w, http.StatusBadRequest, detail("The file must be UTF-8 encoded text."))
		return
	}
	p, err := s.Compose.SetCompanion(r.Context(), id, *body.Path, *body.Content)
	switch {
	case errors.Is(err, composestore.ErrNotFound):
		notFoundFile(w, id)
	case err != nil:
		writeJSON(w, http.StatusBadRequest, detail(err.Error()))
	default:
		f, _ := s.Compose.Get(id)
		writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Saved %s.", p), "compose_file": f.Info()})
	}
}

func (s *Server) deleteCompanion(w http.ResponseWriter, r *http.Request) {
	id, p := r.PathValue("file_id"), r.PathValue("path")
	ok, err := s.Compose.DeleteCompanion(r.Context(), id, p)
	switch {
	case errors.Is(err, composestore.ErrNotFound):
		notFoundFile(w, id)
	case err != nil:
		s.fail(w, err)
	case !ok:
		writeJSON(w, http.StatusNotFound, detail(fmt.Sprintf("'%s' is not a file of this stack.", p)))
	default:
		f, _ := s.Compose.Get(id)
		writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Removed %s.", p), "compose_file": f.Info()})
	}
}

func notFoundFile(w http.ResponseWriter, id string) {
	writeJSON(w, http.StatusNotFound, detail(fmt.Sprintf("Compose file '%s' not found.", id)))
}

func (s *Server) deleteCompose(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("file_id")
	ok, err := s.Compose.Delete(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !ok {
		notFoundFile(w, id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Compose file '%s' deleted.", id)})
}

func (s *Server) composeContent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("file_id")
	f, ok := s.Compose.Get(id)
	if !ok {
		notFoundFile(w, id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file_id": id, "filename": f.Filename, "content": f.Content})
}

func (s *Server) putCompose(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("file_id")
	var body struct {
		Content *string `json:"content"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Content == nil {
		bodyError(w, "content: Field required")
		return
	}
	f, broken, err := s.Compose.Update(r.Context(), id, *body.Content)
	switch {
	case errors.Is(err, composestore.ErrNotFound):
		writeJSON(w, http.StatusUnprocessableEntity, detail(fmt.Sprintf("Compose file '%s' not found.", id)))
	case err != nil:
		writeJSON(w, http.StatusUnprocessableEntity, detail(err.Error()))
	default:
		if broken == nil {
			broken = []composestore.Association{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"message": "Compose file updated.", "compose_file": f.Info(),
			"broken_links": broken})
	}
}

func (s *Server) downloadCompose(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("file_id")
	f, ok := s.Compose.Get(id)
	if !ok {
		notFoundFile(w, id)
		return
	}
	name := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(f.Filename)
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	_, _ = io.WriteString(w, f.Content)
}

// listAssociations lists the containers using a stored compose file, linked
// by hand (via "manual") or matched automatically (via "auto").
func (s *Server) listAssociations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Core.Links())
}

func (s *Server) associate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ContainerName *string `json:"container_name"`
		FileID        *string `json:"file_id"`
		ServiceName   *string `json:"service_name"`
		HostID        string  `json:"host_id"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.ContainerName == nil || body.FileID == nil || body.ServiceName == nil {
		bodyError(w, "container_name, file_id and service_name are required")
		return
	}
	host := s.Core.AssociationHost(*body.ContainerName, body.HostID)
	if host == "" {
		writeJSON(w, http.StatusBadRequest, detail("No Docker host to associate the container with."))
		return
	}
	ok, err := s.Compose.Associate(r.Context(), host, *body.ContainerName, *body.FileID, *body.ServiceName)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, detail(fmt.Sprintf("File '%s' or service '%s' not found.", *body.FileID, *body.ServiceName)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"message": fmt.Sprintf("Associated '%s' with %s/%s.", *body.ContainerName, *body.FileID, *body.ServiceName)})
}

// disassociate stops a container using a stored compose file (it is
// excluded from automatic matching when that would relink it).
func (s *Server) disassociate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.Core.Unlink(r.Context(), name, s.Core.AssociationHost(name, hostParam(r))); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Association removed for '%s'.", name)})
}

// resetAssociation drops a container's manual link or exclusion, so it is
// matched automatically again.
func (s *Server) resetAssociation(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if host := s.Core.AssociationHost(name, hostParam(r)); host != "" {
		if err := s.Compose.Disassociate(r.Context(), host, name); err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("'%s' is matched automatically again.", name)})
}
