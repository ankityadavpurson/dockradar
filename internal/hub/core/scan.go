package core

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/hub/notify"
	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
	"github.com/ankityadavpurson/dockradar/internal/redact"
)

const maxParallelChecks = 8

// Start begins the scan schedule and a startup scan in the background, so
// statuses are fresh without waiting SCAN_INTERVAL_HOURS.
func (c *Core) Start() {
	if c.Sched != nil {
		c.Sched.Start(time.Duration(c.Settings.Int("SCAN_INTERVAL_HOURS"))*time.Hour, c.ScheduledScan)
	}
	c.bg(c.ScheduledScan)
}

// Stop ends the schedule and waits for background work.
func (c *Core) Stop() {
	if c.Sched != nil {
		c.Sched.Stop()
	}
	c.Wait()
}

// StartScan begins a full scan in the background.
func (c *Core) StartScan() error {
	if !c.beginScan() {
		return errf(http.StatusConflict, msgScanBusy)
	}
	c.bg(c.scanAndAutoUpdate)
	return nil
}

// ScheduledScan scans unless something is already running.
func (c *Core) ScheduledScan() {
	if !c.beginScan() {
		c.Log.Info("skipping scan - a scan or update is already running")
		return
	}
	c.scanAndAutoUpdate()
}

// runScan does a full scan, clearing previous progress; the caller has
// claimed the scan flag.
func (c *Core) runScan() { c.scan(true) }

// runRescan runs a post-update scan without clearing the update progress log;
// the caller has claimed the scan flag.
func (c *Core) runRescan() { c.scan(false) }

func (c *Core) scan(clear bool) {
	defer c.endScan()
	ctx := context.Background()
	c.Log.Info("scan started")
	if clear {
		c.clearProgress()
		c.say("🔍 Discovering containers...")
	} else {
		c.say("🔍 Rescanning containers...")
	}
	c.refreshAll(ctx, 0)

	var onlineIDs = map[string]bool{}
	for _, h := range c.Hosts.Hosts() {
		if h.Online {
			onlineIDs[h.ID] = true
		}
	}
	var cs []Container
	for _, ct := range c.all() {
		if onlineIDs[ct.HostID] {
			cs = append(cs, ct)
		}
	}
	total := len(cs)
	c.say(fmt.Sprintf("📦 Found %d containers. Checking registries...", total))

	// One registry lookup per image, however many containers run it.
	multiHost := len(c.Hosts.Hosts()) > 1
	byKey := map[checkKey][]Container{}
	var keys []checkKey
	done := 0
	var mu sync.Mutex
	line := func(ct Container, status string) {
		mu.Lock()
		done++
		n := done
		mu.Unlock()
		name := ct.Name
		if multiHost {
			name = ct.HostName + "/" + ct.Name
		}
		c.say(fmt.Sprintf("  [%d/%d] %s: %s", n, total, name, strings.ReplaceAll(status, "_", " ")))
	}
	for _, ct := range cs {
		if ct.pinnedByDigest() {
			line(ct, registry.StatusUnknown) // nothing to compare a digest pin with
			continue
		}
		k := ct.key()
		if _, ok := byKey[k]; !ok {
			keys = append(keys, k)
		}
		byKey[k] = append(byKey[k], ct)
	}
	sem := make(chan struct{}, maxParallelChecks)
	var wg sync.WaitGroup
	for _, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func(k checkKey) {
			defer func() { <-sem; wg.Done() }()
			ch := c.checkImage(ctx, k)
			for _, ct := range byKey[k] {
				line(ct, ch.status)
			}
		}(k)
	}
	wg.Wait()

	outdated := c.outdated()
	c.mu.Lock()
	c.lastScan = pyTime(time.Now().UTC())
	last := c.lastScan
	c.mu.Unlock()
	if err := c.DB.SetMeta(ctx, "last_scan", last); err != nil {
		c.Log.Warn("could not save last scan time", "error", err)
	}
	c.say(fmt.Sprintf("✅ Scan complete - %d containers, %d update(s) available.", total, len(outdated)))
	c.Log.Info("scan complete", "containers", total, "updates", len(outdated))
	c.pruneChecks(ctx)
	c.maybeNotify(ctx, outdated)
}

