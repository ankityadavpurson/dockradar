// Package importv13 carries a DockRadar v13 install over to the v14 hub on
// its first boot: saved settings, registry credentials, uploaded compose
// files and their container links, and the updates already announced by
// email. v13 kept these as JSON files in its data folder (COMPOSE_DIR).
//
// It runs once (recorded in the meta table). Imported files are renamed to
// *.v13.bak; nothing is deleted. Encrypted values are carried as they are:
// the hub reads v13's enc:v1 values with the same secret key, so the key
// file is copied into the new data folder when the folders differ.
package importv13

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/fsutil"
	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/hub/creds"
	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

const metaKey = "v13_import"

// The files v13 kept in its data folder.
const (
	settingsFile     = "settings.json"
	registriesFile   = "registries.json"
	metadataFile     = "metadata.json"
	associationsFile = "associations.json"
	notifiedFile     = "notified_updates.json"
	scanFile         = "scan_results.json"
)

var markers = []string{settingsFile, registriesFile, metadataFile, associationsFile, notifiedFile}

// Where v13 kept its data: the Docker image, native Linux and macOS installs.
func defaultSources() []string {
	out := []string{"/app/backend/compose_files", "/var/lib/dockradar/compose_files"}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, "Library", "Application Support", "DockRadar", "compose_files"))
	}
	return out
}

// Sources lists the folders to look in, in order: V13_DATA_DIR, the hub's
// own data folder (an upgrade in place), then v13's default locations.
func Sources(dataDir string, getenv func(string) string) []string {
	var out []string
	if v := strings.TrimSpace(getenv("V13_DATA_DIR")); v != "" {
		out = append(out, v)
	}
	out = append(out, dataDir)
	return append(out, defaultSources()...)
}

