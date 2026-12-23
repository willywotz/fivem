package main

import (
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
)

type Source struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	IsDefault bool   `json:"is_default"`
}

type MachineAudio struct {
	MachineID string   `json:"machine_id"`
	Hostname  string   `json:"hostname,omitempty"`
	Username  string   `json:"username,omitempty"`
	Online    bool     `json:"online"`
	Sources   []Source `json:"sources"`
}

type Signal struct {
	Action    string          `json:"action"`
	MachineID string          `json:"machine_id,omitempty"`
	Hostname  string          `json:"hostname,omitempty"`
	Username  string          `json:"username,omitempty"`
	SourceID  string          `json:"source_id,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Direct    bool            `json:"direct,omitempty"`
	SDP       string          `json:"sdp,omitempty"`
	Candidate json.RawMessage `json:"candidate,omitempty"`
	Sources   []Source        `json:"sources,omitempty"`
	Machines  []MachineAudio  `json:"machines,omitempty"`
	Online    bool            `json:"online,omitempty"`
	Message   string          `json:"message,omitempty"`
}

type audioSession struct {
	browser   *wsConn
	helper    *wsConn
	machineID string
	sourceID  string
}

type audioHub struct {
	mu           sync.Mutex
	helpers      map[string]*wsConn
	helperByConn map[*wsConn]string
	sources      map[string][]Source
	hostnames    map[string]string
	usernames    map[string]string
	sessions     map[string]*audioSession
	browsers     map[*wsConn]bool
}

func newAudioHub() *audioHub {
	return &audioHub{
		helpers:      make(map[string]*wsConn),
		helperByConn: make(map[*wsConn]string),
		sources:      make(map[string][]Source),
		hostnames:    make(map[string]string),
		usernames:    make(map[string]string),
		sessions:     make(map[string]*audioSession),
		browsers:     make(map[*wsConn]bool),
	}
}

func (h *audioHub) addBrowser(c *wsConn) {
	h.mu.Lock()
	h.browsers[c] = true
	h.mu.Unlock()
}

func (h *audioHub) removeBrowser(c *wsConn) {
	h.mu.Lock()
	delete(h.browsers, c)
	h.mu.Unlock()
}

type outgoing struct {
	to  *wsConn
	msg Signal
}

func sendSignal(outs []outgoing) {
	for _, o := range outs {
		if o.to == nil {
			continue
		}
		if err := o.to.WriteJSON(o.msg); err != nil {
			log.Printf("failed to send audio signal: %v", err)
		}
	}
}

func (h *audioHub) Handle(c *wsConn, s Signal) bool {
	if !strings.HasPrefix(s.Action, "audio_") {
		return false
	}
	var outs []outgoing
	h.mu.Lock()
	switch s.Action {
	case "audio_register":
		if s.MachineID != "" {
			if prev, ok := h.helperByConn[c]; ok && prev != s.MachineID && h.helpers[prev] == c {
				delete(h.helpers, prev)
				for sid, ses := range h.sessions {
					if ses.machineID == prev {
						if ses.helper == c {
							outs = append(outs, outgoing{c, Signal{Action: "audio_stop", SessionID: sid}})
						}
						outs = append(outs, outgoing{ses.browser, Signal{Action: "audio_error", SessionID: sid, Message: "helper re-registered"}})
						delete(h.sessions, sid)
					}
				}
			}
			if old := h.helpers[s.MachineID]; old != nil && old != c {
				delete(h.helperByConn, old)
				for sid, ses := range h.sessions {
					if ses.machineID == s.MachineID {
						if ses.helper != nil {
							outs = append(outs, outgoing{ses.helper, Signal{Action: "audio_stop", SessionID: sid}})
						}
						outs = append(outs, outgoing{ses.browser, Signal{Action: "audio_error", SessionID: sid, Message: "helper reconnected"}})
						delete(h.sessions, sid)
					}
				}
			}
			h.helpers[s.MachineID] = c
			h.helperByConn[c] = s.MachineID
			h.hostnames[s.MachineID] = s.Hostname
			h.usernames[s.MachineID] = s.Username
		}
	case "audio_sources":
		if s.MachineID != "" && h.helpers[s.MachineID] == c {
			srcs := append([]Source{}, s.Sources...)
			h.sources[s.MachineID] = srcs
			for b := range h.browsers {
				outs = append(outs, outgoing{b, Signal{
					Action:    "audio_sources",
					MachineID: s.MachineID,
					Hostname:  h.hostnames[s.MachineID],
					Username:  h.usernames[s.MachineID],
					Sources:   srcs,
				}})
			}
		}
	case "audio_list":
		outs = append(outs, outgoing{c, Signal{Action: "audio_machines", Machines: h.machinesLocked()}})
	case "audio_offer":
		if s.SessionID == "" || s.MachineID == "" {
			break
		}
		helper := h.helpers[s.MachineID]
		if helper == nil {
			outs = append(outs, outgoing{c, Signal{Action: "audio_error", SessionID: s.SessionID, Message: "machine offline"}})
			break
		}
		if old := h.sessions[s.SessionID]; old != nil {
			if old.browser != c {
				outs = append(outs, outgoing{c, Signal{Action: "audio_error", SessionID: s.SessionID, Message: "session id in use"}})
				break
			}
			if old.helper != helper {
				outs = append(outs, outgoing{old.helper, Signal{Action: "audio_stop", SessionID: s.SessionID}})
			}
		}
		h.sessions[s.SessionID] = &audioSession{browser: c, helper: helper, machineID: s.MachineID, sourceID: s.SourceID}
		outs = append(outs, outgoing{helper, s})
	case "audio_ice":
		ses := h.sessions[s.SessionID]
		if ses == nil {
			break
		}
		var target *wsConn
		if c == ses.helper {
			target = ses.browser
		} else if ses.browser == c {
			target = ses.helper
		}
		if target != nil {
			outs = append(outs, outgoing{target, s})
		}
	case "audio_stop":
		ses := h.sessions[s.SessionID]
		if ses == nil || ses.browser != c {
			break
		}
		delete(h.sessions, s.SessionID)
		if ses.helper != nil {
			outs = append(outs, outgoing{ses.helper, Signal{Action: "audio_stop", SessionID: s.SessionID}})
		}
	case "audio_answer":
		ses := h.sessions[s.SessionID]
		if ses == nil || ses.helper != c {
			break
		}
		outs = append(outs, outgoing{ses.browser, Signal{Action: "audio_answer", SessionID: s.SessionID, SDP: s.SDP}})
	case "audio_error":
		ses := h.sessions[s.SessionID]
		if ses == nil || ses.helper != c {
			break
		}
		delete(h.sessions, s.SessionID)
		outs = append(outs, outgoing{ses.browser, Signal{Action: "audio_error", SessionID: s.SessionID, Message: s.Message}})
	}
	h.mu.Unlock()
	sendSignal(outs)
	return true
}

func (h *audioHub) machinesLocked() []MachineAudio {
	ids := make(map[string]bool)
	for id := range h.sources {
		ids[id] = true
	}
	for id := range h.helpers {
		ids[id] = true
	}
	order := make([]string, 0, len(ids))
	for id := range ids {
		order = append(order, id)
	}
	sort.Strings(order)
	list := make([]MachineAudio, 0, len(order))
	for _, id := range order {
		srcs := append([]Source{}, h.sources[id]...)
		list = append(list, MachineAudio{
			MachineID: id,
			Hostname:  h.hostnames[id],
			Username:  h.usernames[id],
			Online:    h.helpers[id] != nil,
			Sources:   srcs,
		})
	}
	return list
}

func (h *audioHub) Disconnect(c *wsConn) {
	var outs []outgoing
	h.mu.Lock()
	if machineID, ok := h.helperByConn[c]; ok {
		delete(h.helperByConn, c)
		if h.helpers[machineID] == c {
			delete(h.helpers, machineID)
		}
		for sid, ses := range h.sessions {
			if ses.helper == c || ses.machineID == machineID {
				outs = append(outs, outgoing{ses.browser, Signal{Action: "audio_error", SessionID: sid, Message: "helper disconnected"}})
				delete(h.sessions, sid)
			}
		}
		list := h.machinesLocked()
		for b := range h.browsers {
			outs = append(outs, outgoing{b, Signal{Action: "audio_machines", Machines: list}})
		}
	}
	if h.browsers[c] {
		delete(h.browsers, c)
	}
	for sid, ses := range h.sessions {
		if ses.browser == c {
			if ses.helper != nil {
				outs = append(outs, outgoing{ses.helper, Signal{Action: "audio_stop", SessionID: sid}})
			}
			delete(h.sessions, sid)
		}
	}
	h.mu.Unlock()
	sendSignal(outs)
}
