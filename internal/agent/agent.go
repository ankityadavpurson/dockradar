// Package agent is what runs on each Docker host: it answers the hub's
// commands with the local Docker daemon and compose CLI. The hub links it
// in-process as its local agent; cmd/agent runs it on remote hosts.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/ankityadavpurson/dockradar/internal/agent/compose"
	"github.com/ankityadavpurson/dockradar/internal/agent/docker"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
	"github.com/ankityadavpurson/dockradar/internal/redact"
	"github.com/ankityadavpurson/dockradar/internal/version"
)

// ErrReadOnly is returned for changing commands on a read-only agent.
var ErrReadOnly = errors.New("this host's agent is read-only (AGENT_READONLY): it can't update or remove containers")

// Executor carries out hub commands on one Docker host.
type Executor struct {
	Engine   *docker.Engine
	Compose  *compose.Runner
	ReadOnly bool
	Log      *slog.Logger
}

// New builds an Executor for DOCKER_HOST dockerHost. dataDir holds stored
// compose files.
func New(dockerHost, dataDir string, readOnly bool, log *slog.Logger) (*Executor, error) {
	if log == nil {
		log = slog.Default()
	}
	eng, err := docker.NewEngine(dockerHost)
	if err != nil {
		return nil, err
	}
	return &Executor{
		Engine:   eng,
		Compose:  &compose.Runner{Engine: eng, DataDir: dataDir, Log: log},
		ReadOnly: readOnly,
		Log:      log,
	}, nil
}

var startedAt = time.Now()

// Info describes the agent and its Docker daemon.
func (x *Executor) Info(ctx context.Context) protocol.AgentInfo {
	host, _ := os.Hostname()
	info := protocol.AgentInfo{
		AgentVersion: version.Version, ProtocolVersion: protocol.Version, Hostname: host,
		OSArch: runtime.GOOS + "/" + runtime.GOARCH, DockerHost: x.Engine.Host(),
		ComposeCLI: x.Compose.Available(), ReadOnly: x.ReadOnly, StartedAt: startedAt.UTC(),
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if v, err := x.Engine.Version(ctx); err == nil {
		info.DockerConnected, info.DockerVersion = true, v.Version
	}
	return info
}

// Inventory lists the host's containers.
func (x *Executor) Inventory(ctx context.Context) (protocol.Inventory, error) {
	cs, err := x.Engine.Inventory(ctx, x.Log)
	return protocol.Inventory{Containers: cs}, err
}

// Update recreates a container on a new image.
func (x *Executor) Update(ctx context.Context, req protocol.UpdateRequest, progress func(string)) (protocol.UpdateResult, error) {
	if x.ReadOnly {
		return protocol.UpdateResult{}, ErrReadOnly
	}
	r := x.redactor(ctx, req.Name, req.Auth, nil)
	res := x.Engine.Update(ctx, req, r.Func(progress))
	res.Error = r.String(res.Error)
	return res, nil
}

// Remove stops and removes a container.
func (x *Executor) Remove(ctx context.Context, req protocol.RemoveRequest) (protocol.RemoveResult, error) {
	if x.ReadOnly {
		return protocol.RemoveResult{}, ErrReadOnly
	}
	return x.Engine.Remove(ctx, req.Name), nil
}

// StreamLogs streams container log lines to onLine until EOF or ctx ends.
func (x *Executor) StreamLogs(ctx context.Context, req protocol.LogsRequest, onLine func(string)) error {
	r := x.redactor(ctx, req.Name, nil, nil)
	return x.Engine.StreamLogs(ctx, req.Name, req.Tail, req.Follow, r.Func(onLine))
}

// ComposeRead returns a container's own compose file.
func (x *Executor) ComposeRead(ctx context.Context, req protocol.ComposeReadRequest) (protocol.ComposeFile, error) {
	return x.Compose.Read(ctx, req.Name)
}

// ComposeCheck checks a stored compose file can run on this host.
func (x *Executor) ComposeCheck(ctx context.Context, req protocol.ComposeCheckRequest) (protocol.ComposeCheckResult, error) {
	r := x.redactor(ctx, req.Name, req.Auth, req.Files)
	res := x.Compose.Check(ctx, req)
	for i := range res.Errors {
		res.Errors[i] = r.String(res.Errors[i])
	}
	for i := range res.Warnings {
		res.Warnings[i] = r.String(res.Warnings[i])
	}
	for i := range res.Items {
		res.Items[i].Message = r.String(res.Items[i].Message)
	}
	return res, nil
}

// ComposeUpdate runs a compose-based update.
func (x *Executor) ComposeUpdate(ctx context.Context, req protocol.ComposeUpdateRequest, progress func(string)) (protocol.ComposeUpdateResult, error) {
	if x.ReadOnly {
		return protocol.ComposeUpdateResult{}, ErrReadOnly
	}
	r := x.redactor(ctx, req.Name, req.Auth, req.Files)
	res := x.Compose.Update(ctx, req, r.Func(progress))
	res.Message = r.String(res.Message)
	return res, nil
}

// redactor masks the secrets a command's output could reveal: the
// container's sensitive environment values, registry passwords and the
// sensitive values of the companion .env files, plus anything shaped like
// a secret. Log lines and progress pass through it before they leave the
// agent, so they never reach the hub, its API or the UI.
func (x *Executor) redactor(ctx context.Context, name string, auths []protocol.RegistryAuth, files []protocol.CompanionFile) *redact.Redactor {
	r := redact.New()
	if name != "" {
		if raw, err := x.Engine.InspectContainer(ctx, name); err == nil {
			var c struct{ Config struct{ Env []string } }
			if json.Unmarshal(raw, &c) == nil {
				r.AddEnv(c.Config.Env)
			}
		}
	}
	for _, a := range auths {
		r.Add(a.Password)
	}
	for _, f := range files {
		r.AddEnv(dotenvLines(f.Content))
	}
	return r
}

// dotenvLines turns .env content into KEY=value entries (quotes and an
// "export " prefix removed); comments and blank lines are skipped.
func dotenvLines(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out = append(out, strings.TrimSpace(k)+"="+v)
	}
	return out
}

// containerEvents are the Docker events that change the container list.
var containerEvents = map[string]bool{
	"create": true, "destroy": true, "start": true, "stop": true, "die": true, "rename": true,
	"pause": true, "unpause": true, "update": true, "kill": true, "restart": true,
}

// Watch reports container changes from Docker's event stream until it
// breaks. It calls changed once when the stream opens (anything may have
// changed while it was down).
func (x *Executor) Watch(ctx context.Context, changed func()) error {
	return x.Engine.Events(ctx, changed, func(ev docker.Event) {
		action, _, _ := strings.Cut(ev.Action, ":") // "exec_start: sh" etc.
		if containerEvents[action] {
			changed()
		}
	})
}
