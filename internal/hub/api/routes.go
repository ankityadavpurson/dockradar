package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/settings"
)

const maxComposeFileSize = 1 << 20 // 1 MiB

func (s *Server) routes(mux *http.ServeMux) {
	h := mux.HandleFunc
	h("GET /api/health", s.health)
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
	h("DELETE /api/compose/{file_id}", s.deleteCompose)
	h("GET /api/compose/{file_id}/content", s.composeContent)
	h("PUT /api/compose/{file_id}", s.putCompose)
	h("GET /api/compose/{file_id}/download", s.downloadCompose)
}

// ── health, email, settings ─────────────────────────────────────────────────

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Core.Health(r.Context(), s.Version))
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
	writeJSON(w, http.StatusOK, map[string]any{"message": "Compose file saved.", "compose_file": f.Info()})
}

func (s *Server) listCompose(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Compose.List())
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
	f, err := s.Compose.Update(r.Context(), id, *body.Content)
	switch {
	case errors.Is(err, composestore.ErrNotFound):
		writeJSON(w, http.StatusUnprocessableEntity, detail(fmt.Sprintf("Compose file '%s' not found.", id)))
	case err != nil:
		writeJSON(w, http.StatusUnprocessableEntity, detail(err.Error()))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"message": "Compose file updated.", "compose_file": f.Info()})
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

func (s *Server) listAssociations(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	for _, a := range s.Compose.Associations() {
		filename := "unknown"
		if f, ok := s.Compose.Get(a.FileID); ok {
			filename = f.Filename
		}
		out = append(out, map[string]any{"container_name": a.ContainerName, "file_id": a.FileID,
			"service_name": a.ServiceName, "filename": filename, "host_id": a.HostID})
	}
	writeJSON(w, http.StatusOK, out)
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

func (s *Server) disassociate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	host := s.Core.AssociationHost(name, hostParam(r))
	if host != "" {
		if err := s.Compose.Disassociate(r.Context(), host, name); err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Association removed for '%s'.", name)})
}
