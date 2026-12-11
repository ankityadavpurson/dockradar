package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ankityadavpurson/dockradar/internal/agent"
	"github.com/ankityadavpurson/dockradar/internal/protocol"
	"github.com/ankityadavpurson/dockradar/internal/redact"
)

// ErrDisconnected is returned for requests cut short by a lost connection.
var ErrDisconnected = errors.New("the agent disconnected")

// session is a connected remote agent. It implements Agent by sending
// requests over the socket.
type session struct {
	m      *Manager
	hostID string
	conn   *websocket.Conn
	log    *slog.Logger

	mu      sync.Mutex
	seq     uint64
	pending map[string]*call
	info    protocol.AgentInfo
	closed  bool

	done      chan struct{}
	closeOnce sync.Once
}

type call struct {
	res      chan protocol.Envelope
	progress func(string)
}

func newSession(m *Manager, hostID string, conn *websocket.Conn, info protocol.AgentInfo) *session {
	return &session{m: m, hostID: hostID, conn: conn, log: m.log.With("host", hostID),
		pending: map[string]*call{}, info: info, done: make(chan struct{})}
}

func (s *session) cachedInfo() protocol.AgentInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

func (s *session) send(ctx context.Context, env protocol.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageText, data)
}

// close ends the session; pending requests fail with ErrDisconnected.
func (s *session) close(reason string) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		pending := s.pending
		s.pending = map[string]*call{}
		s.mu.Unlock()
		for _, c := range pending {
			close(c.res)
		}
		close(s.done)
		_ = s.conn.Close(websocket.StatusNormalClosure, reason)
		s.m.detach(s.hostID, s, reason)
	})
}

// run reads messages until the connection ends, and heartbeats.
func (s *session) run(ctx context.Context) {
	go s.heartbeat()
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			reason := "connection closed"
			if st := websocket.CloseStatus(err); st == -1 {
				reason = err.Error()
			}
			s.close(reason)
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil {
			s.log.Warn("ignoring malformed agent message")
			continue
		}
		switch env.Type {
		case protocol.TypeResult:
			s.mu.Lock()
			c := s.pending[env.ID]
			delete(s.pending, env.ID)
			s.mu.Unlock()
			if c != nil {
				c.res <- env
			}
		case protocol.TypeProgress:
			s.mu.Lock()
			c := s.pending[env.ID]
			s.mu.Unlock()
			var line string
			if c != nil && c.progress != nil && json.Unmarshal(env.Payload, &line) == nil {
				c.progress(redact.String(line))
			}
		case protocol.TypeInventory:
			var inv protocol.Inventory
			if err := json.Unmarshal(env.Payload, &inv); err != nil {
				s.log.Warn("ignoring malformed inventory", "error", err)
				continue
			}
			s.m.seen(s.hostID, s, nil)
			s.m.PushInventory(s.hostID, inv)
		}
	}
}

// heartbeat pings the agent and refreshes its info. A host goes offline
// when a ping isn't answered within PingTimeout.
func (s *session) heartbeat() {
	t := time.NewTicker(s.m.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.m.PingTimeout)
		err := s.conn.Ping(ctx)
		cancel()
		if err != nil {
			s.close("no heartbeat: " + err.Error())
			return
		}
		ctx, cancel = context.WithTimeout(context.Background(), s.m.PingTimeout)
		var info protocol.AgentInfo
		if err := s.request(ctx, protocol.TypeInfo, struct{}{}, &info, nil); err == nil {
			s.mu.Lock()
			s.info = info
			s.mu.Unlock()
			s.m.seen(s.hostID, s, &info)
		} else {
			s.m.seen(s.hostID, s, nil)
		}
		cancel()
	}
}

// request sends a command and waits for its result.
func (s *session) request(ctx context.Context, typ string, req, out any, progress func(string)) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	c := &call{res: make(chan protocol.Envelope, 1), progress: progress}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrDisconnected
	}
	s.seq++
	id := strconv.FormatUint(s.seq, 10)
	s.pending[id] = c
	s.mu.Unlock()
	forget := func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}
	if err := s.send(ctx, protocol.Envelope{ID: id, Type: typ, Payload: payload}); err != nil {
		forget()
		return fmt.Errorf("%w: %v", ErrDisconnected, err)
	}
	select {
	case env, ok := <-c.res:
		if !ok {
			return ErrDisconnected
		}
		if env.Error != "" {
			switch env.Code {
			case protocol.CodeReadOnly:
				return agent.ErrReadOnly
			case protocol.CodeUnsupported:
				return fmt.Errorf("%w: %s", ErrUnsupported, env.Error)
			}
			return errors.New(env.Error)
		}
		if out != nil {
			return json.Unmarshal(env.Payload, out)
		}
		return nil
	case <-ctx.Done():
		forget()
		go func() { _ = s.send(context.Background(), protocol.Envelope{ID: id, Type: protocol.TypeCancel}) }()
		return ctx.Err()
	}
}

// ── Agent ───────────────────────────────────────────────────────────────────

func (s *session) Info(context.Context) protocol.AgentInfo { return s.cachedInfo() }

func (s *session) Inventory(ctx context.Context) (protocol.Inventory, error) {
	var inv protocol.Inventory
	err := s.request(ctx, protocol.TypeInventoryGet, struct{}{}, &inv, nil)
	return inv, err
}

func (s *session) Update(ctx context.Context, req protocol.UpdateRequest, progress func(string)) (protocol.UpdateResult, error) {
	var res protocol.UpdateResult
	err := s.request(ctx, protocol.TypeUpdate, req, &res, progress)
	res.Error = redact.String(res.Error)
	return res, err
}

func (s *session) Remove(ctx context.Context, req protocol.RemoveRequest) (protocol.RemoveResult, error) {
	var res protocol.RemoveResult
	err := s.request(ctx, protocol.TypeRemove, req, &res, nil)
	return res, err
}

func (s *session) StreamLogs(ctx context.Context, req protocol.LogsRequest, onLine func(string)) error {
	return s.request(ctx, protocol.TypeLogs, req, nil, onLine)
}

func (s *session) ComposeRead(ctx context.Context, req protocol.ComposeReadRequest) (protocol.ComposeFile, error) {
	var res protocol.ComposeFile
	err := s.request(ctx, protocol.TypeComposeRead, req, &res, nil)
	return res, err
}

func (s *session) ComposeCheck(ctx context.Context, req protocol.ComposeCheckRequest) (protocol.ComposeCheckResult, error) {
	var res protocol.ComposeCheckResult
	err := s.request(ctx, protocol.TypeComposeCheck, req, &res, nil)
	return res, err
}

func (s *session) ComposeUpdate(ctx context.Context, req protocol.ComposeUpdateRequest, progress func(string)) (protocol.ComposeUpdateResult, error) {
	var res protocol.ComposeUpdateResult
	err := s.request(ctx, protocol.TypeComposeUpdate, req, &res, progress)
	res.Message = redact.String(res.Message)
	return res, err
}
