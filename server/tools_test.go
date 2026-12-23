package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func readJSONMap(t *testing.T, c *wsConn) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var m map[string]any
	if err := c.ReadJSON(&m); err != nil {
		t.Fatalf("read json: %v", err)
	}
	return m
}

func TestToolCommandForwarding(t *testing.T) {
	_, browserS := wsPair(t)
	machineC, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	cases := []string{
		`{"action":"file_begin","machine_id":"m1","transfer_id":"tr1","name":"a.txt","path":"C:\\tmp","size":10}`,
		`{"action":"file_chunk","machine_id":"m1","transfer_id":"tr1","offset":0,"data":"aGVsbG8="}`,
		`{"action":"file_end","machine_id":"m1","transfer_id":"tr1"}`,
		`{"action":"term_open","machine_id":"m1","session_id":"s1","shell":"powershell"}`,
		`{"action":"term_input","machine_id":"m1","session_id":"s1","data":"dir\n"}`,
		`{"action":"term_close","machine_id":"m1","session_id":"s1"}`,
		`{"action":"task_list","machine_id":"m1","request_id":"r1"}`,
		`{"action":"task_kill","machine_id":"m1","request_id":"r2","pid":1234}`,
		`{"action":"service_list","machine_id":"m1","request_id":"r3"}`,
		`{"action":"service_action","machine_id":"m1","request_id":"r4","name":"Spooler","op":"restart"}`,
	}
	for _, raw := range cases {
		handleText(browserS, []byte(raw))
		_ = machineC.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, got, err := machineC.ReadMessage()
		if err != nil {
			t.Fatalf("read %s: %v", raw, err)
		}
		if string(got) != raw {
			t.Fatalf("forwarded = %s, want %s", got, raw)
		}
	}
}

func TestToolCommandValidationAndOfflineErrors(t *testing.T) {
	browserC, browserS := wsPair(t)
	_, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	cases := []struct {
		name       string
		payload    string
		wantAction string
		idField    string
		wantID     string
	}{
		{"offline file", `{"action":"file_begin","machine_id":"missing","transfer_id":"tr1","name":"a.txt","size":1}`, "file_result", "transfer_id", "tr1"},
		{"bad file name", `{"action":"file_begin","machine_id":"m1","transfer_id":"tr2","name":"../x","size":1}`, "file_result", "transfer_id", "tr2"},
		{"oversize transfer", `{"action":"file_begin","machine_id":"m1","transfer_id":"tr3","name":"a.txt","size":9999999999}`, "file_result", "transfer_id", "tr3"},
		{"neg offset", `{"action":"file_chunk","machine_id":"m1","transfer_id":"tr4","offset":-1,"data":"AA=="}`, "file_result", "transfer_id", "tr4"},
		{"chunk too big", `{"action":"file_chunk","machine_id":"m1","transfer_id":"tr5","offset":0,"data":"` + strings.Repeat("A", maxToolChunkDataBytes+1) + `"}`, "file_result", "transfer_id", "tr5"},
		{"bad shell", `{"action":"term_open","machine_id":"m1","session_id":"s1","shell":"bash"}`, "term_exit", "session_id", "s1"},
		{"term input too big", `{"action":"term_input","machine_id":"m1","session_id":"s2","data":"` + strings.Repeat("a", maxToolTermInputBytes+1) + `"}`, "term_exit", "session_id", "s2"},
		{"offline term", `{"action":"term_close","machine_id":"missing","session_id":"s3"}`, "term_exit", "session_id", "s3"},
		{"bad pid", `{"action":"task_kill","machine_id":"m1","request_id":"r1","pid":0}`, "task_result", "request_id", "r1"},
		{"offline task", `{"action":"task_list","machine_id":"missing","request_id":"r2"}`, "task_result", "request_id", "r2"},
		{"bad service op", `{"action":"service_action","machine_id":"m1","request_id":"r3","name":"Spooler","op":"delete"}`, "service_result", "request_id", "r3"},
		{"bad service name", `{"action":"service_action","machine_id":"m1","request_id":"r4","name":"   ","op":"start"}`, "service_result", "request_id", "r4"},
		{"offline service", `{"action":"service_list","machine_id":"missing","request_id":"r5"}`, "service_result", "request_id", "r5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handleText(browserS, []byte(tc.payload))
			got := readJSONMap(t, browserC)
			if got["action"] != tc.wantAction || got[tc.idField] != tc.wantID || got["error"] == "" {
				t.Fatalf("got = %+v", got)
			}
			if tc.wantAction != "term_exit" && got["ok"] != false {
				t.Fatalf("expected ok=false, got %+v", got)
			}
		})
	}
}

