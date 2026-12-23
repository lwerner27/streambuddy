package sfu

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"streambuddy/server/internal/config"
	"streambuddy/server/internal/protocol"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 45 * time.Second
	pingPeriod     = 20 * time.Second
	authTimeout    = 10 * time.Second
	maxMessageSize = 256 * 1024
	maxNameRunes   = 32
	maxTitleRunes  = 64
	maxPendingICE  = 64
)

// Client represents a single connected WebSocket user.
type Client struct {
	ID       string
	Name     string
	remoteIP string

	hub  *Hub
	conn *websocket.Conn
	send chan []byte

	mu               sync.Mutex
	authed           bool
	closed           bool
	authTimer        *time.Timer
	publishStreamID  string
	watchingStreamID string
}

func (c *Client) Send(msg protocol.Envelope) {
	payload := protocol.MustMarshal(msg)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	dropped := false
	select {
	case c.send <- payload:
	default:
		dropped = true
	}
	c.mu.Unlock()

	if dropped {
		log.Printf("[sfu] dropping slow client=%s (%s)", c.ID, c.Name)
		c.Close()
	}
}

func (c *Client) clearWatching(streamID string) {
	c.mu.Lock()
	if c.watchingStreamID == streamID {
		c.watchingStreamID = ""
	}
	c.mu.Unlock()
}

func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	if c.authTimer != nil {
		c.authTimer.Stop()
		c.authTimer = nil
	}
	close(c.send)
	c.mu.Unlock()
	_ = c.conn.Close()
}

// Hub coordinates authenticated clients, live streams, and signaling messages.
type Hub struct {
	cfg        config.Config
	api        *webrtc.API
	rtcConfig  webrtc.Configuration
	iceServers []protocol.ICEServer
	muxCloser  io.Closer
	upgrader   websocket.Upgrader
	limiter    *authRateLimiter

	activeConns atomic.Int64

	mu      sync.RWMutex
	clients map[string]*Client
	streams map[string]*Stream
}

// NewHub initializes the WebRTC API and returns a ready-to-serve SFU Hub.
func NewHub(cfg config.Config) (*Hub, error) {
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = 50
	}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = 10
	}

	api, rtcCfg, protoICE, muxCloser, err := NewWebRTCAPI(cfg)
	if err != nil {
		return nil, err
	}

	h := &Hub{
		cfg:        cfg,
		api:        api,
		rtcConfig:  rtcCfg,
		iceServers: protoICE,
		muxCloser:  muxCloser,
		limiter:    newAuthRateLimiter(),
		clients:    make(map[string]*Client),
		streams:    make(map[string]*Stream),
	}

	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     h.checkOrigin,
	}

	return h, nil
}

func (h *Hub) checkOrigin(r *http.Request) bool {
	if h.cfg.DevMode {
		return true
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Native / non-browser WebSocket clients do not send an Origin header.
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Allow Wails desktop WebView origins on Windows/macOS.
	if strings.EqualFold(u.Scheme, "wails") || strings.EqualFold(u.Hostname(), "wails.localhost") {
		return true
	}

	// Allow same-host browser access (works seamlessly behind reverse proxies forwarding Host).
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}

	// Allow any explicitly configured origins.
	for _, allowed := range h.cfg.AllowedOrigins {
		if strings.EqualFold(strings.TrimRight(origin, "/"), strings.TrimRight(allowed, "/")) {
			return true
		}
	}
	return false
}

func (h *Hub) extractClientIP(r *http.Request) string {
	if h.cfg.TrustProxy {
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if ip := net.ParseIP(xri); ip != nil {
				return ip.String()
			}
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if ip := net.ParseIP(first); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// Stats returns active client and stream counts.
func (h *Hub) Stats() (clients int, streams int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients), len(h.streams)
}

// ServeWS upgrades an HTTP connection to a signaling WebSocket.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	clientIP := h.extractClientIP(r)
	if !h.limiter.Allow(clientIP) {
		http.Error(w, "too many failed authentication attempts", http.StatusTooManyRequests)
		return
	}

	if h.activeConns.Add(1) > int64(h.cfg.MaxClients) {
		h.activeConns.Add(-1)
		http.Error(w, "server connection limit reached", http.StatusServiceUnavailable)
		return
	}
	defer h.activeConns.Add(-1)

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[sfu] ws upgrade failed from %s: %v", clientIP, err)
		return
	}

	client := &Client{
		ID:       uuid.NewString(),
		remoteIP: clientIP,
		hub:      h,
		conn:     conn,
		send:     make(chan []byte, 64),
	}

	// Disconnect sockets that fail to authenticate promptly.
	client.mu.Lock()
	client.authTimer = time.AfterFunc(authTimeout, func() {
		client.mu.Lock()
		authed := client.authed
		client.mu.Unlock()
		if !authed {
			log.Printf("[sfu] closing unauthenticated client=%s ip=%s (auth timeout)", client.ID, client.remoteIP)
			client.Close()
		}
	})
	client.mu.Unlock()

	go h.writePump(client)
	h.readPump(client)
}

