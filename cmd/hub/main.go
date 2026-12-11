// Command hub is the DockRadar hub: the web UI, the API, the database,
// registry checks, notifications, and (by default) an in-process agent for
// the local Docker daemon.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ankityadavpurson/dockradar/frontend"
	"github.com/ankityadavpurson/dockradar/internal/agent"
	"github.com/ankityadavpurson/dockradar/internal/dotenv"
	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/api"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/core"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/hubkey"
	"github.com/ankityadavpurson/dockradar/internal/hub/importv13"
	"github.com/ankityadavpurson/dockradar/internal/hub/notify"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/settings"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
	"github.com/ankityadavpurson/dockradar/internal/hub/webhooks"
	"github.com/ankityadavpurson/dockradar/internal/logfile"
	"github.com/ankityadavpurson/dockradar/internal/redact"
	"github.com/ankityadavpurson/dockradar/internal/version"
)

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Version)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "dockradar:", err)
		os.Exit(1)
	}
}

func loadEnvFile() error {
	// DOCKRADAR_ENV_FILE is installer-managed: values are literal so
	// passwords containing "${" survive. Otherwise .env is optional.
	if f := strings.TrimSpace(os.Getenv("DOCKRADAR_ENV_FILE")); f != "" {
		if err := dotenv.Load(f, false); err != nil {
			return fmt.Errorf("reading DOCKRADAR_ENV_FILE: %w", err)
		}
		return nil
	}
	if err := dotenv.Load(".env", true); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading .env: %w", err)
	}
	return nil
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil {
		return v
	}
	return def
}

func envStr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func newLogger(logFile string) (*slog.Logger, io.Closer) {
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(envStr("LOG_LEVEL", "info")))
	var out io.Writer = os.Stderr
	var closer io.Closer = io.NopCloser(nil)
	if logFile != "" {
		if f, err := logfile.Open(expandHome(logFile), 10<<20, 5); err == nil {
			out, closer = io.MultiWriter(os.Stderr, f), f
		} else {
			fmt.Fprintf(os.Stderr, "dockradar: could not open log file %s: %v\n", logFile, err)
		}
	}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level, ReplaceAttr: redact.ReplaceAttr})), closer
}

// wantLocalAgent decides whether to run the in-process agent: always with
// LOCAL_AGENT=true, never with false, and with auto (the default) when a
// Docker daemon is configured or its socket exists.
func wantLocalAgent() bool {
	switch strings.ToLower(envStr("LOCAL_AGENT", "auto")) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	if os.Getenv("DOCKER_HOST") != "" {
		return true
	}
	_, err := os.Stat("/var/run/docker.sock")
	return err == nil
}

func boolEnv(name string) bool {
	switch strings.ToLower(os.Getenv(name)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// spaFS finds the UI: embedded, FRONTEND_DIR, or frontend/dist next to the
// working directory or the binary.
func spaFS(log *slog.Logger) fs.FS {
	if f, ok := frontend.FS(); ok {
		return f
	}
	candidates := []string{os.Getenv("FRONTEND_DIR"), "frontend/dist"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "frontend", "dist"))
	}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !st.IsDir() {
			log.Info("serving the UI from disk", "dir", dir)
			return os.DirFS(dir)
		}
	}
	log.Info("no built UI found - API only (run `cd frontend && yarn build`, or `yarn dev`)")
	return nil
}

