package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const maxMessageBytes = 16 << 20 // 16 MiB total message limit

// Frame opcodes per RFC 6455.
const (
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA
)

// Conn wraps a WebSocket connection for concurrent reads and writes.
type Conn struct {
	netConn  net.Conn
	br       *bufio.Reader
	isClient bool
	writeMu  sync.Mutex
	closeMu  sync.Mutex
	closed   bool
}

// Upgrade performs an RFC 6455 WebSocket handshake on an incoming HTTP request.
func Upgrade(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	return UpgradeChecked(w, r, nil)
}

// UpgradeChecked performs an RFC 6455 WebSocket handshake after validating Origin if checkOrigin is non-nil.
func UpgradeChecked(w http.ResponseWriter, r *http.Request, checkOrigin func(*http.Request) bool) (*Conn, error) {
	if checkOrigin != nil && !checkOrigin(r) {
		return nil, errors.New("websocket origin rejected")
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return nil, errors.New("missing websocket upgrade headers")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("http.ResponseWriter does not implement Hijacker")
	}
	netConn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}

	accept := computeAcceptKey(key)
	resp := fmt.Sprintf(
		"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		accept,
	)
	if _, err := rw.WriteString(resp); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = netConn.Close()
		return nil, err
	}

	return &Conn{
		netConn:  netConn,
		br:       rw.Reader,
		isClient: false,
	}, nil
}

// Dial connects as a WebSocket client (supports ws:// and wss:// with optional InsecureSkipVerify).
func Dial(ctx context.Context, rawURL string, insecureTLS bool) (*Conn, error) {
	var tlsCfg *tls.Config
	if insecureTLS {
		tlsCfg = &tls.Config{InsecureSkipVerify: true}
	}
	return DialTLS(ctx, rawURL, tlsCfg)
}

// DialTLS connects as a WebSocket client using an optional custom *tls.Config.
func DialTLS(ctx context.Context, rawURL string, tlsCfg *tls.Config) (*Conn, error) {
	return DialWithHeaders(ctx, rawURL, tlsCfg, nil)
}

// DialWithHeaders connects as a WebSocket client with optional TLS config and extra HTTP headers.
func DialWithHeaders(ctx context.Context, rawURL string, tlsCfg *tls.Config, headers map[string]string) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	dialer := &net.Dialer{Timeout: 8 * time.Second}
	var nc net.Conn
	if u.Scheme == "wss" {
		cfg := tlsCfg
		if cfg == nil {
			cfg = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    cfg,
		}
		nc, err = tlsDialer.DialContext(ctx, "tcp", host)
	} else {
		nc, err = dialer.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = nc.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	var extra strings.Builder
	for k, v := range headers {
		extra.WriteString(k)
		extra.WriteString(": ")
		extra.WriteString(v)
		extra.WriteString("\r\n")
	}
	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n%s\r\n",
		path, u.Host, secKey, extra.String(),
	)
	if _, err := io.WriteString(nc, req); err != nil {
		_ = nc.Close()
		return nil, err
	}

	br := bufio.NewReader(nc)
	httpReq, _ := http.NewRequest(http.MethodGet, rawURL, nil)
	resp, err := http.ReadResponse(br, httpReq)
	if err != nil {
		_ = nc.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = nc.Close()
		return nil, fmt.Errorf("websocket dial failed: HTTP %d", resp.StatusCode)
	}
	expected := computeAcceptKey(secKey)
	if strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")) != expected {
		_ = nc.Close()
		return nil, errors.New("invalid Sec-WebSocket-Accept from server")
	}

	return &Conn{
		netConn:  nc,
		br:       br,
		isClient: true,
	}, nil
}

// RemoteAddr returns the underlying peer network address.
func (c *Conn) RemoteAddr() net.Addr {
	return c.netConn.RemoteAddr()
}

