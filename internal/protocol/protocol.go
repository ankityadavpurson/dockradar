// Package protocol defines what the hub and agents exchange: container
// inventory, commands and their results. The same types are used by the
// in-process local agent and (over WebSocket) by remote agents.
package protocol

import "time"

// Version is bumped when messages change incompatibly. The hub accepts
// agents speaking Version and Version-1.
const Version = 1

// AgentInfo describes an agent and the Docker daemon it manages.
type AgentInfo struct {
	AgentVersion    string `json:"agent_version"`
	ProtocolVersion int    `json:"protocol_version"`
	Hostname        string `json:"hostname"`
	OSArch          string `json:"os_arch"`
	DockerConnected bool   `json:"docker_connected"`
	DockerVersion   string `json:"docker_version"`
	DockerHost      string `json:"docker_host"` // DOCKER_HOST the agent uses ("" = default socket)
	ComposeCLI      bool   `json:"compose_cli"`
	ReadOnly        bool   `json:"readonly"`
	// StartedAt is when the agent process started (zero from older agents).
	StartedAt time.Time `json:"started_at,omitzero"`
}

// ComposeLabels is a container's Docker Compose project, read from the
// labels Compose stamps on every container it creates.
type ComposeLabels struct {
	Project     string   `json:"project"`
	Service     string   `json:"service"`
	ConfigFiles []string `json:"config_files"`
	WorkingDir  string   `json:"working_dir"`
	// Reachable: the agent can read every config file (label-mode updates
	// work). Writable: it can also write them and their folders (a pinned
	// tag can be moved by editing the file).
	Reachable bool `json:"reachable"`
	Writable  bool `json:"writable"`
}

// Details is the container configuration shown in the UI's detail drawer.
// Environment values never leave the host: only the variable names do.
type Details struct {
	Ports           any               `json:"ports"`   // HostConfig.PortBindings as Docker reports it
	Volumes         []string          `json:"volumes"` // HostConfig.Binds
	EnvironmentKeys []string          `json:"environment_keys"`
	RestartPolicy   any               `json:"restart_policy"` // HostConfig.RestartPolicy
	NetworkMode     string            `json:"network_mode"`
	Networks        []string          `json:"networks"`
	Labels          map[string]string `json:"labels"`
	Command         any               `json:"command"`
	Entrypoint      any               `json:"entrypoint"`
	Hostname        string            `json:"hostname"`
	User            string            `json:"user"`
	WorkingDir      string            `json:"working_dir"`
}

// Container is one container as an agent reports it.
type Container struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Image       string         `json:"image"` // reference it runs, e.g. "nginx:1.27"
	Repository  string         `json:"repository"`
	Tag         string         `json:"tag"` // "sha256:..." when pinned by digest only
	State       string         `json:"state"`
	LocalDigest string         `json:"local_digest"` // registry digest of the image ("" if unknown)
	Compose     *ComposeLabels `json:"compose,omitempty"`
	Details     Details        `json:"details"`
}

// Inventory is the full container list of one host.
type Inventory struct {
	Containers []Container `json:"containers"`
}

// RegistryAuth signs in to a registry for a pull. Sent with a command and
// held only in memory by the agent.
type RegistryAuth struct {
	Host     string `json:"host"` // normalized, e.g. "docker.io", "ghcr.io"
	Username string `json:"username"`
	Password string `json:"password"`
}

// UpdateRequest recreates a container on a new image.
type UpdateRequest struct {
	Name       string         `json:"name"`
	Repository string         `json:"repository"`
	Tag        string         `json:"tag"`
	Auth       []RegistryAuth `json:"auth,omitempty"`
}

// Step is one step of an update, as shown in the API result.
type Step struct {
	Step    string `json:"step"`
	Success bool   `json:"success"`
}

// UpdateResult is the outcome of an update.
type UpdateResult struct {
	Container string `json:"container"`
	Success   bool   `json:"success"`
	Steps     []Step `json:"steps"`
	Error     string `json:"error,omitempty"`
}

// RemoveRequest stops and removes a container.
type RemoveRequest struct {
	Name string `json:"name"`
}

// RemoveResult is the outcome of a removal.
type RemoveResult struct {
	Found   bool `json:"found"`
	Stopped bool `json:"stopped"`
	Removed bool `json:"removed"`
}

// LogsRequest asks an agent to stream (or tail) a container's logs.
type LogsRequest struct {
	Name   string `json:"name"`
	Tail   int    `json:"tail,omitempty"`
	Follow bool   `json:"follow,omitempty"`
}

// ComposeReadRequest asks for a container's own compose file (label mode).
type ComposeReadRequest struct {
	Name string `json:"name"`
}

// ComposeFile is a compose file's name and content.
type ComposeFile struct {
	Path     string `json:"path"`
	Filename string `json:"filename"`
	Content  string `json:"content"`
}

// Compose update modes.
const (
	ComposeModeLabels = "labels" // the container's own project and files
	ComposeModeStored = "stored" // a file uploaded to the hub
)

// ComposeUpdateRequest runs `docker compose pull` + `up -d` for a service.
type ComposeUpdateRequest struct {
	Name string `json:"name"` // container name
	Mode string `json:"mode"`
	// Stored mode: the uploaded file and the service to update.
	FileID   string `json:"file_id,omitempty"`
	Filename string `json:"filename,omitempty"` // original upload name, for messages
	Content  string `json:"content,omitempty"`
	Service  string `json:"service,omitempty"`
	// Stored mode: the compose project (when the container has no labels),
	// the real project folder on the host ("" = the stack's own folder on
	// the agent) and the companion files (.env, env_file targets) written
	// into the stack's own folder.
	Project    string          `json:"project,omitempty"`
	ProjectDir string          `json:"project_dir,omitempty"`
	Files      []CompanionFile `json:"files,omitempty"`
	// Label mode: move the service to this image first (pinned tags).
	TargetImage    string         `json:"target_image,omitempty"`
	TimeoutSeconds int            `json:"timeout_seconds"`
	Auth           []RegistryAuth `json:"auth,omitempty"`
}

// CompanionFile is a file a stored compose file needs next to it, by path
// relative to the project folder.
type CompanionFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// ComposeCheckRequest checks a stored compose file can run on the host: the
// files it refers to exist and `docker compose config` accepts it. Only the
// stored-mode fields of the update request are used.
type ComposeCheckRequest = ComposeUpdateRequest

// Compose check item states.
const (
	CheckFound   = "found"
	CheckMissing = "missing"
	CheckBlocked = "blocked" // can't work without a project folder
)

// ComposeCheckItem is one file or folder the compose file refers to.
type ComposeCheckItem struct {
	Kind     string `json:"kind"` // composeedit.Ref*
	Path     string `json:"path"`
	Service  string `json:"service,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	State    string `json:"state"`
	Message  string `json:"message,omitempty"`
}

// ComposeCheckResult is the outcome of a preflight check. OK is false when
// the update must not run; Warnings don't stop it.
type ComposeCheckResult struct {
	OK         bool               `json:"ok"`
	ProjectDir string             `json:"project_dir"` // the folder paths resolve against
	Items      []ComposeCheckItem `json:"items"`
	Errors     []string           `json:"errors"`
	Warnings   []string           `json:"warnings"`
}

// ComposeUpdateResult is the outcome of a compose update.
type ComposeUpdateResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}
