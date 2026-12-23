package sfu

import (
	"errors"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"streambuddy/server/internal/protocol"
)

// Stream represents a single publisher's live broadcast fanned out to N viewers.
type Stream struct {
	ID            string
	PublisherID   string
	PublisherName string
	SourceType    string
	Title         string
	StartedAt     time.Time

	hub   *Hub
	pubPC *webrtc.PeerConnection

	mu          sync.RWMutex
	hasAudio    bool
	audioMuted  bool
	tracks      map[string]*webrtc.TrackLocalStaticRTP // keyed by track ID
	subscribers map[string]*Subscriber                 // keyed by viewer clientID
	closed      bool
	stopCh      chan struct{}

	videoSSRC  atomic.Uint32
	lastPLINs  atomic.Int64
	pendingICE []webrtc.ICECandidateInit
	remoteSet  bool
}

func newStream(hub *Hub, id string, publisher *Client, sourceType, title string, hasAudio bool) (*Stream, error) {
	pc, err := hub.api.NewPeerConnection(hub.rtcConfig)
	if err != nil {
		return nil, err
	}

	if sourceType != "window" {
		sourceType = "desktop"
	}
	if title == "" {
		if sourceType == "window" {
			title = "Window"
		} else {
			title = "Desktop"
		}
	}

	s := &Stream{
		ID:            id,
		PublisherID:   publisher.ID,
		PublisherName: publisher.Name,
		SourceType:    sourceType,
		Title:         title,
		StartedAt:     time.Now().UTC(),
		hub:           hub,
		pubPC:         pc,
		hasAudio:      hasAudio,
		tracks:        make(map[string]*webrtc.TrackLocalStaticRTP),
		subscribers:   make(map[string]*Subscriber),
		stopCh:        make(chan struct{}),
	}

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		publisher.Send(protocol.Envelope{
			Type:      "publish_ice",
			StreamID:  s.ID,
			Candidate: &init,
		})
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		log.Printf("[sfu] stream=%s publisher=%s pc_state=%s", s.ID, s.PublisherName, state.String())
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			go hub.removeStream(s.ID, "publisher disconnected")
		}
	})

	pc.OnTrack(func(remote *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		s.handleRemoteTrack(remote)
	})

	// Periodic safety-net PLI so newly joined viewers recover even if an early PLI drops.
	go s.pliLoop()

	return s, nil
}

func (s *Stream) handleOffer(sdp string) (string, error) {
	offer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdp,
	}
	if err := s.pubPC.SetRemoteDescription(offer); err != nil {
		return "", err
	}

	s.mu.Lock()
	s.remoteSet = true
	pending := s.pendingICE
	s.pendingICE = nil
	s.mu.Unlock()

	for _, cand := range pending {
		if err := s.pubPC.AddICECandidate(cand); err != nil {
			log.Printf("[sfu] stream=%s add buffered pub ICE: %v", s.ID, err)
		}
	}

	answer, err := s.pubPC.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	if err := s.pubPC.SetLocalDescription(answer); err != nil {
		return "", err
	}

	return answer.SDP, nil
}

func (s *Stream) addPublisherICE(cand webrtc.ICECandidateInit) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	if !s.remoteSet {
		if len(s.pendingICE) < maxPendingICE {
			s.pendingICE = append(s.pendingICE, cand)
		}
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	return s.pubPC.AddICECandidate(cand)
}

func (s *Stream) handleRemoteTrack(remote *webrtc.TrackRemote) {
	codec := remote.Codec()
	log.Printf("[sfu] stream=%s received track kind=%s codec=%s id=%s ssrc=%d",
		s.ID, remote.Kind().String(), codec.MimeType, remote.ID(), remote.SSRC())

	localTrack, err := webrtc.NewTrackLocalStaticRTP(
		codec.RTPCodecCapability,
		remote.ID(),
		remote.StreamID(),
	)
	if err != nil {
		log.Printf("[sfu] stream=%s create local track failed: %v", s.ID, err)
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.tracks[localTrack.ID()] = localTrack
	if remote.Kind() == webrtc.RTPCodecTypeAudio {
		s.hasAudio = true
	}
	if remote.Kind() == webrtc.RTPCodecTypeVideo {
		s.videoSSRC.Store(uint32(remote.SSRC()))
	}
	subs := make([]*Subscriber, 0, len(s.subscribers))
	for _, sub := range s.subscribers {
		subs = append(subs, sub)
	}
	s.mu.Unlock()

	if remote.Kind() == webrtc.RTPCodecTypeAudio {
		s.hub.broadcastRoster()
	}

	// Attach newly arrived track to any subscribers that joined early.
	for _, sub := range subs {
		go sub.SyncTracks()
	}

	if remote.Kind() == webrtc.RTPCodecTypeVideo {
		s.RequestKeyframe()
	}

	// Zero-transcode RTP packet fanout loop.
	buf := make([]byte, 1500)
	for {
		n, _, readErr := remote.Read(buf)
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				log.Printf("[sfu] stream=%s track=%s read ended: %v", s.ID, remote.ID(), readErr)
			}
			return
		}
		if _, writeErr := localTrack.Write(buf[:n]); writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) {
			log.Printf("[sfu] stream=%s track=%s write err: %v", s.ID, remote.ID(), writeErr)
		}
	}
}

