package sfu_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"streambuddy/server/internal/config"
	"streambuddy/server/internal/protocol"
	"streambuddy/server/internal/sfu"
)

type wsClient struct {
	t    *testing.T
	conn *websocket.Conn
	mu   sync.Mutex
	msgs chan protocol.Envelope
}

func dialWS(t *testing.T, url string) *wsClient {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	c := &wsClient{
		t:    t,
		conn: conn,
		msgs: make(chan protocol.Envelope, 128),
	}
	go func() {
		defer close(c.msgs)
		for {
			var env protocol.Envelope
			if err := conn.ReadJSON(&env); err != nil {
				return
			}
			c.msgs <- env
		}
	}()
	return c
}

func (c *wsClient) send(msg protocol.Envelope) {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.conn.WriteJSON(msg); err != nil {
		c.t.Fatalf("write json: %v", err)
	}
}

func (c *wsClient) waitFor(timeout time.Duration, pred func(protocol.Envelope) bool) protocol.Envelope {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case msg, ok := <-c.msgs:
			if !ok {
				c.t.Fatalf("ws closed while waiting for message")
			}
			if pred(msg) {
				return msg
			}
		case <-deadline:
			c.t.Fatalf("timed out waiting for expected message")
		}
	}
}

func (c *wsClient) close() {
	_ = c.conn.Close()
}

func TestSFUAuthAndFanOutRelay(t *testing.T) {
	runSFUFanOutTest(t, config.Config{
		Password:   "secret-friends",
		UDPMuxPort: 0,
	})
}

func TestSFUSinglePortUDPMux(t *testing.T) {
	runSFUFanOutTest(t, config.Config{
		Password:   "secret-friends",
		UDPMuxPort: 50555,
	})
}

