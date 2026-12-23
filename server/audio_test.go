package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func newTestHub(t *testing.T) *audioHub {
	t.Helper()
	return newAudioHub()
}

func wsPair(t *testing.T) (*wsConn, *wsConn) {
	t.Helper()
	srvCh := make(chan *wsConn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		srvCh <- &wsConn{Conn: conn}
	}))
	u := "ws" + strings.TrimPrefix(srv.URL, "http")
	cl, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("dial: %v", err)
	}
	select {
	case sc := <-srvCh:
		t.Cleanup(func() {
			_ = cl.Close()
			_ = sc.Close()
			srv.Close()
		})
		return &wsConn{Conn: cl}, sc
	case <-time.After(2 * time.Second):
		srv.Close()
		t.Fatalf("timed out waiting for server conn")
		return nil, nil
	}
}

func readSignal(t *testing.T, c *wsConn) Signal {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var s Signal
	if err := c.ReadJSON(&s); err != nil {
		t.Fatalf("read signal: %v", err)
	}
	return s
}

func writeSignal(t *testing.T, c *wsConn, s Signal) {
	t.Helper()
	if err := c.WriteJSON(s); err != nil {
		t.Fatalf("write signal: %v", err)
	}
}

func sourcesA() []Source {
	return []Source{{ID: "ep1", Name: "Mic", Kind: "input", IsDefault: true}}
}

func TestAudioListMachines(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	_, helperS := wsPair(t)
	hub.addBrowser(browserS)

	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperS, Signal{Action: "audio_sources", MachineID: "m1", Sources: sourcesA()})
	_ = readSignal(t, browserC)
	if !hub.Handle(browserS, Signal{Action: "audio_list"}) {
		t.Fatal("audio_list not handled")
	}
	got := readSignal(t, browserC)
	if got.Action != "audio_machines" || len(got.Machines) != 1 {
		t.Fatalf("got %+v", got)
	}
	m := got.Machines[0]
	if m.MachineID != "m1" || !m.Online || len(m.Sources) != 1 || m.Sources[0].ID != "ep1" {
		t.Fatalf("machine = %+v", m)
	}
}

func TestAudioSourcesBroadcast(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	_, helperS := wsPair(t)
	hub.addBrowser(browserS)

	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperS, Signal{Action: "audio_sources", MachineID: "m1", Sources: sourcesA()})
	got := readSignal(t, browserC)
	if got.Action != "audio_sources" || got.MachineID != "m1" || len(got.Sources) != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestAudioHelperDisconnectKeepsSources(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	_, helperS := wsPair(t)
	hub.addBrowser(browserS)

	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperS, Signal{Action: "audio_sources", MachineID: "m1", Sources: sourcesA()})
	_ = readSignal(t, browserC)

	hub.Disconnect(helperS)
	hub.Handle(browserS, Signal{Action: "audio_list"})
	got := readSignal(t, browserC)
	if len(got.Machines) != 1 {
		t.Fatalf("machines = %+v", got.Machines)
	}
	if got.Machines[0].Online {
		t.Fatalf("machine still online: %+v", got.Machines[0])
	}
	if len(got.Machines[0].Sources) != 1 {
		t.Fatalf("sources lost: %+v", got.Machines[0])
	}
}

