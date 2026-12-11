package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ankityadavpurson/dockradar/internal/composeedit"
	"github.com/ankityadavpurson/dockradar/internal/hub/agents"
	"github.com/ankityadavpurson/dockradar/internal/hub/composestore"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// managedFileID is the stack a container was created from, when its compose
// labels point at DockRadar's own copy of a stored file on the agent:
// <data>/compose_files/<id>/.dockradar-compose.yml, or the older
// <data>/compose_files/<id>.yml.
func (c *Core) managedFileID(cl *protocol.ComposeLabels) string {
	if cl == nil || len(cl.ConfigFiles) == 0 {
		return ""
	}
	p := filepath.ToSlash(cl.ConfigFiles[0])
	dir, base := pathDir(p), pathBase(p)
	var id string
	switch {
	case base == composeedit.StoredFileName && pathBase(pathDir(dir)) == "compose_files":
		id = pathBase(dir)
	case pathBase(dir) == "compose_files" && strings.HasSuffix(base, ".yml"):
		id = strings.TrimSuffix(base, ".yml")
	default:
		return ""
	}
	if _, ok := c.Compose.Get(id); ok {
		return id
	}
	return ""
}

func pathDir(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func pathBase(p string) string { return p[strings.LastIndex(p, "/")+1:] }

// ref is what compose matching needs to know about a container.
func (c *Core) ref(ct Container) composestore.ContainerRef {
	r := composestore.ContainerRef{HostID: ct.HostID, Name: ct.Name, Repository: ct.Repository}
	if cl := ct.Compose; cl != nil {
		r.Project, r.Service, r.WorkingDir = cl.Project, cl.Service, cl.WorkingDir
		r.LabelsReachable = cl.Reachable && len(cl.ConfigFiles) > 0
		if id := c.managedFileID(cl); id != "" {
			// DockRadar's copy, not the user's file: the stack is the source.
			r.ManagedFileID, r.LabelsReachable, r.WorkingDir = id, false, ""
		}
	}
	return r
}

func (c *Core) refs() []composestore.ContainerRef {
	all := c.all()
	out := make([]composestore.ContainerRef, len(all))
	for i, ct := range all {
		out[i] = c.ref(ct)
	}
	return out
}

// composeSource is how a compose update of a container would run. ct is nil
// for a container that no longer exists (only manual links apply then).
func (c *Core) composeSource(hostID, name string, ct *Container) composestore.Source {
	r := composestore.ContainerRef{HostID: hostID, Name: name}
	if ct != nil {
		r = c.ref(*ct)
	}
	return c.Compose.ResolveOne(r)
}

// noComposeMsg explains why a container has no usable compose source.
func noComposeMsg(name string, src composestore.Source) string {
	switch src.Status {
	case composestore.StatusServiceMissing:
		return fmt.Sprintf("'%s' is linked to service '%s' of %s, which no longer defines it. Link it to another service "+
			"or remove the link.", name, src.Service, src.Label)
	case composestore.StatusConflict:
		labels := make([]string, len(src.Candidates))
		for i, cd := range src.Candidates {
			labels[i] = cd.Label + "/" + cd.Service
		}
		return fmt.Sprintf("'%s' matches several compose stacks (%s) - link it to one of them.", name, strings.Join(labels, ", "))
	}
	return fmt.Sprintf("No compose project found for '%s'. Upload its compose file (Compose files), or ensure its "+
		"compose file is readable by DockRadar.", name)
}

// ── stacks ──────────────────────────────────────────────────────────────────

// StackOut is a stored compose file as GET /api/compose lists it.
type StackOut struct {
	composestore.Info
	Matched   int                    `json:"matched"`   // containers using it
	Suggested *composestore.Inferred `json:"suggested"` // inferred project, when not set
}

// Stacks lists the stored compose files with how many containers use each.
func (c *Core) Stacks() []StackOut {
	refs := c.refs()
	sources := c.Compose.Resolve(refs)
	used := map[string]int{}
	for _, s := range sources {
		if s.Usable() && s.Mode == composestore.ModeStored {
			used[s.FileID]++
		}
	}
	out := []StackOut{}
	for _, f := range c.Compose.Files() {
		so := StackOut{Info: f.Info(), Matched: used[f.FileID]}
		if f.Project == "" {
			if inf, ok := composestore.InferProject(f, refs); ok {
				so.Suggested = &inf
			}
		}
		out = append(out, so)
	}
	return out
}

// InferStack sets a freshly uploaded stack's project, host and project
// folder from the running containers, when one project clearly matches.
func (c *Core) InferStack(ctx context.Context, fileID string) (composestore.File, error) {
	f, ok := c.Compose.Get(fileID)
	if !ok {
		return f, composestore.ErrNotFound
	}
	inf, ok := composestore.InferProject(f, c.refs())
	if !ok {
		return f, nil
	}
	c.Log.Info("inferred compose stack project", "file_id", fileID, "project", inf.Project, "host", inf.HostID)
	return c.Compose.SetMeta(ctx, fileID, composestore.Meta{Project: &inf.Project, HostID: &inf.HostID, ProjectDir: &inf.ProjectDir})
}

// LinkOut is a container using a stored compose file.
type LinkOut struct {
	HostID        string `json:"host_id"`
	HostName      string `json:"host_name"`
	ContainerName string `json:"container_name"`
	FileID        string `json:"file_id"`
	Filename      string `json:"filename"`
	Label         string `json:"label"`
	ServiceName   string `json:"service_name"`
	Via           string `json:"via"`    // manual | auto
	Status        string `json:"status"` // ok | service_missing | container_missing
}

// Links lists the containers using a stored compose file (manual and
// automatic), plus manual links whose container is gone.
func (c *Core) Links() []LinkOut {
	all := c.all()
	out := []LinkOut{}
	seen := map[composestore.Key]bool{}
	for _, ct := range all {
		seen[composestore.Key{Host: ct.HostID, Name: ct.Name}] = true
		s := c.composeSource(ct.HostID, ct.Name, &ct)
		if s.FileID == "" || (s.Mode != composestore.ModeStored && s.Status != composestore.StatusServiceMissing) {
			continue
		}
		out = append(out, LinkOut{HostID: ct.HostID, HostName: ct.HostName, ContainerName: ct.Name, FileID: s.FileID,
			Filename: s.Filename, Label: s.Label, ServiceName: s.Service, Via: s.Via, Status: s.Status})
	}
	for _, a := range c.Compose.Associations() {
		if seen[composestore.Key{Host: a.HostID, Name: a.ContainerName}] {
			continue
		}
		f, _ := c.Compose.Get(a.FileID)
		h, _, _ := c.Hosts.Get(a.HostID)
		out = append(out, LinkOut{HostID: a.HostID, HostName: h.Name, ContainerName: a.ContainerName, FileID: a.FileID,
			Filename: f.Filename, Label: f.DisplayName(), ServiceName: a.ServiceName, Via: composestore.ViaManual,
			Status: "container_missing"})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HostID != out[j].HostID {
			return out[i].HostID < out[j].HostID
		}
		return out[i].ContainerName < out[j].ContainerName
	})
	return out
}

