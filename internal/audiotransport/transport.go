package audiotransport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

// STUNOnly drops TURN servers so ICE can use direct paths only.
func STUNOnly(servers []webrtc.ICEServer) []webrtc.ICEServer {
	out := make([]webrtc.ICEServer, 0, len(servers))
	for _, s := range servers {
		var urls []string
		for _, u := range s.URLs {
			if strings.HasPrefix(u, "stun:") || strings.HasPrefix(u, "stuns:") {
				urls = append(urls, u)
			}
		}
		if len(urls) > 0 {
			out = append(out, webrtc.ICEServer{URLs: urls, Username: s.Username, Credential: s.Credential})
		}
	}
	return out
}

func Answer(
	offer webrtc.SessionDescription,
	iceServers []webrtc.ICEServer,
	track *webrtc.TrackLocalStaticSample,
	onCandidate func(*webrtc.ICECandidate),
) (*webrtc.PeerConnection, webrtc.SessionDescription, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return nil, webrtc.SessionDescription{}, fmt.Errorf("register codecs: %w", err)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m))
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		return nil, webrtc.SessionDescription{}, fmt.Errorf("create peer connection: %w", err)
	}
	if onCandidate != nil {
		pc.OnICECandidate(func(c *webrtc.ICECandidate) {
			if c != nil {
				onCandidate(c)
			}
		})
	}
	if err := pc.SetRemoteDescription(offer); err != nil {
		_ = pc.Close()
		return nil, webrtc.SessionDescription{}, fmt.Errorf("set remote description: %w", err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		_ = pc.Close()
		return nil, webrtc.SessionDescription{}, fmt.Errorf("add track: %w", err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		_ = pc.Close()
		return nil, webrtc.SessionDescription{}, fmt.Errorf("create answer: %w", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		_ = pc.Close()
		return nil, webrtc.SessionDescription{}, fmt.Errorf("set local description: %w", err)
	}
	return pc, answer, nil
}

func FetchICEServers(client *http.Client, credentialsURL string) ([]webrtc.ICEServer, error) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Get(credentialsURL)
	if err != nil {
		return nil, fmt.Errorf("get ICE credentials: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get ICE credentials: status %d", resp.StatusCode)
	}
	var body struct {
		ICEServers []struct {
			URLs       []string `json:"urls"`
			Username   string   `json:"username"`
			Credential string   `json:"credential"`
		} `json:"ice_servers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode ICE credentials: %w", err)
	}
	out := make([]webrtc.ICEServer, 0, len(body.ICEServers))
	for i, s := range body.ICEServers {
		if len(s.URLs) == 0 {
			return nil, fmt.Errorf("ICE server %d has no urls", i)
		}
		out = append(out, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
	}
	return out, nil
}
