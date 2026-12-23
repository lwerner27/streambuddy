package config

import (
	"errors"
	"flag"
	"os"
	"strconv"
	"strings"
)

// Config holds runtime settings for the StreamBuddy SFU server.
type Config struct {
	Addr           string
	Password       string
	DevMode        bool
	PublicIP       string
	UDPMuxPort     uint16
	UDPMinPort     uint16
	UDPMaxPort     uint16
	STUNURLs       []string
	TURNURL        string
	TURNUser       string
	TURNPass       string
	WebDir         string
	TLSCert        string
	TLSKey         string
	TrustProxy     bool
	AllowedOrigins []string
	MaxClients     int
	MaxStreams     int
}

// Load parses configuration from environment variables with CLI flag overrides.
func Load() Config {
	cfg := Config{
		Addr:           envOr("STREAM_ADDR", ":8080"),
		Password:       strings.TrimSpace(os.Getenv("STREAM_PASSWORD")),
		DevMode:        envBoolOr("STREAM_DEV", false),
		PublicIP:       strings.TrimSpace(os.Getenv("STREAM_PUBLIC_IP")),
		UDPMuxPort:     uint16(envIntOr("STREAM_UDP_MUX_PORT", 50000)),
		UDPMinPort:     uint16(envIntOr("STREAM_UDP_MIN_PORT", 0)),
		UDPMaxPort:     uint16(envIntOr("STREAM_UDP_MAX_PORT", 0)),
		STUNURLs:       splitCSV(envOr("STREAM_STUN_URLS", "stun:stun.l.google.com:19302")),
		TURNURL:        strings.TrimSpace(os.Getenv("STREAM_TURN_URL")),
		TURNUser:       strings.TrimSpace(os.Getenv("STREAM_TURN_USER")),
		TURNPass:       strings.TrimSpace(os.Getenv("STREAM_TURN_PASS")),
		WebDir:         strings.TrimSpace(os.Getenv("STREAM_WEB_DIR")),
		TLSCert:        strings.TrimSpace(os.Getenv("STREAM_TLS_CERT")),
		TLSKey:         strings.TrimSpace(os.Getenv("STREAM_TLS_KEY")),
		TrustProxy:     envBoolOr("STREAM_TRUST_PROXY", false),
		AllowedOrigins: splitCSV(os.Getenv("STREAM_ALLOWED_ORIGINS")),
		MaxClients:     envIntOr("STREAM_MAX_CLIENTS", 50),
		MaxStreams:     envIntOr("STREAM_MAX_STREAMS", 10),
	}

	var stunCSV, originsCSV string
	var udpMux, udpMin, udpMax int

	flag.StringVar(&cfg.Addr, "addr", cfg.Addr, "HTTP/WebSocket listen address (e.g. :8080)")
	flag.StringVar(&cfg.Password, "password", cfg.Password, "Shared server password for friends (required outside --dev)")
	flag.BoolVar(&cfg.DevMode, "dev", cfg.DevMode, "Enable local development mode (relaxes password & origin checks)")
	flag.StringVar(&cfg.PublicIP, "public-ip", cfg.PublicIP, "Public IPv4 for NAT 1:1 WebRTC mapping (optional)")
	flag.IntVar(&udpMux, "udp-mux-port", int(cfg.UDPMuxPort), "Single multiplexed UDP port for all WebRTC media (0 to disable)")
	flag.IntVar(&udpMin, "udp-min-port", int(cfg.UDPMinPort), "Minimum ephemeral UDP port (used when udp-mux-port is 0)")
	flag.IntVar(&udpMax, "udp-max-port", int(cfg.UDPMaxPort), "Maximum ephemeral UDP port (used when udp-mux-port is 0)")
	flag.StringVar(&stunCSV, "stun", strings.Join(cfg.STUNURLs, ","), "Comma-separated STUN server URLs for clients")
	flag.StringVar(&cfg.TURNURL, "turn", cfg.TURNURL, "Optional TURN server URL")
	flag.StringVar(&cfg.TURNUser, "turn-user", cfg.TURNUser, "Optional TURN username")
	flag.StringVar(&cfg.TURNPass, "turn-pass", cfg.TURNPass, "Optional TURN credential")
	flag.StringVar(&cfg.WebDir, "web-dir", cfg.WebDir, "Optional directory of static web client files to serve")
	flag.StringVar(&cfg.TLSCert, "tls-cert", cfg.TLSCert, "Optional TLS certificate PEM file")
	flag.StringVar(&cfg.TLSKey, "tls-key", cfg.TLSKey, "Optional TLS private key PEM file")
	flag.BoolVar(&cfg.TrustProxy, "trust-proxy", cfg.TrustProxy, "Trust X-Real-IP / X-Forwarded-For from a reverse proxy for rate limiting")
	flag.StringVar(&originsCSV, "allowed-origins", strings.Join(cfg.AllowedOrigins, ","), "Optional comma-separated extra allowed WebSocket origins")
	flag.IntVar(&cfg.MaxClients, "max-clients", cfg.MaxClients, "Maximum concurrent WebSocket connections")
	flag.IntVar(&cfg.MaxStreams, "max-streams", cfg.MaxStreams, "Maximum concurrent live streams")
	flag.Parse()

	if udpMux >= 0 && udpMux <= 65535 {
		cfg.UDPMuxPort = uint16(udpMux)
	}
	if udpMin >= 0 && udpMin <= 65535 {
		cfg.UDPMinPort = uint16(udpMin)
	}
	if udpMax >= 0 && udpMax <= 65535 {
		cfg.UDPMaxPort = uint16(udpMax)
	}
	cfg.STUNURLs = splitCSV(stunCSV)
	cfg.AllowedOrigins = splitCSV(originsCSV)

	if cfg.DevMode && cfg.Password == "" {
		cfg.Password = "friends"
	}
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = 50
	}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = 10
	}

	return cfg
}

// Validate enforces baseline security invariants before the server starts listening.
func (c Config) Validate() error {
	if c.DevMode {
		if c.Password == "" {
			return errors.New("password must not be empty")
		}
		return nil
	}
	if c.Password == "" {
		return errors.New("STREAM_PASSWORD (or --password) is required; pass --dev only for local testing")
	}
	lower := strings.ToLower(c.Password)
	if lower == "friends" || lower == "change-me-to-something-secret" || lower == "password" {
		return errors.New("refusing to start with an insecure placeholder password; set a unique STREAM_PASSWORD")
	}
	if len(c.Password) < 8 {
		return errors.New("STREAM_PASSWORD must be at least 8 characters long")
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envBoolOr(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
