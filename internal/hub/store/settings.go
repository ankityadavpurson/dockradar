package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// SettingsBackend stores UI-saved settings in the settings table. It
// implements settings.Backend.
type SettingsBackend struct{ DB *DB }

// Load returns every saved value, JSON-decoded.
func (b SettingsBackend) Load() (map[string]any, error) {
	rows, err := b.DB.QueryContext(context.Background(), "SELECT key, value FROM settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, fmt.Errorf("setting %s: %w", key, err)
		}
		out[key] = v
	}
	return out, rows.Err()
}

// Save replaces every saved value in one transaction.
func (b SettingsBackend) Save(values map[string]any) error {
	ctx := context.Background()
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "DELETE FROM settings"); err != nil {
		return err
	}
	for k, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("setting %s: %w", k, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key, value) VALUES(?, ?)", k, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Location is the database path.
func (b SettingsBackend) Location() string { return b.DB.Path() }
