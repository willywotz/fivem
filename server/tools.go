package main

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
)

type termOwner struct {
	browser   *wsConn
	machineID string
}

var (
	termSessionsMu sync.Mutex
	termSessions   = make(map[string]termOwner)
)

func trackTermSession(sessionID string, browser *wsConn, machineID string) bool {
	if sessionID == "" || browser == nil || machineID == "" {
		return false
	}
	termSessionsMu.Lock()
	defer termSessionsMu.Unlock()
	if _, exists := termSessions[sessionID]; exists {
		return false
	}
	termSessions[sessionID] = termOwner{browser: browser, machineID: machineID}
	return true
}

func deleteTermSession(sessionID string) {
	if sessionID == "" {
		return
	}
	termSessionsMu.Lock()
	delete(termSessions, sessionID)
	termSessionsMu.Unlock()
}

func deleteTermSessionForMachine(sessionID, machineID string) {
	if sessionID == "" {
		return
	}
	termSessionsMu.Lock()
	if owner, ok := termSessions[sessionID]; ok && owner.machineID == machineID {
		delete(termSessions, sessionID)
	}
	termSessionsMu.Unlock()
}

func clearMachineTermSessions(machineID string) {
	termSessionsMu.Lock()
	for id, owner := range termSessions {
		if owner.machineID == machineID {
			delete(termSessions, id)
		}
	}
	termSessionsMu.Unlock()
}

// closeBrowserTermSessions terminates any agent terminals opened by a browser
// connection that just disconnected so remote shells are not left orphaned.
func closeBrowserTermSessions(c *wsConn) {
	if c == nil {
		return
	}
	type pendingClose struct {
		sessionID string
		machineID string
	}
	var toClose []pendingClose
	termSessionsMu.Lock()
	for id, owner := range termSessions {
		if owner.browser == c {
			toClose = append(toClose, pendingClose{sessionID: id, machineID: owner.machineID})
			delete(termSessions, id)
		}
	}
	termSessionsMu.Unlock()

	for _, item := range toClose {
		wsConnectionsMachineIDMutex.Lock()
		target := wsConnectionsMachineID[item.machineID]
		wsConnectionsMachineIDMutex.Unlock()
		if target == nil {
			continue
		}
		if err := target.WriteJSON(map[string]any{
			"action":     "term_close",
			"machine_id": item.machineID,
			"session_id": item.sessionID,
		}); err != nil {
			log.Printf("Error sending term_close for %s to machine %s: %v", item.sessionID, item.machineID, err)
		}
	}
}

const (
	maxToolFileNameBytes  = 255
	maxToolFilePathBytes  = 1024
	maxToolTransferBytes  = int64(2) << 30 // 2 GiB
	maxToolChunkDataBytes = 256 * 1024     // 256 KiB base64
	maxToolTermInputBytes = 8192
)

