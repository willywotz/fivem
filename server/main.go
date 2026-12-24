package main

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/gorilla/websocket"
)

//go:embed static/*
var staticFS embed.FS

var upgrader = websocket.Upgrader{
	// ReadBufferSize:  1024,
	// WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		// Allow all origins for simplicity in example.
		// In production, tighten this for security!
		// Example: return r.Host == "yourdomain.com" || r.Host == "www.yourdomain.com"
		return true
	},
}

var (
	wsConnections               = make(map[*wsConn]bool)
	wsConnPages                 = make(map[*wsConn]string)
	wsConnectionsMutex          = &sync.Mutex{}
	wsConnectionsMachineID      = make(map[string]*wsConn)
	wsMachineInfo               = make(map[string]registeredMachine)
	wsConnectionsMachineIDMutex = &sync.Mutex{}
	wsChannel                   = make(chan Message, 100)
	audioRelay                  = newAudioHub()
	shotRelay                   = newShotHub()
	streamRelay                 = newStreamHub()
)

type Message struct {
	Type     int           `json:"type"`
	Data     *bytes.Buffer `json:"data"`
	ChatOnly bool          `json:"-"`
}

func isBroadcastTarget(browser bool, page string, msg Message) bool {
	if !browser {
		return false
	}
	return !(msg.ChatOnly && (page == "audio" || page == "wall"))
}

func serveStaticHTML(w http.ResponseWriter, name string) {
	htmlContent, err := staticFS.ReadFile(name)
	if err != nil {
		http.Error(w, "failed to load "+name, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(htmlContent)
}

func wsHandler(w http.ResponseWriter, r *http.Request) {
	raw, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("failed to upgrade connection: %v", err)
		return
	}
	c := &wsConn{Conn: raw, id: newConnID()}
	browser := r.URL.Query().Get("b") == "true"
	page := r.URL.Query().Get("page")
	defer func() {
		wsConnectionsMutex.Lock()
		delete(wsConnections, c)
		delete(wsConnPages, c)
		wsConnectionsMutex.Unlock()
		audioRelay.Disconnect(c)
		shotRelay.Disconnect(c)
		removeWallShotOwnerConn(c)
		closeBrowserTermSessions(c)
		if browser {
			audioRelay.removeBrowser(c)
		}
		wsConnectionsMachineIDMutex.Lock()
		var removedIDs []string
		for id, conn := range wsConnectionsMachineID {
			if conn == c {
				delete(wsConnectionsMachineID, id)
				delete(wsMachineInfo, id)
				removedIDs = append(removedIDs, id)
			}
		}
		wsConnectionsMachineIDMutex.Unlock()
		streamRelay.Disconnect(c)
		for _, id := range removedIDs {
			clearMachineTermSessions(id)
		}
		if len(removedIDs) > 0 {
			broadcastRegisteredMachines()
		}
		_ = c.Close()
	}()

	const readTimeout = 60 * time.Second
	extendDeadline := func() {
		_ = c.SetReadDeadline(time.Now().Add(readTimeout))
	}
	extendDeadline()
	c.SetPongHandler(func(string) error {
		extendDeadline()
		return nil
	})

	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if err := c.WriteMessage(websocket.PingMessage, []byte("ping")); err != nil {
					return
				}
			}
		}
	}()

	wsConnectionsMutex.Lock()
	wsConnections[c] = browser
	wsConnPages[c] = page
	wsConnectionsMutex.Unlock()
	if browser {
		audioRelay.addBrowser(c)
		_ = c.WriteJSON(helloMessage{Action: "hello", ClientID: c.id})
		_ = c.WriteJSON(registeredMachines{Action: "registered_machines", Machines: registeredMachineList()})
	}
	log.Printf("Client connected from %s", r.RemoteAddr)

	for {
		messageType, p, err := c.ReadMessage()
		if err != nil {
			log.Printf("Error reading message: %v", err)
			break
		}
		extendDeadline()
		if messageType == websocket.TextMessage {
			handleText(c, p)
		} else if messageType == websocket.BinaryMessage {
			handleShotFrame(c, p)
		}
	}

	log.Printf("Client disconnected from %s", r.RemoteAddr)
}