func TestAudioOfferAnswerIceStop(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	helperC, helperS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperS, Signal{Action: "audio_sources", MachineID: "m1", Sources: sourcesA()})
	_ = readSignal(t, browserC)

	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "offer-sdp", Direct: true})
	offer := readSignal(t, helperC)
	if offer.Action != "audio_offer" || offer.SessionID != "s1" || offer.SDP != "offer-sdp" || !offer.Direct {
		t.Fatalf("offer = %+v", offer)
	}

	hub.Handle(helperS, Signal{Action: "audio_answer", SessionID: "s1", SDP: "answer-sdp"})
	answer := readSignal(t, browserC)
	if answer.Action != "audio_answer" || answer.SessionID != "s1" || answer.SDP != "answer-sdp" {
		t.Fatalf("answer = %+v", answer)
	}

	hub.Handle(helperS, Signal{Action: "audio_ice", SessionID: "s1", Candidate: json.RawMessage(`{"candidate":"helper"}`)})
	iceToBrowser := readSignal(t, browserC)
	if iceToBrowser.Action != "audio_ice" || string(iceToBrowser.Candidate) != `{"candidate":"helper"}` {
		t.Fatalf("ice to browser = %+v", iceToBrowser)
	}

	hub.Handle(browserS, Signal{Action: "audio_ice", SessionID: "s1", Candidate: json.RawMessage(`{"candidate":"browser"}`)})
	iceToHelper := readSignal(t, helperC)
	if iceToHelper.Action != "audio_ice" || string(iceToHelper.Candidate) != `{"candidate":"browser"}` {
		t.Fatalf("ice to helper = %+v", iceToHelper)
	}

	hub.Handle(browserS, Signal{Action: "audio_stop", SessionID: "s1"})
	stop := readSignal(t, helperC)
	if stop.Action != "audio_stop" || stop.SessionID != "s1" {
		t.Fatalf("stop = %+v", stop)
	}
	hub.Handle(browserS, Signal{Action: "audio_stop", SessionID: "s1"})
}

func TestAudioOfferOfflineMachine(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "missing", SourceID: "ep1", SessionID: "s9", SDP: "x"})
	got := readSignal(t, browserC)
	if got.Action != "audio_error" || got.SessionID != "s9" {
		t.Fatalf("got %+v", got)
	}
}

func TestAudioHelperDisconnectBroadcastsOffline(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	_, helperS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperS, Signal{Action: "audio_sources", MachineID: "m1", Sources: sourcesA()})
	_ = readSignal(t, browserC)

	hub.Disconnect(helperS)
	got := readSignal(t, browserC)
	if got.Action != "audio_machines" || len(got.Machines) != 1 {
		t.Fatalf("got %+v", got)
	}
	if got.Machines[0].Online || len(got.Machines[0].Sources) != 1 {
		t.Fatalf("machine = %+v", got.Machines[0])
	}
}

func TestAudioSessionOwnership(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	helperAC, helperAS := wsPair(t)
	_, helperBS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperAS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperBS, Signal{Action: "audio_register", MachineID: "m2"})
	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "offer"})
	_ = readSignal(t, helperAC)

	hub.Handle(helperBS, Signal{Action: "audio_answer", SessionID: "s1", SDP: "wrong-answer"})
	hub.Handle(helperAS, Signal{Action: "audio_answer", SessionID: "s1", SDP: "right-answer"})
	got := readSignal(t, browserC)
	if got.Action != "audio_answer" || got.SDP != "right-answer" {
		t.Fatalf("got %+v", got)
	}
}

func TestAudioOfferSameSessionStopsOldHelper(t *testing.T) {
	hub := newTestHub(t)
	_, browserS := wsPair(t)
	helperAC, helperAS := wsPair(t)
	_, helperBS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperAS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperBS, Signal{Action: "audio_register", MachineID: "m2"})
	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "offer1"})
	_ = readSignal(t, helperAC)

	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m2", SourceID: "ep1", SessionID: "s1", SDP: "offer2"})
	stop := readSignal(t, helperAC)
	if stop.Action != "audio_stop" || stop.SessionID != "s1" {
		t.Fatalf("stop = %+v", stop)
	}
}

func TestAudioBrowserDisconnectSendsStop(t *testing.T) {
	hub := newTestHub(t)
	_, browserS := wsPair(t)
	helperC, helperS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "x"})
	_ = readSignal(t, helperC)

	hub.Disconnect(browserS)
	stop := readSignal(t, helperC)
	if stop.Action != "audio_stop" || stop.SessionID != "s1" {
		t.Fatalf("stop = %+v", stop)
	}
	hub.mu.Lock()
	n := len(hub.sessions)
	hub.mu.Unlock()
	if n != 0 {
		t.Fatalf("sessions = %d, want 0", n)
	}
}

func TestAudioHelperDisconnectErrorsSessions(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	helperC, helperS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "x"})
	_ = readSignal(t, helperC)

	hub.Disconnect(helperS)
	got := readSignal(t, browserC)
	if got.Action != "audio_error" || got.SessionID != "s1" {
		t.Fatalf("got %+v", got)
	}
}

