package sfu_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"streambuddy/server/internal/config"
	"streambuddy/server/internal/protocol"
	"streambuddy/server/internal/sfu"
)

func TestSecurityAuthDisconnectAndRateLimit(t *testing.T) {
	hub, err := sfu.NewHub(config.Config{
		Password:   "super-secret-pass",
		MaxClients: 10,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer hub.Close()

	srv := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 5 failed attempts should each return an error AND close the socket immediately.
	for i := 0; i < 5; i++ {
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("attempt %d dial: %v", i+1, err)
		}
		if err := conn.WriteJSON(protocol.Envelope{
			Type:     "auth",
			Name:     "Attacker",
			Password: "wrong-password",
		}); err != nil {
			t.Fatalf("attempt %d write: %v", i+1, err)
		}

		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			t.Fatalf("attempt %d read error msg: %v", i+1, err)
		}
		if env.Type != "error" {
			t.Fatalf("attempt %d expected error envelope, got %+v", i+1, env)
		}

		// Server must close socket right after failed auth.
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err := conn.ReadMessage(); err == nil {
			t.Fatalf("attempt %d expected socket to be closed after failed auth", i+1)
		}
		_ = conn.Close()
	}

	// 6th attempt from the same IP must be rejected before upgrade with HTTP 429.
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatalf("expected HTTP 429 lockout on 6th attempt")
	}
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests, got resp=%v err=%v", resp, err)
	}
}

func TestSecurityOriginCheckAndMaxClients(t *testing.T) {
	hub, err := sfu.NewHub(config.Config{
		Password:       "super-secret-pass",
		MaxClients:     1,
		AllowedOrigins: []string{"https://trusted.example"},
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer hub.Close()

	srv := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 1. Untrusted cross-origin must be rejected with 403 Forbidden.
	evilHeaders := http.Header{"Origin": []string{"https://evil.example"}}
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, evilHeaders)
	if err == nil {
		t.Fatalf("expected untrusted origin to be rejected")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for untrusted origin, got %v", resp)
	}

	// 2. Wails desktop origin is allowed and occupies the 1 MaxClients slot.
	wailsHeaders := http.Header{"Origin": []string{"http://wails.localhost"}}
	conn1, _, err := websocket.DefaultDialer.Dial(wsURL, wailsHeaders)
	if err != nil {
		t.Fatalf("expected wails origin to be allowed: %v", err)
	}
	defer conn1.Close()

	// 3. Second concurrent socket must be rejected with 503 Service Unavailable.
	trustedHeaders := http.Header{"Origin": []string{"https://trusted.example"}}
	_, resp2, err := websocket.DefaultDialer.Dial(wsURL, trustedHeaders)
	if err == nil {
		t.Fatalf("expected second client to hit MaxClients limit")
	}
	if resp2 == nil || resp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 Service Unavailable, got %v", resp2)
	}
}
