package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// Timing of the post-update health check. Variables so tests can shorten them.
var (
	StopTimeout  = 30 * time.Second
	VerifyWait   = 10 * time.Second // give up waiting for "running" after this
	VerifySettle = 2 * time.Second  // must stay running this long
	VerifyPoll   = 500 * time.Millisecond
)

// RegistryHostOf is the registry host of an image repository
// ('nginx' → 'docker.io', 'ghcr.io/owner/app' → 'ghcr.io').
func RegistryHostOf(repository string) string {
	first, _, ok := strings.Cut(repository, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		switch h := strings.ToLower(first); h {
		case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com", "hub.docker.com":
			return "docker.io"
		default:
			return h
		}
	}
	return "docker.io"
}

// registryAuthHeader is X-Registry-Auth for repository, or "".
func registryAuthHeader(repository string, auths []protocol.RegistryAuth) string {
	host := RegistryHostOf(repository)
	for _, a := range auths {
		if a.Host == host {
			data, _ := json.Marshal(map[string]string{"username": a.Username, "password": a.Password, "serveraddress": a.Host})
			return base64.URLEncoding.EncodeToString(data)
		}
	}
	return ""
}

type updateRun struct {
	e      *Engine
	ctx    context.Context
	report func(string)
	result protocol.UpdateResult
}

func (u *updateRun) step(name string, ok bool) {
	u.result.Steps = append(u.result.Steps, protocol.Step{Step: name, Success: ok})
}

func (u *updateRun) fail(msg string) protocol.UpdateResult {
	u.result.Error = msg
	return u.result
}

// Update recreates a container on repository:tag, keeping its whole
// configuration (every network and alias, mounts, limits, devices,
// capabilities, healthcheck). The old container is kept, stopped and
// renamed, until the new one has stayed running; if the new one fails, it
// is removed and the old one is put back.
func (e *Engine) Update(ctx context.Context, req protocol.UpdateRequest, progress func(string)) protocol.UpdateResult {
	u := &updateRun{e: e, ctx: ctx, report: func(s string) {
		if progress != nil {
			progress(s)
		}
	}, result: protocol.UpdateResult{Container: req.Name, Steps: []protocol.Step{}}}

	raw, err := e.InspectContainer(ctx, req.Name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return u.fail(fmt.Sprintf("Container '%s' not found.", req.Name))
		}
		return u.fail(fmt.Sprintf("Could not inspect container: %v", err))
	}
	var old map[string]any
	var oldC containerJSON
	if err := json.Unmarshal(raw, &old); err != nil {
		return u.fail(err.Error())
	}
	_ = json.Unmarshal(raw, &oldC)
	name := strings.TrimPrefix(oldC.Name, "/")
	wasRunning := oldC.State.Running || oldC.State.Restarting

	// ── Pull ──
	ref := req.Repository + ":" + req.Tag
	u.report(fmt.Sprintf("Pulling image %s ...", ref))
	if err := e.PullImage(ctx, req.Repository, req.Tag, registryAuthHeader(req.Repository, req.Auth), nil); err != nil {
		u.step("Pull image", false)
		msg := fmt.Sprintf("Failed to pull image %s: %v", ref, err)
		u.report("✗ Pull failed: " + msg)
		return u.fail(msg)
	}
	u.step("Pull image", true)

	body, extraNets, err := e.createBody(ctx, old, oldC, ref)
	if err != nil {
		u.report("✗ " + err.Error())
		return u.fail(err.Error())
	}

	// ── Stop the old container (kept until the new one is confirmed) ──
	u.report("Stopping container ...")
	if err := e.StopContainer(ctx, oldC.ID, StopTimeout); err != nil {
		u.step("Stop container", false)
		msg := fmt.Sprintf("Failed to stop container: %v", err)
		u.report("✗ " + msg)
		return u.fail(msg)
	}
	u.step("Stop container", true)
	backup := fmt.Sprintf("%s-dockradar-old-%s", name, shortID(oldC.ID))
	if err := e.RenameContainer(ctx, oldC.ID, backup); err != nil {
		msg := fmt.Sprintf("Failed to rename the old container: %v", err)
		u.report("✗ " + msg)
		u.restore(oldC.ID, name, "", wasRunning, false)
		return u.fail(msg)
	}

	// ── Create + start the new container ──
	u.report("Recreating container ...")
	newID, err := e.CreateContainer(ctx, name, body)
	if err == nil {
		for net, ep := range extraNets {
			if err = e.ConnectNetwork(ctx, net, newID, ep); err != nil {
				err = fmt.Errorf("connect network %s: %w", net, err)
				break
			}
		}
	}
	if err == nil {
		err = e.StartContainer(ctx, newID)
	}
	if err != nil {
		u.step("Recreate container", false)
		msg := fmt.Sprintf("Failed to recreate container: %v", err)
		u.report("✗ Recreate failed: " + msg)
		u.restore(oldC.ID, name, newID, wasRunning, true)
		return u.fail(msg)
	}
	u.step("Recreate container", true)

	// ── Verify it stays up ──
	if state, ok := e.waitRunning(ctx, newID); !ok {
		u.step("Verify running", false)
		logs, lerr := e.Logs(ctx, newID, 20)
		if lerr != nil {
			logs = "(could not retrieve logs)"
		}
		msg := fmt.Sprintf("Container '%s' entered '%s' state after recreate.\nLast logs:\n%s", name, state, logs)
		u.report("✗ Container started but failed to stay running:\n" + msg)
		u.restore(oldC.ID, name, newID, wasRunning, true)
		return u.fail(msg)
	}
	u.step("Verify running", true)

	if err := e.RemoveContainer(ctx, oldC.ID, false); err != nil {
		u.step("Remove old container", false)
		u.report(fmt.Sprintf("⚠ Updated, but the old container %s could not be removed: %v", backup, err))
	} else {
		u.step("Remove old container", true)
	}
	u.result.Success = true
	u.report(fmt.Sprintf("✓ Container updated and running → %s", ref))
	return u.result
}

