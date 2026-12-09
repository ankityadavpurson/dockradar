package agents

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ankityadavpurson/dockradar/internal/protocol"
)

// MaxMessage is the largest message accepted from an agent (inventories of
// big hosts).
const MaxMessage = 32 << 20

func nonce() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func readEnvelope(ctx context.Context, conn *websocket.Conn) (protocol.Envelope, error) {
	var env protocol.Envelope
	_, data, err := conn.Read(ctx)
	if err != nil {
		return env, err
	}
	return env, json.Unmarshal(data, &env)
}

func writeEnvelope(ctx context.Context, conn *websocket.Conn, typ string, payload any) error {
	p, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(protocol.Envelope{Type: typ, Payload: p})
	return conn.Write(ctx, websocket.MessageText, data)
}

// ServeWS is GET /api/agent/ws: an agent connects, proves its token and
// key, checks the hub's signature, and stays connected for commands.
//
//  1. The token (Authorization: Bearer) picks the host; a bad one is
//     refused before the upgrade.
//  2. hub → challenge{hub_nonce}
//  3. agent → hello{info, agent_key, agent_nonce, sig(agent key)}
//  4. hub checks the signature and the pinned key (pinned on first use),
//     then → welcome{host_id, sig(hub key)}; the agent checks it against
//     HUB_KEY and only then accepts commands.
func (m *Manager) ServeWS(w http.ResponseWriter, r *http.Request) {
	id, ok := m.authenticate(bearer(r))
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"Invalid or missing agent token."}`))
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has answered the request
	}
	conn.SetReadLimit(MaxMessage)

	ctx, cancel := context.WithTimeout(context.Background(), m.HandshakeWait)
	info, reason, err := m.handshake(ctx, conn, id)
	cancel()
	if err != nil {
		m.log.Warn("agent handshake failed", "host", id, "remote", r.RemoteAddr, "error", err)
		if reason != "" {
			wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = writeEnvelope(wctx, conn, protocol.TypeReject, protocol.Reject{Reason: reason})
			wcancel()
		}
		_ = conn.Close(websocket.StatusPolicyViolation, truncate(reason, 120))
		return
	}

	s := newSession(m, id, conn, info)
	if err := m.attach(context.Background(), id, s); err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "host removed")
		return
	}
	s.run(context.Background())
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// handshake returns the agent's info, or an error and the reason to send.
func (m *Manager) handshake(ctx context.Context, conn *websocket.Conn, id string) (protocol.AgentInfo, string, error) {
	hubNonce := nonce()
	if err := writeEnvelope(ctx, conn, protocol.TypeChallenge, protocol.Challenge{HubNonce: hubNonce}); err != nil {
		return protocol.AgentInfo{}, "", err
	}
	env, err := readEnvelope(ctx, conn)
	if err != nil {
		return protocol.AgentInfo{}, "", err
	}
	if env.Type != protocol.TypeHello {
		return protocol.AgentInfo{}, "expected hello", fmt.Errorf("unexpected %q", env.Type)
	}
	var hello protocol.Hello
	if err := json.Unmarshal(env.Payload, &hello); err != nil {
		return protocol.AgentInfo{}, "malformed hello", err
	}
	if !protocol.Compatible(hello.Info.ProtocolVersion) {
		r := fmt.Sprintf("agent protocol %d isn't supported by this hub (protocol %d) - update the agent or the hub",
			hello.Info.ProtocolVersion, protocol.Version)
		return protocol.AgentInfo{}, r, errors.New(r)
	}
	key, err := protocol.DecodeKey(hello.AgentKey)
	if err != nil || hello.AgentNonce == "" ||
		!protocol.Verify(key, protocol.AgentProof(hubNonce, hello.AgentNonce), hello.Signature) {
		return protocol.AgentInfo{}, "invalid agent signature", errors.New("invalid agent signature")
	}
	if err := m.pin(ctx, id, protocol.Fingerprint(key)); err != nil {
		return protocol.AgentInfo{}, err.Error(), err
	}
	h, _, ok := m.Get(id)
	if !ok {
		return protocol.AgentInfo{}, "host removed", ErrNotFound
	}
	welcome := protocol.Welcome{HostID: id, HostName: h.Name,
		Signature: protocol.Sign(m.hubKey, protocol.HubProof(hello.AgentNonce, hubNonce, id))}
	if err := writeEnvelope(ctx, conn, protocol.TypeWelcome, welcome); err != nil {
		return protocol.AgentInfo{}, "", err
	}
	return hello.Info, "", nil
}
