package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"log"
	"sync"

	"github.com/gorilla/websocket"
)

// ShotFrame is the binary frame both the relay and the P2P data channel carry:
// 2-byte big-endian header length, JSON header, WebP image bytes.
const shotHeaderPrefix = 2

type shotSignal struct {
	Action         string          `json:"action"`
	MachineID      string          `json:"machine_id,omitempty"`
	ShotID         string          `json:"shot_id,omitempty"`
	MergeID        string          `json:"merge_id,omitempty"`
	MaxSide        int             `json:"max_side,omitempty"`
	Quality        int             `json:"quality,omitempty"`
	FPS            int             `json:"fps,omitempty"`
	StreamID       string          `json:"stream_id,omitempty"`
	DisplayIndices []int           `json:"display_indices,omitempty"`
	SDP            string          `json:"sdp,omitempty"`
	Candidate      json.RawMessage `json:"candidate,omitempty"`
	Message        string          `json:"message,omitempty"`
}

var (
	wallShotOwnersMu sync.Mutex
	wallShotOwners   = make(map[string]*wsConn)
)

func setWallShotOwner(shotID string, c *wsConn) {
	if shotID == "" || c == nil {
		return
	}
	wallShotOwnersMu.Lock()
	wallShotOwners[shotID] = c
	wallShotOwnersMu.Unlock()
}

func deleteWallShotOwner(shotID string, c *wsConn) {
	wallShotOwnersMu.Lock()
	if wallShotOwners[shotID] == c {
		delete(wallShotOwners, shotID)
	}
	wallShotOwnersMu.Unlock()
}

func takeWallShotOwner(shotID string, final bool) *wsConn {
	if shotID == "" {
		return nil
	}
	wallShotOwnersMu.Lock()
	owner := wallShotOwners[shotID]
	if final && owner != nil {
		delete(wallShotOwners, shotID)
	}
	wallShotOwnersMu.Unlock()
	return owner
}

func removeWallShotOwnerConn(c *wsConn) {
	wallShotOwnersMu.Lock()
	for id, owner := range wallShotOwners {
		if owner == c {
			delete(wallShotOwners, id)
		}
	}
	wallShotOwnersMu.Unlock()
}

type streamFrameMeta struct {
	MachineID    string `json:"machine_id"`
	ShotID       string `json:"shot_id"`
	StreamID     string `json:"stream_id"`
	DisplayIndex int    `json:"display_index"`
	Seq          uint64 `json:"seq"`
	Final        bool   `json:"final"`
}

type shotSession struct {
	browser   *wsConn
	machine   *wsConn
	machineID string
}

type shotHub struct {
	mu       sync.Mutex
	sessions map[string]*shotSession
}

func newShotHub() *shotHub {
	return &shotHub{sessions: make(map[string]*shotSession)}
}

type shotOutgoing struct {
	to  *wsConn
	msg shotSignal
}

func sendShotSignals(outs []shotOutgoing) {
	for _, o := range outs {
		if o.to == nil {
			continue
		}
		if err := o.to.WriteJSON(o.msg); err != nil {
			log.Printf("failed to send shot signal: %v", err)
		}
	}
}