// StackContainer is a container on a stack service.
type StackContainer struct {
	HostID        string `json:"host_id"`
	HostName      string `json:"host_name"`
	ContainerName string `json:"container_name"`
	State         string `json:"state"`
	Via           string `json:"via"`    // manual | auto | labels (matches but runs from its own file)
	Status        string `json:"status"` // ok | conflict | container_missing
}

// StackService is a service of a stack and its containers.
type StackService struct {
	Service    string           `json:"service"`
	Image      string           `json:"image"`
	Containers []StackContainer `json:"containers"`
}

// StackDetail is GET /api/compose/{file_id}/links.
type StackDetail struct {
	FileID      string                    `json:"file_id"`
	Services    []StackService            `json:"services"`
	Broken      []LinkOut                 `json:"broken"`   // manual links to services no longer in the file
	Excluded    []StackContainer          `json:"excluded"` // automatic matching turned off
	Suggestions []composestore.Suggestion `json:"suggestions"`
	Suggested   *composestore.Inferred    `json:"suggested"`
}

// StackLinks shows which containers use each service of a stack.
func (c *Core) StackLinks(fileID string) (StackDetail, error) {
	f, ok := c.Compose.Get(fileID)
	if !ok {
		return StackDetail{}, errf(http.StatusNotFound, "Compose file '%s' not found.", fileID)
	}
	all := c.all()
	refs := make([]composestore.ContainerRef, len(all))
	for i, ct := range all {
		refs[i] = c.ref(ct)
	}
	sources := c.Compose.Resolve(refs)
	d := StackDetail{FileID: fileID, Broken: []LinkOut{}, Excluded: []StackContainer{}}
	bySvc := map[string][]StackContainer{}
	present := map[composestore.Key]bool{}
	for _, ct := range all {
		k := composestore.Key{Host: ct.HostID, Name: ct.Name}
		present[k] = true
		s := sources[k]
		sc := StackContainer{HostID: ct.HostID, HostName: ct.HostName, ContainerName: ct.Name, State: ct.State,
			Via: s.Via, Status: s.Status}
		switch {
		case s.FileID == fileID && s.Status == composestore.StatusServiceMissing:
			d.Broken = append(d.Broken, LinkOut{HostID: ct.HostID, HostName: ct.HostName, ContainerName: ct.Name,
				FileID: fileID, Filename: f.Filename, Label: f.DisplayName(), ServiceName: s.Service, Via: s.Via, Status: s.Status})
		case s.FileID == fileID && s.Status == composestore.StatusExcluded:
			d.Excluded = append(d.Excluded, sc)
		case s.FileID == fileID && s.Mode == composestore.ModeStored:
			bySvc[s.Service] = append(bySvc[s.Service], sc)
		default:
			// It matches this stack but runs from elsewhere (its own file) or
			// is torn between stacks: show it, marked.
			for _, cd := range s.Candidates {
				if cd.FileID == fileID {
					bySvc[cd.Service] = append(bySvc[cd.Service], sc)
				}
			}
		}
	}
	for _, a := range c.Compose.Associations() {
		if a.FileID != fileID || present[composestore.Key{Host: a.HostID, Name: a.ContainerName}] {
			continue
		}
		h, _, _ := c.Hosts.Get(a.HostID)
		sc := StackContainer{HostID: a.HostID, HostName: h.Name, ContainerName: a.ContainerName,
			Via: composestore.ViaManual, Status: "container_missing"}
		if f.HasService(a.ServiceName) {
			bySvc[a.ServiceName] = append(bySvc[a.ServiceName], sc)
		}
	}
	for _, svc := range f.Services {
		cs := bySvc[svc]
		if cs == nil {
			cs = []StackContainer{}
		}
		d.Services = append(d.Services, StackService{Service: svc, Image: f.ServiceImage(svc), Containers: cs})
	}
	if d.Services == nil {
		d.Services = []StackService{}
	}
	d.Suggestions = c.Compose.Suggestions(fileID, refs, sources)
	if d.Suggestions == nil {
		d.Suggestions = []composestore.Suggestion{}
	}
	if f.Project == "" {
		if inf, ok := composestore.InferProject(f, refs); ok {
			d.Suggested = &inf
		}
	}
	return d, nil
}

