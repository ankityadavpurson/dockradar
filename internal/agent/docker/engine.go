// Package docker is the agent's Docker side: a small Docker Engine API
// client, container inventory, and the update (recreate) and remove flows.
//
// The client keeps inspect results as raw JSON so a container can be
// recreated with exactly the configuration Docker reports, including fields
// this code doesn't know about.
package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrNotFound is returned when Docker answers 404.
var ErrNotFound = errors.New("not found")

// APIError is a non-2xx answer from the Docker daemon.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("docker: %s (HTTP %d)", e.Message, e.Status) }

// Engine talks to one Docker daemon over its HTTP API.
type Engine struct {
	host   string // DOCKER_HOST as configured ("" = default socket)
	base   string // URL prefix, e.g. "http://docker"
	client *http.Client
}

// DefaultSocket is the daemon socket used when DOCKER_HOST is unset.
const DefaultSocket = "/var/run/docker.sock"

// NewEngine connects to dockerHost: "", "unix:///path", "tcp://host:port" or
// "http(s)://host:port". (ssh:// is not supported: run an agent on that host.)
func NewEngine(dockerHost string) (*Engine, error) {
	tr := &http.Transport{MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second}
	e := &Engine{host: dockerHost, client: &http.Client{Transport: tr}}
	switch {
	case dockerHost == "" || strings.HasPrefix(dockerHost, "unix://"):
		path := strings.TrimPrefix(dockerHost, "unix://")
		if path == "" {
			path = DefaultSocket
		}
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}
		e.base = "http://docker"
	case strings.HasPrefix(dockerHost, "tcp://"):
		e.base = "http://" + strings.TrimPrefix(dockerHost, "tcp://")
	case strings.HasPrefix(dockerHost, "http://"), strings.HasPrefix(dockerHost, "https://"):
		e.base = strings.TrimRight(dockerHost, "/")
	default:
		return nil, fmt.Errorf("unsupported DOCKER_HOST %q (use unix:// or tcp://; for a remote host, run a DockRadar agent there)", dockerHost)
	}
	return e, nil
}

// Host is the DOCKER_HOST this engine was made for.
func (e *Engine) Host() string { return e.host }

