package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ankityadavpurson/dockradar/internal/fsutil"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
	"github.com/ankityadavpurson/dockradar/internal/redact"
)

// Backend is what the client runs hub commands against (an *Executor).
type Backend interface {
	Info(ctx context.Context) protocol.AgentInfo
	Inventory(ctx context.Context) (protocol.Inventory, error)
	Update(ctx context.Context, req protocol.UpdateRequest, progress func(string)) (protocol.UpdateResult, error)
	Remove(ctx context.Context, req protocol.RemoveRequest) (protocol.RemoveResult, error)
	StreamLogs(ctx context.Context, req protocol.LogsRequest, onLine func(string)) error
	ComposeRead(ctx context.Context, req protocol.ComposeReadRequest) (protocol.ComposeFile, error)
	ComposeUpdate(ctx context.Context, req protocol.ComposeUpdateRequest, progress func(string)) (protocol.ComposeUpdateResult, error)
	ComposeCheck(ctx context.Context, req protocol.ComposeCheckRequest) (protocol.ComposeCheckResult, error)
}

// Client keeps a remote agent connected to its hub.
type Client struct {
	HubURL  string // e.g. https://dockradar.example.com
	Token   string
	HubKey  ed25519.PublicKey
	Key     ed25519.PrivateKey // the agent's own key, pinned by the hub
	Backend Backend
	// Watch reports container changes (Docker events); nil disables
	// pushes, so the hub polls instead.
	Watch      func(ctx context.Context, changed func()) error
	HTTPClient *http.Client
	Log        *slog.Logger

	// Debounce groups bursts of Docker events into one push.
	Debounce time.Duration
	// MinBackoff and MaxBackoff bound reconnect delays.
	MinBackoff, MaxBackoff time.Duration
}

// ErrRejected is a handshake the hub (or the agent) refused.
type ErrRejected struct{ Reason string }

func (e *ErrRejected) Error() string { return "rejected: " + e.Reason }

