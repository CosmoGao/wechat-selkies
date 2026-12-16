package main

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func computeWebSocketAccept(key string) string {
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

func TestWebSocketAuthAndFullDuplexProxy(t *testing.T) {
	t.Parallel()

	var (
		mu              sync.Mutex
		capturedHeaders http.Header
		capturedHost    string
	)

	// Raw RFC 6455 echo upstream simulating Selkies /api/ws.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		capturedHeaders = r.Header.Clone()
		capturedHost = r.Host
		mu.Unlock()

		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "expected websocket upgrade", http.StatusBadRequest)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		accept := computeWebSocketAccept(key)
		proto := r.Header.Get("Sec-WebSocket-Protocol")

		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		resp := "HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\n" +
			"Connection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + accept + "\r\n"
		if proto != "" {
			resp += "Sec-WebSocket-Protocol: " + proto + "\r\n"
		}
		resp += "\r\n"
		if _, err := rw.WriteString(resp); err != nil {
			return
		}
		if err := rw.Flush(); err != nil {
			return
		}

		// Read one masked client text frame and echo back an unmasked server text frame.
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(rw, hdr); err != nil {
			return
		}
		masked := (hdr[1] & 0x80) != 0
		payloadLen := int(hdr[1] & 0x7f)
		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(rw, maskKey[:]); err != nil {
				return
			}
		}
		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(rw, payload); err != nil {
			return
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}

		reply := append([]byte("echo:"), payload...)
		frame := append([]byte{0x81, byte(len(reply))}, reply...)
		_, _ = rw.Write(frame)
		_ = rw.Flush()
	}))
	defer upstream.Close()

	cfg := &Config{
		FeishuAppID:        "cli_ws_test",
		FeishuAppSecret:    "ws_app_secret",
		AllowedOpenIDs:     map[string]struct{}{"ou_ws": {}},
		FeishuOAuthBaseURL: "https://accounts.feishu.cn",
		FeishuAPIBaseURL:   "https://open.feishu.cn",
		FeishuTokenURL:     "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
		SessionSecret:      []byte("0123456789abcdef0123456789abcdef"),
		SessionTTL:         time.Hour,
		Username:           "abc",
		InternalUser:       "abc",
		InternalPassword:   "internal_ws_secret_pw",
		UpstreamURL:        upstream.URL,
	}

	var logBuf bytes.Buffer
	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(&logBuf, "", 0)})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	gwServer := httptest.NewServer(gw)
	defer gwServer.Close()

	addr := strings.TrimPrefix(gwServer.URL, "http://")

	// 1. Unauthenticated WebSocket upgrade must return 401 (never 302).
	t.Run("unauthenticated websocket returns 401", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		req := "GET /api/ws HTTP/1.1\r\n" +
			"Host: wechat.example.com:3000\r\n" +
			"Origin: https://wechat.example.com:3000\r\n" +
			"Upgrade: websocket\r\n" +
			"Connection: Upgrade\r\n" +
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
			"Sec-WebSocket-Version: 13\r\n" +
			"Sec-WebSocket-Protocol: selkies\r\n" +
			"Accept: text/html\r\n\r\n"
		if _, err := conn.Write([]byte(req)); err != nil {
			t.Fatalf("write: %v", err)
		}
		br := bufio.NewReader(conn)
		statusLine, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read status: %v", err)
		}
		if !strings.Contains(statusLine, "401") {
			t.Fatalf("expected 401 for unauthenticated WebSocket, got %q", statusLine)
		}
	})

	// 2. Authenticated WebSocket upgrade must return 101, exchange bidirectional messages,
	// preserve Host/Origin/Sec-WebSocket-Protocol/selkies_socket, inject internal Basic Auth,
	// and strip gateway cookies & client Authorization.
	t.Run("authenticated websocket 101 full-duplex proxy", func(t *testing.T) {
		sessionToken, err := gw.signer.SignSession(SessionPayload{
			Sub:        "ou_ws",
			AuthMethod: "feishu",
			IssuedAt:   time.Now().Unix(),
			ExpiresAt:  time.Now().Add(time.Hour).Unix(),
		})
		if err != nil {
			t.Fatalf("SignSession: %v", err)
		}

		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		wsKey := "dGhlIHNhbXBsZSBub25jZQ=="
		req := fmt.Sprintf("GET /api/ws HTTP/1.1\r\n"+
			"Host: wechat.example.com:3000\r\n"+
			"Origin: https://wechat.example.com:3000\r\n"+
			"Sec-Fetch-Site: same-origin\r\n"+
			"X-Forwarded-Proto: https\r\n"+
			"X-Forwarded-Host: wechat.example.com\r\n"+
			"X-Forwarded-For: 203.0.113.9\r\n"+
			"Authorization: Bearer client_should_be_stripped\r\n"+
			"Cookie: %s=%s; selkies_socket=controller.99999.sig; %s=stale_oauth_val\r\n"+
			"Upgrade: websocket\r\n"+
			"Connection: Upgrade\r\n"+
			"Sec-WebSocket-Key: %s\r\n"+
			"Sec-WebSocket-Version: 13\r\n"+
			"Sec-WebSocket-Protocol: selkies\r\n\r\n",
			SessionCookieName, sessionToken, OAuthCookieName, wsKey)
		if _, err := conn.Write([]byte(req)); err != nil {
			t.Fatalf("write handshake: %v", err)
		}

		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("read handshake response: %v", err)
		}
		if resp.StatusCode != http.StatusSwitchingProtocols {
			t.Fatalf("expected 101 Switching Protocols, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Sec-WebSocket-Accept"); got != computeWebSocketAccept(wsKey) {
			t.Fatalf("unexpected Sec-WebSocket-Accept: %q", got)
		}
		if got := resp.Header.Get("Sec-WebSocket-Protocol"); got != "selkies" {
			t.Fatalf("expected Sec-WebSocket-Protocol=selkies, got %q", got)
		}

		// Send masked client WebSocket text frame "hello-selkies".
		msg := []byte("hello-selkies")
		mask := [4]byte{0x12, 0x34, 0x56, 0x78}
		frame := make([]byte, 0, 2+4+len(msg))
		frame = append(frame, 0x81, byte(0x80|len(msg)))
		frame = append(frame, mask[:]...)
		for i, b := range msg {
			frame = append(frame, b^mask[i%4])
		}
		if _, err := conn.Write(frame); err != nil {
			t.Fatalf("write WS frame: %v", err)
		}

		// Read server echo frame.
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(br, hdr); err != nil {
			t.Fatalf("read echo header: %v", err)
		}
		if hdr[0] != 0x81 {
			t.Fatalf("expected text frame opcode 0x81, got 0x%x", hdr[0])
		}
		echoLen := int(hdr[1] & 0x7f)
		echoBody := make([]byte, echoLen)
		if _, err := io.ReadFull(br, echoBody); err != nil {
			t.Fatalf("read echo payload: %v", err)
		}
		if string(echoBody) != "echo:hello-selkies" {
			t.Fatalf("expected echo:hello-selkies, got %q", string(echoBody))
		}

		// Verify upstream saw exact headers and stripped gateway secrets/cookies.
		mu.Lock()
		h := capturedHeaders
		host := capturedHost
		mu.Unlock()

		if host != "wechat.example.com:3000" {
			t.Fatalf("expected preserved Host wechat.example.com:3000, got %q", host)
		}
		if got := h.Get("Origin"); got != "https://wechat.example.com:3000" {
			t.Fatalf("expected preserved Origin, got %q", got)
		}
		if got := h.Get("Sec-WebSocket-Protocol"); got != "selkies" {
			t.Fatalf("expected preserved Sec-WebSocket-Protocol, got %q", got)
		}
		if got := h.Get("Sec-Fetch-Site"); got != "same-origin" {
			t.Fatalf("expected preserved Sec-Fetch-Site, got %q", got)
		}
		if got := h.Get("X-Forwarded-Proto"); got != "https" {
			t.Fatalf("expected preserved X-Forwarded-Proto=https, got %q", got)
		}
		if got := h.Get("X-Forwarded-Host"); got != "wechat.example.com" {
			t.Fatalf("expected preserved X-Forwarded-Host=wechat.example.com, got %q", got)
		}
		if got := h.Get("X-Forwarded-For"); !strings.Contains(got, "203.0.113.9") {
			t.Fatalf("expected X-Forwarded-For to retain 203.0.113.9, got %q", got)
		}
		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("abc:internal_ws_secret_pw"))
		if got := h.Get("Authorization"); got != wantAuth {
			t.Fatalf("expected internal Basic Auth %q, got %q", wantAuth, got)
		}
		cookieHdr := h.Get("Cookie")
		if strings.Contains(cookieHdr, SessionCookieName) || strings.Contains(cookieHdr, OAuthCookieName) {
			t.Fatalf("gateway cookies leaked to upstream: %q", cookieHdr)
		}
		if !strings.Contains(cookieHdr, "selkies_socket=controller.99999.sig") {
			t.Fatalf("expected selkies_socket cookie to be preserved, got %q", cookieHdr)
		}
	})
}
