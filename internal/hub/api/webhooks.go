package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/hub/core"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/webhooks"
)

// hookPath is where webhooks are triggered. It is outside /api/webhooks so
// the token is the only credential needed (no API key). The token is only
// accepted in the Authorization header, never in the URL, where proxies and
// access logs would record it.
const hookPath = "/api/hooks/update"

func webhookJSON(w webhooks.Webhook) map[string]any {
	var last *string
	if !w.LastTriggeredAt.IsZero() {
		v := w.LastTriggeredAt.UTC().Format(time.RFC3339)
		last = &v
	}
	image := registry.ShortRepo(w.Image)
	return map[string]any{
		"id": w.ID, "name": w.Name, "image": image, "tag": w.Tag, "repository": w.Image,
		"created_at": w.CreatedAt.UTC().Format(time.RFC3339), "last_triggered_at": last,
		"last_result": w.LastResult,
	}
}

func (s *Server) webhookErr(w http.ResponseWriter, err error) {
	var ve *webhooks.ValidationError
	switch {
	case errors.As(err, &ve):
		writeJSON(w, http.StatusUnprocessableEntity, detail(map[string]any{"errors": ve.Errors}))
	case errors.Is(err, webhooks.ErrNotFound):
		writeJSON(w, http.StatusNotFound, detail("Webhook not found."))
	default:
		s.fail(w, err)
	}
}

func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	for _, h := range s.Webhooks.List() {
		out = append(out, webhookJSON(h))
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": out})
}

// webhookSecret is the answer to creating a webhook or rotating its token:
// the token (shown once) and ready-to-paste ways to call it.
func (s *Server) webhookSecret(r *http.Request, h webhooks.Webhook, token string) map[string]any {
	hub := s.hubURL(r)
	trigger := hub + hookPath
	curl := fmt.Sprintf("curl -fsS -X POST -H %s %s", shellQuote("Authorization: Bearer "+token),
		shellQuote(trigger+"?wait=true"))
	actions := fmt.Sprintf(`- name: Update containers running %s
  run: >-
    curl -fsS -X POST
    -H "Authorization: Bearer ${{ secrets.DOCKRADAR_WEBHOOK_TOKEN }}"
    "%s?wait=true"`, registry.ShortRepo(h.Image), trigger)
	warnings := []string{}
	if u, err := url.Parse(hub); err == nil && u.Scheme == "http" && !isLoopback(u.Host) {
		warnings = append(warnings, "The hub is reached over plain HTTP: the webhook token is sent unencrypted. "+
			"Put the hub behind HTTPS and set APP_URL to its https:// address.")
	}
	return map[string]any{
		"webhook": webhookJSON(h), "token": token, "trigger_url": trigger,
		"examples": map[string]any{"curl": curl, "github_actions": actions},
		"warnings": warnings,
	}
}

func (s *Server) createWebhook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  *string `json:"name"`
		Image *string `json:"image"`
	}
	if !readJSON(w, r, &body, false) {
		return
	}
	if body.Name == nil || body.Image == nil {
		bodyError(w, "name and image are required")
		return
	}
	h, token, err := s.Webhooks.Create(r.Context(), *body.Name, *body.Image)
	if err != nil {
		s.webhookErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.webhookSecret(r, h, token))
}

func (s *Server) rotateWebhookToken(w http.ResponseWriter, r *http.Request) {
	h, token, err := s.Webhooks.RotateToken(r.Context(), r.PathValue("id"))
	if err != nil {
		s.webhookErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.webhookSecret(r, h, token))
}

func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	h, err := s.Webhooks.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		s.webhookErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Webhook '%s' removed.", h.Name)})
}

// requestedTag reads an optional tag from a trigger: ?tag= or a JSON body
// {"tag": ...}. Any other body is ignored.
func requestedTag(r *http.Request) string {
	if t := strings.TrimSpace(r.URL.Query().Get("tag")); t != "" {
		return t
	}
	data, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	var body struct {
		Tag string `json:"tag"`
	}
	if json.Unmarshal(data, &body) != nil {
		return ""
	}
	return strings.TrimSpace(body.Tag)
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// triggerWebhook updates the containers running a webhook's image. The
// token comes only as "Authorization: Bearer <token>".
func (s *Server) triggerWebhook(w http.ResponseWriter, r *http.Request) {
	var token string
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		token = strings.TrimSpace(v)
	}
	h, ok := s.Webhooks.Authenticate(token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, detail("Invalid or missing webhook token."))
		return
	}
	tag := requestedTag(r)
	if h.Tag != "" && tag != "" && tag != h.Tag {
		s.Webhooks.RecordTrigger(r.Context(), h.ID, webhooks.ResultRejected)
		writeJSON(w, http.StatusUnprocessableEntity, detail(fmt.Sprintf(
			"This webhook only updates tag '%s', not '%s'.", h.Tag, tag)))
		return
	}
	if h.Tag != "" {
		tag = h.Tag
	}
	wait := truthy(r.URL.Query().Get("wait"))
	s.Log.Info("webhook triggered", "webhook", h.Name, "image", h.Image, "tag", tag, "wait", wait,
		"remote", r.RemoteAddr)
	out, err := s.Core.TriggerImage(r.Context(), h.Image, tag, wait)
	if err != nil {
		result := webhooks.ResultRejected
		var ce *core.Error
		if errors.As(err, &ce) {
			switch ce.Status {
			case http.StatusNotFound:
				result = webhooks.ResultNoMatch
			case http.StatusConflict:
				result = webhooks.ResultBusy
			}
		}
		s.Webhooks.RecordTrigger(r.Context(), h.ID, result)
		s.Log.Info("webhook trigger refused", "webhook", h.Name, "result", result, "error", err)
		s.fail(w, err)
		return
	}
	switch {
	case !wait:
		s.Webhooks.RecordTrigger(r.Context(), h.ID, webhooks.ResultStarted)
		writeJSON(w, http.StatusAccepted, out)
	case *out.Success:
		s.Webhooks.RecordTrigger(r.Context(), h.ID, webhooks.ResultOK)
		writeJSON(w, http.StatusOK, out)
	default:
		// A failed update fails the caller's pipeline step (curl -f).
		s.Webhooks.RecordTrigger(r.Context(), h.ID, webhooks.ResultFailed)
		writeJSON(w, http.StatusInternalServerError, out)
	}
}
