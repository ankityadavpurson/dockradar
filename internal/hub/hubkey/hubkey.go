// Package hubkey keeps the hub's ed25519 signing key. Agents are given its
// public half as HUB_KEY and refuse a hub that can't sign with it.
package hubkey

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"

	"github.com/ankityadavpurson/dockradar/internal/hub/secrets"
	"github.com/ankityadavpurson/dockradar/internal/hub/store"
)

const metaKey = "hub_signing_key"

// Load returns the hub's key, creating it on first use. The private key is
// stored encrypted. If it can't be decrypted (the secret key was lost), a
// new one is made, the old value is kept under a ".locked" name, and every
// agent must be enrolled again with the new HUB_KEY.
func Load(ctx context.Context, db *store.DB, box *secrets.Box, log *slog.Logger) (ed25519.PrivateKey, error) {
	if log == nil {
		log = slog.Default()
	}
	stored, ok, err := db.GetMeta(ctx, metaKey)
	if err != nil {
		return nil, err
	}
	if ok {
		plain, derr := box.Decrypt(stored)
		if derr == nil {
			seed, err := base64.StdEncoding.DecodeString(plain)
			if err == nil && len(seed) == ed25519.SeedSize {
				return ed25519.NewKeyFromSeed(seed), nil
			}
			derr = fmt.Errorf("malformed key")
		}
		log.Error("the hub signing key can't be read - creating a new one; every remote agent must be given the new HUB_KEY",
			"error", derr)
		if err := db.SetMeta(ctx, metaKey+".locked", stored); err != nil {
			return nil, err
		}
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	enc, err := box.Encrypt(base64.StdEncoding.EncodeToString(seed))
	if err != nil {
		return nil, fmt.Errorf("encrypting the hub signing key: %w", err)
	}
	if err := db.SetMeta(ctx, metaKey, enc); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
