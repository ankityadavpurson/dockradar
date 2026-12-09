// Package compose runs compose-based updates on the agent's host:
// `docker compose pull` then `up -d` for one service, either against the
// container's own project (found from its Compose labels) or against a file
// uploaded to the hub.
package compose

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/agent/docker"
	"github.com/ankityadavpurson/dockradar/internal/composeedit"
	"github.com/ankityadavpurson/dockradar/internal/fsutil"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// Runner runs compose commands for one Docker host.
type Runner struct {
	Engine  *docker.Engine
	DataDir string // stored-mode files go in DataDir/compose_files
	Log     *slog.Logger

	binOnce sync.Once
	bin     []string
}

// Bin is the compose command prefix: ["docker","compose"] (plugin) or
// ["docker-compose"] (standalone), or nil when neither is installed.
func (r *Runner) Bin() []string {
	r.binOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if exec.CommandContext(ctx, "docker", "compose", "version").Run() == nil {
			r.bin = []string{"docker", "compose"}
		} else if _, err := exec.LookPath("docker-compose"); err == nil {
			r.bin = []string{"docker-compose"}
		}
	})
	return r.bin
}

// Available reports whether a compose CLI is callable.
func (r *Runner) Available() bool { return r.Bin() != nil }

// Read returns the container's own compose file (label mode).
func (r *Runner) Read(ctx context.Context, name string) (protocol.ComposeFile, error) {
	c, err := r.Engine.Container(ctx, name)
	if err != nil {
		return protocol.ComposeFile{}, err
	}
	if c.Compose == nil || len(c.Compose.ConfigFiles) == 0 {
		return protocol.ComposeFile{}, fmt.Errorf("'%s' was not created by Docker Compose", name)
	}
	path := c.Compose.ConfigFiles[0]
	data, err := os.ReadFile(path)
	if err != nil {
		return protocol.ComposeFile{}, fmt.Errorf("Could not read compose file %s: %v", path, err)
	}
	return protocol.ComposeFile{Path: path, Filename: filepath.Base(path), Content: string(data)}, nil
}

var safeFileID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

type target struct {
	mode, service, label string
	flags, files         []string
}

func (r *Runner) resolve(ctx context.Context, req protocol.ComposeUpdateRequest) (*target, error) {
	var labels *protocol.ComposeLabels
	if c, err := r.Engine.Container(ctx, req.Name); err == nil {
		labels = c.Compose
	}
	switch req.Mode {
	case protocol.ComposeModeLabels:
		if labels == nil || !labels.Reachable {
			return nil, fmt.Errorf("the compose file of '%s' can't be read on this host", req.Name)
		}
		t := &target{mode: req.Mode, service: labels.Service, files: labels.ConfigFiles,
			flags: []string{"-p", labels.Project},
			label: fmt.Sprintf("%s (project %s)", filepath.Base(labels.ConfigFiles[0]), labels.Project)}
		if labels.WorkingDir != "" {
			t.flags = append(t.flags, "--project-directory", labels.WorkingDir)
		}
		for _, f := range labels.ConfigFiles {
			t.flags = append(t.flags, "-f", f)
		}
		return t, nil
	case protocol.ComposeModeStored:
		if !safeFileID.MatchString(req.FileID) || req.Service == "" {
			return nil, errors.New("invalid stored compose file or service")
		}
		path, err := filepath.Abs(filepath.Join(r.DataDir, "compose_files", req.FileID+".yml"))
		if err != nil {
			return nil, err
		}
		// Kept on disk (not a temp file): relative paths in the file resolve
		// against its folder on every update.
		if err := fsutil.WriteFileAtomic(path, []byte(req.Content), 0o600); err != nil {
			return nil, fmt.Errorf("could not write the compose file: %w", err)
		}
		label := req.Filename
		if label == "" {
			label = req.FileID
		}
		t := &target{mode: req.Mode, service: req.Service, files: []string{path}, label: label}
		if labels != nil {
			// Same project as the running container, so compose recreates it
			// in place instead of clashing on the container name.
			t.flags = append(t.flags, "-p", labels.Project)
		}
		t.flags = append(t.flags, "-f", path)
		return t, nil
	}
	return nil, fmt.Errorf("unknown compose mode %q", req.Mode)
}