func hasV13Data(dir string) bool {
	for _, m := range markers {
		if st, err := os.Stat(filepath.Join(dir, m)); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func sameDir(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	if aa == bb {
		return true
	}
	sa, err1 := os.Stat(aa)
	sb, err2 := os.Stat(bb)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// Find returns the first folder holding v13 data, or "" when there is none
// or the import already ran.
func Find(ctx context.Context, db *store.DB, sources []string) (string, error) {
	if _, done, err := db.GetMeta(ctx, metaKey); err != nil || done {
		return "", err
	}
	for _, s := range sources {
		if s != "" && hasV13Data(s) {
			return s, nil
		}
	}
	return "", nil
}

// PrepareKey copies v13's secret.key into dataDir when the import reads
// from another folder, so the hub can read v13's encrypted values. It must
// run before anything uses the hub's secrets. It does nothing when
// DOCKRADAR_SECRET_KEY is set or dataDir already has a key.
func PrepareKey(src, dataDir string, getenv func(string) string) (bool, error) {
	if src == "" || sameDir(src, dataDir) || strings.TrimSpace(getenv(secrets.KeyEnv)) != "" {
		return false, nil
	}
	dst := filepath.Join(dataDir, secrets.KeyFilename)
	if _, err := os.Stat(dst); err == nil {
		return false, nil
	}
	data, err := os.ReadFile(filepath.Join(src, secrets.KeyFilename))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return false, err
	}
	return true, fsutil.WriteFileAtomic(dst, data, 0o600)
}

// Deps are the hub parts the import writes to.
type Deps struct {
	DB       *store.DB
	Settings store.SettingsBackend
	Creds    *creds.Store
	Compose  *composestore.Store
	Hosts    *agents.Manager
	Log      *slog.Logger
}

// Report says what was imported.
type Report struct {
	Source       string
	Settings     int
	Registries   int
	ComposeFiles int
	Associations int
	Notified     int
	Skipped      []string // things that couldn't be carried over, for the log
}

func readJSON(path string, v any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return true, nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		return true, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// Run imports v13 data from src. Call it after the local host is attached
// (compose links and notifications belong to it) and reload settings
// afterwards when Report.Settings > 0.
func Run(ctx context.Context, src string, d Deps) (Report, error) {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	r := Report{Source: src}
	var used []string
	_, hasLocal := func() (agents.Host, bool) { h, _, ok := d.Hosts.Get(agents.LocalID); return h, ok }()

	// Settings: saved values, as stored (secrets stay encrypted). Values
	// already saved in the hub win.
	var saved map[string]any
	if ok, err := readJSON(filepath.Join(src, settingsFile), &saved); err != nil {
		return r, err
	} else if ok {
		used = append(used, settingsFile)
		current, err := d.Settings.Load()
		if err != nil {
			return r, err
		}
		for k, v := range saved {
			if _, exists := current[k]; !exists {
				current[k] = v
				r.Settings++
			}
		}
		if r.Settings > 0 {
			if err := d.Settings.Save(current); err != nil {
				return r, err
			}
		}
	}

	// Registry credentials: {host: {username, password}}.
	var regs map[string]struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if ok, err := readJSON(filepath.Join(src, registriesFile), &regs); err != nil {
		return r, err
	} else if ok {
		used = append(used, registriesFile)
		entries := map[string][2]string{}
		for h, e := range regs {
			entries[h] = [2]string{e.Username, e.Password}
		}
		if len(entries) > 0 {
			if err := d.Creds.Import(ctx, entries); err != nil {
				return r, err
			}
			r.Registries = len(entries)
		}
	}

	// Compose files: metadata.json maps file_id → original filename; the
	// content is <file_id>.yml next to it.
	var meta map[string]string
	if ok, err := readJSON(filepath.Join(src, metadataFile), &meta); err != nil {
		return r, err
	} else if ok {
		used = append(used, metadataFile)
	}
	ids := make([]string, 0, len(meta))
	for id := range meta {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if strings.ContainsAny(id, `/\`) || id == "" {
			r.Skipped = append(r.Skipped, "compose file with an invalid id "+strconv.Quote(id))
			continue
		}
		content, err := os.ReadFile(filepath.Join(src, id+".yml"))
		if err != nil {
			r.Skipped = append(r.Skipped, "compose file "+meta[id]+" ("+id+".yml is missing)")
			continue
		}
		f := composestore.File{FileID: id, Filename: meta[id], Content: string(content)}
		if i := strings.LastIndexByte(id, '_'); i >= 0 {
			if sec, err := strconv.ParseInt(id[i+1:], 10, 64); err == nil && sec > 1e9 {
				f.Created = time.Unix(sec, 0)
			}
		}
		if err := d.Compose.Import(ctx, f); err != nil {
			return r, err
		}
		r.ComposeFiles++
	}

	// Container → compose service links, all on the local host in v13.
	var assocs map[string]struct {
		FileID      string `json:"file_id"`
		ServiceName string `json:"service_name"`
	}
	if ok, err := readJSON(filepath.Join(src, associationsFile), &assocs); err != nil {
		return r, err
	} else if ok {
		used = append(used, associationsFile)
		names := make([]string, 0, len(assocs))
		for n := range assocs {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			a := assocs[n]
			if !hasLocal {
				r.Skipped = append(r.Skipped, "compose link for "+n+" (no local Docker host on this hub)")
				continue
			}
			ok, err := d.Compose.Associate(ctx, agents.LocalID, n, a.FileID, a.ServiceName)
			if err != nil {
				return r, err
			}
			if !ok {
				r.Skipped = append(r.Skipped, "compose link for "+n+" (its file or service is gone)")
				continue
			}
			r.Associations++
		}
	}

	// Updates already emailed, as "name:latest_tag".
	var notified []string
	if ok, err := readJSON(filepath.Join(src, notifiedFile), &notified); err != nil {
		return r, err
	} else if ok {
		used = append(used, notifiedFile)
		for _, k := range notified {
			name, tag, found := strings.Cut(k, ":")
			if !found || name == "" || !hasLocal {
				continue
			}
			if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO notified_updates(host_id, container_name, latest_tag)
				VALUES(?, ?, ?)`, agents.LocalID, name, tag); err != nil {
				return r, err
			}
			r.Notified++
		}
	}
	// scan_results.json isn't imported: the first scan rebuilds it.
	if _, err := os.Stat(filepath.Join(src, scanFile)); err == nil {
		used = append(used, scanFile)
	}

	if err := d.DB.SetMeta(ctx, metaKey, time.Now().UTC().Format(time.RFC3339)+" "+src); err != nil {
		return r, err
	}
	// Keep the old files, out of the way.
	for _, f := range used {
		p := filepath.Join(src, f)
		if err := os.Rename(p, p+".v13.bak"); err != nil {
			log.Warn("could not rename an imported v13 file", "file", p, "error", err)
		}
	}
	for _, s := range r.Skipped {
		log.Warn("v13 import: skipped " + s)
	}
	log.Info("imported DockRadar v13 data", "from", src, "settings", r.Settings, "registries", r.Registries,
		"compose_files", r.ComposeFiles, "compose_links", r.Associations, "notified", r.Notified)
	return r, nil
}

// MarkNone records that there was nothing to import, so later boots don't
// look again.
func MarkNone(ctx context.Context, db *store.DB) error {
	return db.SetMeta(ctx, metaKey, time.Now().UTC().Format(time.RFC3339)+" none")
}