func handleText(c *wsConn, p []byte) {
	if len(p) >= 4 && string(p[:4]) == "ping" {
		if err := c.WriteMessage(websocket.PongMessage, []byte("pong")); err != nil {
			log.Printf("Error writing pong message: %v", err)
		}
		return
	}
	if len(p) >= 10 && string(p[:10]) == "screenshot" {
		handleScreenshotCommand(c, p)
		return
	}
	if len(p) >= 5 && string(p[:5]) == "shell" {
		handleShellCommand(c, p)
		return
	}

	var sig Signal
	if err := json.Unmarshal(p, &sig); err == nil && strings.HasPrefix(sig.Action, "audio_") {
		audioRelay.Handle(c, sig)
		return
	}
	var shot shotSignal
	if err := json.Unmarshal(p, &shot); err == nil {
		if strings.HasPrefix(shot.Action, "stream_") && streamRelay.Handle(c, shot) {
			return
		}
		if shotRelay.Handle(c, shot) {
			return
		}
	}
	if handleToolMessage(c, p) {
		return
	}

	var data struct {
		Action    string `json:"action"`
		MachineID string `json:"machine_id"`
		Hostname  string `json:"hostname"`
		Username  string `json:"username"`
		Text      string `json:"text"`

		Data  any    `json:"data"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(p, &data); err != nil {
		return
	}

	if data.Action == "register" && data.MachineID != "" {
		wsConnectionsMachineIDMutex.Lock()
		wsConnectionsMachineID[data.MachineID] = c
		wsMachineInfo[data.MachineID] = registeredMachine{MachineID: data.MachineID, Hostname: data.Hostname, Username: data.Username}
		wsConnectionsMachineIDMutex.Unlock()
		log.Printf("Registered machine ID: %s", data.MachineID)
		broadcastJSON(machineEvent{
			Action:    "machine_event",
			Event:     "register",
			MachineID: data.MachineID,
			Text:      fmt.Sprintf("Machine %s registered with hostname %s, username %s", data.MachineID, data.Hostname, data.Username),
			Time:      nowRFC3339(),
		})
		broadcastRegisteredMachines()
	} else if data.Action == "unregister" && data.MachineID != "" {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, data.MachineID)
		delete(wsMachineInfo, data.MachineID)
		wsConnectionsMachineIDMutex.Unlock()
		log.Printf("Unregistered machine ID: %s", data.MachineID)
		broadcastJSON(machineEvent{
			Action:    "machine_event",
			Event:     "unregister",
			MachineID: data.MachineID,
			Text:      fmt.Sprintf("Machine %s unregistered", data.MachineID),
			Time:      nowRFC3339(),
		})
		broadcastRegisteredMachines()
	} else if data.Action == "chat" {
		handleChat(c, data.MachineID, data.Text)
	} else if data.Action == "screenshot" {
		wsConnectionsMachineIDMutex.Lock()
		trusted := wsConnectionsMachineID[data.MachineID] == c
		wsConnectionsMachineIDMutex.Unlock()
		if !trusted {
			return
		}
		log.Printf("Received screenshot data from %s, %s, %s", data.MachineID, data.Hostname, data.Username)
		wsChannel <- Message{
			Type:     websocket.TextMessage,
			Data:     bytes.NewBuffer(p),
			ChatOnly: true,
		}
	} else if data.Action == "shell_result" {
		wsConnectionsMachineIDMutex.Lock()
		isMachine := wsConnectionsMachineID[data.MachineID] == c
		wsConnectionsMachineIDMutex.Unlock()
		if !isMachine {
			return
		}
		log.Printf("Received shell result from %s", data.MachineID)
		wsChannel <- Message{
			Type: websocket.TextMessage,
			Data: bytes.NewBuffer(p),
		}
	}
}

const maxChatBytes = 4096
const maxMachineIDBytes = 128

func newConnID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type helloMessage struct {
	Action   string `json:"action"`
	ClientID string `json:"client_id"`
}

type registeredMachine struct {
	MachineID string `json:"machine_id"`
	Hostname  string `json:"hostname"`
	Username  string `json:"username"`
}

type registeredMachines struct {
	Action   string              `json:"action"`
	Machines []registeredMachine `json:"machines"`
}

type machineEvent struct {
	Action    string `json:"action"`
	Event     string `json:"event"`
	MachineID string `json:"machine_id"`
	Text      string `json:"text"`
	Time      string `json:"time"`
}

type chatMessage struct {
	Action    string `json:"action"`
	MachineID string `json:"machine_id"`
	ClientID  string `json:"client_id,omitempty"`
	Text      string `json:"text"`
	Time      string `json:"time"`
}

type commandResult struct {
	Action    string `json:"action"`
	MachineID string `json:"machine_id"`
	OK        bool   `json:"ok"`
	Text      string `json:"text"`
	Time      string `json:"time"`
}

type chatError struct {
	Action    string `json:"action"`
	MachineID string `json:"machine_id"`
	Message   string `json:"message"`
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func broadcastJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("failed to encode broadcast: %v", err)
		return
	}
	wsChannel <- Message{Type: websocket.TextMessage, Data: bytes.NewBuffer(b)}
}

func registeredMachineList() []registeredMachine {
	wsConnectionsMachineIDMutex.Lock()
	defer wsConnectionsMachineIDMutex.Unlock()
	list := make([]registeredMachine, 0, len(wsMachineInfo))
	for _, m := range wsMachineInfo {
		list = append(list, m)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].MachineID < list[j].MachineID })
	return list
}

func broadcastRegisteredMachines() {
	broadcastJSON(registeredMachines{Action: "registered_machines", Machines: registeredMachineList()})
}

func writeCommandResult(c *wsConn, machineID string, ok bool, text string) {
	if err := c.WriteJSON(commandResult{
		Action:    "command_result",
		MachineID: machineID,
		OK:        ok,
		Text:      text,
		Time:      nowRFC3339(),
	}); err != nil {
		log.Printf("failed to write command result: %v", err)
	}
}

func handleChat(c *wsConn, machineID, raw string) {
	text := strings.TrimSpace(raw)
	if machineID == "" || len(machineID) > maxMachineIDBytes || text == "" || len(text) > maxChatBytes {
		if err := c.WriteJSON(chatError{
			Action:    "chat_error",
			MachineID: machineID,
			Message:   "chat message is empty, too long, or has no machine",
		}); err != nil {
			log.Printf("failed to write chat error: %v", err)
		}
		return
	}
	msg := chatMessage{
		Action:    "chat",
		MachineID: machineID,
		ClientID:  c.id,
		Text:      text,
		Time:      nowRFC3339(),
	}
	broadcastJSON(msg)
	wsConnectionsMachineIDMutex.Lock()
	target := wsConnectionsMachineID[machineID]
	wsConnectionsMachineIDMutex.Unlock()
	if target != nil && target != c {
		if err := target.WriteJSON(msg); err != nil {
			log.Printf("failed to forward chat to %s: %v", machineID, err)
		}
	}
}

func shotIDArg(parts []string) string {
	for _, part := range parts {
		if strings.HasPrefix(part, "shot_id=") {
			id := strings.TrimPrefix(part, "shot_id=")
			if len(id) > 0 && len(id) <= 64 && validShotID(id) {
				return id
			}
		}
	}
	return ""
}

func validShotID(id string) bool {
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func shotIntArg(parts []string, prefix string, minVal, maxVal int) int {
	for _, part := range parts {
		if raw, ok := strings.CutPrefix(part, prefix); ok {
			if n, err := strconv.Atoi(raw); err == nil && n >= minVal && n <= maxVal {
				return n
			}
		}
	}
	return 0
}

func takeScreenshotPayload(shotID string, maxSide, quality int) []byte {
	var b strings.Builder
	b.WriteString("take_screenshot")
	if shotID != "" {
		b.WriteString(" shot_id=")
		b.WriteString(shotID)
	}
	if maxSide > 0 {
		b.WriteString(" max_side=")
		b.WriteString(strconv.Itoa(maxSide))
	}
	if quality > 0 {
		b.WriteString(" quality=")
		b.WriteString(strconv.Itoa(quality))
	}
	return []byte(b.String())
}

func isWallConn(c *wsConn) bool {
	wsConnectionsMutex.Lock()
	defer wsConnectionsMutex.Unlock()
	return wsConnPages[c] == "wall"
}

func handleScreenshotCommand(c *wsConn, p []byte) {
	parts := strings.Split(string(p), " ")
	if len(parts) < 2 || len(parts[1]) < 3 {
		writeCommandResult(c, "", false, "Invalid screenshot command")
		return
	}
	shotID := shotIDArg(parts)
	maxSide := shotIntArg(parts, "max_side=", 160, 3840)
	quality := shotIntArg(parts, "quality=", 10, 90)
	payload := takeScreenshotPayload(shotID, maxSide, quality)
	wallOwner := isWallConn(c) && shotID != ""
	if strings.HasPrefix(parts[1], "all") {
		if wallOwner {
			setWallShotOwner(shotID, c)
		}
		wsConnectionsMachineIDMutex.Lock()
		for machineID, targetConn := range wsConnectionsMachineID {
			if err := targetConn.WriteMessage(websocket.TextMessage, payload); err != nil {
				log.Printf("Error sending screenshot command to machine ID %s: %v", machineID, err)
				writeCommandResult(c, machineID, false, "Failed to send screenshot command to machine ID "+machineID)
				continue
			}
			writeCommandResult(c, machineID, true, "Screenshot command sent to machine ID "+machineID)
		}
		wsConnectionsMachineIDMutex.Unlock()
		return
	}
	if strings.HasPrefix(parts[1], "machine_id=") {
		targetMachineID := parts[1][11:]
		if targetMachineID == "" {
			writeCommandResult(c, "", false, "Invalid screenshot command")
			return
		}
		wsConnectionsMachineIDMutex.Lock()
		targetConn, exists := wsConnectionsMachineID[targetMachineID]
		wsConnectionsMachineIDMutex.Unlock()
		if !exists {
			writeCommandResult(c, targetMachineID, false, "Machine ID not found")
			return
		}
		// Record wall ownership before writing so an immediate reply cannot race ahead of registration.
		if wallOwner {
			setWallShotOwner(shotID, c)
		}
		if err := targetConn.WriteMessage(websocket.TextMessage, payload); err != nil {
			if wallOwner {
				deleteWallShotOwner(shotID, c)
			}
			log.Printf("Error sending screenshot command to machine ID %s: %v", targetMachineID, err)
			writeCommandResult(c, targetMachineID, false, "Failed to send screenshot command")
			return
		}
		writeCommandResult(c, targetMachineID, true, "Screenshot command sent to machine ID "+targetMachineID)
		return
	}
	writeCommandResult(c, "", false, "Invalid screenshot command")
}

const maxShellCommandBytes = 2048

type shellRequest struct {
	Action  string `json:"action"`
	Command string `json:"command"`
}

func handleShellCommand(c *wsConn, p []byte) {
	rest := strings.TrimSpace(strings.TrimPrefix(string(p), "shell"))
	if !strings.HasPrefix(rest, "machine_id=") {
		writeCommandResult(c, "", false, "Invalid shell command")
		return
	}
	machineID, command, ok := strings.Cut(strings.TrimPrefix(rest, "machine_id="), " ")
	command = strings.TrimSpace(command)
	if !ok || machineID == "" || len(machineID) > maxMachineIDBytes || command == "" || len(command) > maxShellCommandBytes {
		writeCommandResult(c, "", false, "Invalid shell command")
		return
	}
	wsConnectionsMachineIDMutex.Lock()
	targetConn, exists := wsConnectionsMachineID[machineID]
	wsConnectionsMachineIDMutex.Unlock()
	if !exists {
		writeCommandResult(c, machineID, false, "Machine ID not found")
		return
	}
	if err := targetConn.WriteJSON(shellRequest{Action: "shell", Command: command}); err != nil {
		log.Printf("Error sending shell command to machine ID %s: %v", machineID, err)
		writeCommandResult(c, machineID, false, "Failed to send shell command")
		return
	}
	writeCommandResult(c, machineID, true, "Shell command sent to machine ID "+machineID)
}

type Status struct {
	MachineID string `json:"machine_id"`
	Hostname  string `json:"hostname"`
	Username  string `json:"username"`
	IP        string `json:"ip"`
	Country   string `json:"country"`
	From      string `json:"from"`
	Status    string `json:"status"`
	Version   string `json:"version"`

	Time time.Time `json:"time"`
}

func main() {
	status := make([]Status, 0)
	statusMu := &sync.Mutex{}

	go func() {
		for range time.Tick(4 * time.Hour) {
			statusMu.Lock()
			newStatus := make([]Status, 0)
			for _, s := range status {
				if time.Since(s.Time) < 24*time.Hour {
					newStatus = append(newStatus, s)
				}
			}
			status = newStatus
			statusMu.Unlock()
		}
	}()

	http.HandleFunc("/ws", wsHandler)

	iceCfg := loadICEConfig(os.Getenv)
	http.HandleFunc("/v1/turn-credentials", iceCfg.handler(time.Now))

	http.HandleFunc("/chat", func(w http.ResponseWriter, r *http.Request) {
		serveStaticHTML(w, "static/index.html")
	})
	http.HandleFunc("/audio", func(w http.ResponseWriter, r *http.Request) {
		serveStaticHTML(w, "static/audio.html")
	})
	http.HandleFunc("/wall", func(w http.ResponseWriter, r *http.Request) {
		serveStaticHTML(w, "static/wall.html")
	})

	go func() {
		for msg := range wsChannel {
			wsConnectionsMutex.Lock()
			targets := make([]*wsConn, 0, len(wsConnections))
			for conn, b := range wsConnections {
				if isBroadcastTarget(b, wsConnPages[conn], msg) {
					targets = append(targets, conn)
				}
			}
			wsConnectionsMutex.Unlock()
			for _, conn := range targets {
				if err := conn.WriteMessage(msg.Type, msg.Data.Bytes()); err != nil {
					log.Printf("Error sending message to client: %v", err)
				}
			}
		}
	}()

	http.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		statusMu.Lock()
		defer statusMu.Unlock()

		if r.Method == http.MethodPost {
			var newStatus Status
			defer func() { _ = r.Body.Close() }()
			if err := json.NewDecoder(r.Body).Decode(&newStatus); err != nil {
				hostname := r.Header.Get("Client-Hostname")
				log.Printf("[%v]: failed to decode request body: %v\n", hostname, err)
				http.Error(w, "Invalid request body", http.StatusBadRequest)
				return
			}
			newStatus.IP = r.Header.Get("Cf-Connecting-Ip")
			newStatus.Country = r.Header.Get("Cf-Ipcountry")
			newStatus.Time = time.Now()
			buf := bytes.NewBuffer(nil)
			if err := json.NewEncoder(buf).Encode(newStatus); err != nil {
				log.Printf("[%v]: failed to encode status data: %v\n", newStatus.Hostname, err)
				http.Error(w, "failed to encode status data", http.StatusInternalServerError)
				return
			}
			wsChannel <- Message{
				Type: websocket.TextMessage,
				Data: buf,
			}
			status = append(status, newStatus)
			w.WriteHeader(http.StatusCreated)
			return
		}

		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	})

	http.HandleFunc("/get-status", func(w http.ResponseWriter, r *http.Request) {
		statusMu.Lock()
		defer statusMu.Unlock()

		var data struct {
			Items      []Status `json:"items"`
			TotalItems int      `json:"total_items"`
			Page       int      `json:"page"`
			PerPage    int      `json:"per_page"`
			Reversed   bool     `json:"reversed"`
		}

		data.Page = 1
		data.PerPage = 100
		data.Reversed = true

		if r.URL.Query().Get("page") != "" {
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			if err == nil && page > 0 {
				data.Page = page
			}
		}

		if r.URL.Query().Get("per_page") != "" {
			perPage, err := strconv.Atoi(r.URL.Query().Get("per_page"))
			if err == nil && perPage > 0 && perPage <= 100 {
				data.PerPage = perPage
			}
		}

		if r.URL.Query().Get("reversed") == "false" {
			data.Reversed = false
		}

		items := make([]Status, len(status))
		copy(items, status)

		if data.Reversed {
			for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
				items[i], items[j] = items[j], items[i]
			}
		}

		start := (data.Page - 1) * data.PerPage
		end := start + data.PerPage
		if start >= len(items) {
			data.Items = []Status{}
		} else if end > len(items) {
			data.Items = items[start:]
		} else {
			data.Items = items[start:end]
		}

		data.TotalItems = len(items)

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "max-age=0")
		if err := json.NewEncoder(w).Encode(data); err != nil {
			log.Printf("failed to encode status: %v\n", err)
			http.Error(w, "failed to encode status", http.StatusInternalServerError)
			return
		}
	})

	http.HandleFunc("/players.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

		playerData, err := GetPlayerData()
		data := map[string]any{"players": playerData, "error": err}
		_ = json.NewEncoder(w).Encode(data)
	})

	playerHtmlContent, _ := staticFS.ReadFile("static/players.html")
	playerTemplate, _ := template.New("players").Funcs(template.FuncMap{
		"json": func(v any) string {
			b, err := json.Marshal(v)
			if err != nil {
				log.Printf("failed to marshal JSON: %v", err)
				return "{}"
			}
			return string(b)
		},
	}).Parse(string(playerHtmlContent))

	http.HandleFunc("/players", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

		playerData, err := GetPlayerData()
		data := map[string]any{"players": playerData, "error": err}

		if err := playerTemplate.Execute(w, data); err != nil {
			log.Printf("failed to execute template: %v", err)
			http.Error(w, "Failed to render players page", http.StatusInternalServerError)
			return
		}
	})

	var downloadURL string

	doGetDownloadURL := func() {
		resp, err := http.Get("https://api.github.com/repos/willywotz/fivem/releases/latest")
		if err != nil {
			log.Printf("failed to fetch latest release: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			log.Printf("Unexpected status code: %d", resp.StatusCode)
			return
		}

		var release struct {
			Assets []struct {
				Name string `json:"name"`
				URL  string `json:"browser_download_url"`
			} `json:"assets"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
			log.Printf("failed to decode response: %v", err)
			return
		}

		for _, asset := range release.Assets {
			if asset.Name == "fivem-windows-amd64.exe" {
				downloadURL = asset.URL
				break
			}
		}
	}

	doGetDownloadURL()

	go func() {
		for range time.Tick(5 * time.Minute) {
			doGetDownloadURL()
		}
	}()

	http.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		if downloadURL == "" {
			http.Error(w, "Download URL not available", http.StatusServiceUnavailable)
			return
		}

		w.WriteHeader(http.StatusFound)
		w.Header().Set("Location", downloadURL)
		s := fmt.Sprintf("<script>window.location.href = '%s';</script>", downloadURL)
		_, _ = w.Write([]byte(s))
	})

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Not Found", http.StatusNotFound)
	})

	log.Println("Starting server on :8080")
	log.Println(http.ListenAndServe(":8080", nil))
}

