package lg

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"vexel/internal/ws"
)

var errCertMismatch = errors.New("ssap tls certificate fingerprint mismatch")

type ssapMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	URI     string          `json:"uri,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type ssapRegisterResponsePayload struct {
	ClientKey   string `json:"client-key"`
	PairingType string `json:"pairingType"`
}

// SSAPOptions configures TLS pinning and fallback behavior for SSAP connections.
type SSAPOptions struct {
	PinnedFingerprint string
	AllowInsecureWS   bool
}

// SSAPResult holds the outcome of an SSAP command, any newly issued client-key,
// and the leaf TLS certificate SHA-256 fingerprint observed on wss://:3001.
type SSAPResult struct {
	ClientKey      string
	TLSFingerprint string
	Response       json.RawMessage
}

// SendSSAPCommand connects to an LG webOS TV over SSAP (wss://:3001 with TOFU pinning),
// registers/pairs, and executes a single SSAP request URI.
func SendSSAPCommand(ctx context.Context, ip, clientKey, uri string, payload any, opts SSAPOptions) (SSAPResult, error) {
	conn, observedFP, err := dialSSAP(ctx, ip, opts)
	if err != nil {
		return SSAPResult{}, err
	}
	defer conn.Close()

	regPayload := map[string]any{
		"forcePairing": false,
		"pairingType":  "PROMPT",
		"manifest": map[string]any{
			"manifestVersion": 1,
			"appVersion":      "1.0.0",
			"permissions": []string{
				"LAUNCH",
				"LAUNCH_WEBAPP",
				"APP_TO_APP",
				"CLOSE",
				"TEST_OPEN",
				"CONTROL_POWER",
				"CONTROL_AUDIO",
				"CONTROL_DISPLAY",
				"CONTROL_INPUT_MEDIA_PLAYBACK",
				"READ_INSTALLED_APPS",
				"READ_RUNNING_APPS",
				"WRITE_NOTIFICATION_TOAST",
			},
		},
	}
	if clientKey != "" {
		regPayload["client-key"] = clientKey
	}

	regBytes, _ := json.Marshal(regPayload)
	if err := conn.WriteJSON(ssapMessage{
		ID:      "register_0",
		Type:    "register",
		Payload: regBytes,
	}); err != nil {
		return SSAPResult{}, err
	}

	// Wait for registration confirmation (may prompt user on consumer TVs the very first time).
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	issuedKey := clientKey
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return SSAPResult{}, fmt.Errorf("ssap register read: %w", err)
		}
		var msg ssapMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.Type == "error" {
			return SSAPResult{}, fmt.Errorf("ssap register error: %s", msg.Error)
		}
		if msg.Type == "registered" {
			var rp ssapRegisterResponsePayload
			_ = json.Unmarshal(msg.Payload, &rp)
			if rp.ClientKey != "" {
				issuedKey = rp.ClientKey
			}
			break
		}
	}

	if uri == "" {
		return SSAPResult{ClientKey: issuedKey, TLSFingerprint: observedFP}, nil
	}

	reqBytes, _ := json.Marshal(payload)
	if payload == nil {
		reqBytes = json.RawMessage("{}")
	}
	if err := conn.WriteJSON(ssapMessage{
		ID:      "cmd_1",
		Type:    "request",
		URI:     uri,
		Payload: reqBytes,
	}); err != nil {
		return SSAPResult{ClientKey: issuedKey, TLSFingerprint: observedFP}, err
	}

	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return SSAPResult{ClientKey: issuedKey, TLSFingerprint: observedFP}, fmt.Errorf("ssap command read: %w", err)
		}
		var msg ssapMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.ID != "cmd_1" {
			continue
		}
		if msg.Type == "error" {
			return SSAPResult{ClientKey: issuedKey, TLSFingerprint: observedFP}, fmt.Errorf("ssap command error: %s", msg.Error)
		}
		return SSAPResult{ClientKey: issuedKey, TLSFingerprint: observedFP, Response: msg.Payload}, nil
	}
}

func dialSSAP(ctx context.Context, ip string, opts SSAPOptions) (*ws.Conn, string, error) {
	var observedFP string
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, // LG TVs use self-signed certificates on :3001; verified via TOFU VerifyPeerCertificate below.
		MinVersion:         tls.VersionTLS12,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("ssap peer presented no certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			observedFP = hex.EncodeToString(sum[:])
			if opts.PinnedFingerprint != "" && !strings.EqualFold(opts.PinnedFingerprint, observedFP) {
				return fmt.Errorf("%w: expected %s got %s", errCertMismatch, opts.PinnedFingerprint, observedFP)
			}
			return nil
		},
	}

	conn, err := ws.DialTLS(ctx, fmt.Sprintf("wss://%s:3001", ip), tlsCfg)
	if err == nil {
		return conn, observedFP, nil
	}
	// Never downgrade to plaintext if TLS certificate pinning explicitly failed.
	if errors.Is(err, errCertMismatch) || !opts.AllowInsecureWS {
		return nil, "", fmt.Errorf("failed wss://%s:3001: %w", ip, err)
	}
	conn2, err2 := ws.Dial(ctx, fmt.Sprintf("ws://%s:3000", ip), false)
	if err2 == nil {
		return conn2, "", nil
	}
	return nil, "", fmt.Errorf("failed wss://%s:3001 (%v) and ws://%s:3000 (%w)", ip, err, ip, err2)
}

// LaunchApp launches a webOS app (custom .ipk ID or com.webos.app.browser) with optional params.
func LaunchApp(ctx context.Context, ip, clientKey, appID string, params map[string]any, opts SSAPOptions) (SSAPResult, error) {
	payload := map[string]any{"id": appID}
	if len(params) > 0 {
		payload["params"] = params
	}
	return SendSSAPCommand(ctx, ip, clientKey, "ssap://system.launcher/launch", payload, opts)
}

// TurnOff powers off an LG webOS TV via SSAP.
func TurnOff(ctx context.Context, ip, clientKey string, opts SSAPOptions) (SSAPResult, error) {
	return SendSSAPCommand(ctx, ip, clientKey, "ssap://system/turnOff", nil, opts)
}

// SetVolume sets the system volume (0-100) via SSAP.
func SetVolume(ctx context.Context, ip, clientKey string, volume int, opts SSAPOptions) (SSAPResult, error) {
	return SendSSAPCommand(ctx, ip, clientKey, "ssap://audio/setVolume", map[string]any{"volume": volume}, opts)
}

// SetMute mutes or unmutes the TV via SSAP.
func SetMute(ctx context.Context, ip, clientKey string, mute bool, opts SSAPOptions) (SSAPResult, error) {
	return SendSSAPCommand(ctx, ip, clientKey, "ssap://audio/setMute", map[string]any{"mute": mute}, opts)
}

// ShowToast displays an on-screen toast message on the TV via SSAP.
func ShowToast(ctx context.Context, ip, clientKey, message string, opts SSAPOptions) (SSAPResult, error) {
	return SendSSAPCommand(ctx, ip, clientKey, "ssap://system.notifications/createToast", map[string]any{"message": message}, opts)
}