func (h *Hub) writePump(c *Client) {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()

	for {
		select {
		case payload, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (h *Hub) readPump(c *Client) {
	defer func() {
		h.handleDisconnect(c)
		c.Close()
	}()

	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("[sfu] client=%s ws read error: %v", c.ID, err)
			}
			return
		}

		var msg protocol.Envelope
		if err := json.Unmarshal(data, &msg); err != nil {
			c.Send(protocol.Envelope{Type: "error", Code: "bad_json", Message: "invalid JSON payload"})
			continue
		}

		if stop := h.handleMessage(c, msg); stop {
			return
		}
	}
}

// handleMessage processes one signaling frame and returns true if the socket should be closed.
func (h *Hub) handleMessage(c *Client, msg protocol.Envelope) bool {
	if msg.Type == "auth" {
		return h.handleAuth(c, msg)
	}

	c.mu.Lock()
	authed := c.authed
	c.mu.Unlock()
	if !authed {
		c.Send(protocol.Envelope{Type: "error", Code: "unauthenticated", Message: "authenticate first"})
		return true
	}

	switch msg.Type {
	case "publish_offer":
		h.handlePublishOffer(c, msg)
	case "publish_ice":
		h.handlePublishICE(c, msg)
	case "publish_stop":
		h.handlePublishStop(c)
	case "publish_update":
		h.handlePublishUpdate(c, msg)
	case "watch":
		h.handleWatch(c, msg)
	case "watch_answer":
		h.handleWatchAnswer(c, msg)
	case "watch_ice":
		h.handleWatchICE(c, msg)
	case "unwatch":
		h.handleUnwatch(c)
	default:
		c.Send(protocol.Envelope{Type: "error", Code: "unknown_type", Message: "unknown message type"})
	}
	return false
}

func (h *Hub) handleAuth(c *Client, msg protocol.Envelope) bool {
	c.mu.Lock()
	alreadyAuthed := c.authed
	c.mu.Unlock()
	if alreadyAuthed {
		return false
	}

	if !h.limiter.Allow(c.remoteIP) {
		c.Send(protocol.Envelope{
			Type:    "error",
			Code:    "rate_limited",
			Message: "too many failed attempts; try again in a few minutes",
		})
		time.Sleep(50 * time.Millisecond)
		return true
	}

	if subtle.ConstantTimeCompare([]byte(msg.Password), []byte(h.cfg.Password)) != 1 {
		locked := h.limiter.RecordFailure(c.remoteIP)
		log.Printf("[sfu] failed auth ip=%s locked=%v", c.remoteIP, locked)
		if locked {
			c.Send(protocol.Envelope{
				Type:    "error",
				Code:    "rate_limited",
				Message: "too many failed attempts; try again in a few minutes",
			})
		} else {
			c.Send(protocol.Envelope{
				Type:    "error",
				Code:    "invalid_password",
				Message: "incorrect server password",
			})
		}
		// Give writePump a brief moment to flush the error frame before closing the socket.
		time.Sleep(50 * time.Millisecond)
		return true
	}

	h.limiter.Reset(c.remoteIP)

	name := sanitizeText(msg.Name, maxNameRunes)
	if name == "" {
		name = "Friend-" + c.ID[:4]
	}

	c.mu.Lock()
	c.Name = name
	c.authed = true
	if c.authTimer != nil {
		c.authTimer.Stop()
		c.authTimer = nil
	}
	c.mu.Unlock()

	h.mu.Lock()
	h.clients[c.ID] = c
	h.mu.Unlock()

	log.Printf("[sfu] client joined id=%s name=%q ip=%s", c.ID, name, c.remoteIP)

	streams, peers := h.snapshotRoster()
	c.Send(protocol.Envelope{
		Type:       "welcome",
		ClientID:   c.ID,
		Name:       name,
		ICEServers: h.iceServers,
		Streams:    streams,
		Peers:      peers,
	})
	h.broadcastRoster()
	return false
}

