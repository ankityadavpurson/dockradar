// Package version holds the build version of the hub and agent binaries.
package version

// Version is set at build time:
//
//	go build -ldflags "-X github.com/ankityadavpurson/dockradar/internal/version.Version=14.0.0"
var Version = "dev"
