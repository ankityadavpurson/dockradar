package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// The agent socket. Agents dial it with "Authorization: Bearer <token>".
const WSPath = "/api/agent/ws"

// Envelope is every WebSocket message. Requests and their results share
// an ID; progress lines carry the ID of the request they belong to; events
// (inventory pushes) have none.
type Envelope struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
	Code    string          `json:"code,omitempty"` // machine-readable error kind
}

// Message types.
const (
	// Handshake: hub → challenge, agent → hello, hub → welcome (or reject).
	TypeChallenge = "challenge"
	TypeHello     = "hello"
	TypeWelcome   = "welcome"
	TypeReject    = "reject"

	// Hub → agent requests; the agent answers each with TypeResult.
	TypeInfo          = "info"
	TypeInventoryGet  = "inventory.get"
	TypeUpdate        = "container.update"
	TypeRemove        = "container.remove"
	TypeLogs          = "container.logs"
	TypeComposeRead   = "compose.read"
	TypeComposeUpdate = "compose.update"
	TypeComposeCheck  = "compose.check"

	TypeCancel    = "cancel"    // hub → agent, cancels an in-flight request by ID
	TypeResult    = "result"
	TypeProgress  = "progress"  // agent → hub, Payload is a JSON string
	TypeInventory = "inventory" // agent → hub event, Payload is an Inventory
)

// Error codes.
const (
	CodeReadOnly    = "readonly"
	CodeUnsupported = "unsupported"
)

// Challenge starts the handshake.
type Challenge struct {
	HubNonce string `json:"hub_nonce"` // base64, 32 random bytes
}

// Hello identifies the agent and proves it holds its key.
type Hello struct {
	Info       AgentInfo `json:"info"`
	AgentKey   string    `json:"agent_key"`   // base64 ed25519 public key
	AgentNonce string    `json:"agent_nonce"` // base64, 32 random bytes
	Signature  string    `json:"signature"`   // base64 sig over AgentProof(hub_nonce, agent_nonce)
}

// Welcome proves the hub holds the private half of HUB_KEY.
type Welcome struct {
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	Signature string `json:"signature"` // base64 sig over HubProof(agent_nonce, hub_nonce, host_id)
}

// Reject ends a handshake with a reason.
type Reject struct {
	Reason string `json:"reason"`
}

// AgentProof is what the agent signs.
func AgentProof(hubNonce, agentNonce string) []byte {
	return []byte("dockradar-agent-v1\x00" + hubNonce + "\x00" + agentNonce)
}

// HubProof is what the hub signs.
func HubProof(agentNonce, hubNonce, hostID string) []byte {
	return []byte("dockradar-hub-v1\x00" + agentNonce + "\x00" + hubNonce + "\x00" + hostID)
}

// EncodeKey formats an ed25519 public key for HUB_KEY / agent_key.
func EncodeKey(k ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(k) }

// DecodeKey parses EncodeKey's output (whitespace and an "ed25519:" prefix
// are tolerated).
func DecodeKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "ed25519:")
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(s)
	}
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("not an ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}

// Fingerprint identifies a public key: hex sha256, as pinned by the hub.
func Fingerprint(k ed25519.PublicKey) string {
	sum := sha256.Sum256(k)
	return hex.EncodeToString(sum[:])
}

// Sign and Verify wrap ed25519 with base64 signatures.
func Sign(priv ed25519.PrivateKey, msg []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

func Verify(pub ed25519.PublicKey, msg []byte, sig string) bool {
	b, err := base64.StdEncoding.DecodeString(sig)
	return err == nil && ed25519.Verify(pub, msg, b)
}

// Compatible reports whether the hub speaks an agent's protocol version.
func Compatible(v int) bool { return v == Version || v == Version-1 && v > 0 }