// SetReadDeadline sets the read deadline on the underlying connection.
func (c *Conn) SetReadDeadline(t time.Time) error {
	return c.netConn.SetReadDeadline(t)
}

// ReadMessage reads a complete WebSocket text/binary message, handling fragmentation and control frames.
func (c *Conn) ReadMessage() (byte, []byte, error) {
	var msgOp byte
	var full []byte
	inFragment := false

	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}

		switch op {
		case OpPing:
			_ = c.writeFrame(OpPong, payload)
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.writeFrame(OpClose, nil)
			return OpClose, payload, io.EOF
		case OpText, OpBinary:
			if inFragment {
				return 0, nil, errors.New("unexpected data frame during fragmented message")
			}
			msgOp = op
			inFragment = !fin
			if len(payload) > maxMessageBytes {
				return 0, nil, errors.New("websocket message exceeds 16MB limit")
			}
			full = append(full, payload...)
		case OpContinuation:
			if !inFragment {
				return 0, nil, errors.New("unexpected continuation frame")
			}
			if len(full)+len(payload) > maxMessageBytes {
				return 0, nil, errors.New("websocket message exceeds 16MB limit")
			}
			full = append(full, payload...)
			inFragment = !fin
		default:
			return 0, nil, fmt.Errorf("unsupported websocket opcode 0x%x", op)
		}

		if fin {
			return msgOp, full, nil
		}
	}
}

// WriteText sends a UTF-8 text WebSocket message.
func (c *Conn) WriteText(data []byte) error {
	return c.writeFrame(OpText, data)
}

// WriteBinary sends a binary WebSocket message.
func (c *Conn) WriteBinary(data []byte) error {
	return c.writeFrame(OpBinary, data)
}

// WriteJSON marshals v as JSON and sends it as a text message.
func (c *Conn) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteText(b)
}

// WritePing sends a ping control frame.
func (c *Conn) WritePing() error {
	return c.writeFrame(OpPing, nil)
}

// Close sends a close frame and closes the underlying TCP connection.
func (c *Conn) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	c.closeMu.Unlock()

	_ = c.writeFrame(OpClose, nil)
	return c.netConn.Close()
}

func (c *Conn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = (hdr[0] & 0x80) != 0
	op = hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7F)

	if !c.isClient && !masked {
		return false, 0, nil, errors.New("unmasked client websocket frame")
	}
	if op >= 0x8 && (!fin || length > 125) {
		return false, 0, nil, errors.New("invalid websocket control frame")
	}

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}

	if length > 16<<20 {
		return false, 0, nil, errors.New("websocket frame exceeds 16MB limit")
	}

	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload = make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}
	}

	return fin, op, payload, nil
}

func (c *Conn) writeFrame(op byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	header := make([]byte, 0, 14)
	header = append(header, 0x80|op)

	maskBit := byte(0)
	if c.isClient {
		maskBit = 0x80
	}

	n := len(payload)
	switch {
	case n < 126:
		header = append(header, maskBit|byte(n))
	case n <= 65535:
		header = append(header, maskBit|126)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		header = append(header, ext[:]...)
	default:
		header = append(header, maskBit|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		header = append(header, ext[:]...)
	}

	out := make([]byte, len(header)+n)
	if c.isClient {
		var maskKey [4]byte
		_, _ = rand.Read(maskKey[:])
		header = append(header, maskKey[:]...)
		out = make([]byte, len(header)+n)
		copy(out, header)
		for i := 0; i < n; i++ {
			out[len(header)+i] = payload[i] ^ maskKey[i%4]
		}
	} else {
		copy(out, header)
		copy(out[len(header):], payload)
	}

	_ = c.netConn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.netConn.Write(out)
	return err
}

func computeAcceptKey(key string) string {
	h := sha1.New()
	h.Write([]byte(key))
	h.Write([]byte(wsGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func headerContainsToken(h http.Header, name, token string) bool {
	for _, val := range h.Values(name) {
		for _, part := range strings.Split(val, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}
