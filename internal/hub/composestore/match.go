package composestore

import (
	"sort"

	"github.com/ankityadavpurson/dockradar/internal/hub/registry"
)

// ContainerRef is what matching needs to know about a container.
type ContainerRef struct {
	HostID     string
	Name       string
	Repository string // canonical image repository
	// From its Compose labels, when it has them.
	Project, Service, WorkingDir string
	LabelsReachable              bool // the agent can read its own compose file
	// ManagedFileID: its compose labels point at DockRadar's copy of this
	// stack (it was last created from it), not at a file of the user's.
	ManagedFileID string
}

// Compose sources.
const (
	ModeLabels = "labels" // the container's own compose file on its host
	ModeStored = "stored" // a stack uploaded to the hub

	ViaManual = "manual" // a manual link
	ViaAuto   = "auto"   // matched to a stack automatically
	ViaLabels = "labels" // its own compose labels

	StatusOK             = "ok"
	StatusNone           = "none"            // no compose file
	StatusServiceMissing = "service_missing" // linked service no longer in the file
	StatusConflict       = "conflict"        // several stacks match; pick one
	StatusExcluded       = "excluded"        // automatic matching turned off
)

// Candidate is one stack service a container could use.
type Candidate struct {
	FileID  string `json:"file_id"`
	Label   string `json:"label"`
	Service string `json:"service"`
}

// Source is how a compose update of a container runs, and why.
type Source struct {
	Mode     string `json:"mode"` // labels | stored | ""
	Via      string `json:"via"`  // manual | auto | labels | ""
	Status   string `json:"status"`
	FileID   string `json:"file_id,omitempty"`
	Filename string `json:"filename,omitempty"`
	Label    string `json:"label,omitempty"`
	Service  string `json:"service,omitempty"`
	// Labels mode: the project and its first config file.
	Project string `json:"project,omitempty"`
	// Other stacks that match but aren't used, or the choices of a conflict.
	Candidates []Candidate `json:"candidates,omitempty"`
}

// Usable reports whether a compose update can run from s.
func (s Source) Usable() bool { return s.Mode != "" && s.Status == StatusOK }

// onHost reports whether the stack can run on host.
func (f File) onHost(host string) bool { return f.HostID == "" || f.HostID == host }

// autoService is the service of f that container r matches automatically:
// same project and a service the file defines, or the service whose
// container_name is the container's name. Only stacks with a project match.
func (f File) autoService(r ContainerRef) (string, bool) {
	if f.Project == "" || !f.onHost(r.HostID) {
		return "", false
	}
	if r.Project == f.Project && r.Service != "" && f.HasService(r.Service) {
		return r.Service, true
	}
	for _, svc := range f.Services {
		if cn := f.containerNames[svc]; cn != "" && cn == r.Name {
			return svc, true
		}
	}
	return "", false
}

func candidate(f File, svc string) Candidate {
	return Candidate{FileID: f.FileID, Label: f.DisplayName(), Service: svc}
}

func stored(f File, svc, via string) Source {
	return Source{Mode: ModeStored, Via: via, Status: StatusOK, FileID: f.FileID, Filename: f.Filename,
		Label: f.DisplayName(), Service: svc, Project: f.Project}
}

// resolve picks a container's compose source. First match wins:
//  1. a manual link;
//  2. its own compose file, when the agent can read it;
//  3. exactly one automatic stack match (several are a conflict),
//     unless the container is excluded.
func resolve(r ContainerRef, files []File, ov *Association) Source {
	if ov != nil && ov.Kind == KindLink {
		for _, f := range files {
			if f.FileID != ov.FileID {
				continue
			}
			if !f.HasService(ov.ServiceName) {
				return Source{Via: ViaManual, Status: StatusServiceMissing, FileID: f.FileID, Filename: f.Filename,
					Label: f.DisplayName(), Service: ov.ServiceName}
			}
			return stored(f, ov.ServiceName, ViaManual)
		}
	}
	var matches []Candidate
	var first File
	for _, f := range files {
		if ov != nil && ov.Kind == KindExclude && ov.FileID == f.FileID {
			continue
		}
		if r.ManagedFileID == f.FileID && f.HasService(r.Service) {
			// Created from this stack: it belongs to it whatever its settings.
			if len(matches) == 0 {
				first = f
			}
			matches = append(matches, candidate(f, r.Service))
			continue
		}
		if svc, ok := f.autoService(r); ok {
			if len(matches) == 0 {
				first = f
			}
			matches = append(matches, candidate(f, svc))
		}
	}
	if r.LabelsReachable {
		return Source{Mode: ModeLabels, Via: ViaLabels, Status: StatusOK, Service: r.Service,
			Project: r.Project, Candidates: matches}
	}
	switch {
	case len(matches) == 1:
		return stored(first, matches[0].Service, ViaAuto)
	case len(matches) > 1:
		return Source{Status: StatusConflict, Candidates: matches}
	case ov != nil && ov.Kind == KindExclude:
		return Source{Status: StatusExcluded, FileID: ov.FileID}
	}
	return Source{Status: StatusNone}
}

