package main

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type streamFixture struct {
	hub                *streamHub
	browserC, browserS *wsConn
	svcC, svcS         *wsConn
	helperC, helperS   *wsConn
}

func newStreamFixture(t *testing.T) *streamFixture {
	t.Helper()
	hub := newStreamHub()
	browserC, browserS := wsPair(t)
	svcC, svcS := wsPair(t)
	helperC, helperS := wsPair(t)
	registerShotMachine(t, "m1", svcS)
	return &streamFixture{hub: hub, browserC: browserC, browserS: browserS, svcC: svcC, svcS: svcS, helperC: helperC, helperS: helperS}
}

func (f *streamFixture) start(t *testing.T, streamID string) {
	t.Helper()
	f.hub.Handle(f.browserS, shotSignal{Action: "stream_start", StreamID: streamID, MachineID: "m1", MaxSide: 360, FPS: 2, Quality: 30})
	got := readShotSignal(t, f.svcC)
	if got.Action != "stream_start" || got.StreamID != streamID {
		t.Fatalf("service start = %+v", got)
	}
	f.hub.Handle(f.helperS, shotSignal{Action: "stream_register", StreamID: streamID, MachineID: "m1"})
}

func TestStreamStartAndRegister(t *testing.T) {
	f := newStreamFixture(t)
	f.hub.Handle(f.browserS, shotSignal{Action: "stream_start", StreamID: "s1", MachineID: "m1", MaxSide: 360, FPS: 2, Quality: 30})
	got := readShotSignal(t, f.svcC)
	if got.Action != "stream_start" || got.StreamID != "s1" || got.MaxSide != 360 || got.FPS != 2 || got.Quality != 30 {
		t.Fatalf("service got %+v", got)
	}
	f.hub.Handle(f.helperS, shotSignal{Action: "stream_register", StreamID: "s1", MachineID: "m1"})

	hub := newStreamHub()
	browserC, browserS := wsPair(t)
	hub.Handle(browserS, shotSignal{Action: "stream_start", StreamID: "s2", MachineID: "missing"})
	if stop := readShotSignal(t, browserC); stop.Action != "stream_stop" || stop.StreamID != "s2" || stop.Message != "offline" {
		t.Fatalf("offline stop = %+v", stop)
	}
}

func TestStreamDuplicateReplacesOld(t *testing.T) {
	f := newStreamFixture(t)
	b2C, b2S := wsPair(t)
	f.start(t, "s1")

	f.hub.Handle(b2S, shotSignal{Action: "stream_start", StreamID: "s2", MachineID: "m1"})
	if got := readShotSignal(t, f.svcC); got.Action != "stream_stop" || got.StreamID != "s1" || got.Message != "replaced" {
		t.Fatalf("old service stop = %+v", got)
	}
	if got := readShotSignal(t, f.svcC); got.Action != "stream_start" || got.StreamID != "s2" {
		t.Fatalf("service got %+v", got)
	}
	if stop := readShotSignal(t, f.browserC); stop.Action != "stream_stop" || stop.StreamID != "s1" || stop.Message != "replaced" {
		t.Fatalf("old browser stop = %+v", stop)
	}
	if stop := readShotSignal(t, f.helperC); stop.Action != "stream_stop" || stop.StreamID != "s1" || stop.Message != "replaced" {
		t.Fatalf("old helper stop = %+v", stop)
	}
	_ = b2C
}

func TestStreamUpdateQueuedBeforeRegister(t *testing.T) {
	f := newStreamFixture(t)
	f.hub.Handle(f.browserS, shotSignal{Action: "stream_start", StreamID: "s1", MachineID: "m1"})
	readShotSignal(t, f.svcC)
	f.hub.Handle(f.browserS, shotSignal{Action: "stream_update", StreamID: "s1", MaxSide: 640, FPS: 5, Quality: 50})
	f.hub.Handle(f.helperS, shotSignal{Action: "stream_register", StreamID: "s1", MachineID: "m1"})
	got := readShotSignal(t, f.helperC)
	if got.Action != "stream_update" || got.MaxSide != 640 || got.FPS != 5 || got.Quality != 50 {
		t.Fatalf("queued update = %+v", got)
	}
	f.hub.Handle(f.browserS, shotSignal{Action: "stream_update", StreamID: "s1", MaxSide: 480, FPS: 10, Quality: 60})
	got = readShotSignal(t, f.helperC)
	if got.Action != "stream_update" || got.MaxSide != 480 || got.FPS != 10 || got.Quality != 60 {
		t.Fatalf("live update = %+v", got)
	}
}

func TestStreamFrameUnicastOnlyOwner(t *testing.T) {
	old := streamRelay
	f := newStreamFixture(t)
	streamRelay = f.hub
	t.Cleanup(func() { streamRelay = old })

	otherC, otherS := wsPair(t)
	_, strangerS := wsPair(t)
	f.start(t, "s1")
	_ = otherS

	frame := makeShotFrame(t, map[string]any{"stream_id": "s1", "machine_id": "m1", "seq": 1}, []byte{1, 2, 3})
	handleShotFrame(f.helperS, frame)
	_ = f.browserC.SetReadDeadline(time.Now().Add(time.Second))
	mt, got, err := f.browserC.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || !bytes.Equal(got, frame) {
		t.Fatalf("owner frame mt=%d err=%v equal=%v", mt, err, bytes.Equal(got, frame))
	}
	handleShotFrame(strangerS, makeShotFrame(t, map[string]any{"stream_id": "s1", "machine_id": "m1"}, []byte{9}))
	handleShotFrame(f.helperS, makeShotFrame(t, map[string]any{"stream_id": "unknown", "machine_id": "m1"}, []byte{9}))
	select {
	case msg := <-wsChannel:
		t.Fatalf("stream frame leaked to broadcast: %s", msg.Data)
	default:
	}
	_ = otherC.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, _, err := otherC.ReadMessage(); err == nil {
		t.Fatal("other browser must not get owner frame")
	}
}