// WSURL turns the hub's URL into its agent socket URL.
func WSURL(hub string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(hub))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid HUB_URL %q (expected e.g. https://dockradar.example.com)", hub)
	}
	switch u.Scheme {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("invalid HUB_URL scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + protocol.WSPath
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

func (c *Client) defaults() {
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Debounce == 0 {
		c.Debounce = 2 * time.Second
	}
	if c.MinBackoff == 0 {
		c.MinBackoff = time.Second
	}
	if c.MaxBackoff == 0 {
		c.MaxBackoff = 60 * time.Second
	}
}

func jitter(d time.Duration) time.Duration {
	n, _ := rand.Int(rand.Reader, big.NewInt(int64(d/4)+1))
	return d + time.Duration(n.Int64())
}

// Run connects and reconnects (with backoff) until ctx ends.
func (c *Client) Run(ctx context.Context) error {
	c.defaults()
	backoff := c.MinBackoff
	for {
		start := time.Now()
		err := c.Connect(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var rej *ErrRejected
		switch {
		case errors.As(err, &rej):
			c.Log.Error("the hub connection was refused", "reason", rej.Reason)
		case err != nil:
			c.Log.Warn("hub connection lost", "error", err)
		}
		if time.Since(start) > time.Minute {
			backoff = c.MinBackoff // it was up for a while: retry quickly
		}
		wait := jitter(backoff)
		c.Log.Info("reconnecting", "in", wait.Round(100*time.Millisecond))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff = min(backoff*2, c.MaxBackoff)
	}
}

type conn struct{ ws *websocket.Conn }

func (k *conn) send(ctx context.Context, env protocol.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return k.ws.Write(ctx, websocket.MessageText, data)
}

func (k *conn) read(ctx context.Context) (protocol.Envelope, error) {
	var env protocol.Envelope
	_, data, err := k.ws.Read(ctx)
	if err != nil {
		return env, err
	}
	return env, json.Unmarshal(data, &env)
}

// Connect runs one connection: handshake, then commands until it ends.
func (c *Client) Connect(ctx context.Context) error {
	c.defaults()
	u, err := WSURL(c.HubURL)
	if err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	ws, resp, err := websocket.Dial(dctx, u, &websocket.DialOptions{
		HTTPClient: c.HTTPClient,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.Token}},
	})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return &ErrRejected{"the hub doesn't accept this TOKEN (rotated or host removed?)"}
		}
		return err
	}
	ws.SetReadLimit(8 << 20) // compose files are up to 1 MiB
	k := &conn{ws: ws}
	defer ws.CloseNow()

	hostName, err := c.handshake(ctx, k)
	if err != nil {
		var rej *ErrRejected
		if errors.As(err, &rej) {
			_ = ws.Close(websocket.StatusPolicyViolation, truncate(rej.Reason, 120))
		}
		return err
	}
	c.Log.Info("connected to the hub", "hub", c.HubURL, "host", hostName)

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	var cancelsMu sync.Mutex
	cancels := map[string]context.CancelFunc{}
	go c.pushInventory(sctx, k)
	for {
		env, err := k.read(sctx)
		if err != nil {
			if websocket.CloseStatus(err) != -1 {
				return fmt.Errorf("the hub closed the connection: %w", err)
			}
			return err
		}
		if env.ID == "" {
			continue
		}
		if env.Type == protocol.TypeCancel {
			cancelsMu.Lock()
			cancelReq := cancels[env.ID]
			cancelsMu.Unlock()
			if cancelReq != nil {
				cancelReq()
			}
			continue
		}
		rctx, rcancel := context.WithCancel(sctx)
		cancelsMu.Lock()
		cancels[env.ID] = rcancel
		cancelsMu.Unlock()
		go func(e protocol.Envelope, rctx context.Context, rcancel context.CancelFunc) {
			defer func() {
				rcancel()
				cancelsMu.Lock()
				delete(cancels, e.ID)
				cancelsMu.Unlock()
			}()
			c.handle(rctx, k, e)
		}(env, rctx, rcancel)
	}
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (c *Client) handshake(ctx context.Context, k *conn) (string, error) {
	hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	env, err := k.read(hctx)
	if err != nil {
		return "", err
	}
	if env.Type != protocol.TypeChallenge {
		return "", &ErrRejected{"the server didn't start a DockRadar handshake"}
	}
	var ch protocol.Challenge
	if err := json.Unmarshal(env.Payload, &ch); err != nil || ch.HubNonce == "" {
		return "", &ErrRejected{"malformed challenge"}
	}
	nb := make([]byte, 32)
	_, _ = rand.Read(nb)
	agentNonce := base64.StdEncoding.EncodeToString(nb)
	hello := protocol.Hello{
		Info:       c.Backend.Info(hctx),
		AgentKey:   protocol.EncodeKey(c.Key.Public().(ed25519.PublicKey)),
		AgentNonce: agentNonce,
		Signature:  protocol.Sign(c.Key, protocol.AgentProof(ch.HubNonce, agentNonce)),
	}
	hello.Info.ProtocolVersion = protocol.Version
	payload, _ := json.Marshal(hello)
	if err := k.send(hctx, protocol.Envelope{Type: protocol.TypeHello, Payload: payload}); err != nil {
		return "", err
	}
	env, err = k.read(hctx)
	if err != nil {
		return "", err
	}
	switch env.Type {
	case protocol.TypeReject:
		var r protocol.Reject
		_ = json.Unmarshal(env.Payload, &r)
		return "", &ErrRejected{r.Reason}
	case protocol.TypeWelcome:
	default:
		return "", &ErrRejected{"unexpected handshake message " + env.Type}
	}
	var w protocol.Welcome
	if err := json.Unmarshal(env.Payload, &w); err != nil {
		return "", &ErrRejected{"malformed welcome"}
	}
	// The hub must prove it holds HUB_KEY before it gets to send commands
	// (and registry credentials).
	if !protocol.Verify(c.HubKey, protocol.HubProof(agentNonce, ch.HubNonce, w.HostID), w.Signature) {
		return "", &ErrRejected{"the hub's signature doesn't match HUB_KEY - refusing to connect (wrong HUB_KEY, or not your hub)"}
	}
	return w.HostName, nil
}

