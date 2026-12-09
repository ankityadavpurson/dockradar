//go:build !embedfrontend

// Package frontend holds the built React UI. Release builds embed it with
// `go build -tags embedfrontend` after `yarn build`; development builds serve
// frontend/dist from disk instead (or nothing, with `yarn dev` in front).
package frontend

import "io/fs"

// FS returns nothing: this build has no embedded UI.
func FS() (fs.FS, bool) { return nil, false }
