package sfu

import (
	"log"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"streambuddy/server/internal/protocol"
)

// Subscriber represents one viewer's PeerConnection receiving RTP tracks from a Stream.
type Subscriber struct {
	stream *Stream
	viewer *Client
	pc     *webrtc.PeerConnection

	mu               sync.Mutex
	addedTracks      map[string]bool
	pendingICE       []webrtc.ICECandidateInit
	remoteSet        bool
	negotiating      bool
	needsRenegotiate bool
	closed           bool
}

func newSubscriber(stream *Stream, viewer *Client) (*Subscriber, error) {
	pc, err := stream.hub.api.NewPeerConnection(stream.hub.rtcConfig)
	if err != nil {
		return nil, err
	}

	sub := &Subscriber{
		stream:      stream,
		viewer:      viewer,
		pc:          pc,
		addedTracks: make(map[string]bool),
	}

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		viewer.Send(protocol.Envelope{
			Type:      "watch_ice",
			StreamID:  stream.ID,
			Candidate: &init,
		})
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		log.Printf("[sfu] sub viewer=%s stream=%s state=%s", viewer.Name, stream.ID, state.String())
		switch state {
		case webrtc.PeerConnectionStateConnected:
			stream.RequestKeyframe()
			time.AfterFunc(350*time.Millisecond, func() {
				stream.RequestKeyframe()
			})
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			go stream.hub.detachViewer(viewer, stream.ID)
		}
	})

	return sub, nil
}

// SyncTracks attaches any publisher tracks not yet on this subscriber and triggers SDP offer negotiation.
func (sub *Subscriber) SyncTracks() {
	tracks := sub.stream.snapshotTracks()

	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return
	}

	if sub.negotiating {
		sub.needsRenegotiate = true
		sub.mu.Unlock()
		return
	}

	addedAny := false
	for _, t := range tracks {
		if sub.addedTracks[t.ID()] {
			continue
		}
		sender, err := sub.pc.AddTrack(t)
		if err != nil {
			log.Printf("[sfu] sub viewer=%s add track %s: %v", sub.viewer.Name, t.ID(), err)
			continue
		}
		sub.addedTracks[t.ID()] = true
		addedAny = true
		go sub.drainRTCP(sender)
	}

	if len(sub.addedTracks) == 0 {
		// Publisher tracks have not arrived yet; OnTrack will call SyncTracks shortly.
		sub.mu.Unlock()
		return
	}

	if !addedAny && sub.remoteSet && !sub.needsRenegotiate {
		sub.mu.Unlock()
		return
	}

	sub.negotiating = true
	sub.needsRenegotiate = false
	sub.mu.Unlock()

	sub.sendOffer()
}

func (sub *Subscriber) sendOffer() {
	offer, err := sub.pc.CreateOffer(nil)
	if err != nil {
		log.Printf("[sfu] sub viewer=%s create offer: %v", sub.viewer.Name, err)
		sub.mu.Lock()
		sub.negotiating = false
		sub.mu.Unlock()
		return
	}
	if err := sub.pc.SetLocalDescription(offer); err != nil {
		log.Printf("[sfu] sub viewer=%s set local desc: %v", sub.viewer.Name, err)
		sub.mu.Lock()
		sub.negotiating = false
		sub.mu.Unlock()
		return
	}

	sub.viewer.Send(protocol.Envelope{
		Type:     "watch_offer",
		StreamID: sub.stream.ID,
		SDP:      offer.SDP,
	})
}

func (sub *Subscriber) HandleAnswer(sdp string) error {
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return nil
	}
	sub.mu.Unlock()

	answer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  sdp,
	}
	if err := sub.pc.SetRemoteDescription(answer); err != nil {
		return err
	}

	sub.mu.Lock()
	sub.remoteSet = true
	sub.negotiating = false
	pending := sub.pendingICE
	sub.pendingICE = nil
	reneg := sub.needsRenegotiate
	sub.needsRenegotiate = false
	sub.mu.Unlock()

	for _, cand := range pending {
		if err := sub.pc.AddICECandidate(cand); err != nil {
			log.Printf("[sfu] sub viewer=%s add buffered ICE: %v", sub.viewer.Name, err)
		}
	}

	sub.stream.RequestKeyframe()

	if reneg {
		go sub.SyncTracks()
	}
	return nil
}

func (sub *Subscriber) AddICE(cand webrtc.ICECandidateInit) error {
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return nil
	}
	if !sub.remoteSet {
		if len(sub.pendingICE) < maxPendingICE {
			sub.pendingICE = append(sub.pendingICE, cand)
		}
		sub.mu.Unlock()
		return nil
	}
	sub.mu.Unlock()

	return sub.pc.AddICECandidate(cand)
}

func (sub *Subscriber) drainRTCP(sender *webrtc.RTPSender) {
	buf := make([]byte, 1500)
	for {
		n, _, err := sender.Read(buf)
		if err != nil {
			return
		}
		pkts, err := rtcp.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		for _, p := range pkts {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				sub.stream.RequestKeyframe()
			}
		}
	}
}

func (sub *Subscriber) Close() {
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return
	}
	sub.closed = true
	sub.mu.Unlock()

	_ = sub.pc.Close()
}
