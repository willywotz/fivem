package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"testing"

	"github.com/gen2brain/webp"
)

func decodeShotFrameTest(p []byte) (ShotHeader, []byte, bool) {
	if len(p) < 2 {
		return ShotHeader{}, nil, false
	}
	n := int(binary.BigEndian.Uint16(p[:2]))
	if n == 0 || 2+n > len(p) {
		return ShotHeader{}, nil, false
	}
	var h ShotHeader
	if err := json.Unmarshal(p[2:2+n], &h); err != nil {
		return ShotHeader{}, nil, false
	}
	return h, p[2+n:], true
}

func TestEncodeShotFrameRoundTrip(t *testing.T) {
	h := ShotHeader{ShotID: "abc", MachineID: "m1", DisplayIndex: 1, DisplayBounds: image.Rect(0, 0, 1920, 1080), Width: 1920, Height: 1080, Final: true}
	frame := EncodeShotFrame(h, []byte{1, 2, 3})
	got, img, ok := decodeShotFrameTest(frame)
	if !ok {
		t.Fatal("frame did not parse")
	}
	if got.ShotID != "abc" || got.MachineID != "m1" || got.DisplayIndex != 1 || !got.Final || got.Width != 1920 {
		t.Fatalf("header = %+v", got)
	}
	if string(img) != string([]byte{1, 2, 3}) {
		t.Fatalf("image = %v", img)
	}
	if _, _, ok := decodeShotFrameTest([]byte{0, 5, 1}); ok {
		t.Fatal("truncated header must not parse")
	}
}

func TestEncodeScreenshotCapsSideAndEncodesWebP(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3840, 2160))
	for i := range src.Pix {
		src.Pix[i] = byte(i)
	}
	data, w, h, err := encodeScreenshot(src)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if w != 1920 || h != 1080 {
		t.Fatalf("size = %dx%d", w, h)
	}
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if img.Bounds().Dx() != 1920 || img.Bounds().Dy() != 1080 {
		t.Fatalf("decoded bounds = %v", img.Bounds())
	}

	small := image.NewRGBA(image.Rect(0, 0, 800, 600))
	_, sw, sh, err := encodeScreenshot(small)
	if err != nil || sw != 800 || sh != 600 {
		t.Fatalf("small = %dx%d err %v", sw, sh, err)
	}
}

func TestShotIDParsing(t *testing.T) {
	if id := shotIDFromCommand([]byte("take_screenshot shot_id=abc-123")); id != "abc-123" {
		t.Fatalf("id = %q", id)
	}
	if id := shotIDFromCommand([]byte("take_screenshot shot_id=../bad")); id != "" {
		t.Fatalf("bad id accepted: %q", id)
	}
	if id := shotIDFromCommand([]byte("take_screenshot")); id != "" {
		t.Fatalf("plain command id = %q", id)
	}
	id := newShotID()
	if !validShotID(id) {
		t.Fatalf("generated id invalid: %q", id)
	}
}

func TestSendShotResultsFrames(t *testing.T) {
	var frames [][]byte
	send := func(p []byte) error {
		frames = append(frames, append([]byte(nil), p...))
		return nil
	}

	sendShotResults(send, "s1", "m1", "host", "user", []*CaptureScreenshotItem{
		{DisplayIndex: 0, DisplayBounds: image.Rect(0, 0, 1920, 1080), Width: 1920, Height: 1080, Image: []byte{9}},
		{DisplayIndex: 1, DisplayBounds: image.Rect(1920, 0, 3200, 720), Error: "capture failed"},
	}, nil)
	if len(frames) != 2 {
		t.Fatalf("frames = %d", len(frames))
	}
	h0, img0, ok := decodeShotFrameTest(frames[0])
	if !ok || h0.ShotID != "s1" || h0.DisplayIndex != 0 || h0.Final || len(img0) != 1 {
		t.Fatalf("frame 0 = %+v img %v", h0, img0)
	}
	h1, _, ok := decodeShotFrameTest(frames[1])
	if !ok || h1.DisplayIndex != 1 || !h1.Final || h1.Error != "capture failed" {
		t.Fatalf("frame 1 = %+v", h1)
	}

	frames = nil
	sendShotResults(send, "s2", "m1", "host", "user", nil, errors.New("boom"))
	if len(frames) != 1 {
		t.Fatalf("error frames = %d", len(frames))
	}
	h, _, ok := decodeShotFrameTest(frames[0])
	if !ok || !h.Final || h.Error != "boom" {
		t.Fatalf("error frame = %+v", h)
	}
}
