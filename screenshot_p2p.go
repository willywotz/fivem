package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/willywotz/fivem/internal/audiosignal"
	"github.com/willywotz/fivem/internal/audiotransport"
)

// Data channel messages stay well below the SCTP message size limit.
const shotChunkBytes = 16 * 1024

type shotP2PManager struct {
	send       func(any) error
	machineID  string
	hostname   string
	username   string
	mu         sync.Mutex
	sessions   map[string]*shotP2PSession
	pendingICE map[string][]webrtc.ICECandidateInit
	cancelled  map[string]bool
}

type shotP2PSession struct {
	pc     *webrtc.PeerConnection
	once   sync.Once
	timer  *time.Timer
	mu     sync.Mutex
	remote bool
	queued []webrtc.ICECandidateInit
}

// mergeID is the shot_id of the relayed row this P2P capture replaces.
// It is empty for a normal P2P request.

func (s *shotP2PSession) stop() {
	s.once.Do(func() {
		if s.timer != nil {
			s.timer.Stop()
		}
		_ = s.pc.Close()
	})
}

func (s *shotP2PSession) addICE(init webrtc.ICECandidateInit) {
	s.mu.Lock()
	if !s.remote {
		s.queued = append(s.queued, init)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	_ = s.pc.AddICECandidate(init)
}

func newShotP2PManager(send func(any) error, machineID, hostname, username string) *shotP2PManager {
	return &shotP2PManager{
		send:       send,
		machineID:  machineID,
		hostname:   hostname,
		username:   username,
		sessions:   make(map[string]*shotP2PSession),
		pendingICE: make(map[string][]webrtc.ICECandidateInit),
		cancelled:  make(map[string]bool),
	}
}

func (m *shotP2PManager) handle(action, shotID, mergeID, sdp string, candidate json.RawMessage, opts ShotOptions) {
	switch action {
	case "shot_offer":
		if shotID == "" || sdp == "" {
			return
		}
		go m.startOffer(shotID, mergeID, sdp, opts)
	case "shot_ice":
		if shotID == "" || len(candidate) == 0 {
			return
		}
		var init webrtc.ICECandidateInit
		if err := json.Unmarshal(candidate, &init); err != nil {
			slog.Error("bad shot ICE candidate", "err", err)
			return
		}
		m.addICE(shotID, init)
	case "shot_stop":
		m.stop(shotID)
	}
}

func (m *shotP2PManager) addICE(shotID string, init webrtc.ICECandidateInit) {
	m.mu.Lock()
	ses := m.sessions[shotID]
	if ses == nil {
		m.pendingICE[shotID] = append(m.pendingICE[shotID], init)
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	ses.addICE(init)
}

func (m *shotP2PManager) stop(shotID string) {
	m.mu.Lock()
	ses := m.sessions[shotID]
	if ses == nil {
		if shotID != "" {
			m.cancelled[shotID] = true
		}
		m.mu.Unlock()
		return
	}
	delete(m.sessions, shotID)
	m.mu.Unlock()
	ses.stop()
}

func (m *shotP2PManager) remove(shotID string, ses *shotP2PSession) {
	m.mu.Lock()
	if m.sessions[shotID] == ses {
		delete(m.sessions, shotID)
	}
	m.mu.Unlock()
	ses.stop()
}

func (m *shotP2PManager) closeAll() {
	m.mu.Lock()
	list := make([]*shotP2PSession, 0, len(m.sessions))
	for id, ses := range m.sessions {
		list = append(list, ses)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, ses := range list {
		ses.stop()
	}
}

func (m *shotP2PManager) sendError(shotID string, err error) {
	if serr := m.send(map[string]any{"action": "shot_error", "shot_id": shotID, "message": err.Error()}); serr != nil {
		logShotError("failed to send shot error", serr)
	}
}

func fetchShotICEServers() []webrtc.ICEServer {
	base := GetTxt("base_url", "http://localhost:8080")
	credURL, err := audiosignal.CredentialsURL(base)
	if err != nil {
		slog.Warn("invalid credentials URL", "err", err)
		return nil
	}
	ice, err := audiotransport.FetchICEServers(nil, credURL)
	if err != nil {
		slog.Warn("failed to fetch ICE credentials, continuing without TURN", "err", err)
		return nil
	}
	return ice
}

func (m *shotP2PManager) startOffer(shotID, mergeID, sdp string, opts ShotOptions) {
	ice := fetchShotICEServers()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{ICEServers: ice})
	if err != nil {
		m.sendError(shotID, err)
		return
	}
	ses := &shotP2PSession{pc: pc}
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		raw, _ := json.Marshal(c.ToJSON())
		if err := m.send(map[string]any{"action": "shot_ice", "shot_id": shotID, "candidate": json.RawMessage(raw)}); err != nil {
			logShotError("failed to send shot ICE", err)
		}
	})
	headerShotID := shotID
	if mergeID != "" {
		headerShotID = mergeID
	}
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			go m.sendCapture(headerShotID, dc, opts)
		})
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			m.remove(shotID, ses)
		}
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		ses.stop()
		m.sendError(shotID, err)
		return
	}
	ses.mu.Lock()
	ses.remote = true
	queued := ses.queued
	ses.queued = nil
	ses.mu.Unlock()
	for _, init := range queued {
		_ = pc.AddICECandidate(init)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		ses.stop()
		m.sendError(shotID, err)
		return
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		ses.stop()
		m.sendError(shotID, err)
		return
	}

	m.mu.Lock()
	if m.cancelled[shotID] {
		delete(m.cancelled, shotID)
		m.mu.Unlock()
		ses.stop()
		return
	}
	if old := m.sessions[shotID]; old != nil {
		old.stop()
	}
	m.sessions[shotID] = ses
	pending := m.pendingICE[shotID]
	delete(m.pendingICE, shotID)
	m.mu.Unlock()
	for _, init := range pending {
		_ = pc.AddICECandidate(init)
	}
	ses.timer = time.AfterFunc(30*time.Second, func() {
		m.remove(shotID, ses)
	})

	if err := m.send(map[string]any{"action": "shot_answer", "shot_id": shotID, "sdp": answer.SDP}); err != nil {
		logShotError("failed to send shot answer", err)
		m.remove(shotID, ses)
	}
}

func (m *shotP2PManager) sendCapture(shotID string, dc *webrtc.DataChannel, opts ShotOptions) {
	results, err := CaptureScreenshotWithOptions(opts)
	if err != nil {
		slog.Error("failed to capture screenshot", "err", err)
	}
	sendShotResults(func(frame []byte) error {
		if dc.ReadyState() != webrtc.DataChannelStateOpen {
			return fmt.Errorf("shot data channel closed")
		}
		// Stream framing: 4-byte big-endian frame length, then frame chunks.
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(frame)))
		if err := dc.Send(hdr[:]); err != nil {
			return err
		}
		for off := 0; off < len(frame); off += shotChunkBytes {
			end := off + shotChunkBytes
			if end > len(frame) {
				end = len(frame)
			}
			if err := dc.Send(frame[off:end]); err != nil {
				return err
			}
		}
		return nil
	}, shotID, m.machineID, m.hostname, m.username, results, err)
}
