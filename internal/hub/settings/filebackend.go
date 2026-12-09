package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/ankityadavpurson/dockradar/internal/fsutil"
)

// FileBackend stores settings in a JSON file (v13's settings.json format).
// The hub uses the database; this backend reads v13 data and backs tests.
type FileBackend struct {
	Path   string
	Logger *slog.Logger
}

// Load reads the file. A missing file is empty; an unreadable or corrupt
// one is logged and treated as empty, as v13 did.
func (f FileBackend) Load() (map[string]any, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	out := map[string]any{}
	if err == nil {
		if err = json.Unmarshal(data, &out); err == nil && out == nil {
			err = fmt.Errorf("top level is not an object")
		}
	}
	if err != nil {
		log := f.Logger
		if log == nil {
			log = slog.Default()
		}
		log.Warn("ignoring unreadable settings file", "path", f.Path, "error", err)
		return map[string]any{}, nil
	}
	return out, nil
}

// Save writes the file atomically with owner-only permissions.
func (f FileBackend) Save(values map[string]any) error {
	data, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(f.Path, data, 0o600)
}

// Location is the file path.
func (f FileBackend) Location() string { return f.Path }
