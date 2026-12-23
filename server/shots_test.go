package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func registerShotMachine(t *testing.T, machineID string, c *wsConn) {
	t.Helper()
	wsConnectionsMachineIDMutex.Lock()
	wsConnectionsMachineID[machineID] = c
	wsConnectionsMachineIDMutex.Unlock()
	t.Cleanup(func() {
		wsConnectionsMachineIDMutex.Lock()
		delete(wsConnectionsMachineID, machineID)
		wsConnectionsMachineIDMutex.Unlock()
	})
}

func readShotSignal(t *testing.T, c *wsConn) shotSignal {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var s shotSignal
	if err := c.ReadJSON(&s); err != nil {
		t.Fatalf("read shot signal: %v", err)
	}
	return s
}

func makeShotFrame(t *testing.T, hdr map[string]any, image []byte) []byte {
	t.Helper()
	hb, err := json.Marshal(hdr)
	if err != nil {
		t.Fatalf("encode header: %v", err)
	}
	out := make([]byte, 2+len(hb)+len(image))
	binary.BigEndian.PutUint16(out[:2], uint16(len(hb)))
	copy(out[2:], hb)
	copy(out[2+len(hb):], image)
	return out
}

func TestShotP2PSignalingRoundTrip(t *testing.T) {
	hub := newShotHub()
	browserC, browserS := wsPair(t)
	machineC, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	if !hub.Handle(browserS, shotSignal{Action: "shot_offer", MachineID: "m1", ShotID: "s1", MergeID: "s0", SDP: "offer-sdp"}) {
		t.Fatal("shot_offer not handled")
	}
	offer := readShotSignal(t, machineC)
	if offer.Action != "shot_offer" || offer.ShotID != "s1" || offer.MergeID != "s0" || offer.SDP != "offer-sdp" {
		t.Fatalf("offer = %+v", offer)
	}
	if offer.MachineID != "" {
		t.Fatalf("machine_id must be stripped, got %q", offer.MachineID)
	}

	hub.Handle(machineS, shotSignal{Action: "shot_answer", ShotID: "s1", SDP: "answer-sdp"})
	answer := readShotSignal(t, browserC)
	if answer.Action != "shot_answer" || answer.ShotID != "s1" || answer.SDP != "answer-sdp" {
		t.Fatalf("answer = %+v", answer)
	}

	hub.Handle(machineS, shotSignal{Action: "shot_ice", ShotID: "s1", Candidate: json.RawMessage(`{"candidate":"m"}`)})
	toBrowser := readShotSignal(t, browserC)
	if toBrowser.Action != "shot_ice" || string(toBrowser.Candidate) != `{"candidate":"m"}` {
		t.Fatalf("ice to browser = %+v", toBrowser)
	}
	hub.Handle(browserS, shotSignal{Action: "shot_ice", ShotID: "s1", Candidate: json.RawMessage(`{"candidate":"b"}`)})
	toMachine := readShotSignal(t, machineC)
	if toMachine.Action != "shot_ice" || string(toMachine.Candidate) != `{"candidate":"b"}` {
		t.Fatalf("ice to machine = %+v", toMachine)
	}

	// A signal from an unrelated connection must not reach the browser.
	_, otherS := wsPair(t)
	hub.Handle(otherS, shotSignal{Action: "shot_answer", ShotID: "s1", SDP: "wrong"})
	hub.Handle(machineS, shotSignal{Action: "shot_answer", ShotID: "s1", SDP: "right"})
	if got := readShotSignal(t, browserC); got.SDP != "right" {
		t.Fatalf("unrelated sender leaked: %+v", got)
	}

	hub.Handle(browserS, shotSignal{Action: "shot_stop", ShotID: "s1"})
	stop := readShotSignal(t, machineC)
	if stop.Action != "shot_stop" || stop.ShotID != "s1" {
		t.Fatalf("stop = %+v", stop)
	}
	// Session is gone: later ICE is dropped.
	hub.Handle(machineS, shotSignal{Action: "shot_ice", ShotID: "s1", Candidate: json.RawMessage(`{"candidate":"late"}`)})
	hub.Handle(machineS, shotSignal{Action: "shot_error", ShotID: "s1", Message: "late"})
}