type toolMessage struct {
	Action     string `json:"action"`
	MachineID  string `json:"machine_id"`
	TransferID string `json:"transfer_id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Offset     int64  `json:"offset"`
	Data       string `json:"data"`
	RequestID  string `json:"request_id"`
	SessionID  string `json:"session_id"`
	Shell      string `json:"shell"`
	Op         string `json:"op"`
	PID        int    `json:"pid"`
}

func validToolID(id string) bool {
	return len(id) >= 1 && len(id) <= 64 && validShotID(id)
}

func validToolFileName(name string) bool {
	if len(name) < 1 || len(name) > maxToolFileNameBytes || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, `/\`)
}

func validToolServiceName(name string) bool {
	if len(name) < 1 || len(name) > 256 || strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == ' ' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validToolServiceOp(op string) bool {
	return op == "start" || op == "stop" || op == "restart"
}

func writeToolError(c *wsConn, msg toolMessage, errText string) {
	var payload any
	switch msg.Action {
	case "file_begin", "file_chunk", "file_end":
		payload = map[string]any{
			"action":      "file_result",
			"machine_id":  msg.MachineID,
			"transfer_id": msg.TransferID,
			"ok":          false,
			"error":       errText,
		}
	case "term_open", "term_input", "term_close":
		payload = map[string]any{
			"action":     "term_exit",
			"machine_id": msg.MachineID,
			"session_id": msg.SessionID,
			"error":      errText,
		}
	case "task_list", "task_kill":
		kind := "list"
		if msg.Action == "task_kill" {
			kind = "kill"
		}
		payload = map[string]any{
			"action":     "task_result",
			"machine_id": msg.MachineID,
			"request_id": msg.RequestID,
			"kind":       kind,
			"ok":         false,
			"error":      errText,
		}
	case "service_list", "service_action":
		payload = map[string]any{
			"action":     "service_result",
			"machine_id": msg.MachineID,
			"request_id": msg.RequestID,
			"ok":         false,
			"error":      errText,
		}
	default:
		return
	}
	if err := c.WriteJSON(payload); err != nil {
		log.Printf("failed to write tool error: %v", err)
	}
}

func validateToolRequest(msg toolMessage) string {
	if msg.MachineID == "" || len(msg.MachineID) > maxMachineIDBytes {
		return "invalid machine_id"
	}
	switch msg.Action {
	case "file_begin":
		if !validToolID(msg.TransferID) {
			return "invalid transfer_id"
		}
		if !validToolFileName(msg.Name) {
			return "invalid file name"
		}
		if len(msg.Path) > maxToolFilePathBytes {
			return "path too long"
		}
		if msg.Size < 0 || msg.Size > maxToolTransferBytes {
			return "invalid transfer size"
		}
	case "file_chunk":
		if !validToolID(msg.TransferID) {
			return "invalid transfer_id"
		}
		if msg.Offset < 0 {
			return "invalid offset"
		}
		if len(msg.Data) > maxToolChunkDataBytes {
			return "chunk too large"
		}
	case "file_end":
		if !validToolID(msg.TransferID) {
			return "invalid transfer_id"
		}
	case "term_open":
		if !validToolID(msg.SessionID) {
			return "invalid session_id"
		}
		if msg.Shell != "" && msg.Shell != "cmd" && msg.Shell != "powershell" {
			return "invalid shell"
		}
	case "term_input":
		if !validToolID(msg.SessionID) {
			return "invalid session_id"
		}
		if len(msg.Data) > maxToolTermInputBytes {
			return "input too large"
		}
	case "term_close":
		if !validToolID(msg.SessionID) {
			return "invalid session_id"
		}
	case "task_list":
		if !validToolID(msg.RequestID) {
			return "invalid request_id"
		}
	case "task_kill":
		if !validToolID(msg.RequestID) {
			return "invalid request_id"
		}
		if msg.PID <= 0 {
			return "invalid pid"
		}
	case "service_list":
		if !validToolID(msg.RequestID) {
			return "invalid request_id"
		}
	case "service_action":
		if !validToolID(msg.RequestID) {
			return "invalid request_id"
		}
		if !validToolServiceName(msg.Name) {
			return "invalid service name"
		}
		if !validToolServiceOp(msg.Op) {
			return "invalid service op"
		}
	}
	return ""
}

// handleToolMessage forwards validated browser tool commands to target agents
// and broadcasts trusted agent tool results to browsers.
func handleToolMessage(c *wsConn, p []byte) bool {
	var msg toolMessage
	if json.Unmarshal(p, &msg) != nil {
		return false
	}

	switch msg.Action {
	case "file_result", "term_output", "term_exit", "task_result", "service_result":
		wsConnectionsMachineIDMutex.Lock()
		trusted := msg.MachineID != "" && wsConnectionsMachineID[msg.MachineID] == c
		wsConnectionsMachineIDMutex.Unlock()
		if trusted {
			if msg.Action == "term_exit" {
				deleteTermSessionForMachine(msg.SessionID, msg.MachineID)
			}
			wsChannel <- Message{Type: websocket.TextMessage, Data: bytes.NewBuffer(p), ChatOnly: true}
		}
		return true

	case "file_begin", "file_chunk", "file_end",
		"term_open", "term_input", "term_close",
		"task_list", "task_kill",
		"service_list", "service_action":
		if errText := validateToolRequest(msg); errText != "" {
			writeToolError(c, msg, errText)
			return true
		}
		if msg.Action == "term_close" {
			deleteTermSession(msg.SessionID)
		}
		wsConnectionsMachineIDMutex.Lock()
		target := wsConnectionsMachineID[msg.MachineID]
		wsConnectionsMachineIDMutex.Unlock()
		if target == nil {
			writeToolError(c, msg, "machine offline")
			return true
		}
		tracked := false
		if msg.Action == "term_open" {
			tracked = trackTermSession(msg.SessionID, c, msg.MachineID)
		}
		if err := target.WriteMessage(websocket.TextMessage, p); err != nil {
			if tracked {
				deleteTermSession(msg.SessionID)
			}
			log.Printf("Error sending %s to machine %s: %v", msg.Action, msg.MachineID, err)
			writeToolError(c, msg, "failed to forward tool command")
		}
		return true
	}
	return false
}
