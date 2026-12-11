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
	projectDir           string // stored mode: where relative paths resolve
}

const noCLI = "Neither 'docker compose' (plugin) nor 'docker-compose' (standalone) was found. " +
	"If the DockRadar agent runs in a container, the image must include the Docker CLI + " +
	"compose plugin; on a native install, install Docker Compose on the host."

// manifestName lists the companion files last written to a stack folder,
// so ones removed on the hub are removed here too.
const manifestName = ".dockradar-files"

// storedTarget writes a stored file (and its companion files) into the
// stack's own folder, DataDir/compose_files/<file_id>/, and builds the
// compose command for it. With a project folder, relative paths (.env,
// env_file, ./mounts) resolve against that folder instead, and companion
// files aren't written.
func (r *Runner) storedTarget(req protocol.ComposeUpdateRequest, labels *protocol.ComposeLabels) (*target, error) {
	if !safeFileID.MatchString(req.FileID) || req.Service == "" {
		return nil, errors.New("invalid stored compose file or service")
	}
	dir, err := filepath.Abs(filepath.Join(r.DataDir, "compose_files", req.FileID))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("could not create the stack folder: %w", err)
	}
	path := filepath.Join(dir, composeedit.StoredFileName)
	// Kept on disk (not a temp file) so the containers' compose labels point
	// at a file that exists.
	if err := fsutil.WriteFileAtomic(path, []byte(req.Content), 0o600); err != nil {
		return nil, fmt.Errorf("could not write the compose file: %w", err)
	}
	projectDir := dir
	if req.ProjectDir != "" {
		projectDir = filepath.Clean(req.ProjectDir)
	} else if err := writeCompanions(dir, req.Files); err != nil {
		return nil, err
	}
	label := req.Filename
	if label == "" {
		label = req.FileID
	}
	t := &target{mode: req.Mode, service: req.Service, files: []string{path}, label: label, projectDir: projectDir}
	// Same project as the running container, so compose recreates it in
	// place instead of clashing on the container name.
	switch {
	case labels != nil:
		t.flags = append(t.flags, "-p", labels.Project)
	case req.Project != "":
		t.flags = append(t.flags, "-p", req.Project)
	}
	t.flags = append(t.flags, "--project-directory", projectDir, "-f", path)
	return t, nil
}