// Resolve gives every container its compose source.
func (s *Store) Resolve(refs []ContainerRef) map[Key]Source {
	files := s.Files()
	out := make(map[Key]Source, len(refs))
	for _, r := range refs {
		out[Key{r.HostID, r.Name}] = s.resolveWith(r, files)
	}
	return out
}

// ResolveOne gives one container its compose source. ref may have only a
// host and name (a container that no longer exists): manual links still apply.
func (s *Store) ResolveOne(r ContainerRef) Source { return s.resolveWith(r, s.Files()) }

func (s *Store) resolveWith(r ContainerRef, files []File) Source {
	var ov *Association
	if a, ok := s.Override(r.HostID, r.Name); ok {
		ov = &a
	}
	return resolve(r, files, ov)
}

// Suggestion is a container whose image matches one service of a stack but
// that isn't matched to it otherwise. It's offered, never applied by itself.
type Suggestion struct {
	HostID        string `json:"host_id"`
	ContainerName string `json:"container_name"`
	Service       string `json:"service"`
}

// Suggestions lists containers without a compose source whose image is the
// image of exactly one service of the file.
func (s *Store) Suggestions(fileID string, refs []ContainerRef, sources map[Key]Source) []Suggestion {
	f, ok := s.Get(fileID)
	if !ok {
		return nil
	}
	byRepo := map[string][]string{}
	for _, svc := range f.Services {
		if img := f.images[svc]; img != "" {
			repo := registry.CanonicalRepo(img)
			byRepo[repo] = append(byRepo[repo], svc)
		}
	}
	var out []Suggestion
	for _, r := range refs {
		src := sources[Key{r.HostID, r.Name}]
		if src.Status != StatusNone || !f.onHost(r.HostID) || r.Repository == "" {
			continue
		}
		if svcs := byRepo[registry.CanonicalRepo(r.Repository)]; len(svcs) == 1 {
			out = append(out, Suggestion{HostID: r.HostID, ContainerName: r.Name, Service: svcs[0]})
		}
	}
	return out
}

// Inferred is the project a stack most likely runs as.
type Inferred struct {
	Project    string `json:"project"`
	HostID     string `json:"host_id"`
	ProjectDir string `json:"project_dir"`
	Matches    int    `json:"matches"` // services of the file running in that project
}

// InferProject finds the compose project (and host) running the most of the
// file's services. It fails on a tie or when no labelled container matches.
func InferProject(f File, refs []ContainerRef) (Inferred, bool) {
	type key struct{ host, project string }
	services := map[key]map[string]bool{}
	dirs := map[key]string{}
	for _, r := range refs {
		if r.Project == "" || !f.HasService(r.Service) {
			continue
		}
		k := key{r.HostID, r.Project}
		if services[k] == nil {
			services[k] = map[string]bool{}
		}
		services[k][r.Service] = true
		if dirs[k] == "" {
			dirs[k] = r.WorkingDir
		}
	}
	var best []Inferred
	for k, svcs := range services {
		best = append(best, Inferred{Project: k.project, HostID: k.host, ProjectDir: dirs[k], Matches: len(svcs)})
	}
	if len(best) == 0 {
		return Inferred{}, false
	}
	sort.Slice(best, func(i, j int) bool { return best[i].Matches > best[j].Matches })
	if len(best) > 1 && best[1].Matches == best[0].Matches {
		return Inferred{}, false
	}
	return best[0], true
}
