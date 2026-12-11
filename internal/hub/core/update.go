package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/agent"
	"github.com/ankityadavpurson/dockradar/internal/composeedit"
	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// UpdateResultOut is POST /containers/{name}/update.
type UpdateResultOut struct {
	Container string          `json:"container"`
	Success   bool            `json:"success"`
	Steps     []protocol.Step `json:"steps"`
	Error     *string         `json:"error"`
}

func agentErr(err error) *Error {
	switch {
	case errors.Is(err, agents.ErrOffline):
		return errf(http.StatusServiceUnavailable, "The host's agent is offline.")
	case errors.Is(err, agent.ErrReadOnly):
		return errf(http.StatusForbidden, "%s", err.Error())
	}
	return errf(http.StatusBadGateway, "Agent error: %v", err)
}

// target is the image an update moves a container to.
func (c *Core) target(ct Container) string {
	ch, ok := c.checkOf(ct)
	if ok && ch.latest != "" && ch.latest != "unknown" && !ct.pinnedByDigest() {
		return ch.latest
	}
	return ct.Tag
}

// afterUpdate refreshes a host's list and checks the new image, so the
// container shows its new status without waiting for a scan.
func (c *Core) afterUpdate(ctx context.Context, hostID string, names ...string) {
	if err := c.refreshHost(ctx, hostID); err != nil {
		return
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	seen := map[checkKey]bool{}
	for _, ct := range c.all() {
		if ct.HostID == hostID && want[ct.Name] && !ct.pinnedByDigest() && !seen[ct.key()] {
			seen[ct.key()] = true
			c.checkImage(ctx, ct.key())
		}
	}
}

// UpdateOne pulls and recreates one container, blocking until done.
func (c *Core) UpdateOne(ctx context.Context, name, hostID string) (UpdateResultOut, error) {
	ct, ferr := c.findFresh(ctx, name, hostID)
	if ferr != nil {
		if !c.busy() {
			return UpdateResultOut{}, ferr
		}
		return UpdateResultOut{}, errf(http.StatusConflict, msgUpdateBusy)
	}
	if werr := c.writable(ct.HostID); werr != nil {
		return UpdateResultOut{}, werr
	}
	if !c.beginUpdate(ct.HostID) {
		return UpdateResultOut{}, errf(http.StatusConflict, msgUpdateBusy)
	}
	defer c.endUpdate(ct.HostID)

	c.clearProgress()
	prefix := c.label(ct.HostName, ct.Name)
	c.say(prefix + fmt.Sprintf("Starting update: %s", ct.Name))

	a, err := c.Hosts.Agent(ct.HostID)
	if err != nil {
		ae := agentErr(err)
		c.say(prefix + "✗ " + ae.Error())
		return UpdateResultOut{}, ae
	}
	if ch, ok := c.checkOf(ct); !ct.pinnedByDigest() && (!ok || ch.latest == "" || ch.latest == "unknown") {
		c.checkImage(ctx, ct.key())
	}
	tag := c.target(ct)
	res, err := a.Update(ctx, protocol.UpdateRequest{Name: ct.Name, Repository: ct.Repository, Tag: tag,
		Auth: c.Creds.AuthFor(ct.Repository)}, func(msg string) {
		c.Log.Info("update", "container", name, "msg", msg)
		c.say(prefix + msg)
	})
	if err != nil {
		ae := agentErr(err)
		c.say(prefix + "✗ " + ae.Error())
		return UpdateResultOut{}, ae
	}
	if res.Success {
		c.Registry.Invalidate(ct.Repository)
		c.afterUpdate(context.WithoutCancel(ctx), ct.HostID, ct.Name)
	} else {
		msg := res.Error
		if msg == "" {
			msg = "Update failed."
		}
		c.say(prefix + "✗ " + msg)
	}
	steps := res.Steps
	if steps == nil {
		steps = []protocol.Step{}
	}
	return UpdateResultOut{Container: res.Container, Success: res.Success, Steps: steps, Error: strPtr(res.Error)}, nil
}

// pyList formats names like Python's repr of a list of strings.
func pyList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
			q[i] = `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
		} else {
			q[i] = "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
		}
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func hostsOf(cs []Container) []string {
	set := map[string]bool{}
	var out []string
	for _, ct := range cs {
		if !set[ct.HostID] {
			set[ct.HostID] = true
			out = append(out, ct.HostID)
		}
	}
	return out
}

func names(cs []Container) []string {
	out := make([]string, len(cs))
	for i, ct := range cs {
		out[i] = ct.Name
	}
	return out
}

// UpdateSelected updates the given containers (by Docker id, or by name as
// in v13) in the background.
func (c *Core) UpdateSelected(ctx context.Context, ids, byName []string) (map[string]any, error) {
	if !c.canUpdateAny() {
		return nil, errf(http.StatusConflict, msgUpdateBusy)
	}
	c.ensureFresh(ctx)
	all := c.all()
	var targets []Container
	var missing []string
	if len(ids) > 0 {
		byID := map[string]Container{}
		for _, ct := range all {
			byID[ct.ID] = ct
		}
		for _, id := range uniq(ids) {
			if ct, ok := byID[id]; ok {
				targets = append(targets, ct)
			} else {
				missing = append(missing, id)
			}
		}
	} else {
		byN := map[string][]Container{}
		for _, ct := range all {
			byN[ct.Name] = append(byN[ct.Name], ct)
		}
		for _, n := range uniq(byName) {
			if m := byN[n]; len(m) > 0 {
				targets = append(targets, m...)
			} else {
				missing = append(missing, n)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, errf(http.StatusNotFound, "Containers not found in last scan: %s. Run /api/scan first.", pyList(missing))
	}
	if len(targets) == 0 {
		return nil, errf(http.StatusBadRequest, "No valid containers specified.")
	}
	hosts := hostsOf(targets)
	for _, h := range hosts {
		if werr := c.writable(h); werr != nil {
			return nil, werr
		}
	}
	if !c.beginUpdate(hosts...) {
		return nil, errf(http.StatusConflict, msgUpdateBusy)
	}
	c.bg(func() { c.runUpdates(targets, hosts, updateOpts{}) })
	return map[string]any{
		"message":    fmt.Sprintf("Update started for %d container(s).", len(targets)),
		"containers": names(targets), "poll": "/api/scan/status",
	}, nil
}

func (c *Core) canUpdateAny() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.scanning
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// UpdateAll updates every container with an update available.
func (c *Core) UpdateAll(ctx context.Context) (map[string]any, error) {
	c.ensureFresh(ctx)
	var targets []Container
	for _, ct := range c.outdated() {
		if c.writable(ct.HostID) == nil { // read-only hosts are only monitored
			targets = append(targets, ct)
		}
	}
	if c.busy() {
		// v13 refuses while anything runs, even with nothing to update.
		hosts := hostsOf(targets)
		if len(hosts) == 0 {
			hosts = []string{agents.LocalID}
		}
		if !c.beginUpdate(hosts...) {
			return nil, errf(http.StatusConflict, msgUpdateBusy)
		}
		c.endUpdate(hosts...)
	}
	if len(targets) == 0 {
		return map[string]any{"message": "No outdated containers found. Run /api/scan first.", "containers": []string{}}, nil
	}
	hosts := hostsOf(targets)
	if !c.beginUpdate(hosts...) {
		return nil, errf(http.StatusConflict, msgUpdateBusy)
	}
	c.bg(func() { c.runUpdates(targets, hosts, updateOpts{}) })
	return map[string]any{
		"message":    fmt.Sprintf("Update started for %d outdated container(s).", len(targets)),
		"containers": names(targets), "poll": "/api/scan/status",
	}, nil
}

// updateOpts says how runUpdates updates its targets.
type updateOpts struct {
	// modes is the update mode of each target by autoKey (AutoCompose or
	// AutoPull); a target with none is pulled and recreated.
	modes map[string]string
	kind  string // progress label: "update", "auto-update", "webhook update"
	// keepTag re-pulls each container's current tag instead of moving it
	// to the newer tag a check found (and leaves compose files as they are).
	keepTag bool
}

// UpdateOutcome is how the update of one container went.
type UpdateOutcome struct {
	Container string  `json:"container"`
	HostID    string  `json:"host_id"`
	HostName  string  `json:"host_name"`
	Mode      string  `json:"mode"` // pull | compose
	Success   bool    `json:"success"`
	Error     *string `json:"error"`
}

// runUpdates updates containers, then rescans. The caller has claimed the
// update flag of hosts.
func (c *Core) runUpdates(targets []Container, hosts []string, o updateOpts) []UpdateOutcome {
	out := c.doUpdates(targets, hosts, o)
	if c.beginScan() {
		c.runRescan()
	}
	return out
}

// doUpdates updates containers one at a time per host (hosts in parallel)
// and releases each host's update flag when its containers are done.
func (c *Core) doUpdates(targets []Container, hosts []string, o updateOpts) []UpdateOutcome {
	ctx := context.Background()
	c.clearProgress()
	total := len(targets)
	kind := o.kind
	if kind == "" {
		kind = "update"
	}
	type job struct {
		n  int
		ct Container
	}
	byHost := map[string][]job{}
	for i, ct := range targets {
		byHost[ct.HostID] = append(byHost[ct.HostID], job{i + 1, ct})
	}
	outcomes := make([]UpdateOutcome, total)
	// Hosts update in parallel; containers on one host one at a time.
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func(hostID string, jobs []job) {
			defer wg.Done()
			defer c.endUpdate(hostID)
			for _, j := range jobs {
				ct := j.ct
				res := UpdateOutcome{Container: ct.Name, HostID: ct.HostID, HostName: ct.HostName, Mode: AutoPull}
				if o.modes[autoKey(ct.HostID, ct.Name)] == AutoCompose {
					res.Mode = AutoCompose
				}
				res.Success, res.Error = c.updateJob(ctx, ct, j.n, total, kind, res.Mode, o.keepTag)
				outcomes[j.n-1] = res
			}
		}(h, byHost[h])
	}
	wg.Wait()
	// Drop stale cache entries so the rescan sees the new images.
	for _, ct := range targets {
		c.Registry.Invalidate(ct.Repository)
	}
	return outcomes
}

// updateJob updates one container within doUpdates.
func (c *Core) updateJob(ctx context.Context, ct Container, n, total int, kind, mode string, keepTag bool) (bool, *string) {
	prefix := c.label(ct.HostName, ct.Name)
	c.Log.Info("updating container", "n", n, "of", total, "container", ct.Name, "host", ct.HostID, "kind", kind)
	c.say(prefix + fmt.Sprintf("Starting %s %d/%d: %s", kind, n, total, ct.Name))
	a, err := c.Hosts.Agent(ct.HostID)
	if err != nil {
		msg := agentErr(err).Error()
		c.say(prefix + "✗ " + msg)
		return false, &msg
	}
	if mode == AutoCompose {
		ok, msg := c.composeJob(ctx, a, ct, prefix, keepTag)
		return ok, strPtr(msg)
	}
	tag := c.target(ct)
	if keepTag {
		tag = ct.Tag
	}
	res, err := a.Update(ctx, protocol.UpdateRequest{Name: ct.Name, Repository: ct.Repository,
		Tag: tag, Auth: c.Creds.AuthFor(ct.Repository)}, func(msg string) { c.say(prefix + msg) })
	switch {
	case err != nil:
		msg := agentErr(err).Error()
		c.say(prefix + "✗ " + msg)
		return false, &msg
	case !res.Success:
		if res.Error != "" {
			c.Log.Warn("update failed", "container", ct.Name, "host", ct.HostID, "error", res.Error)
		}
		msg := res.Error
		if msg == "" {
			msg = "Update failed."
		}
		return false, &msg
	}
	return true, nil
}

// Remove stops and removes a container (no recreate).
func (c *Core) Remove(ctx context.Context, name, hostID string) (map[string]any, error) {
	ct, ferr := c.findFresh(ctx, name, hostID)
	if ferr != nil {
		return nil, ferr
	}
	if werr := c.writable(ct.HostID); werr != nil {
		return nil, werr
	}
	a, err := c.Hosts.Agent(ct.HostID)
	if err != nil {
		return nil, agentErr(err)
	}
	res, err := a.Remove(ctx, protocol.RemoveRequest{Name: ct.Name})
	if err != nil {
		return nil, agentErr(err)
	}
	if !res.Found {
		return nil, errf(http.StatusNotFound, "Container '%s' not found.", name)
	}
	c.mu.Lock()
	var keep []protocol.Container
	for _, pc := range c.snaps[ct.HostID] {
		if pc.Name != ct.Name {
			keep = append(keep, pc)
		}
	}
	if keep == nil {
		keep = []protocol.Container{}
	}
	c.snaps[ct.HostID] = keep
	c.mu.Unlock()
	c.saveSnapshot(context.WithoutCancel(ctx), ct.HostID, keep)
	return map[string]any{"container": name, "stopped": res.Stopped, "removed": res.Removed,
		"success": res.Stopped && res.Removed}, nil
}

// ── compose ─────────────────────────────────────────────────────────────────

type composeTarget struct {
	mode, service, label string
	fileID, filename     string // stored mode
	labels               *protocol.ComposeLabels
	src                  composestore.Source
}

// resolveCompose picks how to run compose for a container (see
// composestore.Resolve): a manual link to a stored file, else its own
// project when the agent can read the file (label mode), else a stack it
// matches automatically. nil when there is no usable source.
func (c *Core) resolveCompose(hostID, name string, ct *Container) *composeTarget {
	src := c.composeSource(hostID, name, ct)
	if !src.Usable() {
		return nil
	}
	if src.Mode == composestore.ModeLabels {
		cl := ct.Compose
		return &composeTarget{mode: protocol.ComposeModeLabels, service: cl.Service, labels: cl, src: src,
			label: fmt.Sprintf("%s (project %s)", filepath.Base(cl.ConfigFiles[0]), cl.Project)}
	}
	return &composeTarget{mode: protocol.ComposeModeStored, service: src.Service, label: src.Label,
		fileID: src.FileID, filename: src.Filename, src: src}
}

// ComposeDiff shows the compose file now and with the image moved to the
// latest tag, before a compose update.
func (c *Core) ComposeDiff(ctx context.Context, name, hostID string) (map[string]any, error) {
	c.ensureFresh(ctx)
	ct, ferr := c.find(name, hostID)
	if ferr != nil {
		if ferr.Status == http.StatusNotFound {
			return nil, errf(http.StatusNotFound, "Container '%s' not found. Run a scan first.", name)
		}
		return nil, ferr
	}
	t := c.resolveCompose(ct.HostID, ct.Name, &ct)
	if t == nil {
		return nil, errf(http.StatusBadRequest, "%s", noComposeMsg(name, c.composeSource(ct.HostID, ct.Name, &ct)))
	}
	var content, filename, currentImage string
	var check any // stored mode: the preflight, when the agent supports it
	var fileID any
	editable := false
	if t.mode == protocol.ComposeModeStored {
		f, _ := c.Compose.Get(t.fileID)
		content, filename, fileID, editable = f.Content, f.Filename, f.FileID, true
		if res, err := c.ComposeCheck(ctx, f.FileID, ct.HostID); err == nil {
			check = res
		}
	} else {
		a, err := c.Hosts.Agent(ct.HostID)
		if err != nil {
			return nil, agentErr(err)
		}
		cf, err := a.ComposeRead(ctx, protocol.ComposeReadRequest{Name: ct.Name})
		if err != nil {
			return nil, errf(http.StatusInternalServerError, "%v", err)
		}
		content, filename = cf.Content, cf.Filename
	}
	currentImage = composeedit.ServiceImage(content, t.service)
	if currentImage == "" {
		currentImage = ct.Image
	}
	latestTag := ct.Tag
	if ch, ok := c.checkOf(ct); ok && ch.latest != "" && !ct.pinnedByDigest() {
		latestTag = ch.latest
	}
	latestImage := ct.Repository + ":" + latestTag
	hasChange := currentImage != "" && currentImage != latestImage
	proposed := content
	if hasChange {
		proposed, _ = composeedit.SetServiceImage(content, t.service, latestImage)
	}
	return map[string]any{
		"container_name": name, "service_name": t.service, "mode": t.mode, "editable": editable,
		"will_update_file": hasChange, "project": t.label, "filename": filename, "file_id": fileID,
		"current_image": currentImage, "latest_image": latestImage, "has_change": hasChange,
		"current_content": content, "proposed_content": proposed, "update_status": c.out(ct).UpdateStatus,
		"host_id": ct.HostID, "via": t.src.Via, "check": check,
	}, nil
}

// ComposeUpdate runs `docker compose pull` + `up -d` for the container's
// service in the background.
func (c *Core) ComposeUpdate(ctx context.Context, name, hostID string) (map[string]any, error) {
	var ctp *Container
	ct, ferr := c.find(name, hostID)
	switch {
	case ferr == nil:
		ctp, hostID = &ct, ct.HostID
	case ferr.Status != http.StatusNotFound:
		return nil, ferr
	case hostID == "":
		hostID = c.Hosts.DefaultID()
	}
	if werr := c.writable(hostID); werr != nil {
		return nil, werr
	}
	if !c.beginUpdate(hostID) {
		return nil, errf(http.StatusConflict, msgUpdateBusy)
	}
	t := c.resolveCompose(hostID, name, ctp)
	if t == nil {
		c.endUpdate(hostID)
		return nil, errf(http.StatusBadRequest, "%s", noComposeMsg(name, c.composeSource(hostID, name, ctp)))
	}
	req, repo, err := c.composeRequest(ctx, name, t, ctp, false)
	if err != nil {
		c.endUpdate(hostID)
		return nil, errf(http.StatusInternalServerError, "%v", err)
	}
	c.bg(func() { c.runComposeUpdate(hostID, req, repo) })
	return map[string]any{"message": fmt.Sprintf("Compose update started for '%s'.", name), "poll": "/api/scan/status"}, nil
}

// composeRequest builds a compose update of a container's service (ct is
// nil when the container doesn't exist any more). repo is its image
// repository, when known.
// With keepTag the compose file keeps the tag it has.
func (c *Core) composeRequest(ctx context.Context, name string, t *composeTarget, ct *Container, keepTag bool) (req protocol.ComposeUpdateRequest, repo string, err error) {
	req = protocol.ComposeUpdateRequest{Name: name, Mode: t.mode, Service: t.service,
		TimeoutSeconds: c.Settings.Int("COMPOSE_TIMEOUT")}
	if ct != nil {
		repo = ct.Repository
		if ch, ok := c.checkOf(*ct); !keepTag && ok && ch.latest != "" && ch.latest != "unknown" && ch.latest != ct.Tag && !ct.pinnedByDigest() {
			req.TargetImage = ct.Repository + ":" + ch.latest
		}
		req.Auth = c.Creds.AuthFor(ct.Repository)
	}
	if t.mode == protocol.ComposeModeStored {
		f, _ := c.Compose.Get(t.fileID)
		if err := c.storedRequest(ctx, &req, f); err != nil {
			return req, repo, err
		}
		if repo == "" {
			if img := composeedit.ServiceImage(f.Content, t.service); img != "" {
				req.Auth = c.Creds.AuthFor(img)
			}
		}
	}
	return req, repo, nil
}

// composeJob runs a compose update of one container within doUpdates. It
// returns whether it worked and, if not, why.
func (c *Core) composeJob(ctx context.Context, a agents.Agent, ct Container, prefix string, keepTag bool) (bool, string) {
	t := c.resolveCompose(ct.HostID, ct.Name, &ct)
	if t == nil {
		msg := noComposeMsg(ct.Name, c.composeSource(ct.HostID, ct.Name, &ct))
		c.say(prefix + "✗ " + msg + " Skipped; or switch auto-update to pull + recreate.")
		c.Log.Warn("compose update skipped: no compose project", "container", ct.Name, "host", ct.HostID)
		return false, msg
	}
	req, _, err := c.composeRequest(ctx, ct.Name, t, &ct, keepTag)
	if err != nil {
		c.say(prefix + "✗ " + err.Error())
		return false, err.Error()
	}
	res, err := a.ComposeUpdate(ctx, req, func(msg string) { c.say(prefix + msg) })
	switch {
	case err != nil:
		msg := "Compose update failed: " + agentErr(err).Error()
		c.say(prefix + "✗ " + msg)
		return false, msg
	case res.Success:
		c.say(prefix + "✓ Compose update complete.")
		return true, ""
	default:
		c.say(prefix + "✗ Compose update failed: " + res.Message)
		c.Log.Warn("compose update failed", "container", ct.Name, "host", ct.HostID, "error", res.Message)
		return false, "Compose update failed: " + res.Message
	}
}

func (c *Core) runComposeUpdate(hostID string, req protocol.ComposeUpdateRequest, repo string) {
	ctx := context.Background()
	h, _, _ := c.Hosts.Get(hostID)
	prefix := c.label(h.Name, req.Name)
	func() {
		defer c.endUpdate(hostID)
		c.clearProgress()
		a, err := c.Hosts.Agent(hostID)
		if err != nil {
			c.say(prefix + "✗ Compose update failed: " + agentErr(err).Error())
			return
		}
		res, err := a.ComposeUpdate(ctx, req, func(msg string) {
			c.say(prefix + msg)
			c.Log.Info("compose update", "container", req.Name, "msg", msg)
		})
		switch {
		case err != nil:
			c.say(prefix + "✗ Compose update failed: " + agentErr(err).Error())
		case res.Success:
			c.say(prefix + "✓ Compose update complete.")
			if repo != "" {
				c.Registry.Invalidate(repo)
			}
		default:
			c.say(prefix + "✗ Compose update failed: " + res.Message)
			c.Log.Warn("compose update failed", "container", req.Name, "host", hostID, "error", res.Message)
		}
	}()
	if c.beginScan() {
		c.runRescan()
	}
}

// ── health ──────────────────────────────────────────────────────────────────

// Health is GET /api/health.
func (c *Core) Health(ctx context.Context, version string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.Hosts.RefreshInfo(ctx)
	docker, compose := false, false
	total, online := 0, 0
	for _, h := range c.Hosts.Hosts() {
		total++
		if h.Online {
			online++
			docker = docker || h.Info.DockerConnected
			compose = compose || h.Info.ComposeCLI
		}
	}
	s := c.Settings
	return map[string]any{
		"status": "ok", "version": version, "docker_connected": docker, "compose_cli": compose,
		"scheduler_running": c.Sched != nil && c.Sched.Running(), "next_scan": c.NextScan(),
		"last_scan": c.LastScan(), "scan_interval_hours": s.Int("SCAN_INTERVAL_HOURS"),
		"email_configured": s.EmailConfigured(), "smtp_host": s.String("SMTP_HOST"), "smtp_port": s.Int("SMTP_PORT"),
		"email_from": s.String("EMAIL_FROM"), "email_to": s.String("EMAIL_TO"),
		"smtp_auth":    s.String("SMTP_USER") != "" && s.String("SMTP_PASSWORD") != "",
		"smtp_use_ssl": s.Bool("SMTP_USE_SSL"), "smtp_starttls": s.Bool("SMTP_STARTTLS"),
		"hosts_total": total, "hosts_online": online,
	}
}

// AssociationHost picks the host for a compose association by container
// name: the host running it, else the default host.
func (c *Core) AssociationHost(name, hostID string) string {
	if hostID != "" {
		return hostID
	}
	if ct, err := c.find(name, ""); err == nil {
		return ct.HostID
	}
	return c.Hosts.DefaultID()
}
