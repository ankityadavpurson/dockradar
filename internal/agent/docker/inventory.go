package docker

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// Labels Docker Compose stamps on every container it creates.
const (
	labelProject     = "com.docker.compose.project"
	labelService     = "com.docker.compose.service"
	labelConfigFiles = "com.docker.compose.project.config_files"
	labelWorkingDir  = "com.docker.compose.project.working_dir"
)

// containerJSON is the part of GET /containers/{id}/json we read.
type containerJSON struct {
	ID    string `json:"Id"`
	Name  string
	Image string // image ID
	State struct {
		Status     string
		Running    bool
		Restarting bool
		StartedAt  string
	}
	Config struct {
		Image      string
		Env        []string
		Labels     map[string]string
		Cmd        any
		Entrypoint any
		Hostname   string
		User       string
		WorkingDir string
	}
	HostConfig struct {
		PortBindings  any
		Binds         []string
		RestartPolicy any
		NetworkMode   string
	}
	NetworkSettings struct {
		Networks map[string]json.RawMessage
	}
}

type imageJSON struct {
	ID          string `json:"Id"`
	RepoTags    []string
	RepoDigests []string
}

var imageIDRE = regexp.MustCompile(`^(sha256:.+|[0-9a-f]{12,64})$`)

// SplitImage splits an image reference into repository and tag. It handles
// "repo:tag", "repo@sha256:...", "repo:tag@sha256:..." and registry hosts
// with ports. With only a digest, the digest is the tag, so digest-pinned
// containers can be recognised (and skipped by scans).
func SplitImage(ref string) (repo, tag string) {
	defaultTag := "latest"
	if i := strings.IndexByte(ref, '@'); i >= 0 {
		ref, defaultTag = ref[:i], ref[i+1:]
	}
	last := ref[strings.LastIndexByte(ref, '/')+1:]
	if strings.Contains(last, ":") {
		i := strings.LastIndexByte(ref, ':')
		return ref[:i], ref[i+1:]
	}
	return ref, defaultTag
}

// familiar shortens a repository the way Docker prints it:
// docker.io/library/nginx → nginx.
func familiar(repo string) string {
	for _, p := range []string{"docker.io/", "index.docker.io/", "registry-1.docker.io/"} {
		repo = strings.TrimPrefix(repo, p)
	}
	return strings.TrimPrefix(repo, "library/")
}

// localDigest picks the image's registry digest for repo (images pulled from
// several repositories have one digest each).
func localDigest(repoDigests []string, repo string) string {
	want := familiar(repo)
	first := ""
	for _, rd := range repoDigests {
		name, digest, ok := strings.Cut(rd, "@")
		if !ok {
			continue
		}
		if first == "" {
			first = digest
		}
		if familiar(name) == want {
			return digest
		}
	}
	return first
}

// imageRef is the reference a container runs, as shown in the UI.
func imageRef(cfgImage string, img imageJSON) string {
	ref := cfgImage
	if ref == "" || imageIDRE.MatchString(ref) {
		// Created from an image ID (or the tag moved on): use the image's tag.
		if len(img.RepoTags) > 0 && img.RepoTags[0] != "<none>:<none>" {
			ref = img.RepoTags[0]
		}
	}
	if !strings.Contains(ref, "@") {
		if repo, tag := SplitImage(ref); tag == "latest" && !strings.HasSuffix(ref, ":latest") {
			ref = repo + ":latest"
		}
	}
	return ref
}