func (s *Stream) pliLoop() {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.mu.RLock()
			hasViewers := len(s.subscribers) > 0
			s.mu.RUnlock()
			if hasViewers {
				s.RequestKeyframe()
			}
		}
	}
}

// RequestKeyframe sends an RTCP PLI to the publisher, throttled to avoid flooding.
func (s *Stream) RequestKeyframe() {
	ssrc := s.videoSSRC.Load()
	if ssrc == 0 {
		return
	}
	now := time.Now().UnixNano()
	prev := s.lastPLINs.Load()
	if now-prev < int64(150*time.Millisecond) {
		return
	}
	if !s.lastPLINs.CompareAndSwap(prev, now) {
		return
	}

	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return
	}

	if err := s.pubPC.WriteRTCP([]rtcp.Packet{
		&rtcp.PictureLossIndication{MediaSSRC: ssrc},
	}); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		log.Printf("[sfu] stream=%s write PLI: %v", s.ID, err)
	}
}

func (s *Stream) snapshotTracks() []*webrtc.TrackLocalStaticRTP {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*webrtc.TrackLocalStaticRTP, 0, len(s.tracks))
	for _, t := range s.tracks {
		out = append(out, t)
	}
	return out
}

func (s *Stream) addSubscriber(viewer *Client) (*Subscriber, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("stream has ended")
	}
	if old, ok := s.subscribers[viewer.ID]; ok {
		delete(s.subscribers, viewer.ID)
		go old.Close()
	}
	s.mu.Unlock()

	sub, err := newSubscriber(s, viewer)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		sub.Close()
		return nil, errors.New("stream has ended")
	}
	s.subscribers[viewer.ID] = sub
	s.mu.Unlock()

	return sub, nil
}

func (s *Stream) removeSubscriber(viewerID string) {
	s.mu.Lock()
	sub, ok := s.subscribers[viewerID]
	if ok {
		delete(s.subscribers, viewerID)
	}
	s.mu.Unlock()

	if ok {
		sub.Close()
	}
}

func (s *Stream) getSubscriber(viewerID string) *Subscriber {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.subscribers[viewerID]
}

func (s *Stream) updateAudioState(hasAudio, audioMuted *bool) {
	s.mu.Lock()
	if hasAudio != nil {
		s.hasAudio = *hasAudio
	}
	if audioMuted != nil {
		s.audioMuted = *audioMuted
	}
	s.mu.Unlock()
}

func (s *Stream) Info() protocol.StreamInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return protocol.StreamInfo{
		ID:            s.ID,
		PublisherID:   s.PublisherID,
		PublisherName: s.PublisherName,
		SourceType:    s.SourceType,
		Title:         s.Title,
		HasAudio:      s.hasAudio,
		AudioMuted:    s.audioMuted,
		ViewerCount:   len(s.subscribers),
		StartedAt:     s.StartedAt,
	}
}

func (s *Stream) Close(reason string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.stopCh)
	subs := make([]*Subscriber, 0, len(s.subscribers))
	for _, sub := range s.subscribers {
		subs = append(subs, sub)
	}
	s.subscribers = make(map[string]*Subscriber)
	s.mu.Unlock()

	_ = s.pubPC.Close()

	for _, sub := range subs {
		sub.viewer.clearWatching(s.ID)
		sub.viewer.Send(protocol.Envelope{
			Type:     "stream_ended",
			StreamID: s.ID,
			Reason:   reason,
		})
		sub.Close()
	}
}