// checkImage asks the registry about one image and stores the result.
func (c *Core) checkImage(ctx context.Context, k checkKey) check {
	r := c.Registry.Check(ctx, k.repo, k.tag, k.digest)
	ch := check{latest: r.LatestTag, status: r.Status, errMsg: redact.String(r.Error), verified: r.DigestVerified, at: time.Now()}
	c.mu.Lock()
	c.checks[k] = ch
	c.mu.Unlock()
	c.saveCheck(ctx, k, ch)
	return ch
}

// outdated lists the containers with an update available (online hosts).
func (c *Core) outdated() []Container {
	online := map[string]bool{}
	for _, h := range c.Hosts.Hosts() {
		online[h.ID] = h.Online
	}
	var out []Container
	for _, ct := range c.all() {
		if !online[ct.HostID] || ct.pinnedByDigest() {
			continue
		}
		if ch, ok := c.checkOf(ct); ok && ch.status == registry.StatusUpdateAvailable {
			out = append(out, ct)
		}
	}
	return out
}

// ScanOne checks one container right away, skipping the cached result
// (e.g. after adding registry credentials).
func (c *Core) ScanOne(ctx context.Context, name, hostID string) (ContainerOut, error) {
	if c.busy() {
		return ContainerOut{}, errf(http.StatusConflict, msgScanBusy)
	}
	ct, err := c.findFresh(ctx, name, hostID)
	if err != nil {
		return ContainerOut{}, err
	}
	if !ct.pinnedByDigest() {
		c.Registry.Invalidate(ct.Repository)
		ch := c.checkImage(ctx, ct.key())
		c.Log.Info("scanned container", "container", name, "status", ch.status)
	}
	c.maybeNotify(ctx, c.outdated())
	return c.out(ct), nil
}

func notifiedKey(hostID, name, latest string) string { return hostID + "\x00" + name + "\x00" + latest }

// maybeNotify emails updates not announced before. Each (container, new
// tag) is announced once; entries for applied updates are pruned.
func (c *Core) maybeNotify(ctx context.Context, outdated []Container) {
	current := map[string]Container{}
	for _, ct := range outdated {
		ch, _ := c.checkOf(ct)
		current[notifiedKey(ct.HostID, ct.Name, ch.latest)] = ct
	}
	c.mu.Lock()
	fresh := false
	for k := range current {
		if !c.notified[k] {
			fresh = true
			break
		}
	}
	same := len(current) == len(c.notified)
	c.mu.Unlock()

	if !fresh {
		if !same {
			c.saveNotified(ctx, current)
		}
		return
	}
	if !c.Settings.EmailConfigured() || c.Mail == nil {
		return
	}
	var rows []notify.Update
	for _, ct := range outdated {
		digest := "-"
		if ct.LocalDigest != "" {
			digest = strings.TrimPrefix(ct.LocalDigest, "sha256:")
			if len(digest) > 12 {
				digest = digest[:12]
			}
		}
		rows = append(rows, notify.Update{ContainerName: ct.Name, Image: ct.Repository, Tag: ct.Tag, Digest: digest})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].ContainerName < rows[j].ContainerName })
	if c.Mail.SendUpdates(rows) {
		c.saveNotified(ctx, current)
	}
}

func (c *Core) saveNotified(ctx context.Context, current map[string]Container) {
	set := map[string]bool{}
	for k := range current {
		set[k] = true
	}
	c.mu.Lock()
	c.notified = set
	c.mu.Unlock()
	err := func() error {
		tx, err := c.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "DELETE FROM notified_updates"); err != nil {
			return err
		}
		for k := range set {
			p := strings.SplitN(k, "\x00", 3)
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO notified_updates(host_id, container_name, latest_tag) VALUES(?, ?, ?)",
				p[0], p[1], p[2]); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		c.Log.Warn("could not save notified updates", "error", err)
	}
}