// Handle routes P2P screenshot signaling between one browser and one agent.
func (h *shotHub) Handle(c *wsConn, s shotSignal) bool {
	switch s.Action {
	case "shot_offer", "shot_answer", "shot_ice", "shot_error", "shot_stop":
	default:
		return false
	}
	var outs []shotOutgoing
	if s.Action == "shot_offer" {
		wsConnectionsMachineIDMutex.Lock()
		machine := wsConnectionsMachineID[s.MachineID]
		wsConnectionsMachineIDMutex.Unlock()
		if machine == nil {
			sendShotSignals([]shotOutgoing{{c, shotSignal{Action: "shot_error", ShotID: s.ShotID, Message: "machine offline"}}})
			return true
		}
		s.MachineID = ""
		h.mu.Lock()
		if s.ShotID != "" {
			if old := h.sessions[s.ShotID]; old != nil && old.browser != c {
				h.mu.Unlock()
				sendShotSignals([]shotOutgoing{{c, shotSignal{Action: "shot_error", ShotID: s.ShotID, Message: "shot id in use"}}})
				return true
			}
			h.sessions[s.ShotID] = &shotSession{browser: c, machine: machine}
		}
		h.mu.Unlock()
		sendShotSignals([]shotOutgoing{{machine, s}})
		return true
	}

	h.mu.Lock()
	ses := h.sessions[s.ShotID]
	switch s.Action {
	case "shot_answer":
		if ses != nil && ses.machine == c {
			outs = append(outs, shotOutgoing{ses.browser, s})
		}
	case "shot_ice":
		if ses != nil {
			if c == ses.machine {
				outs = append(outs, shotOutgoing{ses.browser, s})
			} else if c == ses.browser {
				outs = append(outs, shotOutgoing{ses.machine, s})
			}
		}
	case "shot_error":
		if ses != nil && ses.machine == c {
			delete(h.sessions, s.ShotID)
			outs = append(outs, shotOutgoing{ses.browser, s})
		}
	case "shot_stop":
		if ses != nil && (c == ses.browser || c == ses.machine) {
			delete(h.sessions, s.ShotID)
			peer := ses.machine
			if c == ses.machine {
				peer = ses.browser
			}
			outs = append(outs, shotOutgoing{peer, s})
		}
	}
	h.mu.Unlock()
	sendShotSignals(outs)
	return true
}

func (h *shotHub) Disconnect(c *wsConn) {
	var outs []shotOutgoing
	h.mu.Lock()
	for id, ses := range h.sessions {
		if ses.machine == c {
			delete(h.sessions, id)
			outs = append(outs, shotOutgoing{ses.browser, shotSignal{Action: "shot_error", ShotID: id, Message: "machine disconnected"}})
		} else if ses.browser == c {
			delete(h.sessions, id)
			outs = append(outs, shotOutgoing{ses.machine, shotSignal{Action: "shot_stop", ShotID: id}})
		}
	}
	h.mu.Unlock()
	sendShotSignals(outs)
}

// parseShotFrame returns the header JSON and the image bytes of one frame.
func parseShotFrame(p []byte) ([]byte, []byte, bool) {
	if len(p) < shotHeaderPrefix {
		return nil, nil, false
	}
	n := int(binary.BigEndian.Uint16(p[:shotHeaderPrefix]))
	if n == 0 || shotHeaderPrefix+n > len(p) {
		return nil, nil, false
	}
	return p[shotHeaderPrefix : shotHeaderPrefix+n], p[shotHeaderPrefix+n:], true
}

// handleShotFrame relays one screenshot frame to its owning wall client or to chat browsers.
func handleShotFrame(c *wsConn, p []byte) {
	hdr, _, ok := parseShotFrame(p)
	if !ok {
		return
	}
	var meta streamFrameMeta
	if json.Unmarshal(hdr, &meta) != nil || meta.MachineID == "" {
		return
	}
	if meta.StreamID != "" {
		streamRelay.RouteFrame(c, meta.StreamID, p)
		return
	}
	wsConnectionsMachineIDMutex.Lock()
	trusted := wsConnectionsMachineID[meta.MachineID] == c
	wsConnectionsMachineIDMutex.Unlock()
	if !trusted {
		return
	}
	if owner := takeWallShotOwner(meta.ShotID, meta.Final); owner != nil {
		if err := owner.WriteMessage(websocket.BinaryMessage, p); err != nil {
			log.Printf("failed to send wall shot frame: %v", err)
		}
		return
	}
	wsChannel <- Message{Type: websocket.BinaryMessage, Data: bytes.NewBuffer(p), ChatOnly: true}
}