// Update runs the compose update and streams progress lines.
func (r *Runner) Update(ctx context.Context, req protocol.ComposeUpdateRequest, progress func(string)) protocol.ComposeUpdateResult {
	report := func(s string) {
		if progress != nil {
			progress(s)
		}
	}
	fail := func(msg string) protocol.ComposeUpdateResult { return protocol.ComposeUpdateResult{Message: msg} }

	t, err := r.resolve(ctx, req)
	if err != nil {
		return fail(fmt.Sprintf("No compose project found for '%s': %v", req.Name, err))
	}
	bin := r.Bin()
	if bin == nil {
		return fail("Neither 'docker compose' (plugin) nor 'docker-compose' (standalone) was found. " +
			"If the DockRadar agent runs in a container, the image must include the Docker CLI + " +
			"compose plugin; on a native install, install Docker Compose on the host.")
	}
	timeout := time.Duration(req.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}

	report(fmt.Sprintf("Update mode: %s - %s", t.mode, t.label))
	report("Service: " + t.service)

	// Move a pinned tag by editing the real file (label mode only; stored
	// files are edited on the hub before the update).
	if req.TargetImage != "" && t.mode == protocol.ComposeModeLabels {
		if err := applyImageEdit(t.files, t.service, req.TargetImage, report); err != nil {
			return fail(fmt.Sprintf("Could not update the compose file's image tag: %v", err))
		}
	}

	env, cleanup, err := dockerConfigEnv(req.Auth)
	if err != nil {
		return fail(fmt.Sprintf("Could not prepare registry credentials: %v", err))
	}
	defer cleanup()
	run := func(args ...string) (bool, string) {
		return runStreaming(ctx, append(append(append([]string{}, bin...), t.flags...), args...), env, report, timeout)
	}

	report(fmt.Sprintf("Pulling latest image for service '%s'...", t.service))
	if ok, out := run("pull", t.service); !ok {
		// Pull doesn't touch the running container, so nothing to recover.
		return fail("compose pull failed:\n" + out)
	}

	// An in-place `up -d`: compose recreates the container it manages, so
	// the old one keeps running if this fails for a config reason. Only when
	// the name is taken by a container compose didn't create do we remove it
	// and retry.
	report(fmt.Sprintf("Recreating service '%s'...", t.service))
	ok, out := run("up", "-d", "--no-deps", t.service)
	if !ok && isNameConflict(out) {
		report("Container was created outside this compose project - replacing it...")
		if c, err := r.Engine.Container(ctx, req.Name); err == nil {
			_ = r.Engine.StopContainer(ctx, c.ID, docker.StopTimeout)
			_ = r.Engine.RemoveContainer(ctx, c.ID, false)
		}
		ok, out = run("up", "-d", "--no-deps", t.service)
	}
	if !ok {
		report("✗ compose up failed - attempting to restore the previous container...")
		if r.Engine.StartContainer(context.Background(), req.Name) == nil {
			report(fmt.Sprintf("Restored '%s' on its previous image.", req.Name))
			return fail("compose up failed; the previous container was restarted (still on the old image).\n" + out)
		}
		return fail("compose up failed and the service is DOWN - manual intervention needed.\n" + out)
	}
	report(fmt.Sprintf("✓ Service '%s' updated via compose.", t.service))

	if c, err := r.Engine.Container(ctx, req.Name); err == nil {
		short := strings.TrimPrefix(c.LocalDigest, "sha256:")
		if len(short) > 12 {
			short = short[:12]
		}
		line := "Now running: " + c.Image
		if short != "" {
			line += " @ " + short
		}
		report(line)
	}
	return protocol.ComposeUpdateResult{Success: true,
		Message: fmt.Sprintf("Updated via compose (%s): %s / %s", t.mode, t.label, t.service)}
}