func TestStreamStopNotifiesBoth(t *testing.T) {
	f := newStreamFixture(t)
	f.start(t, "s1")
	f.hub.Handle(f.browserS, shotSignal{Action: "stream_stop", StreamID: "s1", Message: "user"})
	if got := readShotSignal(t, f.svcC); got.Action != "stream_stop" || got.Message != "user" {
		t.Fatalf("service stop = %+v", got)
	}
	if got := readShotSignal(t, f.helperC); got.Action != "stream_stop" || got.Message != "user" {
		t.Fatalf("helper stop = %+v", got)
	}

	f.start(t, "s1")
	f.hub.Disconnect(f.svcS)
	if got := readShotSignal(t, f.browserC); got.Action != "stream_stop" || got.Message != "machine" {
		t.Fatalf("browser machine stop = %+v", got)
	}
	if got := readShotSignal(t, f.helperC); got.Action != "stream_stop" || got.Message != "machine" {
		t.Fatalf("helper machine stop = %+v", got)
	}
}

func TestStreamIDCollisionRejected(t *testing.T) {
	f := newStreamFixture(t)
	f.start(t, "s1")
	_, svc2S := wsPair(t)
	registerShotMachine(t, "m2", svc2S)
	b2C, b2S := wsPair(t)
	f.hub.Handle(b2S, shotSignal{Action: "stream_start", StreamID: "s1", MachineID: "m2"})
	if got := readShotSignal(t, b2C); got.Action != "stream_stop" || got.Message != "in use" {
		t.Fatalf("collision stop = %+v", got)
	}
	// The original session still routes frames to its owner.
	frame := makeShotFrame(t, map[string]any{"stream_id": "s1"}, []byte{4})
	f.hub.RouteFrame(f.helperS, "s1", frame)
	_ = f.browserC.SetReadDeadline(time.Now().Add(time.Second))
	if _, got, err := f.browserC.ReadMessage(); err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("owner frame lost after collision err=%v", err)
	}
}

func TestStreamHelperReconnect(t *testing.T) {
	f := newStreamFixture(t)
	f.start(t, "s1")
	f.hub.Disconnect(f.helperS)
	if f.hub.RouteFrame(f.helperS, "s1", makeShotFrame(t, map[string]any{"stream_id": "s1"}, []byte{1})) == false {
		t.Fatal("stream frame should be consumed")
	}
	newHelperC, newHelperS := wsPair(t)
	f.hub.Handle(newHelperS, shotSignal{Action: "stream_register", StreamID: "s1", MachineID: "m1"})
	frame := makeShotFrame(t, map[string]any{"stream_id": "s1"}, []byte{7})
	f.hub.RouteFrame(newHelperS, "s1", frame)
	_ = f.browserC.SetReadDeadline(time.Now().Add(time.Second))
	_, got, err := f.browserC.ReadMessage()
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("browser frame err=%v equal=%v", err, bytes.Equal(got, frame))
	}
	f.hub.Handle(f.helperS, shotSignal{Action: "stream_register", StreamID: "s1", MachineID: "m1"})
	if stop := readShotSignal(t, newHelperC); stop.Action != "stream_stop" || stop.Message != "replaced" {
		t.Fatalf("new helper stop = %+v", stop)
	}
}

func TestStreamErrorFromService(t *testing.T) {
	f := newStreamFixture(t)
	f.start(t, "s1")
	f.hub.Handle(f.svcS, shotSignal{Action: "stream_error", StreamID: "s1", Message: "helper failed"})
	if got := readShotSignal(t, f.browserC); got.Action != "stream_error" || got.Message != "helper failed" {
		t.Fatalf("browser error = %+v", got)
	}
	if got := readShotSignal(t, f.helperC); got.Action != "stream_stop" || got.Message != "error" {
		t.Fatalf("helper stop = %+v", got)
	}
	f.hub.mu.Lock()
	_, exists := f.hub.byID["s1"]
	f.hub.mu.Unlock()
	if exists {
		t.Fatal("session must be removed after error")
	}
}

func TestStreamRace(t *testing.T) {
	f := newStreamFixture(t)
	f.start(t, "s1")
	frame := makeShotFrame(t, map[string]any{"stream_id": "s1"}, []byte{1})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			f.hub.Handle(f.browserS, shotSignal{Action: "stream_update", StreamID: "s1", MaxSide: 480, FPS: 5, Quality: 40})
		}()
		go func() {
			defer wg.Done()
			f.hub.RouteFrame(f.helperS, "s1", frame)
		}()
		go func() {
			defer wg.Done()
			f.hub.mu.Lock()
			_ = f.hub.byMachine["m1"]
			f.hub.mu.Unlock()
		}()
	}
	wg.Wait()
	f.hub.Disconnect(f.browserS)
}
