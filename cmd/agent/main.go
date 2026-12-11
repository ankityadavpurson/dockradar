// Command agent runs on a Docker host and connects it to a DockRadar hub.
//
// It dials the hub (no inbound port), proves its TOKEN and its own key,
// checks the hub's signature against HUB_KEY, then carries out the hub's
// commands with the local Docker daemon and pushes container changes.
//
// Environment:
//
//	HUB_URL         the hub's address, e.g. https://dockradar.example.com
//	TOKEN           the host token shown when the host was added
//	HUB_KEY         the hub's public key, shown with the token
//	DOCKER_HOST     Docker daemon (default unix:///var/run/docker.sock)
//	AGENT_DATA_DIR  where the agent keeps its key and stored compose files
//	                (default /data in the container image, else ./data)
//	AGENT_READONLY  true = only monitor; refuse updates and removals
//	LOG_LEVEL       debug, info, warn or error
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ankityadavpurson/dockradar/internal/agent"
	"github.com/ankityadavpurson/dockradar/internal/dotenv"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
	"github.com/ankityadavpurson/dockradar/internal/redact"
	"github.com/ankityadavpurson/dockradar/internal/version"
)

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	envFile := flag.String("env-file", "", "read settings from this .env file first")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Version)
		return
	}
	if *envFile != "" {
		// Installer-written: values are literal (no $ expansion).
		if err := dotenv.Load(*envFile, false); err != nil {
			fmt.Fprintln(os.Stderr, "dockradar-agent:", err)
			os.Exit(2)
		}
	}
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "dockradar-agent:", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func boolEnv(k string) bool {
	switch strings.ToLower(env(k, "")) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func defaultDataDir() string {
	if st, err := os.Stat("/data"); err == nil && st.IsDir() {
		return "/data"
	}
	return "data"
}

func run() error {
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(env("LOG_LEVEL", "info")))
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level, ReplaceAttr: redact.ReplaceAttr}))
	slog.SetDefault(log)

	hubURL, token, hubKey := env("HUB_URL", ""), env("TOKEN", ""), env("HUB_KEY", "")
	var missing []string
	for k, v := range map[string]string{"HUB_URL": hubURL, "TOKEN": token, "HUB_KEY": hubKey} {
		if v == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing %s - copy the install command from the hub (Settings → Hosts → Add host)",
			strings.Join(missing, ", "))
	}
	if _, err := agent.WSURL(hubURL); err != nil {
		return err
	}
	pub, err := protocol.DecodeKey(hubKey)
	if err != nil {
		return fmt.Errorf("HUB_KEY: %w", err)
	}
	dataDir := env("AGENT_DATA_DIR", defaultDataDir())
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("creating AGENT_DATA_DIR: %w", err)
	}
	key, err := agent.LoadOrCreateKey(filepath.Join(dataDir, "agent.key"))
	if err != nil {
		return err
	}
	x, err := agent.New(os.Getenv("DOCKER_HOST"), dataDir, boolEnv("AGENT_READONLY"), log)
	if err != nil {
		return err
	}
	log.Info("starting DockRadar agent", "version", version.Version, "hub", hubURL,
		"docker_host", x.Engine.Host(), "readonly", x.ReadOnly,
		"key", protocol.Fingerprint(key.Public().(ed25519.PublicKey))[:16])
	if strings.HasPrefix(strings.ToLower(hubURL), "http://") {
		log.Warn("HUB_URL uses plain http: traffic to the hub (including registry credentials sent with updates) isn't encrypted")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &agent.Client{HubURL: hubURL, Token: token, HubKey: pub, Key: key, Backend: x, Watch: x.Watch, Log: log}
	err = c.Run(ctx)
	log.Info("agent stopped")
	return err
}
