package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func nextBroadcast(t *testing.T) []byte {
	t.Helper()
	select {
	case msg := <-wsChannel:
		return append([]byte(nil), msg.Data.Bytes()...)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for broadcast")
		return nil
	}
}

func TestHandleChatBroadcastsTaggedMessage(t *testing.T) {
	_, s := wsPair(t)
	s.id = "conn-1"
	handleChat(s, "m1", "  hello there  ")

	var got chatMessage
	if err := json.Unmarshal(nextBroadcast(t), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Action != "chat" || got.MachineID != "m1" || got.ClientID != "conn-1" || got.Text != "hello there" || got.Time == "" {
		t.Fatalf("got %+v", got)
	}
}

func TestHandleChatRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name      string
		machineID string
		text      string
	}{
		{"empty text", "m1", "   "},
		{"no machine", "", "hi"},
		{"too long", "m1", strings.Repeat("a", maxChatBytes+1)},
		{"machine id too long", strings.Repeat("m", maxMachineIDBytes+1), "hi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, s := wsPair(t)
			s.id = "conn-x"
			handleChat(s, tc.machineID, tc.text)

			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			var got chatError
			if err := c.ReadJSON(&got); err != nil {
				t.Fatalf("read error: %v", err)
			}
			if got.Action != "chat_error" || got.Message == "" {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestHandleTextChatAndRegisterEvents(t *testing.T) {
	machineC, machineS := wsPair(t)
	_, browserS := wsPair(t)
	browserS.id = "conn-b"
	t.Cleanup(func() {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, "m7")
		delete(wsMachineInfo, "m7")
		wsConnectionsMachineIDMutex.Unlock()
	})

	handleText(machineS, []byte(`{"action":"register","machine_id":"m7","hostname":"host","username":"user"}`))
	wsConnectionsMachineIDMutex.Lock()
	_, registered := wsConnectionsMachineID["m7"]
	wsConnectionsMachineIDMutex.Unlock()
	if !registered {
		t.Fatal("machine not registered")
	}
	var ev machineEvent
	if err := json.Unmarshal(nextBroadcast(t), &ev); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	if ev.Action != "machine_event" || ev.Event != "register" || ev.MachineID != "m7" || ev.Text == "" {
		t.Fatalf("got %+v", ev)
	}
	var reg registeredMachines
	if err := json.Unmarshal(nextBroadcast(t), &reg); err != nil {
		t.Fatalf("decode registry: %v", err)
	}
	found := false
	for _, m := range reg.Machines {
		if m.MachineID == "m7" && m.Hostname == "host" && m.Username == "user" {
			found = true
		}
	}
	if reg.Action != "registered_machines" || !found {
		t.Fatalf("got %+v", reg)
	}

	handleText(browserS, []byte(`{"action":"chat","machine_id":"m7","text":"ping machine"}`))
	var chat chatMessage
	if err := json.Unmarshal(nextBroadcast(t), &chat); err != nil {
		t.Fatalf("decode chat: %v", err)
	}
	if chat.Action != "chat" || chat.MachineID != "m7" || chat.ClientID != "conn-b" || chat.Text != "ping machine" {
		t.Fatalf("got %+v", chat)
	}

	// The target machine receives a copy of the chat message.
	_ = machineC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var forwarded chatMessage
	if err := machineC.ReadJSON(&forwarded); err != nil {
		t.Fatalf("read forwarded chat: %v", err)
	}
	if forwarded.Action != "chat" || forwarded.Text != "ping machine" {
		t.Fatalf("forwarded = %+v", forwarded)
	}

	handleText(browserS, []byte(`{"action":"unregister","machine_id":"m7"}`))
	_ = nextBroadcast(t) // unregister event
	var regAfter registeredMachines
	if err := json.Unmarshal(nextBroadcast(t), &regAfter); err != nil {
		t.Fatalf("decode registry after unregister: %v", err)
	}
	for _, m := range regAfter.Machines {
		if m.MachineID == "m7" {
			t.Fatalf("m7 still registered: %+v", regAfter)
		}
	}
}

func TestScreenshotCommandTargetsMachine(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	targetC, targetS := wsPair(t)

	wsConnectionsMachineIDMutex.Lock()
	wsConnectionsMachineID["m1"] = targetS
	wsConnectionsMachineIDMutex.Unlock()
	t.Cleanup(func() {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, "m1")
		wsConnectionsMachineIDMutex.Unlock()
	})

	handleScreenshotCommand(requesterS, []byte("screenshot machine_id=m1"))

	_ = targetC.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, payload, err := targetC.ReadMessage()
	if err != nil {
		t.Fatalf("target read: %v", err)
	}
	if string(payload) != "take_screenshot" {
		t.Fatalf("command = %q", payload)
	}

	_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var res commandResult
	if err := requesterC.ReadJSON(&res); err != nil {
		t.Fatalf("read result: %v", err)
	}
	if res.Action != "command_result" || res.MachineID != "m1" || !res.OK {
		t.Fatalf("got %+v", res)
	}
}

func TestScreenshotCommandUnknownMachine(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	handleScreenshotCommand(requesterS, []byte("screenshot machine_id=missing"))

	_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var res commandResult
	if err := requesterC.ReadJSON(&res); err != nil {
		t.Fatalf("read result: %v", err)
	}
	if res.MachineID != "missing" || res.OK || res.Text == "" {
		t.Fatalf("got %+v", res)
	}
}

func TestScreenshotAllHandlesDeadConnection(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	_, targetS := wsPair(t)

	wsConnectionsMachineIDMutex.Lock()
	wsConnectionsMachineID["m2"] = targetS
	wsConnectionsMachineIDMutex.Unlock()
	t.Cleanup(func() {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, "m2")
		wsConnectionsMachineIDMutex.Unlock()
	})

	_ = targetS.Close()
	handleScreenshotCommand(requesterS, []byte("screenshot all"))

	_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var res commandResult
	for {
		if err := requesterC.ReadJSON(&res); err != nil {
			t.Fatalf("read result: %v", err)
		}
		if res.MachineID == "m2" {
			break
		}
	}
	if res.Action != "command_result" || res.MachineID != "m2" || res.OK || res.Text == "" {
		t.Fatalf("got %+v", res)
	}
}

