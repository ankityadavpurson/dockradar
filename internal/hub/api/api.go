// Package api is the hub's HTTP API: the DockRadar v13 contract (same
// routes, fields, status codes and {"detail": ...} errors) plus the
// multi-host additions, the API-key guard, CORS and the SPA.
package api

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/core"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/notify"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/settings"
	"github.com/ankityadavpurson/dockradar/internal/hub/webhooks"
)

// Server serves the API and the SPA.
type Server struct {
	Core     *core.Core
	Settings *settings.Store
	Creds    *creds.Store
	Compose  *composestore.Store
	Registry *registry.Checker
	Mail     *notify.Mailer
	Hosts    *agents.Manager
	Webhooks *webhooks.Store
	Version  string
	SPA      fs.FS // built frontend (index.html + assets/), nil if not built
	Log      *slog.Logger
}

// AllowedOrigins may call the API from a browser (the dev server and the
// default port), as in v13.
var AllowedOrigins = map[string]bool{
	"http://localhost:5173": true, "http://localhost:8086": true,
	"http://127.0.0.1:5173": true, "http://127.0.0.1:8086": true,
}

// Handler returns the hub's HTTP handler.
func (s *Server) Handler() http.Handler {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	mux := http.NewServeMux()
	s.routes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		// The catch-all matches every method, so the mux never answers 405
		// itself: look for a route with another method.
		var allow []string
		for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if m == r.Method {
				continue
			}
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "/api/" && pattern != "" {
				allow = append(allow, m)
			}
		}
		if len(allow) > 0 {
			w.Header().Set("Allow", strings.Join(allow, ", "))
			writeJSON(w, http.StatusMethodNotAllowed, detail("Method Not Allowed"))
			return
		}
		writeJSON(w, http.StatusNotFound, detail("Not Found"))
	})
	mux.HandleFunc("/", s.serveSPA)
	return s.cors(s.apiKey(jsonMethodErrors(mux)))
}

// ── helpers ─────────────────────────────────────────────────────────────────

func detail(v any) map[string]any { return map[string]any{"detail": v} }

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"detail":"Internal Server Error"}`)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	// API answers can hold secrets (a new agent or webhook token): keep
	// them out of browser and proxy caches.
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(bytes.TrimRight(buf.Bytes(), "\n"))
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	var ce *core.Error
	if errors.As(err, &ce) {
		writeJSON(w, ce.Status, detail(ce.Detail))
		return
	}
	s.Log.Error("request failed", "error", err)
	writeJSON(w, http.StatusInternalServerError, detail("Internal Server Error"))
}

func (s *Server) result(w http.ResponseWriter, v any, err error) {
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// bodyError is a malformed request body, answered like FastAPI's 422.
func bodyError(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusUnprocessableEntity, detail([]map[string]any{
		{"loc": []string{"body"}, "msg": msg, "type": "value_error"},
	}))
}

// readJSON decodes the request body into v. Empty bodies are an error
// unless allowEmpty.
func readJSON(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, detail("Request body too large."))
		return false
	}
	if len(bytes.TrimSpace(data)) == 0 {
		if allowEmpty {
			return true
		}
		bodyError(w, "Field required")
		return false
	}
	if err := json.Unmarshal(data, v); err != nil {
		bodyError(w, "Invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// ── middleware ──────────────────────────────────────────────────────────────

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		allowed := AllowedOrigins[origin]
		h := w.Header()
		h.Add("Vary", "Origin")
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if !allowed {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, "Disallowed CORS origin")
				return
			}
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Methods", "DELETE, GET, HEAD, OPTIONS, PATCH, POST, PUT")
			if reqH := r.Header.Get("Access-Control-Request-Headers"); reqH != "" {
				h.Set("Access-Control-Allow-Headers", reqH)
			}
			h.Set("Access-Control-Max-Age", "600")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "OK")
			return
		}
		if allowed {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
		}
		next.ServeHTTP(w, r)
	})
}

// openPaths skip the API key: health (the UI shows status before a key is
// entered), the agent socket (agents authenticate with their token) and
// webhook triggers (authenticated by the webhook's token).
var openPaths = map[string]bool{"/api/health": true, "/api/agent/ws": true, hookPath: true}

func (s *Server) apiKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := s.Settings.APIKey()
		if key != "" && r.Method != http.MethodOptions && strings.HasPrefix(r.URL.Path, "/api/") && !openPaths[r.URL.Path] {
			got := r.Header.Get("X-Api-Key")
			if got == "" && strings.HasSuffix(r.URL.Path, "/logs/ws") {
				// Browsers can't set headers on a WebSocket, so the key
				// rides in Sec-WebSocket-Protocol: never in the URL, where
				// proxies and access logs would record it.
				got = wsProtocolKey(r)
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
				writeJSON(w, http.StatusUnauthorized, detail("Invalid or missing API key (X-Api-Key header)."))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Live-log WebSocket subprotocols. The client offers wsProtocol and, when
// an API key is set, wsKeyPrefix + base64url(key); the hub answers with
// wsProtocol only, so the key is never echoed back.
const (
	wsProtocol  = "dockradar.logs"
	wsKeyPrefix = "dockradar.key."
)

// wsProtocolKey is the API key a WebSocket client offered as a subprotocol.
func wsProtocolKey(r *http.Request) string {
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			if enc, ok := strings.CutPrefix(strings.TrimSpace(p), wsKeyPrefix); ok {
				if b, err := base64.RawURLEncoding.DecodeString(enc); err == nil {
					return string(b)
				}
			}
		}
	}
	return ""
}

// methodRewriter turns the mux's plain-text 405 into FastAPI's JSON one.
type methodRewriter struct {
	http.ResponseWriter
	swallow bool
}

func (m *methodRewriter) WriteHeader(status int) {
	if status == http.StatusMethodNotAllowed && !strings.HasPrefix(m.Header().Get("Content-Type"), "application/json") {
		m.swallow = true
		m.Header().Set("Content-Type", "application/json")
		m.Header().Del("X-Content-Type-Options")
		m.ResponseWriter.WriteHeader(status)
		_, _ = m.ResponseWriter.Write([]byte(`{"detail":"Method Not Allowed"}`))
		return
	}
	m.ResponseWriter.WriteHeader(status)
}

func (m *methodRewriter) Write(b []byte) (int, error) {
	if m.swallow {
		return len(b), nil
	}
	return m.ResponseWriter.Write(b)
}

func (m *methodRewriter) Unwrap() http.ResponseWriter { return m.ResponseWriter }

func jsonMethodErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&methodRewriter{ResponseWriter: w}, r)
	})
}

// ── SPA ─────────────────────────────────────────────────────────────────────

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if p == "docs" || p == "redoc" || p == "openapi.json" {
		writeJSON(w, http.StatusNotFound, detail("Not Found"))
		return
	}
	if s.SPA == nil {
		if p == "" || p == "." {
			writeJSON(w, http.StatusOK, map[string]any{
				"message":  "DockRadar API is running.",
				"docs":     "/docs",
				"frontend": "Run `cd frontend && yarn install && yarn dev` for the UI.",
			})
			return
		}
		writeJSON(w, http.StatusNotFound, detail("Not Found"))
		return
	}
	if p != "" && p != "." && p != "index.html" {
		if st, err := fs.Stat(s.SPA, p); err == nil && !st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				// Vite file names carry a content hash.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, s.SPA, p)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			writeJSON(w, http.StatusNotFound, detail("Not Found"))
			return
		}
	}
	index, err := fs.ReadFile(s.SPA, "index.html")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Frontend not built. Run: cd frontend && yarn build"})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
}
