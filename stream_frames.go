package main

import (
	"bytes"
	"encoding/binary"
	"image"

	"github.com/gen2brain/webp"
	"github.com/willywotz/fivem/internal/stream"
)

const shotHeaderPrefix = 2

func parseShotFrame(p []byte) ([]byte, []byte, bool) {
	if len(p) < shotHeaderPrefix {
		return nil, nil, false
	}
	n := int(binary.BigEndian.Uint16(p[:shotHeaderPrefix]))
	if n == 0 || shotHeaderPrefix+n > len(p) {
		return nil, nil, false
	}
	return p[shotHeaderPrefix : shotHeaderPrefix+n], p[shotHeaderPrefix+n:], true
}

func encodeStreamFrame(h ShotHeader, img *image.RGBA, quality int) ([]byte, error) {
	if quality < 1 || quality > 100 {
		quality = stream.DefaultQuality
	}
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: quality, Method: 4}); err != nil {
		return nil, err
	}
	b := img.Bounds()
	h.Width = b.Dx()
	h.Height = b.Dy()
	return EncodeShotFrame(h, buf.Bytes()), nil
}
