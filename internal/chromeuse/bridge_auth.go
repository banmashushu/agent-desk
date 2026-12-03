package chromeuse

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Bridge authentication (protocol v1).
//
// The extension and Agent Desk share a 32-byte secret created during a
// user-initiated pairing and bound to one extension origin
// (chrome-extension://<id>) plus one random extension instance ID kept in
// chrome.storage.local. Every connection is mutually authenticated with
// HMAC-SHA256 over fresh server and client nonces before it may carry
// requests or replace the current connection:
//
//	server → {"event":"auth_challenge","v":1,"nonce":Ns}
//	client → {"auth":{"instanceId":I,"clientNonce":Nc,"mac":HMAC(secret,"client",O,I,Ns,Nc)}}
//	server → {"event":"auth_ok","mac":HMAC(secret,"server",O,I,Ns,Nc)}
//
// Pairing uses a short one-time code the user copies from Agent Desk into the
// extension popup; the code authenticates both sides and wraps the new
// secret:
//
//	client → {"pair":{"instanceId":I,"clientNonce":Nc,"mac":HMAC(code,"pair-client",O,I,Ns,Nc)}}
//	server → {"event":"paired","secret":secret⊕HMAC(code,"pair-wrap",…),"mac":HMAC(code,"pair-server",…)}
//
// Secrets, codes and MACs are never logged.
const (
	bridgeAuthVersion     = 1
	bridgeAuthTimeout     = 10 * time.Second
	bridgePairingCodeTTL  = 5 * time.Minute
	bridgePairingAttempts = 5
	bridgeSecretSize      = 32
	bridgePairingCodeLen  = 8
	bridgePairingAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	bridgeMACPrefix       = "agent-desk-bridge/v1/"
)

var (
	errBridgeNotPaired   = errors.New("not_paired")
	errBridgeBadProof    = errors.New("bad_proof")
	errBridgeNoPairing   = errors.New("no_pairing_in_progress")
	errBridgePairExpired = errors.New("pairing_code_expired")
	errBridgeBadRequest  = errors.New("bad_request")
)

type bridgePairingRecord struct {
	Origin     string    `json:"origin"`
	InstanceID string    `json:"instanceId"`
	Secret     string    `json:"secret"` // base64url, no padding
	PairedAt   time.Time `json:"pairedAt"`
}

// bridgePairing holds the single extension instance the user authorized and
// any pairing code currently on offer. path == "" keeps it in memory only.
type bridgePairing struct {
	path string
	now  func() time.Time

	mu  sync.Mutex
	rec *bridgePairingRecord
	// gen is the authorization generation: it changes whenever the paired
	// identity is replaced or revoked. A connection is only valid while the
	// generation it authenticated under is current and still paired.
	gen          uint64
	code         string
	codeExpires  time.Time
	codeAttempts int
}

// DefaultBridgePairingPath is where the authorized extension instance is kept.
func DefaultBridgePairingPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".agent-desk", "chrome-bridge-pairing.json")
}

func newBridgePairing(path string) *bridgePairing {
	p := &bridgePairing{path: path, now: time.Now}
	if path == "" {
		return p
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return p
	}
	var rec bridgePairingRecord
	if json.Unmarshal(raw, &rec) != nil || !validBridgeRecord(rec) {
		return p
	}
	p.rec = &rec
	p.gen = 1
	return p
}

func validBridgeRecord(rec bridgePairingRecord) bool {
	secret, err := base64.RawURLEncoding.DecodeString(rec.Secret)
	return err == nil && len(secret) == bridgeSecretSize &&
		validExtensionOrigin(rec.Origin) && validBridgeToken(rec.InstanceID)
}

// Paired reports whether an extension instance is authorized.
func (p *bridgePairing) Paired() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rec != nil
}

// authorizes reports whether gen is the current generation and a pairing
// exists, i.e. a connection authenticated under gen may be (or stay) active.
func (p *bridgePairing) authorizes(gen uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rec != nil && gen != 0 && gen == p.gen
}

