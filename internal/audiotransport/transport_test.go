package audiotransport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func newOfferer(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatalf("register codecs: %v", err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("new offerer: %v", err)
	}
	return pc
}

func waitState(t *testing.T, pc *webrtc.PeerConnection, want webrtc.PeerConnectionState) {
	t.Helper()
	ch := make(chan webrtc.PeerConnectionState, 8)
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		select {
		case ch <- s:
		default:
		}
	})
	deadline := time.After(5 * time.Second)
	if pc.ConnectionState() == want {
		return
	}
	for {
		select {
		case s := <-ch:
			if s == want {
				return
			}
		case <-deadline:
			t.Fatalf("state = %v, want %v", pc.ConnectionState(), want)
		}
	}
}

func TestAnswerLoopback(t *testing.T) {
	offerer := newOfferer(t)
	defer func() { _ = offerer.Close() }()

	offererCands := make(chan *webrtc.ICECandidate, 32)
	offerer.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			select {
			case offererCands <- c:
			default:
			}
		}
	})

	packetCh := make(chan error, 1)
	offerer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		_, _, err := track.ReadRTP()
		packetCh <- err
	})

	if _, err := offerer.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatalf("add transceiver: %v", err)
	}
	offer, err := offerer.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	if err := offerer.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local offer: %v", err)
	}

	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypeOpus,
		ClockRate: 48000,
		Channels:  2,
	}, "audio", "s1")
	if err != nil {
		t.Fatalf("new track: %v", err)
	}

	answerCands := make(chan *webrtc.ICECandidate, 32)
	answerer, answer, err := Answer(offer, nil, track, func(c *webrtc.ICECandidate) {
		select {
		case answerCands <- c:
		default:
		}
	})
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	defer func() { _ = answerer.Close() }()

	if err := offerer.SetRemoteDescription(answer); err != nil {
		t.Fatalf("set remote answer: %v", err)
	}
	if n := strings.Count(answer.SDP, "m=audio"); n != 1 {
		t.Fatalf("answer has %d audio m-lines, want 1", n)
	}

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case c := <-offererCands:
				if err := answerer.AddICECandidate(c.ToJSON()); err != nil {
					return
				}
			case <-stop:
				return
			}
		}
	}()
	// Answer candidates may already be queued; drain until stopped.
	go func() {
		for {
			select {
			case c := <-answerCands:
				if err := offerer.AddICECandidate(c.ToJSON()); err != nil {
					return
				}
			case <-stop:
				return
			}
		}
	}()

	waitState(t, offerer, webrtc.PeerConnectionStateConnected)
	waitState(t, answerer, webrtc.PeerConnectionStateConnected)

	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = track.WriteSample(media.Sample{
				Data:     []byte{0xF8, 0xFF, 0xFE},
				Duration: 20 * time.Millisecond,
			})
			time.Sleep(20 * time.Millisecond)
		}
	}()

	select {
	case err := <-packetCh:
		if err != nil {
			t.Fatalf("read RTP: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no RTP packet received within 5s")
	}
}

func TestFetchICEServers(t *testing.T) {
	var handler http.HandlerFunc
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r)
	}))
	defer srv.Close()

	handler = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ice_servers":[{"urls":["turn:h:3478"],"username":"u","credential":"c"}]}`))
	}
	got, err := FetchICEServers(srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("FetchICEServers: %v", err)
	}
	if len(got) != 1 || len(got[0].URLs) != 1 || got[0].URLs[0] != "turn:h:3478" || got[0].Username != "u" || got[0].Credential != "c" {
		t.Fatalf("got %+v", got)
	}

	handler = func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}
	if _, err := FetchICEServers(srv.Client(), srv.URL); err == nil {
		t.Fatal("status 500: want error")
	}

	handler = func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{bad`))
	}
	if _, err := FetchICEServers(srv.Client(), srv.URL); err == nil {
		t.Fatal("invalid JSON: want error")
	}

	handler = func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ice_servers":[{"urls":[]}]}`))
	}
	if _, err := FetchICEServers(srv.Client(), srv.URL); err == nil {
		t.Fatal("empty urls: want error")
	}
}