func TestAudioStaleHelperClose(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	_ = browserC
	_, helperA := wsPair(t)
	_, helperB := wsPair(t)
	hub.addBrowser(browserS)

	hub.Handle(helperA, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(helperB, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Disconnect(helperA)
	hub.Handle(browserS, Signal{Action: "audio_list"})
	got := readSignal(t, browserC)
	if len(got.Machines) != 1 || !got.Machines[0].Online {
		t.Fatalf("machines = %+v", got.Machines)
	}
}

func TestAudioShortTextFrameNoPanic(t *testing.T) {
	_, c := wsPair(t)
	handleText(c, []byte("p"))
	handleText(c, []byte(""))
	handleText(c, []byte("screenshot"))
}

func TestAudioConcurrentSessions(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	helperC, helperS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})

	var wg sync.WaitGroup
	drain := func(c *wsConn, n int) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < n; i++ {
				_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
				var s Signal
				if err := c.ReadJSON(&s); err != nil {
					return
				}
			}
		}()
	}

	const n = 8
	drain(browserC, n)
	drain(helperC, 2*n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sid := "s" + string(rune('a'+i))
			hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: sid, SDP: "o"})
			hub.Handle(helperS, Signal{Action: "audio_answer", SessionID: sid, SDP: "a"})
			hub.Handle(browserS, Signal{Action: "audio_stop", SessionID: sid})
		}(i)
	}
	wg.Wait()
}

func TestAudioOfferSessionIDOwnedByBrowser(t *testing.T) {
	hub := newTestHub(t)
	browserAC, browserAS := wsPair(t)
	browserBC, browserBS := wsPair(t)
	helperC, helperS := wsPair(t)
	hub.addBrowser(browserAS)
	hub.addBrowser(browserBS)
	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1"})

	hub.Handle(browserAS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "o1"})
	_ = readSignal(t, helperC)
	hub.Handle(browserBS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "o2"})
	got := readSignal(t, browserBC)
	if got.Action != "audio_error" || got.Message != "session id in use" {
		t.Fatalf("got %+v", got)
	}
	hub.Handle(helperS, Signal{Action: "audio_answer", SessionID: "s1", SDP: "a1"})
	ans := readSignal(t, browserAC)
	if ans.Action != "audio_answer" || ans.SDP != "a1" {
		t.Fatalf("answer = %+v", ans)
	}
}

func TestAudioHelperReplaceStopsOldSessions(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	helperAC, helperAS := wsPair(t)
	_, helperBS := wsPair(t)
	hub.addBrowser(browserS)
	hub.Handle(helperAS, Signal{Action: "audio_register", MachineID: "m1"})
	hub.Handle(browserS, Signal{Action: "audio_offer", MachineID: "m1", SourceID: "ep1", SessionID: "s1", SDP: "o1"})
	_ = readSignal(t, helperAC)

	hub.Handle(helperBS, Signal{Action: "audio_register", MachineID: "m1"})
	stop := readSignal(t, helperAC)
	if stop.Action != "audio_stop" || stop.SessionID != "s1" {
		t.Fatalf("stop = %+v", stop)
	}
	errSig := readSignal(t, browserC)
	if errSig.Action != "audio_error" || errSig.Message != "helper reconnected" {
		t.Fatalf("err = %+v", errSig)
	}
}

func TestAudioMachineIdentity(t *testing.T) {
	hub := newTestHub(t)
	browserC, browserS := wsPair(t)
	_, helperS := wsPair(t)
	hub.addBrowser(browserS)

	hub.Handle(helperS, Signal{Action: "audio_register", MachineID: "m1", Hostname: "HOST", Username: "alice"})
	hub.Handle(browserS, Signal{Action: "audio_list"})
	got := readSignal(t, browserC)
	if got.Action != "audio_machines" || len(got.Machines) != 1 {
		t.Fatalf("got %+v", got)
	}
	if got.Machines[0].Hostname != "HOST" || got.Machines[0].Username != "alice" {
		t.Fatalf("machine = %+v", got.Machines[0])
	}
}
