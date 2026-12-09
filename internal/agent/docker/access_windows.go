//go:build windows

package docker

import "os"

// writable reports whether path exists and isn't read-only. (Windows has no
// access(2); ACLs aren't checked. Agents run on Linux and macOS.)
func writable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && (st.IsDir() || st.Mode().Perm()&0o200 != 0)
}