// pushInventory sends the container list now and after every burst of
// Docker events.
func (c *Client) pushInventory(ctx context.Context, k *conn) {
	push := func() {
		ictx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		inv, err := c.Backend.Inventory(ictx)
		if err != nil {
			c.Log.Warn("could not list containers", "error", err)
			return
		}
		payload, _ := json.Marshal(inv)
		if err := k.send(ctx, protocol.Envelope{Type: protocol.TypeInventory, Payload: payload}); err != nil && ctx.Err() == nil {
			c.Log.Warn("could not send the container list", "error", err)
		}
	}
	push()
	if c.Watch == nil {
		return
	}
	WatchDebounced(ctx, c.Watch, c.Debounce, push, c.Log)
}

// WatchDebounced runs watch (restarting it when it fails) and calls push
// once per burst of changes, waiting debounce after the last one.
func WatchDebounced(ctx context.Context, watch func(context.Context, func()) error, debounce time.Duration, push func(), log *slog.Logger) {
	changes := make(chan struct{}, 1)
	notify := func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}
	go func() {
		backoff := time.Second
		for ctx.Err() == nil {
			start := time.Now()
			err := watch(ctx, notify)
			if ctx.Err() != nil {
				return
			}
			if time.Since(start) > time.Minute {
				backoff = time.Second
			}
			log.Debug("docker event stream ended", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 30*time.Second)
		}
	}()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-changes:
			timer.Reset(debounce)
		case <-timer.C:
			push()
		}
	}
}

// handle answers one hub request.
func (c *Client) handle(ctx context.Context, k *conn, env protocol.Envelope) {
	progress := func(line string) {
		p, _ := json.Marshal(redact.String(line))
		_ = k.send(ctx, protocol.Envelope{ID: env.ID, Type: protocol.TypeProgress, Payload: p})
	}
	var out any
	var err error
	decode := func(v any) bool {
		if e := json.Unmarshal(env.Payload, v); e != nil {
			err = fmt.Errorf("malformed %s request: %v", env.Type, e)
			return false
		}
		return true
	}
	b := c.Backend
	switch env.Type {
	case protocol.TypeInfo:
		out = b.Info(ctx)
	case protocol.TypeInventoryGet:
		out, err = b.Inventory(ctx)
	case protocol.TypeUpdate:
		var req protocol.UpdateRequest
		if decode(&req) {
			c.Log.Info("update requested", "container", req.Name, "image", req.Repository+":"+req.Tag)
			out, err = b.Update(ctx, req, progress)
		}
	case protocol.TypeRemove:
		var req protocol.RemoveRequest
		if decode(&req) {
			c.Log.Info("removal requested", "container", req.Name)
			out, err = b.Remove(ctx, req)
		}
	case protocol.TypeLogs:
		var req protocol.LogsRequest
		if decode(&req) {
			err = b.StreamLogs(ctx, req, progress)
		}
	case protocol.TypeComposeRead:
		var req protocol.ComposeReadRequest
		if decode(&req) {
			out, err = b.ComposeRead(ctx, req)
		}
	case protocol.TypeComposeUpdate:
		var req protocol.ComposeUpdateRequest
		if decode(&req) {
			c.Log.Info("compose update requested", "container", req.Name, "mode", req.Mode)
			out, err = b.ComposeUpdate(ctx, req, progress)
		}
	case protocol.TypeComposeCheck:
		var req protocol.ComposeCheckRequest
		if decode(&req) {
			out, err = b.ComposeCheck(ctx, req)
		}
	default:
		_ = k.send(ctx, protocol.Envelope{ID: env.ID, Type: protocol.TypeResult,
			Error: "unsupported request " + env.Type, Code: protocol.CodeUnsupported})
		return
	}
	res := protocol.Envelope{ID: env.ID, Type: protocol.TypeResult}
	if err != nil {
		res.Error = redact.String(err.Error())
		if errors.Is(err, ErrReadOnly) {
			res.Code = protocol.CodeReadOnly
		}
	} else {
		res.Payload, _ = json.Marshal(out)
	}
	if err := k.send(ctx, res); err != nil && ctx.Err() == nil {
		c.Log.Warn("could not send a result", "type", env.Type, "error", err)
	}
}

// LoadOrCreateKey reads the agent's private key from path (base64 seed),
// creating it on first run.
func LoadOrCreateKey(path string) (ed25519.PrivateKey, error) {
	if data, err := os.ReadFile(path); err == nil {
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("%s is not a DockRadar agent key", path)
		}
		return ed25519.NewKeyFromSeed(seed), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
