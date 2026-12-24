package ws

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebSocketRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := Upgrade(w, r)
		if err != nil {
			t.Errorf("Upgrade failed: %v", err)
			return
		}
		defer conn.Close()

		for {
			op, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if op == OpText {
				if err := conn.WriteText([]byte("echo:" + string(msg))); err != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, wsURL, false)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	// Small message
	if err := client.WriteText([]byte("hello")); err != nil {
		t.Fatalf("WriteText failed: %v", err)
	}
	_, resp, err := client.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage failed: %v", err)
	}
	if string(resp) != "echo:hello" {
		t.Fatalf("unexpected echo: %q", string(resp))
	}

	// Medium (>126 bytes) message
	large := strings.Repeat("A", 1024)
	if err := client.WriteText([]byte(large)); err != nil {
		t.Fatalf("WriteText large failed: %v", err)
	}
	_, resp2, err := client.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage large failed: %v", err)
	}
	if string(resp2) != "echo:"+large {
		t.Fatalf("large payload mismatch: got len %d", len(resp2))
	}
}

func TestWebSocketProtocolGuards(t *testing.T) {
	// Server reading unmasked client frame must fail.
	unmasked := []byte{0x81, 0x05, 'h', 'e', 'l', 'l', 'o'}
	c1 := &Conn{br: bufio.NewReader(bytes.NewReader(unmasked)), isClient: false}
	if _, _, err := c1.ReadMessage(); err == nil {
		t.Fatal("expected unmasked client frame to be rejected")
	}

	// Unexpected continuation frame must fail.
	maskedCont := []byte{0x80, 0x81, 0x00, 0x00, 0x00, 0x00, 'a'}
	c2 := &Conn{br: bufio.NewReader(bytes.NewReader(maskedCont)), isClient: false}
	if _, _, err := c2.ReadMessage(); err == nil {
		t.Fatal("expected unexpected continuation frame to be rejected")
	}

	// Control frame > 125 bytes must fail.
	badPing := []byte{0x89, 0xFE, 0x00, 0x7E, 0x00, 0x00, 0x00, 0x00}
	c3 := &Conn{br: bufio.NewReader(bytes.NewReader(badPing)), isClient: false}
	if _, _, err := c3.ReadMessage(); err == nil {
		t.Fatal("expected oversized control frame to be rejected")
	}
}
