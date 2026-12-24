package main

import (
	"encoding/json"
	"image"
	"image/color"
	"testing"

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
