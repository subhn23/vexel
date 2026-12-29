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
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"vexel/internal/ws"
)

const (
	defaultSSAPPort = 3001
	requestTimeout  = 8 * time.Second
	pairTimeout     = 30 * time.Second
)

var (
	errCertMismatch = errors.New("ssap tls certificate fingerprint mismatch")

	// ErrNotPaired means the TV wants someone to accept a pairing prompt on screen.
	ErrNotPaired = errors.New("TV is not paired; pair it from the remote and accept the prompt on the TV")
)

// RequestError is a refusal sent by the TV itself: the connection still works.
type RequestError struct{ Message string }

func (e *RequestError) Error() string {
	if strings.HasPrefix(e.Message, "401") {
		return "TV refused: " + e.Message + " (pair the TV again to grant this permission)"
	}
	return "TV refused: " + e.Message
}

type ssapMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	URI     string          `json:"uri,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// permissions asked for when pairing. A TV grants them once, so a TV paired
// before an entry was added must be paired again to use it.
var permissions = []string{
	"LAUNCH", "LAUNCH_WEBAPP", "APP_TO_APP", "CLOSE", "TEST_OPEN", "TEST_PROTECTED",
	"CONTROL_POWER", "CONTROL_AUDIO", "CONTROL_DISPLAY", "CONTROL_TV_SCREEN",
	"CONTROL_INPUT_TV", "CONTROL_INPUT_JOYSTICK", "CONTROL_INPUT_TEXT",
	"CONTROL_INPUT_MEDIA_PLAYBACK", "CONTROL_MOUSE_AND_KEYBOARD",
	"READ_APP_STATUS", "READ_INSTALLED_APPS", "READ_RUNNING_APPS",
	"READ_INPUT_DEVICE_LIST", "READ_TV_CHANNEL_LIST", "READ_CURRENT_CHANNEL",
	"READ_NETWORK_STATE", "READ_POWER_STATE", "READ_SETTINGS",
	"WRITE_NOTIFICATION_TOAST",
}

// Options configures a connection to a TV.
type Options struct {
	ClientKey         string
	PinnedFingerprint string // empty trusts the certificate seen first
	AllowInsecureWS   bool
	NoPrompt          bool // fail with ErrNotPaired instead of waiting for someone at the TV
	Port              int  // 0 means 3001
}

// Session is a paired SSAP connection. Its methods are safe for concurrent use.
type Session struct {
	ClientKey      string // current pairing key, possibly just issued
	TLSFingerprint string // SHA-256 of the TV's certificate; empty over plain ws

	ip      string
	port    string
	tlsCfg  *tls.Config
	conn    *ws.Conn
	pointer *ws.Conn
	mu      sync.Mutex
	nextID  int
}

// Connect opens an SSAP connection and registers with the TV.
func Connect(ctx context.Context, ip string, opts Options) (*Session, error) {
	s := &Session{ip: ip, port: strconv.Itoa(defaultSSAPPort)}
	if opts.Port != 0 {
		s.port = strconv.Itoa(opts.Port)
	}
	if err := s.dial(ctx, opts); err != nil {
		return nil, err
	}
	if err := s.register(ctx, opts); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Session) dial(ctx context.Context, opts Options) error {
	s.tlsCfg = &tls.Config{
		InsecureSkipVerify: true, // LG TVs use self-signed certificates; the fingerprint is pinned below instead.
		MinVersion:         tls.VersionTLS12,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("ssap peer presented no certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			seen := hex.EncodeToString(sum[:])
			pinned := opts.PinnedFingerprint
			if pinned == "" {
				pinned = s.TLSFingerprint // later sockets must be the same TV
			}
			if pinned != "" && !strings.EqualFold(pinned, seen) {
				return fmt.Errorf("%w: expected %s got %s", errCertMismatch, pinned, seen)
			}
			s.TLSFingerprint = seen
			return nil
		},
	}

	conn, err := ws.DialTLS(ctx, "wss://"+net.JoinHostPort(s.ip, s.port), s.tlsCfg)
	if err == nil {
		s.conn = conn
		return nil
	}
	// Never downgrade to plaintext if TLS certificate pinning explicitly failed.
	if errors.Is(err, errCertMismatch) || !opts.AllowInsecureWS {
		return fmt.Errorf("cannot reach TV at %s:%s: %w", s.ip, s.port, err)
	}
	conn, err2 := ws.Dial(ctx, "ws://"+net.JoinHostPort(s.ip, "3000"), false)
	if err2 != nil {
		return fmt.Errorf("cannot reach TV at %s:%s (%v) or port 3000 (%w)", s.ip, s.port, err, err2)
	}
	s.conn = conn
	s.TLSFingerprint = ""
	return nil
}

func (s *Session) register(ctx context.Context, opts Options) error {
	payload := map[string]any{
		"forcePairing": false,
		"pairingType":  "PROMPT",
		"manifest": map[string]any{
			"manifestVersion": 1,
			"appVersion":      "1.1.0",
			"permissions":     permissions,
		},
	}
	if opts.ClientKey != "" {
		payload["client-key"] = opts.ClientKey
	}
	raw, _ := json.Marshal(payload)
	if err := s.conn.WriteJSON(ssapMessage{ID: "register_0", Type: "register", Payload: raw}); err != nil {
		return err
	}

	_ = s.conn.SetReadDeadline(deadline(ctx, pairTimeout))
	for {
		msg, err := s.read()
		if err != nil {
			return fmt.Errorf("pairing was not accepted on the TV in time: %w", err)
		}
		var p struct {
			ClientKey   string `json:"client-key"`
			PairingType string `json:"pairingType"`
		}
		_ = json.Unmarshal(msg.Payload, &p)
		switch {
		case msg.Type == "error":
			return &RequestError{msg.Error}
		case msg.Type == "registered":
			s.ClientKey = opts.ClientKey
			if p.ClientKey != "" {
				s.ClientKey = p.ClientKey
			}
			return nil
		case p.PairingType != "" && opts.NoPrompt:
			return ErrNotPaired
		}
	}
}

// read returns the next well-formed message.
func (s *Session) read() (ssapMessage, error) {
	for {
		_, raw, err := s.conn.ReadMessage()
		if err != nil {
			return ssapMessage{}, err
		}
		var msg ssapMessage
		if json.Unmarshal(raw, &msg) == nil {
			return msg, nil
		}
	}
}

// Request sends one SSAP request ("audio/getVolume") and decodes the reply into
// out, which may be nil. A *RequestError means the TV answered but refused.
func (s *Session) Request(ctx context.Context, uri string, payload, out any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.request(ctx, uri, payload, out)
}

func (s *Session) request(ctx context.Context, uri string, payload, out any) error {
	if payload == nil {
		payload = struct{}{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.nextID++
	id := "cmd_" + strconv.Itoa(s.nextID)
	if err := s.conn.WriteJSON(ssapMessage{ID: id, Type: "request", URI: "ssap://" + uri, Payload: body}); err != nil {
		return err
	}
	_ = s.conn.SetReadDeadline(deadline(ctx, requestTimeout))
	for {
		msg, err := s.read()
		if err != nil {
			return fmt.Errorf("no reply from TV: %w", err)
		}
		if msg.ID != id {
			continue
		}
		if msg.Type == "error" {
			return &RequestError{msg.Error}
		}
		var status struct {
			ReturnValue *bool  `json:"returnValue"`
			ErrorText   string `json:"errorText"`
		}
		_ = json.Unmarshal(msg.Payload, &status)
		if status.ReturnValue != nil && !*status.ReturnValue {
			return &RequestError{status.ErrorText}
		}
		if out == nil || len(msg.Payload) == 0 {
			return nil
		}
		return json.Unmarshal(msg.Payload, out)
	}
}

// Button presses one remote-control key; see IsButton for the accepted names.
func (s *Session) Button(ctx context.Context, name string) error {
	if !IsButton(name) {
		return &RequestError{"unknown button " + name}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pointer == nil {
		if err := s.openPointer(ctx); err != nil {
			return err
		}
	}
	return s.pointer.WriteText([]byte("type:button\nname:" + name + "\n\n"))
}

func (s *Session) openPointer(ctx context.Context) error {
	var res struct {
		SocketPath string `json:"socketPath"`
	}
	if err := s.request(ctx, "com.webos.service.networkinput/getPointerInputSocket", nil, &res); err != nil {
		return err
	}
	u, err := url.Parse(res.SocketPath)
	if err != nil || (u.Scheme != "wss" && u.Scheme != "ws") {
		return errors.New("TV returned an unusable remote-control address")
	}
	// Only the path is taken from the reply: it must not send us to another host.
	port := "3000"
	if u.Scheme == "wss" {
		port = s.port
	}
	u.Host = net.JoinHostPort(s.ip, port)
	s.pointer, err = ws.DialTLS(ctx, u.String(), s.tlsCfg)
	return err
}

// Close ends the connection.
func (s *Session) Close() {
	if s.pointer != nil {
		_ = s.pointer.Close()
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
}

func deadline(ctx context.Context, max time.Duration) time.Time {
	d := time.Now().Add(max)
	if cd, ok := ctx.Deadline(); ok && cd.Before(d) {
		return cd
	}
	return d
}

// Reachable reports whether the TV accepts control connections.
func Reachable(ctx context.Context, ip string, port int) bool {
	if port == 0 {
		port = defaultSSAPPort
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
