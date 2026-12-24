package main

import (
	"log"
	"sync"

	"github.com/gorilla/websocket"
)

type streamSession struct {
	ID            string
	MachineID     string
	Browser       *wsConn
	Service       *wsConn
	Helper        *wsConn
	PendingUpdate *shotSignal
}

type streamHub struct {
	mu        sync.Mutex
	byID      map[string]*streamSession
	byMachine map[string]string
}

func newStreamHub() *streamHub {
	return &streamHub{
		byID:      make(map[string]*streamSession),
		byMachine: make(map[string]string),
	}
}

type streamOut struct {
	to  *wsConn
	msg shotSignal
}

func sendStreamOut(outs []streamOut) {
	for _, o := range outs {
		if o.to == nil {
			continue
		}
		if err := o.to.WriteJSON(o.msg); err != nil {
			log.Printf("failed to send stream signal: %v", err)
		}
	}
}

func streamCopyUpdate(s shotSignal) shotSignal {
	return shotSignal{
		Action:         "stream_update",
		StreamID:       s.StreamID,
		DisplayIndices: append([]int(nil), s.DisplayIndices...),
		MaxSide:        s.MaxSide,
		FPS:            s.FPS,
		Quality:        s.Quality,
	}
}

func (h *streamHub) Handle(c *wsConn, s shotSignal) bool {
	var outs []streamOut
	h.mu.Lock()
	switch s.Action {
	case "stream_start":
		if !validShotID(s.StreamID) || s.MachineID == "" {
			h.mu.Unlock()
			sendStreamOut([]streamOut{{c, shotSignal{Action: "stream_stop", StreamID: s.StreamID, Message: "offline"}}})
			return true
		}
		if h.byID[s.StreamID] != nil {
			h.mu.Unlock()
			sendStreamOut([]streamOut{{c, shotSignal{Action: "stream_stop", StreamID: s.StreamID, Message: "in use"}}})
			return true
		}
		wsConnectionsMachineIDMutex.Lock()
		svc := wsConnectionsMachineID[s.MachineID]
		wsConnectionsMachineIDMutex.Unlock()
		if svc == nil {
			h.mu.Unlock()
			sendStreamOut([]streamOut{{c, shotSignal{Action: "stream_stop", StreamID: s.StreamID, Message: "offline"}}})
			return true
		}
		if oldID, ok := h.byMachine[s.MachineID]; ok {
			if old := h.byID[oldID]; old != nil {
				stop := shotSignal{Action: "stream_stop", StreamID: old.ID, Message: "replaced"}
				outs = append(outs, streamOut{old.Browser, stop}, streamOut{old.Service, stop}, streamOut{old.Helper, stop})
				delete(h.byID, old.ID)
			}
			delete(h.byMachine, s.MachineID)
		}
		ses := &streamSession{ID: s.StreamID, MachineID: s.MachineID, Browser: c, Service: svc}
		h.byID[s.StreamID] = ses
		h.byMachine[s.MachineID] = s.StreamID
		outs = append(outs, streamOut{svc, s})
	case "stream_register":
		ses := h.byID[s.StreamID]
		if ses == nil || ses.MachineID != s.MachineID {
			h.mu.Unlock()
			sendStreamOut([]streamOut{{c, shotSignal{Action: "stream_stop", StreamID: s.StreamID, Message: "offline"}}})
			return true
		}
		if ses.Helper != nil && ses.Helper != c {
			outs = append(outs, streamOut{ses.Helper, shotSignal{Action: "stream_stop", StreamID: ses.ID, Message: "replaced"}})
		}
		ses.Helper = c
		if ses.PendingUpdate != nil {
			outs = append(outs, streamOut{c, *ses.PendingUpdate})
			ses.PendingUpdate = nil
		}
	case "stream_update":
		ses := h.byID[s.StreamID]
		if ses == nil || ses.Browser != c {
			break
		}
		up := streamCopyUpdate(s)
		if ses.Helper != nil {
			outs = append(outs, streamOut{ses.Helper, up})
		} else {
			ses.PendingUpdate = &up
		}
	case "stream_stop":
		ses := h.byID[s.StreamID]
		if ses == nil || (c != ses.Browser && c != ses.Service && c != ses.Helper) {
			break
		}
		msg := s.Message
		if msg == "" {
			msg = "user"
		}
		stop := shotSignal{Action: "stream_stop", StreamID: ses.ID, Message: msg}
		for _, peer := range []*wsConn{ses.Browser, ses.Service, ses.Helper} {
			if peer != nil && peer != c {
				outs = append(outs, streamOut{peer, stop})
			}
		}
		h.removeLocked(ses)
	case "stream_error":
		ses := h.byID[s.StreamID]
		if ses == nil || ses.Service != c {
			break
		}
		outs = append(outs,
			streamOut{ses.Browser, shotSignal{Action: "stream_error", StreamID: ses.ID, Message: s.Message}},
			streamOut{ses.Helper, shotSignal{Action: "stream_stop", StreamID: ses.ID, Message: "error"}},
		)
		h.removeLocked(ses)
	default:
		h.mu.Unlock()
		return false
	}
	h.mu.Unlock()
	sendStreamOut(outs)
	return true
}

func (h *streamHub) removeLocked(ses *streamSession) {
	delete(h.byID, ses.ID)
	if h.byMachine[ses.MachineID] == ses.ID {
		delete(h.byMachine, ses.MachineID)
	}
}

func (h *streamHub) RouteFrame(c *wsConn, streamID string, data []byte) bool {
	if streamID == "" {
		return false
	}
	h.mu.Lock()
	ses := h.byID[streamID]
	var browser *wsConn
	if ses != nil && ses.Helper == c {
		browser = ses.Browser
	}
	h.mu.Unlock()
	if browser != nil {
		if err := browser.WriteMessage(websocket.BinaryMessage, data); err != nil {
			log.Printf("failed to write stream frame: %v", err)
		}
	}
	return true
}

func (h *streamHub) Disconnect(c *wsConn) {
	var outs []streamOut
	h.mu.Lock()
	for _, ses := range h.byID {
		switch c {
		case ses.Browser:
			stop := shotSignal{Action: "stream_stop", StreamID: ses.ID, Message: "user"}
			outs = append(outs, streamOut{ses.Service, stop}, streamOut{ses.Helper, stop})
			h.removeLocked(ses)
		case ses.Service:
			stop := shotSignal{Action: "stream_stop", StreamID: ses.ID, Message: "machine"}
			outs = append(outs, streamOut{ses.Browser, stop}, streamOut{ses.Helper, stop})
			h.removeLocked(ses)
		case ses.Helper:
			ses.Helper = nil
		}
	}
	h.mu.Unlock()
	sendStreamOut(outs)
}