func (h *Hub) handlePublishOffer(c *Client, msg protocol.Envelope) {
	if msg.SDP == "" {
		c.Send(protocol.Envelope{Type: "error", Code: "invalid_offer", Message: "missing SDP offer"})
		return
	}

	// Stop any existing broadcast by this client first.
	c.mu.Lock()
	oldStreamID := c.publishStreamID
	c.publishStreamID = ""
	c.mu.Unlock()
	if oldStreamID != "" {
		h.removeStream(oldStreamID, "publisher started a new stream")
	}

	h.mu.RLock()
	activeStreams := len(h.streams)
	h.mu.RUnlock()
	if activeStreams >= h.cfg.MaxStreams {
		c.Send(protocol.Envelope{Type: "error", Code: "stream_limit", Message: "maximum active stream limit reached"})
		return
	}

	hasAudio := false
	if msg.HasAudio != nil {
		hasAudio = *msg.HasAudio
	}

	title := sanitizeText(msg.Title, maxTitleRunes)
	streamID := uuid.NewString()
	stream, err := newStream(h, streamID, c, msg.SourceType, title, hasAudio)
	if err != nil {
		c.Send(protocol.Envelope{Type: "error", Code: "publish_failed", Message: err.Error()})
		return
	}

	answerSDP, err := stream.handleOffer(msg.SDP)
	if err != nil {
		stream.Close("offer failed")
		c.Send(protocol.Envelope{Type: "error", Code: "publish_failed", Message: err.Error()})
		return
	}

	h.mu.Lock()
	h.streams[streamID] = stream
	h.mu.Unlock()

	c.mu.Lock()
	c.publishStreamID = streamID
	c.mu.Unlock()

	log.Printf("[sfu] stream started id=%s publisher=%q source=%s title=%q",
		streamID, c.Name, stream.SourceType, stream.Title)

	c.Send(protocol.Envelope{
		Type:     "publish_answer",
		StreamID: streamID,
		SDP:      answerSDP,
	})
	h.broadcastRoster()
}

func (h *Hub) handlePublishICE(c *Client, msg protocol.Envelope) {
	if msg.Candidate == nil {
		return
	}
	c.mu.Lock()
	streamID := c.publishStreamID
	c.mu.Unlock()
	if streamID == "" {
		return
	}

	h.mu.RLock()
	stream := h.streams[streamID]
	h.mu.RUnlock()
	if stream == nil {
		return
	}

	if err := stream.addPublisherICE(*msg.Candidate); err != nil {
		log.Printf("[sfu] stream=%s add pub ICE: %v", streamID, err)
	}
}

func (h *Hub) handlePublishStop(c *Client) {
	c.mu.Lock()
	streamID := c.publishStreamID
	c.publishStreamID = ""
	c.mu.Unlock()

	if streamID != "" {
		h.removeStream(streamID, "stream stopped by host")
	}
}

func (h *Hub) handlePublishUpdate(c *Client, msg protocol.Envelope) {
	c.mu.Lock()
	streamID := c.publishStreamID
	c.mu.Unlock()
	if streamID == "" {
		return
	}

	h.mu.RLock()
	stream := h.streams[streamID]
	h.mu.RUnlock()
	if stream == nil {
		return
	}

	stream.updateAudioState(msg.HasAudio, msg.AudioMuted)
	h.broadcastRoster()
}

func (h *Hub) handleWatch(c *Client, msg protocol.Envelope) {
	// Detach from any previous stream first.
	h.handleUnwatch(c)

	h.mu.RLock()
	stream := h.streams[msg.StreamID]
	h.mu.RUnlock()
	if stream == nil {
		c.Send(protocol.Envelope{Type: "error", Code: "stream_not_found", Message: "stream is no longer live"})
		return
	}

	sub, err := stream.addSubscriber(c)
	if err != nil {
		c.Send(protocol.Envelope{Type: "error", Code: "watch_failed", Message: err.Error()})
		return
	}

	c.mu.Lock()
	c.watchingStreamID = stream.ID
	c.mu.Unlock()

	sub.SyncTracks()
	h.broadcastRoster()
}

func (h *Hub) handleWatchAnswer(c *Client, msg protocol.Envelope) {
	h.mu.RLock()
	stream := h.streams[msg.StreamID]
	h.mu.RUnlock()
	if stream == nil {
		return
	}
	sub := stream.getSubscriber(c.ID)
	if sub == nil {
		return
	}
	if err := sub.HandleAnswer(msg.SDP); err != nil {
		log.Printf("[sfu] watch answer viewer=%s stream=%s: %v", c.Name, msg.StreamID, err)
	}
}