func TestToolResultsRequireTrustedMachineAndBroadcast(t *testing.T) {
	_, machineS := wsPair(t)
	_, strayS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	actions := []string{
		`{"action":"file_result","machine_id":"m1","transfer_id":"t1","ok":true,"bytes":5}`,
		`{"action":"term_output","machine_id":"m1","session_id":"s1","data":"hi\n"}`,
		`{"action":"term_exit","machine_id":"m1","session_id":"s1","exit_code":0}`,
		`{"action":"task_result","machine_id":"m1","request_id":"r1","kind":"list","ok":true,"tasks":[]}`,
		`{"action":"service_result","machine_id":"m1","request_id":"r2","ok":true,"services":[]}`,
	}
	for _, raw := range actions {
		// Untrusted sender must be ignored.
		handleText(strayS, []byte(raw))
		handleText(machineS, []byte(raw))
		select {
		case msg := <-wsChannel:
			if !msg.ChatOnly {
				t.Fatalf("expected ChatOnly=true for %s", raw)
			}
			if isBroadcastTarget(true, "audio", msg) || isBroadcastTarget(true, "wall", msg) {
				t.Fatalf("tool result %s must not target /audio or /wall", raw)
			}
			got := msg.Data.Bytes()
			var m map[string]any
			if err := json.Unmarshal(got, &m); err != nil {
				t.Fatalf("decode broadcast: %v", err)
			}
			if string(got) != raw {
				t.Fatalf("broadcast = %s, want %s", got, raw)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for broadcast of %s", raw)
		}
	}
}

func TestTermSessionCleanupOnBrowserDisconnect(t *testing.T) {
	_, browserS := wsPair(t)
	machineC, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)
	t.Cleanup(func() {
		clearMachineTermSessions("m1")
	})

	handleText(browserS, []byte(`{"action":"term_open","machine_id":"m1","session_id":"s-keep","shell":"cmd"}`))
	_ = readJSONMap(t, machineC)
	handleText(browserS, []byte(`{"action":"term_open","machine_id":"m1","session_id":"s-closed","shell":"cmd"}`))
	_ = readJSONMap(t, machineC)

	// Explicitly closed session must be removed before disconnect.
	handleText(browserS, []byte(`{"action":"term_close","machine_id":"m1","session_id":"s-closed"}`))
	closedMsg := readJSONMap(t, machineC)
	if closedMsg["action"] != "term_close" || closedMsg["session_id"] != "s-closed" {
		t.Fatalf("explicit close = %+v", closedMsg)
	}

	// Browser disconnect sends term_close only for remaining owned sessions.
	closeBrowserTermSessions(browserS)
	autoClose := readJSONMap(t, machineC)
	if autoClose["action"] != "term_close" || autoClose["machine_id"] != "m1" || autoClose["session_id"] != "s-keep" {
		t.Fatalf("disconnect close = %+v", autoClose)
	}

	termSessionsMu.Lock()
	_, stillTracked := termSessions["s-keep"]
	termSessionsMu.Unlock()
	if stillTracked {
		t.Fatal("s-keep still tracked after browser disconnect")
	}
}
