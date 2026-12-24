package stream

import (
	"context"
	"errors"
	"image"
	"image/color"
	"sync"
	"testing"
	"time"
)

func solid(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestNormalizeConfig(t *testing.T) {
	def := NormalizeConfig(Config{StreamID: "s1"})
	if def.MaxSide != 360 || def.FPS != 2 || def.Quality != 30 {
		t.Fatalf("defaults = %+v", def)
	}
	ok := NormalizeConfig(Config{StreamID: "s1", MaxSide: 960, FPS: 30, Quality: 100})
	if ok.MaxSide != 960 || ok.FPS != 30 || ok.Quality != 100 {
		t.Fatalf("valid = %+v", ok)
	}
	bad := NormalizeConfig(Config{StreamID: "s1", MaxSide: 500, FPS: 3, Quality: 0})
	if bad.MaxSide != 360 || bad.FPS != 2 || bad.Quality != 30 {
		t.Fatalf("bad = %+v", bad)
	}
	low := NormalizeConfig(Config{StreamID: "s1", Quality: 1})
	if low.Quality != 1 {
		t.Fatalf("quality 1 = %d", low.Quality)
	}
}

func TestHashRGBADiffers(t *testing.T) {
	a := solid(4, 4, color.RGBA{1, 2, 3, 255})
	b := solid(4, 4, color.RGBA{1, 2, 4, 255})
	if HashRGBA(a) == HashRGBA(b) {
		t.Fatal("different pixels must hash differently")
	}
	if HashRGBA(a) != HashRGBA(solid(4, 4, color.RGBA{1, 2, 3, 255})) {
		t.Fatal("same pixels must hash equal")
	}
}

func TestTrackerChangeAndHeartbeat(t *testing.T) {
	tr := NewTracker()
	now := time.Unix(100, 0)
	a := solid(2, 2, color.RGBA{1, 1, 1, 255})
	b := solid(2, 2, color.RGBA{2, 2, 2, 255})
	if send, unchanged := tr.Check(0, a, now); !send || unchanged {
		t.Fatal("first frame must send changed")
	}
	if send, _ := tr.Check(0, a, now.Add(time.Second)); send {
		t.Fatal("same frame before 5s must skip")
	}
	if send, unchanged := tr.Check(0, a, now.Add(5*time.Second)); !send || !unchanged {
		t.Fatal("same frame after 5s must send heartbeat")
	}
	if send, unchanged := tr.Check(0, b, now.Add(6*time.Second)); !send || unchanged {
		t.Fatal("changed frame must send changed")
	}
	if send, _ := tr.Check(1, a, now.Add(6*time.Second)); !send {
		t.Fatal("display 1 has its own hash")
	}
	tr.Reset()
	if send, unchanged := tr.Check(0, b, now.Add(7*time.Second)); !send || unchanged {
		t.Fatal("reset must force changed frame")
	}
}

func TestRunnerMultidisplayUpdateHeartbeat(t *testing.T) {
	displays := []Display{
		{Index: 0, Bounds: image.Rect(0, 0, 10, 10)},
		{Index: 1, Bounds: image.Rect(10, 0, 20, 10)},
	}
	now := time.Unix(100, 0)
	imgs := map[int]*image.RGBA{
		0: solid(2, 2, color.RGBA{1, 1, 1, 255}),
		1: solid(2, 2, color.RGBA{2, 2, 2, 255}),
	}
	var sent []Frame
	r := NewRunner(Config{StreamID: "s1", MaxSide: 360, FPS: 2, Quality: 30}, displays,
		func(d Display) (*image.RGBA, error) { return imgs[d.Index], nil },
		func(f Frame, _ Config) error { sent = append(sent, f); return nil },
		func() time.Time { return now })

	cfg := NormalizeConfig(Config{StreamID: "s1"})
	if err := r.tick(cfg, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].Unchanged || sent[1].Unchanged {
		t.Fatalf("first tick = %+v", sent)
	}
	sent = nil
	if err := r.tick(cfg, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 {
		t.Fatalf("unchanged tick sent %+v", sent)
	}
	if err := r.tick(cfg, now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || !sent[0].Unchanged || sent[0].Image != nil {
		t.Fatalf("heartbeat tick = %+v", sent)
	}
	sent = nil
	imgs[0] = solid(2, 2, color.RGBA{9, 9, 9, 255})
	r.Update(Config{StreamID: "s1", DisplayIndices: []int{0}, MaxSide: 640, FPS: 5, Quality: 50})
	cfg = NormalizeConfig(Config{StreamID: "s1", DisplayIndices: []int{0}, MaxSide: 640, FPS: 5, Quality: 50})
	if err := r.tick(cfg, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].DisplayIndex != 0 || sent[0].Unchanged {
		t.Fatalf("tick after update = %+v", sent)
	}
}

func TestRunnerUpdateResetsAndSendsImmediately(t *testing.T) {
	displays := []Display{{Index: 0, Bounds: image.Rect(0, 0, 10, 10)}}
	var mu sync.Mutex
	var sent []Frame
	r := NewRunner(Config{StreamID: "s1"}, displays,
		func(Display) (*image.RGBA, error) { return solid(2, 2, color.RGBA{1, 1, 1, 255}), nil },
		func(f Frame, _ Config) error { mu.Lock(); sent = append(sent, f); mu.Unlock(); return nil },
		time.Now)
	if err := r.tick(NormalizeConfig(Config{StreamID: "s1"}), time.Now()); err != nil {
		t.Fatal(err)
	}
	if r.tracker.len() != 1 {
		t.Fatal("first tick must record one display hash")
	}
	r.Update(NormalizeConfig(Config{StreamID: "s1", MaxSide: 640, FPS: 5, Quality: 50}))
	if r.tracker.len() != 0 {
		t.Fatal("update must reset tracker")
	}
}

func TestRunnerIdleOnSendError(t *testing.T) {
	displays := []Display{{Index: 0, Bounds: image.Rect(0, 0, 10, 10)}}
	r := NewRunner(Config{StreamID: "s1", FPS: 30}, displays,
		func(Display) (*image.RGBA, error) { return solid(2, 2, color.RGBA{1, 1, 1, 255}), nil },
		func(Frame, Config) error { return errors.New("send failed") },
		time.Now)
	r.IdleTimeout = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.Run(ctx); !errors.Is(err, ErrIdle) {
		t.Fatalf("Run err = %v, want ErrIdle", err)
	}
}

func TestRunnerRaceUpdate(t *testing.T) {
	displays := []Display{{Index: 0, Bounds: image.Rect(0, 0, 10, 10)}}
	r := NewRunner(Config{StreamID: "s1", FPS: 30}, displays,
		func(Display) (*image.RGBA, error) { return solid(2, 2, color.RGBA{1, 1, 1, 255}), nil },
		func(Frame, Config) error { return nil }, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	for i := 0; i < 100; i++ {
		r.Update(Config{StreamID: "s1", FPS: 30, Quality: 30 + i%70})
		r.SetDisplays(displays)
	}
}

func TestRunnerSetDisplaysRefreshes(t *testing.T) {
	now := time.Unix(100, 0)
	boundsA := image.Rect(0, 0, 10, 10)
	boundsB := image.Rect(20, 0, 30, 10)
	boundsC := image.Rect(40, 0, 50, 10)
	var sent []Frame
	r := NewRunner(Config{StreamID: "s1", DisplayIndices: []int{0}}, []Display{{Index: 0, Bounds: boundsA}},
		func(d Display) (*image.RGBA, error) { return solid(2, 2, color.RGBA{1, 1, 1, 255}), nil },
		func(f Frame, _ Config) error { sent = append(sent, f); return nil },
		func() time.Time { return now })
	cfg := NormalizeConfig(Config{StreamID: "s1", DisplayIndices: []int{0}})
	if err := r.tick(cfg, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Bounds != boundsA {
		t.Fatalf("initial tick = %+v", sent)
	}
	sent = nil
	r.SetDisplays([]Display{{Index: 0, Bounds: boundsB}})
	if err := r.tick(cfg, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Bounds != boundsB || sent[0].Unchanged {
		t.Fatalf("tick after display move = %+v", sent)
	}
	sent = nil
	r.SetDisplays([]Display{{Index: 1, Bounds: boundsC}})
	if err := r.tick(cfg, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 {
		t.Fatalf("removed display must send nothing: %+v", sent)
	}
	cfg2 := NormalizeConfig(Config{StreamID: "s1", DisplayIndices: []int{1}})
	if err := r.tick(cfg2, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].DisplayIndex != 1 || sent[0].Bounds != boundsC {
		t.Fatalf("new display tick = %+v", sent)
	}
}

func TestRunnerDropsStaleCaptureAfterSetDisplays(t *testing.T) {
	now := time.Unix(100, 0)
	boundsA := image.Rect(0, 0, 10, 10)
	boundsB := image.Rect(20, 0, 30, 10)
	var sent []Frame
	var r *Runner
	first := true
	r = NewRunner(Config{StreamID: "s1"}, []Display{{Index: 0, Bounds: boundsA}},
		func(d Display) (*image.RGBA, error) {
			if first {
				first = false
				r.SetDisplays([]Display{{Index: 0, Bounds: boundsB}})
			}
			return solid(2, 2, color.RGBA{1, 1, 1, 255}), nil
		},
		func(f Frame, _ Config) error { sent = append(sent, f); return nil },
		func() time.Time { return now })
	cfg := NormalizeConfig(Config{StreamID: "s1"})
	if err := r.tick(cfg, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 {
		t.Fatalf("stale capture must be dropped: %+v", sent)
	}
	if err := r.tick(cfg, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Bounds != boundsB || sent[0].Unchanged {
		t.Fatalf("fresh capture = %+v", sent)
	}
}