// BeginPairing offers a fresh one-time code, replacing any earlier code.
func (p *bridgePairing) BeginPairing() (string, time.Time, error) {
	code, err := randomPairingCode()
	if err != nil {
		return "", time.Time{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code = code
	p.codeExpires = p.now().Add(bridgePairingCodeTTL)
	p.codeAttempts = 0
	return formatPairingCode(code), p.codeExpires, nil
}

// Unpair forgets the authorized instance and any pending code and starts a
// new generation, so connections authenticated earlier stop being valid. The
// file is removed under the same lock that persists new pairings, so memory
// and disk always agree and a pairing that completes afterwards is kept.
func (p *bridgePairing) Unpair() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rec = nil
	p.code = ""
	p.gen++
	if p.path == "" {
		return nil
	}
	if err := os.Remove(p.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("chromeuse: remove bridge pairing: %w", err)
	}
	return nil
}

// verifyAuth checks a reconnecting extension's proof and returns the server's
// counter-proof. The origin is the HTTP Origin of this connection.
func (p *bridgePairing) verifyAuth(origin, instanceID, serverNonce, clientNonce, mac string) (string, error) {
	smac, _, err := p.verifyAuthGen(origin, instanceID, serverNonce, clientNonce, mac)
	return smac, err
}

// verifyAuthGen is verifyAuth that also returns the generation the proof was
// checked against (read atomically with the record).
func (p *bridgePairing) verifyAuthGen(origin, instanceID, serverNonce, clientNonce, mac string) (string, uint64, error) {
	if !validExtensionOrigin(origin) || !validBridgeToken(instanceID) || !validBridgeToken(clientNonce) {
		return "", 0, errBridgeBadRequest
	}
	p.mu.Lock()
	rec, gen := p.rec, p.gen
	p.mu.Unlock()
	if rec == nil {
		return "", 0, errBridgeNotPaired
	}
	if rec.Origin != origin || rec.InstanceID != instanceID {
		return "", 0, errBridgeNotPaired
	}
	secret, err := base64.RawURLEncoding.DecodeString(rec.Secret)
	if err != nil {
		return "", 0, errBridgeNotPaired
	}
	want := bridgeMAC(secret, "client", origin, instanceID, serverNonce, clientNonce)
	if !macEqual(want, mac) {
		return "", 0, errBridgeBadProof
	}
	return bridgeMAC(secret, "server", origin, instanceID, serverNonce, clientNonce), gen, nil
}

// completePairing checks a pairing proof made with the code on offer and, on
// success, authorizes this origin+instance (replacing any earlier one). It
// returns the wrapped secret and the server's counter-proof.
func (p *bridgePairing) completePairing(origin, instanceID, serverNonce, clientNonce, mac string) (wrapped, serverMAC string, err error) {
	wrapped, serverMAC, _, err = p.completePairingGen(origin, instanceID, serverNonce, clientNonce, mac)
	return wrapped, serverMAC, err
}

// completePairingGen is completePairing that also returns the new generation.
func (p *bridgePairing) completePairingGen(origin, instanceID, serverNonce, clientNonce, mac string) (wrapped, serverMAC string, gen uint64, err error) {
	wrapped, serverMAC, err = p.completePairingCore(origin, instanceID, serverNonce, clientNonce, mac, &gen)
	if err != nil {
		return "", "", 0, err
	}
	return wrapped, serverMAC, gen, nil
}

// completePairingCore does the work under p.mu; on success it stores the new
// generation in *outGen inside the same critical section that installs it.
func (p *bridgePairing) completePairingCore(origin, instanceID, serverNonce, clientNonce, mac string, outGen *uint64) (wrapped, serverMAC string, err error) {
	if !validExtensionOrigin(origin) || !validBridgeToken(instanceID) || !validBridgeToken(clientNonce) {
		return "", "", errBridgeBadRequest
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" {
		return "", "", errBridgeNoPairing
	}
	if p.now().After(p.codeExpires) {
		p.code = ""
		return "", "", errBridgePairExpired
	}
	key := []byte(p.code)
	if !macEqual(bridgeMAC(key, "pair-client", origin, instanceID, serverNonce, clientNonce), mac) {
		p.codeAttempts++
		if p.codeAttempts >= bridgePairingAttempts {
			p.code = ""
		}
		return "", "", errBridgeBadProof
	}
	secret := make([]byte, bridgeSecretSize)
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	rec := &bridgePairingRecord{
		Origin:     origin,
		InstanceID: instanceID,
		Secret:     base64.RawURLEncoding.EncodeToString(secret),
		PairedAt:   p.now().UTC(),
	}
	if err := p.persistLocked(rec); err != nil {
		return "", "", err
	}
	p.rec = rec
	p.code = ""
	p.gen++
	*outGen = p.gen

	pad, _ := hex.DecodeString(bridgeMAC(key, "pair-wrap", origin, instanceID, serverNonce, clientNonce))
	wrappedBytes := make([]byte, bridgeSecretSize)
	for i := range wrappedBytes {
		wrappedBytes[i] = secret[i] ^ pad[i]
	}
	return base64.RawURLEncoding.EncodeToString(wrappedBytes),
		bridgeMAC(key, "pair-server", origin, instanceID, serverNonce, clientNonce), nil
}

func (p *bridgePairing) persistLocked(rec *bridgePairingRecord) error {
	if p.path == "" {
		return nil
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return fmt.Errorf("chromeuse: save bridge pairing: %w", err)
	}
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("chromeuse: save bridge pairing: %w", err)
	}
	if err := os.Rename(tmp, p.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("chromeuse: save bridge pairing: %w", err)
	}
	return nil
}

// bridgeMAC is HMAC-SHA256 over a newline-joined, labelled transcript, hex encoded.
func bridgeMAC(key []byte, label, origin, instanceID, serverNonce, clientNonce string) string {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(bridgeMACPrefix + label + "\n" + origin + "\n" + instanceID + "\n" + serverNonce + "\n" + clientNonce))
	return hex.EncodeToString(h.Sum(nil))
}

func macEqual(want, got string) bool {
	g, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(got)))
	if err != nil {
		return false
	}
	w, _ := hex.DecodeString(want)
	return hmac.Equal(w, g)
}

func newBridgeNonce() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomPairingCode() (string, error) {
	b := make([]byte, bridgePairingCodeLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, bridgePairingCodeLen)
	for i, v := range b {
		out[i] = bridgePairingAlphabet[int(v)%len(bridgePairingAlphabet)]
	}
	return string(out), nil
}

// formatPairingCode shows the code as XXXX-XXXX; the extension strips the dash
// and upper-cases before use, so the MAC key is always the bare code.
func formatPairingCode(code string) string {
	if len(code) != bridgePairingCodeLen {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// validExtensionOrigin accepts chrome-extension://<32 chars a-p>, the only
// form Chrome uses for extension IDs.
func validExtensionOrigin(origin string) bool {
	id, ok := strings.CutPrefix(origin, "chrome-extension://")
	if !ok || len(id) != 32 {
		return false
	}
	for _, r := range id {
		if r < 'a' || r > 'p' {
			return false
		}
	}
	return true
}

// validBridgeToken accepts 16..128 base64url characters (instance IDs and nonces).
func validBridgeToken(s string) bool {
	if len(s) < 16 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