// writeCompanions writes the companion files into dir and removes the ones
// written before that are gone now.
func writeCompanions(dir string, files []protocol.CompanionFile) error {
	keep := map[string]bool{}
	var names []string
	for _, f := range files {
		rel, err := composeedit.CleanRelPath(f.Path)
		if err != nil {
			return fmt.Errorf("companion file %q: %v", f.Path, err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if !inside(dir, dst) {
			return fmt.Errorf("companion file %q is outside the stack folder", f.Path)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := fsutil.WriteFileAtomic(dst, []byte(f.Content), 0o600); err != nil {
			return fmt.Errorf("could not write %s: %w", rel, err)
		}
		keep[rel] = true
		names = append(names, rel)
	}
	var old []string
	if data, err := os.ReadFile(filepath.Join(dir, manifestName)); err == nil {
		_ = json.Unmarshal(data, &old)
	}
	for _, rel := range old {
		if clean, err := composeedit.CleanRelPath(rel); err == nil && !keep[clean] {
			if dst := filepath.Join(dir, filepath.FromSlash(clean)); inside(dir, dst) {
				_ = os.Remove(dst)
			}
		}
	}
	data, _ := json.Marshal(names)
	return fsutil.WriteFileAtomic(filepath.Join(dir, manifestName), data, 0o600)
}

// inside reports whether p is within dir.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Check is the preflight of a stored compose file: the files it refers to
// exist where compose will look for them, and `docker compose config`
// accepts it. It writes the file into its stack folder, as an update would.
func (r *Runner) Check(ctx context.Context, req protocol.ComposeCheckRequest) protocol.ComposeCheckResult {
	var labels *protocol.ComposeLabels
	if req.Name != "" {
		if c, err := r.Engine.Container(ctx, req.Name); err == nil {
			labels = c.Compose
		}
	}
	req.Mode = protocol.ComposeModeStored
	if req.Service == "" {
		req.Service = "-" // only checked for being set
	}
	t, err := r.storedTarget(req, labels)
	if err != nil {
		return protocol.ComposeCheckResult{Items: []protocol.ComposeCheckItem{}, Errors: []string{err.Error()}, Warnings: []string{}}
	}
	return r.check(ctx, t, req.Content, req.ProjectDir != "")
}

func (r *Runner) check(ctx context.Context, t *target, content string, hasProjectDir bool) protocol.ComposeCheckResult {
	res := protocol.ComposeCheckResult{ProjectDir: t.projectDir, Items: []protocol.ComposeCheckItem{},
		Errors: []string{}, Warnings: []string{}}
	if hasProjectDir {
		if st, err := os.Stat(t.projectDir); err != nil || !st.IsDir() {
			res.Errors = append(res.Errors, fmt.Sprintf("The project folder %s doesn't exist on this host, or the "+
				"DockRadar agent can't see it (if the agent runs in a container, mount the folder at the same path).", t.projectDir))
			return res
		}
	}
	for _, ref := range composeedit.References(content) {
		it := protocol.ComposeCheckItem{Kind: ref.Kind, Path: ref.Path, Service: ref.Service, Optional: ref.Optional}
		p := ref.Path
		if ref.IsRelative() {
			p = filepath.Join(t.projectDir, filepath.FromSlash(p))
		} else if strings.HasPrefix(p, "~") {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
		_, statErr := os.Stat(p)
		switch {
		case strings.HasPrefix(ref.Path, "$"):
			it.State, it.Message = protocol.CheckFound, "path set by a variable; not checked"
		case ref.Kind == composeedit.RefBindMount && ref.IsRelative() && !hasProjectDir:
			it.State = protocol.CheckBlocked
			it.Message = "relative to the project folder, which isn't set"
			res.Errors = append(res.Errors, fmt.Sprintf("Service '%s' mounts %s: without the stack's project folder it would "+
				"point at an empty folder inside DockRadar's data. Set the project folder (where the compose file "+
				"normally lives) so the mount uses your real data.", ref.Service, ref.Path))
		case statErr == nil:
			it.State = protocol.CheckFound
		case ref.Kind == composeedit.RefBindMount:
			it.State, it.Message = protocol.CheckMissing, "Docker will create it as an empty folder"
			res.Warnings = append(res.Warnings, fmt.Sprintf("Service '%s' mounts %s, which doesn't exist on this host; "+
				"Docker will create an empty folder.", ref.Service, ref.Path))
		case ref.Optional:
			it.State = protocol.CheckMissing
			if ref.Kind == composeedit.RefDotEnv {
				res.Warnings = append(res.Warnings, fmt.Sprintf("No .env in %s: variables (%s) are blank unless "+
					"the file sets defaults. Upload a .env to the stack, or set the project folder.",
					t.projectDir, strings.Join(composeedit.Variables(content), ", ")))
			}
		default:
			it.State = protocol.CheckMissing
			where := "in the project folder"
			if !ref.IsRelative() {
				where = "on this host"
			}
			res.Errors = append(res.Errors, fmt.Sprintf("%s %s is missing %s (%s). Upload it to the stack, or set the project folder.",
				refNoun(ref.Kind), ref.Path, where, t.projectDir))
		}
		res.Items = append(res.Items, it)
	}
	if len(res.Errors) == 0 {
		if bin := r.Bin(); bin != nil {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			args := append(append(append([]string{}, bin[1:]...), t.flags...), "config", "--quiet")
			out, err := exec.CommandContext(cctx, bin[0], args...).CombinedOutput()
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				if err != nil {
					res.Errors = append(res.Errors, "docker compose config: "+line)
				} else {
					res.Warnings = append(res.Warnings, line)
				}
			}
			if err != nil && len(res.Errors) == 0 {
				res.Errors = append(res.Errors, "docker compose config failed: "+err.Error())
			}
		} else {
			res.Warnings = append(res.Warnings, "Docker Compose isn't installed on this host, so the file couldn't be validated.")
		}
	}
	res.OK = len(res.Errors) == 0
	return res
}

func refNoun(kind string) string {
	switch kind {
	case composeedit.RefEnvFile:
		return "env_file"
	case composeedit.RefConfig:
		return "Config file"
	case composeedit.RefSecret:
		return "Secret file"
	case composeedit.RefExtends:
		return "Extended file"
	case composeedit.RefInclude:
		return "Included file"
	}
	return "File"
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
		return r.storedTarget(req, labels)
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
		return fail(noCLI)
	}
	timeout := time.Duration(req.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}

	report(fmt.Sprintf("Update mode: %s - %s", t.mode, t.label))
	report("Service: " + t.service)
	if t.mode == protocol.ComposeModeStored {
		report("Project folder: " + t.projectDir)
		chk := r.check(ctx, t, req.Content, req.ProjectDir != "")
		for _, w := range chk.Warnings {
			report("⚠ " + w)
		}
		if !chk.OK {
			return fail("The compose file can't run on this host yet:\n- " + strings.Join(chk.Errors, "\n- "))
		}
	}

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