// restore puts the old container back after a failed update.
func (u *updateRun) restore(oldID, name, newID string, start, renamed bool) {
	// Use a fresh context: the request's may be what failed.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ok := true
	if newID != "" {
		if err := u.e.RemoveContainer(ctx, newID, true); err != nil {
			ok = false
		}
	}
	if renamed {
		if err := u.e.RenameContainer(ctx, oldID, name); err != nil {
			ok = false
		}
	}
	if start {
		if err := u.e.StartContainer(ctx, oldID); err != nil {
			ok = false
		}
	}
	if ok {
		u.report(fmt.Sprintf("↩ Restored '%s' on its previous image.", name))
	} else {
		u.report(fmt.Sprintf("⚠ Could not fully restore '%s' - check it with `docker ps -a`.", name))
	}
}

// waitRunning waits for a started container to settle. It returns the last
// state and whether the container is healthy enough to keep.
func (e *Engine) waitRunning(ctx context.Context, id string) (string, bool) {
	deadline := time.Now().Add(VerifyWait)
	var runningSince time.Time
	state := "unknown"
	for {
		c, err := e.inspect(ctx, id)
		if err != nil {
			return "missing", false
		}
		state = c.State.Status
		switch {
		case c.State.Restarting || state == "exited" || state == "dead":
			return state, false
		case state == "running":
			if runningSince.IsZero() {
				runningSince = time.Now()
			}
			if time.Since(runningSince) >= VerifySettle {
				return state, true
			}
		}
		if time.Now().After(deadline) {
			return state, state == "running"
		}
		select {
		case <-ctx.Done():
			return state, false
		case <-time.After(VerifyPoll):
		}
	}
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// createBody builds the POST /containers/create body for the new container
// from the old one's inspect output. Values the old container only had
// because its image set them are dropped, so the new image's defaults apply.
// Networks beyond the first are returned to connect before starting.
func (e *Engine) createBody(ctx context.Context, old map[string]any, oldC containerJSON, ref string) (map[string]any, map[string]any, error) {
	cfg := cloneMap(asMap(old["Config"]))
	host := cloneMap(asMap(old["HostConfig"]))

	var oldImg struct{ Config map[string]any }
	if raw, err := e.InspectImage(ctx, oldC.Image); err == nil {
		_ = json.Unmarshal(raw, &oldImg)
	}
	stripImageDefaults(cfg, oldImg.Config)

	cfg["Image"] = ref
	delete(cfg, "MacAddress") // deprecated; per-network since API 1.44
	if h, _ := cfg["Hostname"].(string); h == shortID(oldC.ID) {
		delete(cfg, "Hostname") // Docker's generated default
	}
	mode, _ := host["NetworkMode"].(string)
	if strings.HasPrefix(mode, "container:") {
		// Shares another container's network: these are refused.
		for _, k := range []string{"Hostname", "Domainname", "ExposedPorts"} {
			delete(cfg, k)
		}
	}
	keepAnonymousVolumes(host, old)

	// Networks: the primary one at create, the rest connected afterwards
	// (Docker before API 1.44 accepts only one at create).
	nets := asMap(asMap(old["NetworkSettings"])["Networks"])
	primary := mode
	if primary == "" || primary == "default" {
		primary = "bridge"
	}
	endpoints := map[string]any{}
	extra := map[string]any{}
	if primary != "host" && primary != "none" && !strings.HasPrefix(primary, "container:") {
		for name, ep := range nets {
			clean := cleanEndpoint(asMap(ep), shortID(oldC.ID))
			if name == primary {
				endpoints[name] = clean
			} else {
				extra[name] = clean
			}
		}
	}
	body := cfg
	body["HostConfig"] = host
	body["NetworkingConfig"] = map[string]any{"EndpointsConfig": endpoints}
	return body, extra, nil
}

// stripImageDefaults removes container settings equal to the old image's.
func stripImageDefaults(cfg, img map[string]any) {
	if img == nil {
		return
	}
	if env, ok := cfg["Env"].([]any); ok {
		def := map[string]bool{}
		for _, v := range asSlice(img["Env"]) {
			if s, ok := v.(string); ok {
				def[s] = true
			}
		}
		kept := []any{}
		for _, v := range env {
			if s, ok := v.(string); ok && def[s] {
				continue
			}
			kept = append(kept, v)
		}
		cfg["Env"] = kept
	}
	if labels := asMap(cfg["Labels"]); labels != nil {
		imgLabels := asMap(img["Labels"])
		kept := map[string]any{}
		for k, v := range labels {
			if iv, ok := imgLabels[k]; ok && iv == v {
				continue
			}
			kept[k] = v
		}
		cfg["Labels"] = kept
	}
	for _, k := range []string{"Cmd", "Entrypoint", "WorkingDir", "User", "Healthcheck", "ExposedPorts", "Volumes", "StopSignal", "Shell", "OnBuild"} {
		if v, ok := cfg[k]; ok && reflect.DeepEqual(v, img[k]) {
			delete(cfg, k)
		}
	}
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// keepAnonymousVolumes re-attaches the old container's anonymous volumes so
// their data survives (a new container would otherwise get empty ones).
func keepAnonymousVolumes(host map[string]any, old map[string]any) {
	named := map[string]bool{}
	for _, b := range asSlice(host["Binds"]) {
		if s, ok := b.(string); ok {
			src, _, _ := strings.Cut(s, ":")
			named[src] = true
		}
	}
	mounts := asSlice(host["Mounts"])
	for _, m := range mounts {
		if src, ok := asMap(m)["Source"].(string); ok {
			named[src] = true
		}
	}
	added := false
	for _, m := range asSlice(old["Mounts"]) {
		mm := asMap(m)
		name, _ := mm["Name"].(string)
		dest, _ := mm["Destination"].(string)
		if mm["Type"] != "volume" || name == "" || dest == "" || named[name] {
			continue
		}
		rw, _ := mm["RW"].(bool)
		mounts = append(mounts, map[string]any{"Type": "volume", "Source": name, "Target": dest, "ReadOnly": !rw})
		added = true
	}
	if added {
		host["Mounts"] = mounts
	}
}

// cleanEndpoint keeps the user-set parts of a network endpoint (aliases,
// static IPs, links, driver options) and drops runtime state.
func cleanEndpoint(ep map[string]any, oldShortID string) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"IPAMConfig", "Links", "DriverOpts"} {
		if v, ok := ep[k]; ok && v != nil {
			out[k] = v
		}
	}
	var aliases []any
	for _, a := range asSlice(ep["Aliases"]) {
		if a != oldShortID {
			aliases = append(aliases, a)
		}
	}
	if len(aliases) > 0 {
		out["Aliases"] = aliases
	}
	return out
}

// Remove stops and removes a container (the DELETE /api/containers flow).
func (e *Engine) Remove(ctx context.Context, name string) protocol.RemoveResult {
	c, err := e.inspect(ctx, name)
	if err != nil {
		return protocol.RemoveResult{}
	}
	res := protocol.RemoveResult{Found: true}
	res.Stopped = e.StopContainer(ctx, c.ID, StopTimeout) == nil
	res.Removed = e.RemoveContainer(ctx, c.ID, false) == nil
	return res
}
