package sfu

import (
	"fmt"
	"io"
	"net"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"streambuddy/server/internal/config"
	"streambuddy/server/internal/protocol"
)

// NewWebRTCAPI constructs a Pion WebRTC API configured with default codecs,
// NACK/RTCP interceptors, single-port UDP multiplexing (ideal for homelabs),
// and optional LAN+WAN NAT 1:1 mapping.
func NewWebRTCAPI(cfg config.Config) (*webrtc.API, webrtc.Configuration, []protocol.ICEServer, io.Closer, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, webrtc.Configuration{}, nil, nil, fmt.Errorf("register default codecs: %w", err)
	}

	interceptorRegistry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(mediaEngine, interceptorRegistry); err != nil {
		return nil, webrtc.Configuration{}, nil, nil, fmt.Errorf("register default interceptors: %w", err)
	}

	settingEngine := webrtc.SettingEngine{}
	var muxCloser io.Closer

	if cfg.UDPMuxPort > 0 {
		udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: int(cfg.UDPMuxPort)})
		if err != nil {
			return nil, webrtc.Configuration{}, nil, nil, fmt.Errorf("listen udp mux port %d: %w", cfg.UDPMuxPort, err)
		}
		udpMux := webrtc.NewICEUDPMux(nil, udpConn)
		settingEngine.SetICEUDPMux(udpMux)
		muxCloser = udpMux
	} else if cfg.UDPMinPort > 0 && cfg.UDPMaxPort >= cfg.UDPMinPort {
		if err := settingEngine.SetEphemeralUDPPortRange(cfg.UDPMinPort, cfg.UDPMaxPort); err != nil {
			return nil, webrtc.Configuration{}, nil, nil, fmt.Errorf("set udp port range: %w", err)
		}
	}

	// When PublicIP is configured in a homelab, advertise it as an srflx candidate
	// so LAN clients connect directly to the host IP (no NAT hairpinning needed)
	// while internet friends connect via the forwarded public IP.
	if cfg.PublicIP != "" {
		settingEngine.SetNAT1To1IPs([]string{cfg.PublicIP}, webrtc.ICECandidateTypeSrflx)
	}

	api := webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(interceptorRegistry),
		webrtc.WithSettingEngine(settingEngine),
	)

	var pionICE []webrtc.ICEServer
	var protoICE []protocol.ICEServer

	// Always pass STUN to clients; only pass STUN to the server PeerConnection
	// when PublicIP is NOT set (Pion disallows STUN combined with NAT1To1 Srflx).
	if len(cfg.STUNURLs) > 0 {
		protoICE = append(protoICE, protocol.ICEServer{URLs: cfg.STUNURLs})
		if cfg.PublicIP == "" {
			pionICE = append(pionICE, webrtc.ICEServer{URLs: cfg.STUNURLs})
		}
	}
	if cfg.TURNURL != "" {
		pionICE = append(pionICE, webrtc.ICEServer{
			URLs:       []string{cfg.TURNURL},
			Username:   cfg.TURNUser,
			Credential: cfg.TURNPass,
		})
		protoICE = append(protoICE, protocol.ICEServer{
			URLs:       []string{cfg.TURNURL},
			Username:   cfg.TURNUser,
			Credential: cfg.TURNPass,
		})
	}

	return api, webrtc.Configuration{ICEServers: pionICE}, protoICE, muxCloser, nil
}
