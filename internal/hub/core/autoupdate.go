package core

import (
	"context"
	"net/http"
	"strings"
)

// Auto-update modes of a container.
const (
	AutoOff     = "off"
	AutoPull    = "pull"    // pull the new image and recreate the container
	AutoCompose = "compose" // docker compose pull + up -d for its service
)

func autoKey(hostID, name string) string { return hostID + "\x00" + name }

// restoreAuto loads the auto-update choices.
func (c *Core) restoreAuto(ctx context.Context) (map[string]string, error) {
	rows, err := c.DB.QueryContext(ctx, "SELECT host_id, container_name, mode FROM auto_updates")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var h, n, m string
		if err := rows.Scan(&h, &n, &m); err != nil {
			return nil, err
		}
		if m == AutoPull || m == AutoCompose {
			out[autoKey(h, n)] = m
		}
	}
	return out, rows.Err()
}

// autoMode is a container's auto-update mode (AutoOff when not set).
func (c *Core) autoMode(hostID, name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.auto[autoKey(hostID, name)]; ok {
		return m
	}
	return AutoOff
}

// SetAutoUpdate turns auto-update of a container on (mode "pull" or
// "compose") or off ("off").
func (c *Core) SetAutoUpdate(ctx context.Context, name, hostID, mode string) (ContainerOut, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = AutoOff
	}
	if mode != AutoOff && mode != AutoPull && mode != AutoCompose {
		return ContainerOut{}, errf(http.StatusBadRequest, "mode must be 'off', 'pull' or 'compose'.")
	}
	ct, ferr := c.findFresh(ctx, name, hostID)
	if ferr != nil {
		return ContainerOut{}, ferr
	}
	if mode != AutoOff {
		if werr := c.writable(ct.HostID); werr != nil {
			return ContainerOut{}, werr
		}
		if ct.pinnedByDigest() {
			return ContainerOut{}, errf(http.StatusBadRequest,
				"'%s' is pinned to a digest - there is no newer image to update it to.", ct.Name)
		}
	}
	if mode == AutoCompose && c.resolveCompose(ct.HostID, ct.Name, &ct) == nil {
		return ContainerOut{}, errf(http.StatusBadRequest, "No compose project found for '%s' - associate a compose "+
			"file first, or use mode 'pull'.", ct.Name)
	}
	var err error
	if mode == AutoOff {
		_, err = c.DB.ExecContext(ctx, "DELETE FROM auto_updates WHERE host_id = ? AND container_name = ?",
			ct.HostID, ct.Name)
	} else {
		_, err = c.DB.ExecContext(ctx, `INSERT INTO auto_updates(host_id, container_name, mode) VALUES(?, ?, ?)
			ON CONFLICT(host_id, container_name) DO UPDATE SET mode = excluded.mode`, ct.HostID, ct.Name, mode)
	}
	if err != nil {
		return ContainerOut{}, errf(http.StatusInternalServerError, "Could not save auto-update: %v", err)
	}
	c.mu.Lock()
	if mode == AutoOff {
		delete(c.auto, autoKey(ct.HostID, ct.Name))
	} else {
		c.auto[autoKey(ct.HostID, ct.Name)] = mode
	}
	c.mu.Unlock()
	c.Log.Info("auto-update changed", "container", ct.Name, "host", ct.HostID, "mode", mode)
	return c.out(ct), nil
}

// scanAndAutoUpdate runs a full scan (the caller has claimed the scan
// flag), then updates the outdated containers that have auto-update on.
// The rescan after those updates doesn't auto-update again, so an update
// that keeps failing is retried at the next scan, not in a loop.
func (c *Core) scanAndAutoUpdate() {
	c.runScan()
	c.autoUpdate()
}

// autoUpdate starts updates of outdated containers with auto-update on.
func (c *Core) autoUpdate() {
	var targets []Container
	modes := map[string]string{}
	for _, ct := range c.outdated() {
		m := c.autoMode(ct.HostID, ct.Name)
		if m == AutoOff || c.writable(ct.HostID) != nil {
			continue
		}
		targets = append(targets, ct)
		modes[autoKey(ct.HostID, ct.Name)] = m
	}
	if len(targets) == 0 {
		return
	}
	hosts := hostsOf(targets)
	if !c.beginUpdate(hosts...) {
		c.Log.Info("skipping auto-update - a scan or update is already running")
		return
	}
	c.Log.Info("auto-update started", "containers", names(targets))
	c.runUpdates(targets, hosts, updateOpts{modes: modes, kind: "auto-update"})
}