type Player struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Ping int    `json:"ping"`
}

var (
	playerData          []*Player
	playerDataError     error
	playerDataMu        sync.Mutex
	playerDataLastFetch time.Time
)

func GetPlayerData() ([]*Player, error) {
	playerDataMu.Lock()
	defer playerDataMu.Unlock()

	if playerData == nil {
		playerData = make([]*Player, 0)
		playerDataError = nil
		playerDataLastFetch = time.Time{}
	}

	if time.Since(playerDataLastFetch) < 15*time.Second {
		return playerData, playerDataError
	}

	defer func() {
		playerDataLastFetch = time.Now()
	}()

	url := "http://141.98.19.200:30120/players.json"
	resp, err := http.Get(url)
	if err != nil {
		playerDataError = fmt.Errorf("failed to fetch players: %w", err)
		return playerData, playerDataError
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		playerDataError = fmt.Errorf("failed to fetch players: unexpected status code %d", resp.StatusCode)
		return playerData, playerDataError
	}

	var players []*Player
	if err := json.NewDecoder(resp.Body).Decode(&players); err != nil {
		playerDataError = fmt.Errorf("failed to decode players response: %w", err)
		return playerData, playerDataError
	}

	if len(players) == 0 {
		playerDataError = fmt.Errorf("no players online")
		return playerData, playerDataError
	}

	playerData = make([]*Player, len(players))
	for i, p := range players {
		playerData[i] = &Player{
			ID:   p.ID,
			Name: p.Name,
			Ping: p.Ping,
		}
	}

	playerDataError = nil

	return playerData, nil
}
