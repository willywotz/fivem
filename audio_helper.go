package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"time"

	ole "github.com/go-ole/go-ole"
	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/willywotz/fivem/internal/audiosignal"
	"github.com/willywotz/fivem/internal/audiotransport"
	"golang.org/x/sys/windows"
)

const audioMutexName = `Global\FiveMToolsAudio`

func acquireAudioInstanceMutex() (windows.Handle, bool) {
	name, _ := windows.UTF16PtrFromString(audioMutexName)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		slog.Error("failed to create audio mutex", "err", err)
		return 0, false
	}
	ev, err := windows.WaitForSingleObject(h, 0)
	if err != nil || ev != windows.WAIT_OBJECT_0 {
		_ = windows.CloseHandle(h)
		return 0, false
	}
	return h, true
}

// initAudioCOM tolerates S_FALSE (already initialized) and RPC_E_CHANGED_MODE.
// The returned cleanup calls CoUninitialize only when COM init counted us.
func initAudioCOM() (func(), error) {
	const sFalse, rpcChangedMode = uintptr(0x00000001), uintptr(0x80010106)
	err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if err == nil {
		return ole.CoUninitialize, nil
	}
	code := uintptr(0)
	if oleErr, ok := err.(*ole.OleError); ok {
		code = oleErr.Code()
	}
	switch code {
	case sFalse:
		return ole.CoUninitialize, nil
	case rpcChangedMode:
		return func() {}, nil
	default:
		return nil, fmt.Errorf("failed to initialize COM: %w", err)
	}
}

func runAudioHelper() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	cleanupCOM, err := initAudioCOM()
	if err != nil {
		slog.Error("audio helper COM init failed", "err", err)
		os.Exit(1)
	}
	defer cleanupCOM()

	if h, ok := acquireAudioInstanceMutex(); !ok {
		slog.Error("audio helper already running")
		os.Exit(0)
	} else {
		defer func() { _ = windows.CloseHandle(h) }()
	}

	for {
		runAudioHelperSession()
		time.Sleep(5 * time.Second)
	}
}

type audioSession struct {
	id, sourceID string
	cancel       context.CancelFunc
	stopOnce     sync.Once

	mu      sync.Mutex
	pc      *webrtc.PeerConnection
	pending []webrtc.ICECandidateInit
	stopped bool
}

func (s *audioSession) stop() {
	s.stopOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		s.stopped = true
		pc := s.pc
		s.mu.Unlock()
		if pc != nil {
			_ = pc.Close()
		}
	})
}

func (s *audioSession) setPC(pc *webrtc.PeerConnection) bool {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return false
	}
	s.pc = pc
	pending := s.pending
	s.pending = nil
	s.mu.Unlock()
	for _, init := range pending {
		if err := pc.AddICECandidate(init); err != nil {
			slog.Error("add queued ICE candidate failed", "err", err)
		}
	}
	return true
}

func (s *audioSession) addICE(init webrtc.ICECandidateInit) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	if s.pc == nil {
		s.pending = append(s.pending, init)
		s.mu.Unlock()
		return
	}
	pc := s.pc
	s.mu.Unlock()
	if err := pc.AddICECandidate(init); err != nil && !errors.Is(err, webrtc.ErrConnectionClosed) {
		slog.Error("add ICE candidate failed", "err", err)
	}
}

type audioHelper struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	baseURL string
	machine string

	mu       sync.Mutex
	sources  []audiosignal.Source
	sessions map[string]*audioSession
}

func newAudioHelper(ws *websocket.Conn, baseURL, machine string) *audioHelper {
	return &audioHelper{
		ws:       ws,
		baseURL:  baseURL,
		machine:  machine,
		sessions: make(map[string]*audioSession),
	}
}

func (h *audioHelper) send(sig audiosignal.Signal) error {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	return h.ws.WriteJSON(sig)
}

func (h *audioHelper) sendError(sessionID, msg string) {
	if err := h.send(audiosignal.Signal{Action: "audio_error", SessionID: sessionID, Message: msg}); err != nil {
		slog.Error("failed to send audio error", "err", err)
	}
}

func (h *audioHelper) stopSession(id string) {
	h.mu.Lock()
	ses := h.sessions[id]
	delete(h.sessions, id)
	h.mu.Unlock()
	if ses != nil {
		ses.stop()
	}
}