func (h *Hub) handleWatchICE(c *Client, msg protocol.Envelope) {
	if msg.Candidate == nil {
		return
	}
	h.mu.RLock()
	stream := h.streams[msg.StreamID]
	h.mu.RUnlock()
	if stream == nil {
		return
	}
	sub := stream.getSubscriber(c.ID)
	if sub == nil {
		return
	}
	if err := sub.AddICE(*msg.Candidate); err != nil {
		log.Printf("[sfu] watch ICE viewer=%s stream=%s: %v", c.Name, msg.StreamID, err)
	}
}

func (h *Hub) handleUnwatch(c *Client) {
	c.mu.Lock()
	streamID := c.watchingStreamID
	c.watchingStreamID = ""
	c.mu.Unlock()

	if streamID == "" {
		return
	}

	h.mu.RLock()
	stream := h.streams[streamID]
	h.mu.RUnlock()
	if stream != nil {
		stream.removeSubscriber(c.ID)
	}
	h.broadcastRoster()
}

func (h *Hub) detachViewer(viewer *Client, streamID string) {
	viewer.clearWatching(streamID)
	h.mu.RLock()
	stream := h.streams[streamID]
	h.mu.RUnlock()
	if stream != nil {
		stream.removeSubscriber(viewer.ID)
	}
	h.broadcastRoster()
}

func (h *Hub) removeStream(streamID, reason string) {
	h.mu.Lock()
	stream, ok := h.streams[streamID]
	if ok {
		delete(h.streams, streamID)
	}
	var publisher *Client
	if ok {
		publisher = h.clients[stream.PublisherID]
	}
	h.mu.Unlock()

	if !ok {
		return
	}

	if publisher != nil {
		publisher.mu.Lock()
		if publisher.publishStreamID == streamID {
			publisher.publishStreamID = ""
		}
		publisher.mu.Unlock()
	}

	log.Printf("[sfu] stream ended id=%s publisher=%q reason=%q", streamID, stream.PublisherName, reason)
	stream.Close(reason)
	h.broadcastRoster()
}

func (h *Hub) handleDisconnect(c *Client) {
	c.mu.Lock()
	authed := c.authed
	pubStreamID := c.publishStreamID
	watchStreamID := c.watchingStreamID
	c.publishStreamID = ""
	c.watchingStreamID = ""
	c.mu.Unlock()

	if !authed {
		return
	}

	h.mu.Lock()
	delete(h.clients, c.ID)
	h.mu.Unlock()

	log.Printf("[sfu] client left id=%s name=%q", c.ID, c.Name)

	if watchStreamID != "" {
		h.mu.RLock()
		stream := h.streams[watchStreamID]
		h.mu.RUnlock()
		if stream != nil {
			stream.removeSubscriber(c.ID)
		}
	}

	if pubStreamID != "" {
		h.removeStream(pubStreamID, "publisher disconnected")
		return
	}

	h.broadcastRoster()
}

func (h *Hub) snapshotRoster() ([]protocol.StreamInfo, []protocol.PeerInfo) {
	h.mu.RLock()
	streams := make([]protocol.StreamInfo, 0, len(h.streams))
	for _, s := range h.streams {
		streams = append(streams, s.Info())
	}
	clients := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.RUnlock()

	sort.Slice(streams, func(i, j int) bool {
		return streams[i].StartedAt.Before(streams[j].StartedAt)
	})

	peers := make([]protocol.PeerInfo, 0, len(clients))
	for _, c := range clients {
		c.mu.Lock()
		peers = append(peers, protocol.PeerInfo{
			ID:               c.ID,
			Name:             c.Name,
			Streaming:        c.publishStreamID != "",
			WatchingStreamID: c.watchingStreamID,
		})
		c.mu.Unlock()
	}
	sort.Slice(peers, func(i, j int) bool {
		return strings.ToLower(peers[i].Name) < strings.ToLower(peers[j].Name)
	})

	return streams, peers
}

func (h *Hub) broadcastRoster() {
	streams, peers := h.snapshotRoster()
	msg := protocol.Envelope{
		Type:    "streams_update",
		Streams: streams,
		Peers:   peers,
	}

	h.mu.RLock()
	clients := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.RUnlock()

	for _, c := range clients {
		c.Send(msg)
	}
}

// Close shuts down all active streams and client sockets cleanly.
func (h *Hub) Close() {
	h.mu.Lock()
	streams := make([]*Stream, 0, len(h.streams))
	for _, s := range h.streams {
		streams = append(streams, s)
	}
	clients := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.streams = make(map[string]*Stream)
	h.clients = make(map[string]*Client)
	h.mu.Unlock()

	for _, s := range streams {
		s.Close("server shutting down")
	}
	for _, c := range clients {
		c.Close()
	}
	if h.muxCloser != nil {
		_ = h.muxCloser.Close()
	}
}

func sanitizeText(raw string, maxRunes int) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}
