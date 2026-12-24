package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/gen2brain/webp"
	"github.com/willywotz/fivem/internal/stream"
	"golang.org/x/image/draw"
)

const (
	maxScreenshotSide      = 1920
	screenshotQuality      = 70
	minScreenshotSide      = 160
	maxScreenshotSideLimit = 3840
	minScreenshotQuality   = 10
	maxScreenshotQuality   = 90
)

type ShotOptions struct {
	MaxSide int
	Quality int
}

func defaultShotOptions() ShotOptions {
	return ShotOptions{MaxSide: maxScreenshotSide, Quality: screenshotQuality}
}

func normalizeShotOptions(opts ShotOptions) ShotOptions {
	if opts.MaxSide < minScreenshotSide || opts.MaxSide > maxScreenshotSideLimit {
		opts.MaxSide = maxScreenshotSide
	}
	if opts.Quality < minScreenshotQuality || opts.Quality > maxScreenshotQuality {
		opts.Quality = screenshotQuality
	}
	return opts
}

func shotOptionsFromTokens(tokens []string) ShotOptions {
	opts := defaultShotOptions()
	for _, tok := range tokens {
		if v, ok := strings.CutPrefix(tok, "max_side="); ok {
			if n, err := strconv.Atoi(v); err == nil && n >= minScreenshotSide && n <= maxScreenshotSideLimit {
				opts.MaxSide = n
			}
		} else if v, ok := strings.CutPrefix(tok, "quality="); ok {
			if q, err := strconv.Atoi(v); err == nil && q >= minScreenshotQuality && q <= maxScreenshotQuality {
				opts.Quality = q
			}
		}
	}
	return opts
}

func shotOptionsFromCommand(p []byte) ShotOptions {
	return shotOptionsFromTokens(strings.Fields(string(p)))
}

func shotOptionsFromArgs(args []string) ShotOptions {
	return shotOptionsFromTokens(args)
}

// ShotHeader is the JSON part of every screenshot frame, on the relay and on P2P.
type ShotHeader struct {
	ShotID        string           `json:"shot_id"`
	MachineID     string           `json:"machine_id,omitempty"`
	Hostname      string           `json:"hostname,omitempty"`
	Username      string           `json:"username,omitempty"`
	DisplayIndex  int              `json:"display_index"`
	DisplayBounds image.Rectangle  `json:"display_bounds"`
	Width         int              `json:"width,omitempty"`
	Height        int              `json:"height,omitempty"`
	Error         string           `json:"error,omitempty"`
	Final         bool             `json:"final,omitempty"`
	StreamID      string           `json:"stream_id,omitempty"`
	Seq           uint64           `json:"seq,omitempty"`
	Unchanged     bool             `json:"unchanged,omitempty"`
	Displays      []stream.Display `json:"displays,omitempty"`
}

// EncodeShotFrame builds one frame: 2-byte big-endian header length, JSON header, image bytes.
func EncodeShotFrame(h ShotHeader, img []byte) []byte {
	hb, err := json.Marshal(h)
	if err != nil {
		hb = []byte(`{}`)
	}
	out := make([]byte, 2+len(hb)+len(img))
	binary.BigEndian.PutUint16(out[:2], uint16(len(hb)))
	copy(out[2:], hb)
	copy(out[2+len(hb):], img)
	return out
}

func newShotID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("s%d", b[0])
	}
	return hex.EncodeToString(b[:])
}

func validShotID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func shotIDFromCommand(p []byte) string {
	for _, part := range strings.Fields(string(p)) {
		if id := strings.TrimPrefix(part, "shot_id="); id != part && validShotID(id) {
			return id
		}
	}
	return ""
}

// encodeScreenshot scales the image down to the default cap and encodes it as WebP.
func encodeScreenshot(img image.Image) (data []byte, w, h int, err error) {
	return encodeScreenshotWithOptions(img, defaultShotOptions())
}

// encodeScreenshotWithOptions scales the image down to opts.MaxSide and encodes it as WebP.
func encodeScreenshotWithOptions(img image.Image, opts ShotOptions) (data []byte, w, h int, err error) {
	opts = normalizeShotOptions(opts)
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	var src image.Image = img
	if w > opts.MaxSide || h > opts.MaxSide {
		scale := float64(opts.MaxSide) / float64(max(w, h))
		nw := int(math.Round(float64(w) * scale))
		nh := int(math.Round(float64(h) * scale))
		if nw < 1 {
			nw = 1
		}
		if nh < 1 {
			nh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		src = dst
		w, h = nw, nh
	}
	var buf bytes.Buffer
	if err := webp.Encode(&buf, src, webp.Options{Quality: opts.Quality, Method: 4}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}

type shotFrameSender func([]byte) error

// sendShotResults sends one frame per display and marks the last frame final.
func sendShotResults(send shotFrameSender, shotID, machineID, hostname, username string, results []*CaptureScreenshotItem, capErr error) {
	if capErr != nil || len(results) == 0 {
		msg := "no displays found"
		if capErr != nil {
			msg = capErr.Error()
		}
		h := ShotHeader{ShotID: shotID, MachineID: machineID, Hostname: hostname, Username: username, Error: msg, Final: true}
		if err := send(EncodeShotFrame(h, nil)); err != nil {
			logShotError("failed to send screenshot error frame", err)
		}
		return
	}
	for i, r := range results {
		h := ShotHeader{
			ShotID:        shotID,
			MachineID:     machineID,
			Hostname:      hostname,
			Username:      username,
			DisplayIndex:  r.DisplayIndex,
			DisplayBounds: r.DisplayBounds,
			Width:         r.Width,
			Height:        r.Height,
			Error:         r.Error,
			Final:         i == len(results)-1,
		}
		if err := send(EncodeShotFrame(h, r.Image)); err != nil {
			logShotError("failed to send screenshot frame", err)
			return
		}
	}
}

func logShotError(msg string, err error) {
	slog.Error(msg, "err", err)
}