func (h *audioHelper) stopIf(ses *audioSession) {
	h.mu.Lock()
	if h.sessions[ses.id] == ses {
		delete(h.sessions, ses.id)
	}
	h.mu.Unlock()
	ses.stop()
}

func (h *audioHelper) stopAll() {
	h.mu.Lock()
	all := make([]*audioSession, 0, len(h.sessions))
	for id, ses := range h.sessions {
		all = append(all, ses)
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	for _, ses := range all {
		ses.stop()
	}
}

// updateSources stores a new source list, broadcasts it, and stops sessions
// whose source disappeared.
func (h *audioHelper) updateSources(next []audiosignal.Source) error {
	present := make(map[string]bool, len(next))
	for _, s := range next {
		present[s.ID] = true
	}
	var removed []*audioSession
	h.mu.Lock()
	h.sources = next
	for id, ses := range h.sessions {
		if !present[ses.sourceID] {
			removed = append(removed, ses)
			delete(h.sessions, id)
		}
	}
	h.mu.Unlock()

	err := h.send(audiosignal.Signal{Action: "audio_sources", MachineID: h.machine, Sources: next})
	for _, ses := range removed {
		if err == nil {
			h.sendError(ses.id, "source removed")
		}
		ses.stop()
	}
	return err
}

// startOffer registers the session synchronously so ICE and stop messages that
// arrive during setup find it. Setup itself runs in runOffer.
func (h *audioHelper) startOffer(sig audiosignal.Signal) {
	if sig.SessionID == "" || sig.SourceID == "" {
		h.sendError(sig.SessionID, "invalid offer")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ses := &audioSession{id: sig.SessionID, sourceID: sig.SourceID, cancel: cancel}

	h.mu.Lock()
	var source audiosignal.Source
	found := false
	for _, s := range h.sources {
		if s.ID == sig.SourceID {
			source = s
			found = true
			break
		}
	}
	if !found {
		h.mu.Unlock()
		cancel()
		h.sendError(sig.SessionID, "source not found")
		return
	}
	old := h.sessions[sig.SessionID]
	h.sessions[sig.SessionID] = ses
	h.mu.Unlock()
	if old != nil {
		old.stop()
	}
	go h.runOffer(ctx, ses, source, sig)
}

func (h *audioHelper) runOffer(ctx context.Context, ses *audioSession, source audiosignal.Source, sig audiosignal.Signal) {
	// Each session owns a locked COM thread for its capture client.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cleanupCOM, err := initAudioCOM()
	if err != nil {
		if ctx.Err() == nil {
			h.sendError(sig.SessionID, err.Error())
		}
		h.stopIf(ses)
		return
	}
	defer cleanupCOM()

	loopback := source.Kind == "output"
	capture, err := openAudioCapture(source.ID, loopback)
	if err != nil {
		if ctx.Err() == nil {
			h.sendError(sig.SessionID, err.Error())
		}
		h.stopIf(ses)
		return
	}
	if ctx.Err() != nil {
		_ = capture.Close()
		return
	}

	var ice []webrtc.ICEServer
	if iceURL, err := audiosignal.CredentialsURL(h.baseURL); err == nil {
		if fetched, err := audiotransport.FetchICEServers(nil, iceURL); err != nil {
			slog.Warn("failed to fetch ICE credentials, continuing without TURN", "err", err)
		} else {
			ice = fetched
		}
	} else {
		slog.Warn("invalid credentials URL", "err", err)
	}
	if ctx.Err() != nil {
		_ = capture.Close()
		return
	}

	// Browsers offer opus/48000/2. A mono encoder still sends valid mono Opus
	// packets, so the track capability stays stereo to match the browser SDP.
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypeOpus,
		ClockRate: 48000,
		Channels:  2,
	}, "audio", sig.SessionID)
	if err != nil {
		_ = capture.Close()
		if ctx.Err() == nil {
			h.sendError(sig.SessionID, err.Error())
		}
		h.stopIf(ses)
		return
	}

	var (
		candMu   sync.Mutex
		pending  []webrtc.ICECandidateInit
		answered bool
	)
	onCandidate := func(c *webrtc.ICECandidate) {
		init := c.ToJSON()
		candMu.Lock()
		if !answered {
			pending = append(pending, init)
			candMu.Unlock()
			return
		}
		candMu.Unlock()
		raw, _ := json.Marshal(init)
		if err := h.send(audiosignal.Signal{Action: "audio_ice", SessionID: sig.SessionID, Candidate: raw}); err != nil {
			slog.Error("failed to send ICE candidate", "err", err)
		}
	}

	offer := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sig.SDP}
	pc, answer, err := audiotransport.Answer(offer, ice, track, onCandidate)
	if err != nil {
		_ = capture.Close()
		if ctx.Err() == nil {
			h.sendError(sig.SessionID, err.Error())
		}
		h.stopIf(ses)
		return
	}
	if !ses.setPC(pc) {
		_ = pc.Close()
		_ = capture.Close()
		return
	}

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed || state == webrtc.PeerConnectionStateDisconnected {
			h.stopIf(ses)
		}
	})

	if err := h.send(audiosignal.Signal{Action: "audio_answer", SessionID: sig.SessionID, SDP: answer.SDP}); err != nil {
		_ = capture.Close()
		h.stopIf(ses)
		return
	}

	candMu.Lock()
	answered = true
	toSend := pending
	pending = nil
	candMu.Unlock()
	for _, init := range toSend {
		raw, _ := json.Marshal(init)
		if err := h.send(audiosignal.Signal{Action: "audio_ice", SessionID: sig.SessionID, Candidate: raw}); err != nil {
			slog.Error("failed to send ICE candidate", "err", err)
		}
	}

	sender, err := newAudioSender(capture, func(p []byte) error {
		return track.WriteSample(media.Sample{Data: p, Duration: 20 * time.Millisecond})
	})
	if err != nil {
		_ = capture.Close()
		if ctx.Err() == nil {
			h.sendError(sig.SessionID, err.Error())
		}
		h.stopIf(ses)
		return
	}

	if err := sender.Run(ctx); err != nil && ctx.Err() == nil {
		slog.Error("audio sender stopped", "err", err)
		h.sendError(sig.SessionID, err.Error())
	}
	_ = capture.Close()
	h.stopIf(ses)
}

