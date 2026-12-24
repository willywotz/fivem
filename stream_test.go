package main

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"sync"
	"testing"
	"time"

	"github.com/willywotz/fivem/internal/stream"
)

func TestEncodeStreamFrameHeader(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(0, 0, color.RGBA{1, 2, 3, 255})
	h := ShotHeader{
		StreamID: "s1", Seq: 1, DisplayIndex: 1,
		DisplayBounds: image.Rect(0, 0, 1920, 1080), Width: 4, Height: 4,
		Displays: []stream.Display{{Index: 1, Bounds: image.Rect(0, 0, 1920, 1080)}},
	}
	for _, q := range []int{1, 30, 100} {
		raw, err := encodeStreamFrame(h, img, q)
		if err != nil {
			t.Fatalf("q=%d: %v", q, err)
		}
		hb, body, ok := parseShotFrame(raw)
		if !ok || len(body) == 0 {
			t.Fatalf("q=%d: bad frame", q)
		}
		var got ShotHeader
		if err := json.Unmarshal(hb, &got); err != nil {
			t.Fatal(err)
		}
		if got.StreamID != "s1" || got.Seq != 1 || got.DisplayIndex != 1 || len(got.Displays) != 1 {
			t.Fatalf("q=%d header = %+v", q, got)
		}
	}
}

func TestEncodeStreamFrameHeaderOnly(t *testing.T) {
	raw := EncodeShotFrame(ShotHeader{StreamID: "s1", Seq: 3, Unchanged: true}, nil)
	hb, body, ok := parseShotFrame(raw)
	if !ok || len(body) != 0 {
		t.Fatalf("bad header-only frame ok=%v body=%d", ok, len(body))
	}
	var got ShotHeader
	if err := json.Unmarshal(hb, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Unchanged || got.Seq != 3 || got.StreamID != "s1" {
		t.Fatalf("header = %+v", got)
	}
}

func TestStreamConfigFromArgs(t *testing.T) {
	cfg := streamConfigFromArgs([]string{"stream_id=s1", "max_side=640", "quality=50", "fps=10", "displays=1,0"})
	if cfg.StreamID != "s1" || cfg.MaxSide != 640 || cfg.Quality != 50 || cfg.FPS != 10 {
		t.Fatalf("cfg = %+v", cfg)
	}
	if len(cfg.DisplayIndices) != 2 || cfg.DisplayIndices[0] != 1 || cfg.DisplayIndices[1] != 0 {
		t.Fatalf("displays = %+v", cfg.DisplayIndices)
	}
	if len(streamConfigFromArgs([]string{"stream_id=s1"}).DisplayIndices) != 0 {
		t.Fatal("no displays token means all displays")
	}
}

func TestFrameWriterOneSlotAndSeq(t *testing.T) {
	var written [][]byte
	w := newFrameWriter(ShotHeader{StreamID: "s1", MachineID: "m1"}, []stream.Display{{Index: 0}}, func(b []byte) error {
		written = append(written, b)
		return nil
	})
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	cfg := stream.NormalizeConfig(stream.Config{StreamID: "s1"})
	for i := 0; i < 3; i++ {
		if err := w.Submit(stream.Frame{DisplayIndex: 0, Bounds: image.Rect(0, 0, 2, 2), Image: img}, cfg); err != nil {
			t.Fatal(err)
		}
	}
	if w.pendingCount() != 1 {
		t.Fatalf("pending = %d, want 1", w.pendingCount())
	}
}

func TestFrameWriterRunSeqAndDisplays(t *testing.T) {
	var mu sync.Mutex
	var written [][]byte
	w := newFrameWriter(ShotHeader{StreamID: "s1", MachineID: "m1"},
		[]stream.Display{{Index: 0, Bounds: image.Rect(0, 0, 2, 2)}},
		func(b []byte) error {
			mu.Lock()
			written = append(written, append([]byte(nil), b...))
			mu.Unlock()
			return nil
		})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = w.Run(ctx) }()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	cfg := stream.NormalizeConfig(stream.Config{StreamID: "s1"})
	if err := w.Submit(stream.Frame{DisplayIndex: 0, Bounds: image.Rect(0, 0, 2, 2), Image: img}, cfg); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(written)
		mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("writer did not write frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := w.SendFinal(""); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	hb, _, ok := parseShotFrame(written[0])
	if !ok {
		t.Fatal("bad first frame")
	}
	var h0 ShotHeader
	if err := json.Unmarshal(hb, &h0); err != nil {
		t.Fatal(err)
	}
	if h0.Seq != 1 || len(h0.Displays) != 1 || h0.StreamID != "s1" {
		t.Fatalf("first header = %+v", h0)
	}
	hb, _, ok = parseShotFrame(written[1])
	if !ok {
		t.Fatal("bad final frame")
	}
	var h1 ShotHeader
	if err := json.Unmarshal(hb, &h1); err != nil {
		t.Fatal(err)
	}
	if !h1.Final || h1.Seq != 2 {
		t.Fatalf("final header = %+v", h1)
	}
}

func TestStreamHelperArgs(t *testing.T) {
	cfg := stream.NormalizeConfig(stream.Config{StreamID: "s1", DisplayIndices: []int{0, 1}, MaxSide: 640, FPS: 5, Quality: 50})
	got := streamHelperArgs(cfg)
	want := "-stream stream_id=s1 max_side=640 quality=50 fps=5 displays=0,1"
	if got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	cfg.DisplayIndices = nil
	if got := streamHelperArgs(cfg); got != "-stream stream_id=s1 max_side=640 quality=50 fps=5" {
		t.Fatalf("all displays args = %q", got)
	}
}

func TestNextStreamRetry(t *testing.T) {
	cases := []struct {
		attempt int
		ranFor  time.Duration
		retry   bool
		delay   time.Duration
		next    int
	}{
		{0, time.Second, true, time.Second, 1},
		{1, time.Second, true, 2 * time.Second, 2},
		{2, time.Second, true, 4 * time.Second, 3},
		{3, time.Second, false, 0, 3},
		{3, 30 * time.Second, true, time.Second, 1},
	}
	for _, tc := range cases {
		retry, delay, next := nextStreamRetry(tc.attempt, tc.ranFor)
		if retry != tc.retry || delay != tc.delay || next != tc.next {
			t.Fatalf("(%d,%v) = %v,%v,%d", tc.attempt, tc.ranFor, retry, delay, next)
		}
	}
}
