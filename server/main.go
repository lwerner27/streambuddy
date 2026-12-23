package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"streambuddy/server/internal/config"
	"streambuddy/server/internal/sfu"
)

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy",
			"default-src 'self'; connect-src 'self' ws: wss:; media-src 'self' blob:; style-src 'self'; script-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		next.ServeHTTP(w, r)
	})
}

func main() {
	cfg := config.Load()

	if err := cfg.Validate(); err != nil {
		log.Fatalf("[server] invalid configuration: %v", err)
	}
	if cfg.DevMode {
		log.Println("[server] WARNING: running in --dev mode (relaxed password & origin checks)")
	}

	hub, err := sfu.NewHub(cfg)
	if err != nil {
		log.Fatalf("[server] failed to initialize SFU hub: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", hub.ServeWS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "ok",
		})
	})

	if cfg.WebDir != "" {
		log.Printf("[server] serving static web client from %s", cfg.WebDir)
		mux.Handle("/", http.FileServer(http.Dir(cfg.WebDir)))
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("StreamBuddy SFU server is running.\nConnect with the StreamBuddy desktop client via /ws.\n"))
		})
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if cfg.UDPMuxPort > 0 {
			log.Printf("[server] listening on %s (single UDP mux port %d)", cfg.Addr, cfg.UDPMuxPort)
		} else if cfg.UDPMinPort > 0 && cfg.UDPMaxPort >= cfg.UDPMinPort {
			log.Printf("[server] listening on %s (UDP media ports %d-%d)", cfg.Addr, cfg.UDPMinPort, cfg.UDPMaxPort)
		} else {
			log.Printf("[server] listening on %s (ephemeral UDP ports)", cfg.Addr)
		}
		if cfg.PublicIP != "" {
			log.Printf("[server] advertising public IP %s alongside LAN host candidates", cfg.PublicIP)
		}
		var serveErr error
		if cfg.TLSCert != "" && cfg.TLSKey != "" {
			serveErr = srv.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			serveErr = srv.ListenAndServe()
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			log.Fatalf("[server] HTTP server error: %v", serveErr)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	log.Println("[server] shutting down...")
	hub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