func TestShotP2POfferFailures(t *testing.T) {
	hub := newShotHub()
	browserC, browserS := wsPair(t)
	_, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	hub.Handle(browserS, shotSignal{Action: "shot_offer", MachineID: "missing", ShotID: "s1", SDP: "x"})
	offline := readShotSignal(t, browserC)
	if offline.Action != "shot_error" || offline.ShotID != "s1" || offline.Message != "machine offline" {
		t.Fatalf("offline = %+v", offline)
	}

	hub.Handle(browserS, shotSignal{Action: "shot_offer", MachineID: "m1", ShotID: "s2", SDP: "x"})
	otherBrowserC, otherBrowserS := wsPair(t)
	hub.Handle(otherBrowserS, shotSignal{Action: "shot_offer", MachineID: "m1", ShotID: "s2", SDP: "y"})
	inUse := readShotSignal(t, otherBrowserC)
	if inUse.Action != "shot_error" || inUse.Message != "shot id in use" {
		t.Fatalf("in use = %+v", inUse)
	}

	hub.Handle(browserS, shotSignal{Action: "shot_stop", ShotID: "s2"})
	hub.Handle(browserS, shotSignal{Action: "shot_offer", MachineID: "m1", ShotID: "s3", SDP: "x"})
	// Machine-side error ends the session.
	hub.Handle(machineS, shotSignal{Action: "shot_error", ShotID: "s3", Message: "capture failed"})
	if got := readShotSignal(t, browserC); got.Action != "shot_error" || got.Message != "capture failed" {
		t.Fatalf("error = %+v", got)
	}
	hub.Handle(machineS, shotSignal{Action: "shot_ice", ShotID: "s3", Candidate: json.RawMessage(`{"candidate":"none"}`)})
}

func TestShotHubDisconnect(t *testing.T) {
	hub := newShotHub()
	browserC, browserS := wsPair(t)
	machineC, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	hub.Handle(browserS, shotSignal{Action: "shot_offer", MachineID: "m1", ShotID: "s1", SDP: "x"})
	_ = readShotSignal(t, machineC)
	hub.Disconnect(browserS)
	if got := readShotSignal(t, machineC); got.Action != "shot_stop" || got.ShotID != "s1" {
		t.Fatalf("browser disconnect stop = %+v", got)
	}

	hub.Handle(browserS, shotSignal{Action: "shot_offer", MachineID: "m1", ShotID: "s2", SDP: "x"})
	_ = readShotSignal(t, machineC)
	hub.Disconnect(machineS)
	if got := readShotSignal(t, browserC); got.Action != "shot_error" || got.Message != "machine disconnected" {
		t.Fatalf("machine disconnect error = %+v", got)
	}
}