func TestChatPageAutomation(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command("node", "testdata/chat_page_test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("chat page test failed: %v\n%s", err, out)
	}
}

func TestAudioPageServed(t *testing.T) {
	rec := httptest.NewRecorder()
	serveStaticHTML(rec, "static/audio.html")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "2 Global audio source") {
		t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestAudioPageAutomation(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command("node", "testdata/audio_page_test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("audio page test failed: %v\n%s", err, out)
	}
}

func TestShellCommandTargetsMachine(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	targetC, targetS := wsPair(t)

	wsConnectionsMachineIDMutex.Lock()
	wsConnectionsMachineID["m9"] = targetS
	wsConnectionsMachineIDMutex.Unlock()
	t.Cleanup(func() {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, "m9")
		wsConnectionsMachineIDMutex.Unlock()
	})

	handleText(requesterS, []byte("shell machine_id=m9 whoami /groups"))

	_ = targetC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var req shellRequest
	if err := targetC.ReadJSON(&req); err != nil {
		t.Fatalf("target read: %v", err)
	}
	if req.Action != "shell" || req.Command != "whoami /groups" {
		t.Fatalf("got %+v", req)
	}

	_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var res commandResult
	if err := requesterC.ReadJSON(&res); err != nil {
		t.Fatalf("read result: %v", err)
	}
	if res.Action != "command_result" || res.MachineID != "m9" || !res.OK {
		t.Fatalf("got %+v", res)
	}
}

func TestShellCommandRejectsInvalidInput(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	handleShellCommand(requesterS, []byte("shell machine_id=m9"))
	_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
	var res commandResult
	if err := requesterC.ReadJSON(&res); err != nil {
		t.Fatalf("read result: %v", err)
	}
	if res.OK || res.Text == "" {
		t.Fatalf("got %+v", res)
	}
}

func TestShellResultBroadcastsToBrowsers(t *testing.T) {
	_, machineS := wsPair(t)
	wsConnectionsMachineIDMutex.Lock()
	wsConnectionsMachineID["m9"] = machineS
	wsConnectionsMachineIDMutex.Unlock()
	t.Cleanup(func() {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, "m9")
		wsConnectionsMachineIDMutex.Unlock()
	})
	handleText(machineS, []byte(`{"action":"shell_result","machine_id":"m9","command":"whoami","output":"system","exit_code":0}`))
	var got struct {
		Action    string `json:"action"`
		MachineID string `json:"machine_id"`
		Output    string `json:"output"`
	}
	if err := json.Unmarshal(nextBroadcast(t), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Action != "shell_result" || got.MachineID != "m9" || got.Output != "system" {
		t.Fatalf("got %+v", got)
	}
}
