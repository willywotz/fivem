package main

import (
	"fmt"
	"image"
	"math"

	"github.com/kbinani/screenshot"
	"github.com/willywotz/fivem/internal/stream"
	"golang.org/x/image/draw"
)

func listStreamDisplays() ([]stream.Display, error) {
	n := screenshot.NumActiveDisplays()
	if n <= 0 {
		return nil, fmt.Errorf("no active displays")
	}
	out := make([]stream.Display, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, stream.Display{Index: i, Bounds: screenshot.GetDisplayBounds(i)})
	}
	return out, nil
}

func captureStreamDisplay(d stream.Display, maxSide int) (*image.RGBA, error) {
	if maxSide <= 0 {
		maxSide = stream.DefaultMaxSide
	}
	img, err := screenshot.CaptureRect(d.Bounds)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxSide && h <= maxSide {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
		return dst, nil
	}
	scale := float64(maxSide) / float64(max(w, h))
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
	return dst, nil
}