func (e *Engine) do(ctx context.Context, method, path string, query url.Values, body any, header http.Header) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(data)
	}
	u := e.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var m struct{ Message string }
		msg := strings.TrimSpace(string(data))
		if json.Unmarshal(data, &m) == nil && m.Message != "" {
			msg = m.Message
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, msg)
		}
		return nil, &APIError{Status: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

func (e *Engine) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	resp, err := e.do(ctx, http.MethodGet, path, query, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

func (e *Engine) post(ctx context.Context, path string, query url.Values, body any, out any) error {
	resp, err := e.do(ctx, http.MethodPost, path, query, body, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// Ping checks the daemon answers.
func (e *Engine) Ping(ctx context.Context) error {
	resp, err := e.do(ctx, http.MethodGet, "/_ping", nil, nil, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// VersionInfo is the part of GET /version we use.
type VersionInfo struct {
	Version    string
	APIVersion string `json:"ApiVersion"`
	Os         string
	Arch       string
}

// Version returns the daemon version.
func (e *Engine) Version(ctx context.Context) (VersionInfo, error) {
	var v VersionInfo
	err := e.getJSON(ctx, "/version", nil, &v)
	return v, err
}

// ContainerSummary is one entry of GET /containers/json.
type ContainerSummary struct {
	ID    string `json:"Id"`
	Names []string
	State string
}

// ListContainers lists every container (running and stopped).
func (e *Engine) ListContainers(ctx context.Context) ([]ContainerSummary, error) {
	var out []ContainerSummary
	err := e.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &out)
	return out, err
}

// InspectContainer returns GET /containers/{id}/json as raw JSON.
func (e *Engine) InspectContainer(ctx context.Context, idOrName string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := e.getJSON(ctx, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &raw)
	return raw, err
}

// InspectImage returns GET /images/{id}/json as raw JSON.
func (e *Engine) InspectImage(ctx context.Context, idOrRef string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := e.getJSON(ctx, "/images/"+idOrRef+"/json", nil, &raw)
	return raw, err
}

// PullImage pulls repository:tag. auth is the X-Registry-Auth value ("" for
// anonymous). progress gets one line per status change.
func (e *Engine) PullImage(ctx context.Context, repository, tag, auth string, progress func(string)) error {
	h := http.Header{}
	if auth != "" {
		h.Set("X-Registry-Auth", auth)
	}
	resp, err := e.do(ctx, http.MethodPost, "/images/create",
		url.Values{"fromImage": {repository}, "tag": {tag}}, nil, h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// The body is a stream of JSON messages; an error arrives in-band.
	dec := json.NewDecoder(bufio.NewReader(resp.Body))
	last := ""
	for {
		var m struct {
			Status      string
			ID          string                   `json:"id"`
			Error       string                   `json:"error"`
			ErrorDetail struct{ Message string } `json:"errorDetail"`
		}
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if m.Error != "" {
			return errors.New(m.Error)
		}
		// Per-layer chatter is noise in the UI; report image-level status.
		if m.ID == "" || m.ID == tag {
			if s := strings.TrimSpace(m.Status); s != "" && s != last && progress != nil {
				progress(s)
				last = s
			}
		}
	}
}

// StopContainer stops a container (no-op if already stopped).
func (e *Engine) StopContainer(ctx context.Context, id string, timeout time.Duration) error {
	return e.post(ctx, "/containers/"+url.PathEscape(id)+"/stop",
		url.Values{"t": {fmt.Sprint(int(timeout.Seconds()))}}, nil, nil)
}

// StartContainer starts a container (no-op if running).
func (e *Engine) StartContainer(ctx context.Context, id string) error {
	return e.post(ctx, "/containers/"+url.PathEscape(id)+"/start", nil, nil, nil)
}

// RenameContainer renames a container.
func (e *Engine) RenameContainer(ctx context.Context, id, name string) error {
	return e.post(ctx, "/containers/"+url.PathEscape(id)+"/rename", url.Values{"name": {name}}, nil, nil)
}

// RemoveContainer removes a container. Volumes are never removed.
func (e *Engine) RemoveContainer(ctx context.Context, id string, force bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	resp, err := e.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), q, nil, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// CreateContainer creates a container from a create body.
func (e *Engine) CreateContainer(ctx context.Context, name string, body map[string]any) (string, error) {
	var out struct {
		ID       string `json:"Id"`
		Warnings []string
	}
	err := e.post(ctx, "/containers/create", url.Values{"name": {name}}, body, &out)
	return out.ID, err
}

// ConnectNetwork attaches a container to a network.
func (e *Engine) ConnectNetwork(ctx context.Context, network, container string, endpoint any) error {
	return e.post(ctx, "/networks/"+url.PathEscape(network)+"/connect", nil,
		map[string]any{"Container": container, "EndpointConfig": endpoint}, nil)
}

// Logs returns the last tail lines of a container's output.
func (e *Engine) Logs(ctx context.Context, id string, tail int) (string, error) {
	resp, err := e.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs",
		url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {fmt.Sprint(tail)}}, nil, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", err
	}
	return demuxLogs(data), nil
}

// StreamLogs streams container log lines (optionally following live output)
// until EOF or ctx cancellation.
func (e *Engine) StreamLogs(ctx context.Context, id string, tail int, follow bool, onLine func(string)) error {
	if tail <= 0 {
		tail = 200
	}
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {fmt.Sprint(tail)}}
	if follow {
		q.Set("follow", "1")
	}
	resp, err := e.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	emitLines := func(buf *bytes.Buffer, chunk []byte) {
		buf.Write(chunk)
		for {
			b := buf.Bytes()
			i := bytes.IndexByte(b, '\n')
			if i < 0 {
				break
			}
			line := strings.TrimRight(string(b[:i]), "\r")
			buf.Next(i + 1)
			if line != "" && onLine != nil {
				onLine(line)
			}
		}
	}

	ct := resp.Header.Get("Content-Type")
	br := bufio.NewReader(resp.Body)
	multiplexed := strings.Contains(ct, "multiplexed-stream")
	if !multiplexed && !strings.Contains(ct, "raw-stream") {
		if hdr, err := br.Peek(8); err == nil && (hdr[0] == 0 || hdr[0] == 1 || hdr[0] == 2) && hdr[1] == 0 && hdr[2] == 0 && hdr[3] == 0 {
			multiplexed = true
		}
	}

	if multiplexed {
		// One buffer per stream: stdout and stderr frames interleave, and a
		// frame may end mid-line.
		var lineBufs [3]bytes.Buffer
		var hdr [8]byte
		for {
			if _, err := io.ReadFull(br, hdr[:]); err != nil {
				for i := range lineBufs {
					if s := strings.TrimRight(lineBufs[i].String(), "\r\n"); s != "" && onLine != nil {
						onLine(s)
					}
				}
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || ctx.Err() != nil {
					return nil
				}
				return err
			}
			n := int(hdr[4])<<24 | int(hdr[5])<<16 | int(hdr[6])<<8 | int(hdr[7])
			if n <= 0 {
				continue
			}
			if n > 4<<20 {
				return fmt.Errorf("docker log frame too large (%d bytes)", n)
			}
			frame := make([]byte, n)
			if _, err := io.ReadFull(br, frame); err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || ctx.Err() != nil {
					return nil
				}
				return err
			}
			emitLines(&lineBufs[min(int(hdr[0]), 2)], frame)
		}
	}

	sc := bufio.NewScanner(br)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		if s := strings.TrimRight(sc.Text(), "\r"); s != "" && onLine != nil {
			onLine(s)
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// demuxLogs strips Docker's 8-byte stream headers (non-TTY containers).
func demuxLogs(data []byte) string {
	var out bytes.Buffer
	for len(data) >= 8 && (data[0] == 0 || data[0] == 1 || data[0] == 2) && data[1] == 0 && data[2] == 0 && data[3] == 0 {
		n := int(data[4])<<24 | int(data[5])<<16 | int(data[6])<<8 | int(data[7])
		if 8+n > len(data) {
			break
		}
		out.Write(data[8 : 8+n])
		data = data[8+n:]
	}
	out.Write(data) // TTY containers: raw text
	return strings.TrimSpace(out.String())
}

// DockerHostFromEnv is DOCKER_HOST from the environment.
func DockerHostFromEnv() string { return os.Getenv("DOCKER_HOST") }

// Event is a Docker event (only the fields DockRadar uses).
type Event struct {
	Type   string `json:"Type"`
	Action string `json:"Action"`
	Actor  struct {
		ID string `json:"ID"`
	} `json:"Actor"`
}

// Events streams container events to fn until ctx ends or the stream
// breaks. connected runs once the daemon has accepted the stream.
func (e *Engine) Events(ctx context.Context, connected func(), fn func(Event)) error {
	q := url.Values{"filters": {`{"type":["container"]}`}}
	resp, err := e.do(ctx, http.MethodGet, "/events", q, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if connected != nil {
		connected()
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var ev Event
		if err := dec.Decode(&ev); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		fn(ev)
	}
}