func isNameConflict(out string) bool {
	low := strings.ToLower(out)
	return strings.Contains(low, "is already in use by container") ||
		(strings.Contains(low, "conflict") && strings.Contains(low, "container name")) ||
		strings.Contains(low, "already in use")
}

// applyImageEdit sets the service's image in whichever file defines it,
// keeping a .bak copy.
func applyImageEdit(files []string, service, image string, report func(string)) error {
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		out, changed := composeedit.SetServiceImage(string(data), service, image)
		if !changed {
			continue
		}
		st, _ := os.Stat(f)
		perm := os.FileMode(0o644)
		if st != nil {
			perm = st.Mode().Perm()
		}
		backup := f + ".bak"
		if err := os.WriteFile(backup, data, perm); err != nil {
			return err
		}
		if err := os.WriteFile(f, []byte(out), perm); err != nil {
			return err
		}
		report(fmt.Sprintf("Updated image for '%s' → %s in %s (backup: %s)", service, image, filepath.Base(f), filepath.Base(backup)))
		return nil
	}
	return nil
}

// runStreaming runs a command, forwarding each non-blank output line.
func runStreaming(ctx context.Context, cmd []string, env []string, report func(string), timeout time.Duration) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Env = env
	pr, pw := io.Pipe()
	c.Stdout, c.Stderr = pw, pw
	if err := c.Start(); err != nil {
		return false, err.Error()
	}
	var lines []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			lines = append(lines, line)
			if strings.TrimSpace(line) != "" {
				report(line)
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err := c.Wait()
	_ = pw.Close()
	<-done
	out := strings.TrimSpace(strings.Join(lines, "\n"))
	if ctx.Err() == context.DeadlineExceeded {
		msg := fmt.Sprintf("Command timed out after %ds.", int(timeout.Seconds()))
		return false, strings.TrimSpace(out + "\n" + msg)
	}
	if out == "" {
		out = "(no output)"
	}
	return err == nil, out
}

// dockerConfigEnv returns the environment for a docker/compose command that
// can pull with the given credentials: a temporary DOCKER_CONFIG with the
// user's config.json plus the credentials (which win over credential
// helpers for those hosts), and the user's cli-plugins linked in.
func dockerConfigEnv(auths []protocol.RegistryAuth) ([]string, func(), error) {
	env := os.Environ()
	if len(auths) == 0 {
		return env, func() {}, nil
	}
	srcDir := os.Getenv("DOCKER_CONFIG")
	if srcDir == "" {
		home, _ := os.UserHomeDir()
		srcDir = filepath.Join(home, ".docker")
	}
	base := map[string]any{}
	if data, err := os.ReadFile(filepath.Join(srcDir, "config.json")); err == nil {
		if json.Unmarshal(data, &base) != nil || base == nil {
			base = map[string]any{}
		}
	}
	authMap, _ := base["auths"].(map[string]any)
	if authMap == nil {
		authMap = map[string]any{}
	}
	helpers, _ := base["credHelpers"].(map[string]any)
	for _, a := range auths {
		key := a.Host
		if a.Host == "docker.io" {
			key = "https://index.docker.io/v1/"
		}
		authMap[key] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + a.Password))}
		delete(helpers, key)
		delete(helpers, a.Host)
		if a.Host == "docker.io" {
			delete(helpers, "index.docker.io")
		}
	}
	base["auths"] = authMap
	if len(helpers) > 0 {
		base["credHelpers"] = helpers
	} else {
		delete(base, "credHelpers")
	}
	delete(base, "credsStore") // a global store would be asked first and hide ours

	tmp, err := os.MkdirTemp("", "dockradar-docker-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	data, _ := json.Marshal(base)
	if err := os.WriteFile(filepath.Join(tmp, "config.json"), data, 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}
	if st, err := os.Stat(filepath.Join(srcDir, "cli-plugins")); err == nil && st.IsDir() {
		_ = os.Symlink(filepath.Join(srcDir, "cli-plugins"), filepath.Join(tmp, "cli-plugins"))
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "DOCKER_CONFIG=") {
			out = append(out, kv)
		}
	}
	return append(out, "DOCKER_CONFIG="+tmp), cleanup, nil
}