// Unlink stops a container using a stored compose file: its manual link is
// removed and, if it would still be matched automatically, it is excluded
// from that stack so the unlink sticks.
func (c *Core) Unlink(ctx context.Context, name, hostID string) error {
	var ctp *Container
	if ct, err := c.find(name, hostID); err == nil {
		ctp, hostID = &ct, ct.HostID
	}
	if hostID == "" {
		return nil
	}
	if err := c.Compose.Disassociate(ctx, hostID, name); err != nil {
		return err
	}
	if s := c.composeSource(hostID, name, ctp); s.Mode == composestore.ModeStored && s.Via == composestore.ViaAuto {
		return c.Compose.Exclude(ctx, hostID, name, s.FileID)
	}
	return nil
}

// ── preflight ───────────────────────────────────────────────────────────────

// storedRequest is the stored-mode part of a compose request for a stack:
// the file, its project, project folder and companion files.
func (c *Core) storedRequest(ctx context.Context, req *protocol.ComposeUpdateRequest, f composestore.File) error {
	req.FileID, req.Filename, req.Content = f.FileID, f.Filename, f.Content
	req.Project, req.ProjectDir = f.Project, f.ProjectDir
	if f.ProjectDir == "" && len(f.Companions) > 0 {
		comps, err := c.Compose.Companions(ctx, f.FileID)
		if err != nil {
			return err
		}
		for _, cp := range comps {
			req.Files = append(req.Files, protocol.CompanionFile{Path: cp.Path, Content: cp.Content})
		}
	}
	return nil
}

// ComposeCheck runs the preflight of a stack on a host: whether the files it
// refers to exist and docker compose accepts it. hostID defaults to the
// stack's host, then the host of a container using it, then the default host.
func (c *Core) ComposeCheck(ctx context.Context, fileID, hostID string) (protocol.ComposeCheckResult, error) {
	f, ok := c.Compose.Get(fileID)
	if !ok {
		return protocol.ComposeCheckResult{}, errf(http.StatusNotFound, "Compose file '%s' not found.", fileID)
	}
	var name, service string
	for _, l := range c.Links() {
		if l.FileID == fileID && l.Status == composestore.StatusOK && (hostID == "" || l.HostID == hostID) {
			if hostID == "" && f.HostID != "" && l.HostID != f.HostID {
				continue
			}
			name, service = l.ContainerName, l.ServiceName
			if hostID == "" {
				hostID = l.HostID
			}
			break
		}
	}
	if hostID == "" {
		hostID = f.HostID
	}
	if hostID == "" {
		hostID = c.Hosts.DefaultID()
	}
	if service == "" && len(f.Services) > 0 {
		service = f.Services[0]
	}
	a, err := c.Hosts.Agent(hostID)
	if err != nil {
		return protocol.ComposeCheckResult{}, agentErr(err)
	}
	req := protocol.ComposeCheckRequest{Name: name, Mode: protocol.ComposeModeStored, Service: service}
	if err := c.storedRequest(ctx, &req, f); err != nil {
		return protocol.ComposeCheckResult{}, errf(http.StatusInternalServerError, "%v", err)
	}
	res, err := a.ComposeCheck(ctx, req)
	if errors.Is(err, agents.ErrUnsupported) {
		return protocol.ComposeCheckResult{}, errf(http.StatusNotImplemented,
			"This host's agent is too old to check compose files - update the agent.")
	}
	if err != nil {
		return protocol.ComposeCheckResult{}, agentErr(err)
	}
	return res, nil
}