func (h *audioHelper) handleICE(sig audiosignal.Signal) {
	if sig.SessionID == "" || len(sig.Candidate) == 0 {
		return
	}
	var init webrtc.ICECandidateInit
	if err := json.Unmarshal(sig.Candidate, &init); err != nil {
		slog.Error("bad ICE candidate", "err", err)
		return
	}
	h.mu.Lock()
	ses := h.sessions[sig.SessionID]
	h.mu.Unlock()
	if ses == nil {
		return
	}
	ses.addICE(init)
}

func (h *audioHelper) dispatch(p []byte) {
	var sig audiosignal.Signal
	if err := json.Unmarshal(p, &sig); err != nil {
		return
	}
	switch sig.Action {
	case "audio_offer":
		h.startOffer(sig)
	case "audio_ice":
		h.handleICE(sig)
	case "audio_stop":
		h.stopSession(sig.SessionID)
	}
}

func runAudioHelperSession() {
	base := GetTxt("base_url", "http://localhost:8080")
	wsURL, err := audiosignal.WSURL(base)
	if err != nil {
		slog.Error("invalid base_url for audio helper", "err", err)
		return
	}
	machineID, err := machineID()
	if err != nil {
		slog.Error("failed to get machine id", "err", err)
		return
	}

	dialer := websocket.Dialer{HandshakeTimeout: 45 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		slog.Error("audio helper dial failed", "err", err)
		return
	}
	defer func() { _ = conn.Close() }()

	h := newAudioHelper(conn, base, machineID)
	defer h.stopAll()

	if err := h.send(audiosignal.Signal{Action: "audio_register", MachineID: machineID}); err != nil {
		slog.Error("audio register failed", "err", err)
		return
	}

	const readTimeout = 30 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})

	readErr := make(chan error, 1)
	go func() {
		for {
			mt, p, err := conn.ReadMessage()
			if err != nil {
				readErr <- err
				return
			}
			if mt == websocket.TextMessage {
				h.dispatch(p)
			}
		}
	}()

	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	var last []audiosignal.Source
	pollSources := func() {
		next, err := listAudioEndpoints()
		if err != nil {
			slog.Error("failed to list audio endpoints", "err", err)
			return
		}
		if !audiosignal.SourcesChanged(last, next) {
			return
		}
		if err := h.updateSources(next); err != nil {
			slog.Error("failed to send audio sources", "err", err)
			return
		}
		last = next
	}
	pollSources()

	for {
		select {
		case err := <-readErr:
			slog.Error("audio helper read failed", "err", err)
			return
		case <-poll.C:
			pollSources()
		}
	}
}
