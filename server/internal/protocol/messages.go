package protocol

import (
	"encoding/json"
	"time"

	"github.com/pion/webrtc/v4"
)

// Envelope wraps every WebSocket JSON message.
type Envelope struct {
	Type string `json:"type"`

	// Auth
	Name     string `json:"name,omitempty"`
	Password string `json:"password,omitempty"`

	// Welcome / Roster
	ClientID   string       `json:"clientId,omitempty"`
	ICEServers []ICEServer  `json:"iceServers,omitempty"`
	Streams    []StreamInfo `json:"streams,omitempty"`
	Peers      []PeerInfo   `json:"peers,omitempty"`

	// Publishing & Watching
	StreamID   string                   `json:"streamId,omitempty"`
	SourceType string                   `json:"sourceType,omitempty"` // "desktop" or "window"
	Title      string                   `json:"title,omitempty"`
	HasAudio   *bool                    `json:"hasAudio,omitempty"`
	AudioMuted *bool                    `json:"audioMuted,omitempty"`
	SDP        string                   `json:"sdp,omitempty"`
	Candidate  *webrtc.ICECandidateInit `json:"candidate,omitempty"`

	// Errors & Events
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ICEServer matches the browser RTCIceServer JSON shape.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// StreamInfo describes an active broadcast available to watch.
type StreamInfo struct {
	ID            string    `json:"id"`
	PublisherID   string    `json:"publisherId"`
	PublisherName string    `json:"publisherName"`
	SourceType    string    `json:"sourceType"` // "desktop" or "window"
	Title         string    `json:"title"`
	HasAudio      bool      `json:"hasAudio"`
	AudioMuted    bool      `json:"audioMuted"`
	ViewerCount   int       `json:"viewerCount"`
	StartedAt     time.Time `json:"startedAt"`
}

// PeerInfo describes a connected friend in the server.
type PeerInfo struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Streaming        bool   `json:"streaming"`
	WatchingStreamID string `json:"watchingStreamId,omitempty"`
}

// MustMarshal serializes an envelope to JSON bytes.
func MustMarshal(msg Envelope) []byte {
	b, err := json.Marshal(msg)
	if err != nil {
		panic(err)
	}
	return b
}