func run() error {
	if err := loadEnvFile(); err != nil {
		return err
	}
	host := envStr("HOST", "0.0.0.0")
	port := envInt("PORT", 8086)
	logFile := os.Getenv("LOG_FILE")
	if _, set := os.LookupEnv("LOG_FILE"); !set {
		logFile = "dockradar.log"
	}
	// DATA_DIR replaces v13's COMPOSE_DIR, which is still honoured.
	dataDir := expandHome(envStr("DATA_DIR", envStr("COMPOSE_DIR", "data")))

	log, logCloser := newLogger(logFile)
	defer logCloser.Close()
	slog.SetDefault(log)
	log.Info("starting DockRadar hub", "version", version.Version, "data_dir", dataDir)

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("creating data folder: %w", err)
	}
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dataDir, "dockradar.db"))
	if err != nil {
		return err
	}
	defer db.Close()

	// A v13 install is imported on first boot. Its secret key must be in
	// place before anything reads or writes encrypted values.
	v13src, err := importv13.Find(ctx, db, importv13.Sources(dataDir, os.Getenv))
	if err != nil {
		return fmt.Errorf("looking for v13 data: %w", err)
	}
	if v13src != "" {
		log.Info("found DockRadar v13 data to import", "from", v13src)
		if copied, err := importv13.PrepareKey(v13src, dataDir, os.Getenv); err != nil {
			return fmt.Errorf("copying the v13 secret key: %w", err)
		} else if copied {
			log.Info("copied the v13 secret key into the data folder", "data_dir", dataDir)
		}
	}
	box := secrets.NewBox(dataDir, os.Getenv)
	set := settings.New(settings.Options{
		Backend: store.SettingsBackend{DB: db}, Box: box,
		Server:         map[string]any{"HOST": host, "PORT": port, "LOG_FILE": logFile, "DATA_DIR": dataDir},
		ServerDefaults: map[string]any{"DATA_DIR": "data"},
		Logger:         log,
	})
	if err := set.Load(); err != nil {
		return fmt.Errorf("loading settings: %w", err)
	}
	cr := creds.New(db, box, log)
	if err := cr.Load(ctx); err != nil {
		return fmt.Errorf("loading registry credentials: %w", err)
	}
	cs := composestore.New(db, log)
	cs.UseSecrets(box)
	if err := cs.Load(ctx); err != nil {
		return fmt.Errorf("loading compose files: %w", err)
	}
	hooks := webhooks.New(db, log)
	if err := hooks.Load(ctx); err != nil {
		return fmt.Errorf("loading webhooks: %w", err)
	}
	reg := registry.New(cr.Get, time.Duration(set.Int("REGISTRY_CACHE_TTL"))*time.Second, log)
	cr.OnChange(reg.CredentialsChanged) // new credentials apply to the very next check

	hubKey, err := hubkey.Load(ctx, db, box, log)
	if err != nil {
		return fmt.Errorf("loading the hub signing key: %w", err)
	}
	hosts := agents.NewManager(db, hubKey, log)
	if err := hosts.Load(ctx); err != nil {
		return fmt.Errorf("loading hosts: %w", err)
	}
	if wantLocalAgent() {
		x, err := agent.New(os.Getenv("DOCKER_HOST"), dataDir, boolEnv("AGENT_READONLY"), log)
		if err != nil {
			return fmt.Errorf("local agent: %w", err)
		}
		if err := hosts.AttachLocal(ctx, envStr("LOCAL_HOST_NAME", ""), x); err != nil {
			return fmt.Errorf("local agent: %w", err)
		}
		log.Info("local Docker agent attached", "docker_host", x.Engine.Host())
	} else {
		log.Info("no local Docker agent (LOCAL_AGENT, DOCKER_HOST or /var/run/docker.sock)")
	}

	if v13src != "" {
		rep, err := importv13.Run(ctx, v13src, importv13.Deps{DB: db, Settings: store.SettingsBackend{DB: db},
			Creds: cr, Compose: cs, Hosts: hosts, Log: log})
		if err != nil {
			return fmt.Errorf("importing v13 data from %s: %w", v13src, err)
		}
		if rep.Settings > 0 {
			if err := set.Load(); err != nil {
				return fmt.Errorf("loading imported settings: %w", err)
			}
			reg.SetTTL(time.Duration(set.Int("REGISTRY_CACHE_TTL")) * time.Second)
		}
	} else if err := importv13.MarkNone(ctx, db); err != nil {
		return err
	}

	mail := notify.New(func() notify.Config {
		return notify.Config{
			Host: set.String("SMTP_HOST"), Port: set.Int("SMTP_PORT"), User: set.String("SMTP_USER"),
			Password: set.String("SMTP_PASSWORD"), From: set.String("EMAIL_FROM"), To: set.String("EMAIL_TO"),
			UseSSL: set.Bool("SMTP_USE_SSL"), StartTLS: set.Bool("SMTP_STARTTLS"), AppURL: set.String("APP_URL"),
		}
	}, log)

	c := core.New(core.Deps{DB: db, Settings: set, Hosts: hosts, Registry: reg, Creds: cr, Compose: cs,
		Mail: mail, Sched: core.NewScheduler(log), Log: log})
	if err := c.Restore(ctx); err != nil {
		return fmt.Errorf("restoring state: %w", err)
	}
	hosts.SetEvents(agents.Events{Inventory: c.SetInventory, Online: c.HostOnline,
		Offline: c.HostOffline, Removed: c.ForgetHost})

	srv := &http.Server{
		Addr: net.JoinHostPort(host, strconv.Itoa(port)),
		Handler: (&api.Server{Core: c, Settings: set, Creds: cr, Compose: cs, Registry: reg, Mail: mail,
			Hosts: hosts, Webhooks: hooks, Version: version.Version, SPA: spaFS(log), Log: log}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return err
	}
	c.Start()
	log.Info("listening", "addr", ln.Addr().String())

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case s := <-sig:
		log.Info("shutting down", "signal", s.String())
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hosts.Close() // agent sockets are hijacked: Shutdown doesn't wait for them
	_ = srv.Shutdown(shutCtx)
	done := make(chan struct{})
	go func() { c.Stop(); close(done) }()
	select {
	case <-done:
	case <-shutCtx.Done():
		log.Warn("background work still running at shutdown")
	}
	return nil
}