func runSFUFanOutTest(t *testing.T, cfg config.Config) {
	t.Helper()
	hub, err := sfu.NewHub(cfg)
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer hub.Close()

	srv := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 1. Reject wrong password
	bad := dialWS(t, wsURL)
	defer bad.close()
	bad.send(protocol.Envelope{Type: "auth", Name: "Mallory", Password: "wrong"})
	errMsg := bad.waitFor(3*time.Second, func(m protocol.Envelope) bool { return m.Type == "error" })
	if errMsg.Code != "invalid_password" {
		t.Fatalf("expected invalid_password, got %q", errMsg.Code)
	}

	// 2. Connect publisher + two viewers
	pubWS := dialWS(t, wsURL)
	defer pubWS.close()
	pubWS.send(protocol.Envelope{Type: "auth", Name: "Alice", Password: "secret-friends"})
	pubWS.waitFor(3*time.Second, func(m protocol.Envelope) bool { return m.Type == "welcome" })

	viewer1WS := dialWS(t, wsURL)
	defer viewer1WS.close()
	viewer1WS.send(protocol.Envelope{Type: "auth", Name: "Bob", Password: "secret-friends"})
	viewer1WS.waitFor(3*time.Second, func(m protocol.Envelope) bool { return m.Type == "welcome" })

	viewer2WS := dialWS(t, wsURL)
	defer viewer2WS.close()
	viewer2WS.send(protocol.Envelope{Type: "auth", Name: "Charlie", Password: "secret-friends"})
	viewer2WS.waitFor(3*time.Second, func(m protocol.Envelope) bool { return m.Type == "welcome" })

	// 3. Publisher sends VP8 + Opus tracks
	pubPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("pub pc: %v", err)
	}
	defer pubPC.Close()

	videoTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8},
		"video-1",
		"stream-alice",
	)
	if err != nil {
		t.Fatalf("video track: %v", err)
	}
	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus},
		"audio-1",
		"stream-alice",
	)
	if err != nil {
		t.Fatalf("audio track: %v", err)
	}
	if _, err := pubPC.AddTrack(videoTrack); err != nil {
		t.Fatalf("add video: %v", err)
	}
	if _, err := pubPC.AddTrack(audioTrack); err != nil {
		t.Fatalf("add audio: %v", err)
	}

	pubPC.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		pubWS.send(protocol.Envelope{Type: "publish_ice", Candidate: &init})
	})

	offer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	if err := pubPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local desc: %v", err)
	}

	hasAudio := true
	pubWS.send(protocol.Envelope{
		Type:       "publish_offer",
		SourceType: "window",
		Title:      "Minecraft",
		HasAudio:   &hasAudio,
		SDP:        offer.SDP,
	})

	pubAns := pubWS.waitFor(5*time.Second, func(m protocol.Envelope) bool { return m.Type == "publish_answer" })
	streamID := pubAns.StreamID
	if streamID == "" {
		t.Fatalf("empty streamId in publish_answer")
	}
	if err := pubPC.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  pubAns.SDP,
	}); err != nil {
		t.Fatalf("pub set remote desc: %v", err)
	}

	// Keep forwarding server ICE to publisher
	pubDone := make(chan struct{})
	go func() {
		defer close(pubDone)
		for msg := range pubWS.msgs {
			if msg.Type == "publish_ice" && msg.Candidate != nil {
				_ = pubPC.AddICECandidate(*msg.Candidate)
			}
		}
	}()

	// Pump synthetic RTP video & audio packets from publisher
	stopPump := make(chan struct{})
	defer close(stopPump)
	go func() {
		var seq uint16 = 1
		var ts uint32 = 1000
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPump:
				return
			case <-ticker.C:
				_ = videoTrack.WriteRTP(&rtp.Packet{
					Header: rtp.Header{
						Version:        2,
						PayloadType:    96,
						SequenceNumber: seq,
						Timestamp:      ts,
						SSRC:           0x11223344,
					},
					Payload: []byte{0x10, 0x00, 0x01, 0x02, 0x03},
				})
				_ = audioTrack.WriteRTP(&rtp.Packet{
					Header: rtp.Header{
						Version:        2,
						PayloadType:    111,
						SequenceNumber: seq,
						Timestamp:      ts,
						SSRC:           0x55667788,
					},
					Payload: []byte{0xf8, 0xff, 0xfe},
				})
				seq++
				ts += 960
			}
		}
	}()

	// 4. Both viewers subscribe and must receive real RTP packets for both video and audio
	subscribeAndVerify := func(name string, vWS *wsClient) *webrtc.PeerConnection {
		vPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatalf("%s pc: %v", name, err)
		}

		gotVideo := make(chan struct{}, 1)
		gotAudio := make(chan struct{}, 1)
		vPC.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			buf := make([]byte, 1500)
			if _, _, err := remote.Read(buf); err == nil {
				if remote.Kind() == webrtc.RTPCodecTypeVideo {
					select {
					case gotVideo <- struct{}{}:
					default:
					}
				} else if remote.Kind() == webrtc.RTPCodecTypeAudio {
					select {
					case gotAudio <- struct{}{}:
					default:
					}
				}
			}
		})

		vPC.OnICECandidate(func(c *webrtc.ICECandidate) {
			if c == nil {
				return
			}
			init := c.ToJSON()
			vWS.send(protocol.Envelope{Type: "watch_ice", StreamID: streamID, Candidate: &init})
		})

		vWS.send(protocol.Envelope{Type: "watch", StreamID: streamID})

		var pendingICE []webrtc.ICECandidateInit
		remoteSet := false

		go func() {
			for msg := range vWS.msgs {
				switch msg.Type {
				case "watch_offer":
					if err := vPC.SetRemoteDescription(webrtc.SessionDescription{
						Type: webrtc.SDPTypeOffer,
						SDP:  msg.SDP,
					}); err != nil {
						return
					}
					remoteSet = true
					for _, c := range pendingICE {
						_ = vPC.AddICECandidate(c)
					}
					pendingICE = nil

					ans, err := vPC.CreateAnswer(nil)
					if err != nil {
						return
					}
					if err := vPC.SetLocalDescription(ans); err != nil {
						return
					}
					vWS.send(protocol.Envelope{Type: "watch_answer", StreamID: streamID, SDP: ans.SDP})
				case "watch_ice":
					if msg.Candidate != nil {
						if !remoteSet {
							pendingICE = append(pendingICE, *msg.Candidate)
						} else {
							_ = vPC.AddICECandidate(*msg.Candidate)
						}
					}
				}
			}
		}()

		select {
		case <-gotVideo:
		case <-time.After(8 * time.Second):
			t.Fatalf("%s timed out waiting for relayed video RTP", name)
		}
		select {
		case <-gotAudio:
		case <-time.After(8 * time.Second):
			t.Fatalf("%s timed out waiting for relayed audio RTP", name)
		}
		return vPC
	}

	v1PC := subscribeAndVerify("Bob", viewer1WS)
	defer v1PC.Close()
	v2PC := subscribeAndVerify("Charlie", viewer2WS)
	defer v2PC.Close()

	// Verify Hub reports 3 clients and 1 stream
	clients, streams := hub.Stats()
	if clients != 3 || streams != 1 {
		t.Fatalf("expected 3 clients and 1 stream, got %d clients, %d streams", clients, streams)
	}

	// 5. Stop publishing and verify stream count drops to 0
	pubWS.send(protocol.Envelope{Type: "publish_stop"})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, s := hub.Stats()
		if s == 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("stream was not removed after publish_stop")
}