func TestLegacyScreenshotRequiresRegisteredMachine(t *testing.T) {
	_, machineS := wsPair(t)
	_, strayS := wsPair(t)
	registerShotMachine(t, "m1", machineS)
	payload := `{"action":"screenshot","machine_id":"m1","hostname":"host","username":"user","data":[]}`

	handleText(strayS, []byte(payload))
	handleText(machineS, []byte(payload))

	select {
	case msg := <-wsChannel:
		if msg.Type != websocket.TextMessage || !msg.ChatOnly || string(msg.Data.Bytes()) != payload {
			t.Fatalf("legacy broadcast = type %d chatOnly %v data %s", msg.Type, msg.ChatOnly, msg.Data.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no legacy screenshot broadcast")
	}
}

func TestShotFrameRelay(t *testing.T) {
	_, machineS := wsPair(t)
	_, strayS := wsPair(t)
	registerShotMachine(t, "m1", machineS)
	frame := makeShotFrame(t, map[string]any{"machine_id": "m1", "shot_id": "s1", "display_index": 0}, []byte("webp-bytes"))

	// Bad inputs and untrusted agents are dropped silently.
	for _, bad := range [][]byte{nil, {0, 1}, {0, 0}} {
		handleShotFrame(machineS, bad)
	}
	handleShotFrame(strayS, makeShotFrame(t, map[string]any{"machine_id": "m1"}, []byte("x")))
	handleShotFrame(machineS, makeShotFrame(t, map[string]any{"machine_id": "other"}, []byte("x")))
	handleShotFrame(machineS, frame)

	select {
	case msg := <-wsChannel:
		if msg.Type != websocket.BinaryMessage || !msg.ChatOnly {
			t.Fatalf("msg meta = type %d chatOnly %v", msg.Type, msg.ChatOnly)
		}
		if !bytes.Equal(msg.Data.Bytes(), frame) {
			t.Fatalf("relayed bytes differ")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no relayed frame")
	}
}

func TestShotSignalViaHandleText(t *testing.T) {
	browserC, browserS := wsPair(t)
	machineC, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)
	t.Cleanup(func() { shotRelay.Disconnect(browserS); shotRelay.Disconnect(machineS) })

	handleText(browserS, []byte(`{"action":"shot_offer","machine_id":"m1","shot_id":"s-text","sdp":"offer"}`))
	offer := readShotSignal(t, machineC)
	if offer.Action != "shot_offer" || offer.ShotID != "s-text" {
		t.Fatalf("offer = %+v", offer)
	}
	handleText(machineS, []byte(`{"action":"shot_answer","shot_id":"s-text","sdp":"answer"}`))
	if got := readShotSignal(t, browserC); got.Action != "shot_answer" || got.SDP != "answer" {
		t.Fatalf("answer = %+v", got)
	}
	handleText(browserS, []byte(`{"action":"shot_stop","shot_id":"s-text"}`))
	if got := readShotSignal(t, machineC); got.Action != "shot_stop" {
		t.Fatalf("stop = %+v", got)
	}
}

func TestScreenshotCommandPassesShotID(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	targetC, targetS := wsPair(t)
	registerShotMachine(t, "m1", targetS)

	handleScreenshotCommand(requesterS, []byte("screenshot machine_id=m1 shot_id=abc-123"))
	_ = targetC.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, payload, err := targetC.ReadMessage()
	if err != nil {
		t.Fatalf("target read: %v", err)
	}
	if string(payload) != "take_screenshot shot_id=abc-123" {
		t.Fatalf("payload = %q", payload)
	}
	var res commandResult
	_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := requesterC.ReadJSON(&res); err != nil || !res.OK {
		t.Fatalf("result = %+v err %v", res, err)
	}

	// An invalid shot id is ignored and the plain command still goes out.
	handleScreenshotCommand(requesterS, []byte("screenshot machine_id=m1 shot_id=../bad"))
	_ = targetC.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, payload, err = targetC.ReadMessage()
	if err != nil {
		t.Fatalf("target read 2: %v", err)
	}
	if string(payload) != "take_screenshot" {
		t.Fatalf("payload = %q", payload)
	}
}

func TestBroadcastTargetFilter(t *testing.T) {
	msg := Message{ChatOnly: true}
	if isBroadcastTarget(false, "", msg) {
		t.Fatal("agents must not get broadcasts")
	}
	if isBroadcastTarget(true, "audio", msg) {
		t.Fatal("audio page must not get chat-only frames")
	}
	if !isBroadcastTarget(true, "", msg) || !isBroadcastTarget(true, "chat", msg) {
		t.Fatal("chat page must get chat-only frames")
	}
	reg := Message{}
	if !isBroadcastTarget(true, "audio", reg) {
		t.Fatal("audio page still gets registry broadcasts")
	}
	if isBroadcastTarget(true, "wall", msg) {
		t.Fatal("wall page must not get chat-only frames")
	}
	if !isBroadcastTarget(true, "wall", reg) {
		t.Fatal("wall page still gets registry broadcasts")
	}
}

func TestScreenshotCommandOptionsPayload(t *testing.T) {
	requesterC, requesterS := wsPair(t)
	targetC, targetS := wsPair(t)
	registerShotMachine(t, "m1", targetS)

	cases := []struct {
		cmd  string
		want string
	}{
		{"screenshot machine_id=m1 shot_id=w1 max_side=640 quality=45", "take_screenshot shot_id=w1 max_side=640 quality=45"},
		{"screenshot machine_id=m1 shot_id=w2 max_side=50 quality=100", "take_screenshot shot_id=w2"},
		{"screenshot machine_id=m1 max_side=360 quality=25", "take_screenshot max_side=360 quality=25"},
		{"screenshot machine_id=m1", "take_screenshot"},
	}
	for _, tc := range cases {
		handleScreenshotCommand(requesterS, []byte(tc.cmd))
		_ = targetC.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, payload, err := targetC.ReadMessage()
		if err != nil {
			t.Fatalf("read target for %q: %v", tc.cmd, err)
		}
		if string(payload) != tc.want {
			t.Fatalf("%q -> %q, want %q", tc.cmd, payload, tc.want)
		}
		var res commandResult
		_ = requesterC.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := requesterC.ReadJSON(&res); err != nil || !res.OK {
			t.Fatalf("result = %+v err %v", res, err)
		}
	}
}

func TestWallShotRoutingAndCleanup(t *testing.T) {
	wallC, wallS := wsPair(t)
	machineC, machineS := wsPair(t)
	registerShotMachine(t, "m1", machineS)

	wsConnectionsMutex.Lock()
	wsConnPages[wallS] = "wall"
	wsConnectionsMutex.Unlock()
	t.Cleanup(func() {
		wsConnectionsMutex.Lock()
		delete(wsConnPages, wallS)
		wsConnectionsMutex.Unlock()
		removeWallShotOwnerConn(wallS)
	})

	handleScreenshotCommand(wallS, []byte("screenshot machine_id=m1 shot_id=wall-1 max_side=640 quality=45"))
	_ = machineC.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := machineC.ReadMessage()
	if err != nil {
		t.Fatalf("machine read: %v", err)
	}
	var cmdRes commandResult
	_ = wallC.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wallC.ReadJSON(&cmdRes); err != nil || !cmdRes.OK {
		t.Fatalf("cmd res = %+v err %v", cmdRes, err)
	}

	// Non-final frame goes directly to wall owner and keeps ownership.
	frame0 := makeShotFrame(t, map[string]any{"machine_id": "m1", "shot_id": "wall-1", "display_index": 0, "final": false}, []byte("img0"))
	handleShotFrame(machineS, frame0)

	_ = wallC.SetReadDeadline(time.Now().Add(2 * time.Second))
	mt, got0, err := wallC.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || !bytes.Equal(got0, frame0) {
		t.Fatalf("wall frame0 mt=%d err=%v match=%v", mt, err, bytes.Equal(got0, frame0))
	}
	select {
	case msg := <-wsChannel:
		t.Fatalf("wall frame leaked to broadcast: type=%d", msg.Type)
	default:
	}

	// Final frame goes to wall owner and deletes ownership.
	frame1 := makeShotFrame(t, map[string]any{"machine_id": "m1", "shot_id": "wall-1", "display_index": 1, "final": true}, []byte("img1"))
	handleShotFrame(machineS, frame1)

	_ = wallC.SetReadDeadline(time.Now().Add(2 * time.Second))
	mt, got1, err := wallC.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || !bytes.Equal(got1, frame1) {
		t.Fatalf("wall frame1 mt=%d err=%v match=%v", mt, err, bytes.Equal(got1, frame1))
	}
	wallShotOwnersMu.Lock()
	_, stillOwned := wallShotOwners["wall-1"]
	wallShotOwnersMu.Unlock()
	if stillOwned {
		t.Fatal("final frame did not clear wall shot owner")
	}

	// Disconnect removes pending owners.
	setWallShotOwner("wall-disconnect", wallS)
	removeWallShotOwnerConn(wallS)
	wallShotOwnersMu.Lock()
	_, stillOwned = wallShotOwners["wall-disconnect"]
	wallShotOwnersMu.Unlock()
	if stillOwned {
		t.Fatal("disconnect did not clear wall shot owner")
	}
}
