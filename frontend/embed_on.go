//go:build embedfrontend

// Package frontend holds the built React UI. Release builds embed it with
// `go build -tags embedfrontend` after `yarn build`.
package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the embedded UI (index.html and assets/).
func FS() (fs.FS, bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	return sub, true
}