func composeLabels(labels map[string]string) *protocol.ComposeLabels {
	project, service, files := labels[labelProject], labels[labelService], labels[labelConfigFiles]
	if project == "" || service == "" || files == "" {
		return nil
	}
	cl := &protocol.ComposeLabels{Project: project, Service: service, WorkingDir: labels[labelWorkingDir]}
	for _, f := range strings.Split(files, ",") {
		if f = strings.TrimSpace(f); f != "" {
			cl.ConfigFiles = append(cl.ConfigFiles, f)
		}
	}
	if len(cl.ConfigFiles) == 0 {
		return nil
	}
	cl.Reachable, cl.Writable = true, true
	for _, f := range cl.ConfigFiles {
		if st, err := os.Stat(f); err != nil || !st.Mode().IsRegular() {
			cl.Reachable = false
		}
		// The folder must be writable too: a .bak copy is made there.
		if !writable(f) || !writable(filepath.Dir(f)) {
			cl.Writable = false
		}
	}
	cl.Writable = cl.Writable && cl.Reachable
	return cl
}

func details(c *containerJSON) protocol.Details {
	keys := make([]string, 0, len(c.Config.Env))
	for _, e := range c.Config.Env {
		k, _, _ := strings.Cut(e, "=")
		keys = append(keys, k)
	}
	sort.Strings(keys)
	nets := make([]string, 0, len(c.NetworkSettings.Networks))
	for n := range c.NetworkSettings.Networks {
		nets = append(nets, n)
	}
	sort.Strings(nets)
	d := protocol.Details{
		Ports: c.HostConfig.PortBindings, Volumes: c.HostConfig.Binds, EnvironmentKeys: keys,
		RestartPolicy: c.HostConfig.RestartPolicy, NetworkMode: c.HostConfig.NetworkMode,
		Networks: nets, Labels: c.Config.Labels, Command: c.Config.Cmd, Entrypoint: c.Config.Entrypoint,
		Hostname: c.Config.Hostname, User: c.Config.User, WorkingDir: c.Config.WorkingDir,
	}
	if d.Ports == nil {
		d.Ports = map[string]any{}
	}
	if d.Volumes == nil {
		d.Volumes = []string{}
	}
	if d.RestartPolicy == nil {
		d.RestartPolicy = map[string]any{}
	}
	if d.Labels == nil {
		d.Labels = map[string]string{}
	}
	return d
}

// describe turns inspect output into an inventory entry.
func describe(c *containerJSON, img imageJSON) protocol.Container {
	ref := imageRef(c.Config.Image, img)
	repo, tag := SplitImage(ref)
	return protocol.Container{
		ID:          c.ID,
		Name:        strings.TrimPrefix(c.Name, "/"),
		Image:       ref,
		Repository:  repo,
		Tag:         tag,
		State:       c.State.Status,
		LocalDigest: localDigest(img.RepoDigests, repo),
		Compose:     composeLabels(c.Config.Labels),
		Details:     details(c),
	}
}

// Inventory lists every container on the daemon.
func (e *Engine) Inventory(ctx context.Context, log *slog.Logger) ([]protocol.Container, error) {
	list, err := e.ListContainers(ctx)
	if err != nil {
		return nil, err
	}
	images := map[string]imageJSON{}
	out := make([]protocol.Container, 0, len(list))
	for _, s := range list {
		c, err := e.inspect(ctx, s.ID)
		if err != nil {
			log.Warn("skipping container", "id", s.ID, "error", err) // removed meanwhile, usually
			continue
		}
		img, ok := images[c.Image]
		if !ok {
			if raw, err := e.InspectImage(ctx, c.Image); err == nil {
				_ = json.Unmarshal(raw, &img)
			}
			images[c.Image] = img
		}
		out = append(out, describe(c, img))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (e *Engine) inspect(ctx context.Context, id string) (*containerJSON, error) {
	raw, err := e.InspectContainer(ctx, id)
	if err != nil {
		return nil, err
	}
	var c containerJSON
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Container returns one container's inventory entry by name or ID.
func (e *Engine) Container(ctx context.Context, nameOrID string) (protocol.Container, error) {
	c, err := e.inspect(ctx, nameOrID)
	if err != nil {
		return protocol.Container{}, err
	}
	var img imageJSON
	if raw, err := e.InspectImage(ctx, c.Image); err == nil {
		_ = json.Unmarshal(raw, &img)
	}
	return describe(c, img), nil
}
