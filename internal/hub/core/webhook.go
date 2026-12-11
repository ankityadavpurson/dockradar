package core

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
)

// TriggerTarget is a container a webhook trigger updates.
type TriggerTarget struct {
	Container string `json:"container"`
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	Tag       string `json:"tag"`
	Mode      string `json:"mode"` // pull | compose
}

// TriggerSkip is a container running the image that a trigger leaves alone.
type TriggerSkip struct {
	Container string `json:"container"`
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	Reason    string `json:"reason"`
}

// TriggerOut answers a webhook trigger.
type TriggerOut struct {
	Message    string          `json:"message"`
	Image      string          `json:"image"`
	Containers []TriggerTarget `json:"containers"`
	Skipped    []TriggerSkip   `json:"skipped"`
	Poll       string          `json:"poll,omitempty"`
	// Set when the caller waited for the updates.
	Success *bool           `json:"success,omitempty"`
	Results []UpdateOutcome `json:"results,omitempty"`
}

// matchImage splits the containers running repo (canonical; on tag, when
// given) into those an update may change and those it must skip.
func (c *Core) matchImage(repo, tag string) (targets []Container, skipped []TriggerSkip) {
	for _, ct := range c.all() {
		if registry.CanonicalRepo(ct.Repository) != repo || (tag != "" && ct.Tag != tag) {
			continue
		}
		skip := func(reason string) {
			skipped = append(skipped, TriggerSkip{Container: ct.Name, HostID: ct.HostID, HostName: ct.HostName, Reason: reason})
		}
		if ct.pinnedByDigest() {
			skip("Pinned to a digest - there is no tag to pull again.")
			continue
		}
		if werr := c.writable(ct.HostID); werr != nil {
			skip(werr.Error())
			continue
		}
		targets = append(targets, ct)
	}
	return targets, skipped
}

// TriggerImage updates every container running repo (a canonical
// repository, see registry.CanonicalRepo), optionally only those on tag,
// for a webhook. Each container re-pulls the tag it already runs - never
// another one - through its compose project when it has one, else by pull
// and recreate. With wait it blocks until the updates finish and reports
// each one; otherwise they run in the background.
func (c *Core) TriggerImage(ctx context.Context, repo, tag string, wait bool) (TriggerOut, error) {
	c.ensureFresh(ctx)
	targets, skipped := c.matchImage(repo, tag)
	if len(targets) == 0 && len(skipped) == 0 && !c.busy() {
		c.refreshAll(ctx, 0) // a container just created may not be listed yet
		targets, skipped = c.matchImage(repo, tag)
	}
	image := registry.ShortRepo(repo)
	if tag != "" {
		image += ":" + tag
	}
	out := TriggerOut{Image: image, Containers: []TriggerTarget{}, Skipped: skipped}
	if out.Skipped == nil {
		out.Skipped = []TriggerSkip{}
	}
	if len(targets) == 0 {
		if len(skipped) > 0 {
			return out, &Error{Status: http.StatusUnprocessableEntity, Detail: map[string]any{
				"message": fmt.Sprintf("Every container running %s was skipped.", image), "skipped": skipped}}
		}
		return out, errf(http.StatusNotFound, "No container runs %s.", image)
	}

	modes := map[string]string{}
	for _, ct := range targets {
		mode := AutoPull
		if c.resolveCompose(ct.HostID, ct.Name, &ct) != nil {
			mode = AutoCompose
		}
		modes[autoKey(ct.HostID, ct.Name)] = mode
		out.Containers = append(out.Containers, TriggerTarget{Container: ct.Name, HostID: ct.HostID,
			HostName: ct.HostName, Tag: ct.Tag, Mode: mode})
	}
	hosts := hostsOf(targets)
	if !c.beginUpdate(hosts...) {
		return out, errf(http.StatusConflict, msgUpdateBusy)
	}
	c.Log.Info("webhook update started", "image", image, "containers", names(targets))
	opts := updateOpts{modes: modes, kind: "webhook update", keepTag: true}
	if !wait {
		c.bg(func() { c.runUpdates(targets, hosts, opts) })
		out.Message = fmt.Sprintf("Update started for %d container(s) running %s.", len(targets), image)
		out.Poll = "/api/scan/status"
		return out, nil
	}
	results := c.doUpdates(targets, hosts, opts)
	c.bg(func() {
		if c.beginScan() {
			c.runRescan()
		}
	})
	ok := true
	failed := 0
	for _, r := range results {
		if !r.Success {
			ok = false
			failed++
		}
	}
	out.Success, out.Results = &ok, results
	if ok {
		out.Message = fmt.Sprintf("Updated %d container(s) running %s.", len(results), image)
	} else {
		out.Message = fmt.Sprintf("%d of %d update(s) of %s failed.", failed, len(results), image)
	}
	return out, nil
}
