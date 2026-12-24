package stream

import (
	"context"
	"errors"
	"hash/fnv"
	"image"
	"sync"
	"time"
)

const (
	DefaultMaxSide     = 360
	DefaultFPS         = 2
	DefaultQuality     = 30
	HeartbeatInterval  = 5 * time.Second
	DefaultIdleTimeout = 30 * time.Second
)

var (
	allowedMaxSides = map[int]bool{360: true, 480: true, 640: true, 960: true}
	allowedFPS      = map[int]bool{1: true, 2: true, 5: true, 10: true, 15: true, 30: true}
	ErrIdle         = errors.New("stream idle timeout")
)

type Config struct {
	StreamID       string `json:"stream_id"`
	DisplayIndices []int  `json:"display_indices,omitempty"`
	MaxSide        int    `json:"max_side"`
	FPS            int    `json:"fps"`
	Quality        int    `json:"quality"`
}

func NormalizeConfig(c Config) Config {
	if !allowedMaxSides[c.MaxSide] {
		c.MaxSide = DefaultMaxSide
	}
	if !allowedFPS[c.FPS] {
		c.FPS = DefaultFPS
	}
	if c.Quality < 1 || c.Quality > 100 {
		c.Quality = DefaultQuality
	}
	if len(c.DisplayIndices) > 0 {
		c.DisplayIndices = append([]int(nil), c.DisplayIndices...)
	} else {
		c.DisplayIndices = nil
	}
	return c
}

type Display struct {
	Index  int             `json:"index"`
	Bounds image.Rectangle `json:"bounds"`
}

func HashRGBA(img *image.RGBA) uint64 {
	b := img.Bounds()
	h := fnv.New64a()
	var dims [8]byte
	d := uint64(b.Dx())<<32 | uint64(b.Dy())
	for i := 0; i < 8; i++ {
		dims[i] = byte(d >> (8 * i))
	}
	_, _ = h.Write(dims[:])
	_, _ = h.Write(img.Pix)
	return h.Sum64()
}

type Tracker struct {
	hashes map[int]uint64
	sent   map[int]time.Time
}

func NewTracker() *Tracker {
	return &Tracker{hashes: make(map[int]uint64), sent: make(map[int]time.Time)}
}

func (t *Tracker) Reset() {
	t.hashes = make(map[int]uint64)
	t.sent = make(map[int]time.Time)
}

func (t *Tracker) len() int {
	return len(t.hashes)
}

func (t *Tracker) Check(displayIndex int, img *image.RGBA, now time.Time) (send bool, unchanged bool) {
	sum := HashRGBA(img)
	prev, seen := t.hashes[displayIndex]
	if seen && prev == sum {
		if now.Sub(t.sent[displayIndex]) < HeartbeatInterval {
			return false, false
		}
		t.sent[displayIndex] = now
		return true, true
	}
	t.hashes[displayIndex] = sum
	t.sent[displayIndex] = now
	return true, false
}

type Frame struct {
	DisplayIndex int
	Bounds       image.Rectangle
	Image        *image.RGBA
	Unchanged    bool
}

type CaptureFunc func(Display) (*image.RGBA, error)
type SendFunc func(Frame, Config) error

type Runner struct {
	IdleTimeout time.Duration

	displays []Display
	capture  CaptureFunc
	send     SendFunc
	now      func() time.Time

	mu             sync.Mutex
	tracker        *Tracker
	pending        *Config
	pendingRefresh bool
	displaysGen    uint64
	lastSuccess    time.Time
	wake           chan struct{}
}

func NewRunner(cfg Config, displays []Display, capture CaptureFunc, send SendFunc, now func() time.Time) *Runner {
	if now == nil {
		now = time.Now
	}
	return &Runner{
		IdleTimeout: DefaultIdleTimeout,
		displays:    displays,
		capture:     capture,
		send:        send,
		now:         now,
		tracker:     NewTracker(),
		pending:     &cfg,
		wake:        make(chan struct{}, 1),
	}
}

func (r *Runner) Update(cfg Config) {
	cfg = NormalizeConfig(cfg)
	r.mu.Lock()
	r.tracker.Reset()
	r.pending = &cfg
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Runner) SetDisplays(displays []Display) {
	next := append([]Display(nil), displays...)
	r.mu.Lock()
	r.displays = next
	r.displaysGen++
	r.tracker.Reset()
	r.pendingRefresh = true
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Runner) takePending() (*Config, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var cfg *Config
	if r.pending != nil {
		c := *r.pending
		cfg = &c
		r.pending = nil
	}
	refresh := r.pendingRefresh
	r.pendingRefresh = false
	return cfg, refresh
}

func (r *Runner) Run(ctx context.Context) error {
	cfg := NormalizeConfig(Config{})
	if next, _ := r.takePending(); next != nil {
		cfg = *next
	}
	r.mu.Lock()
	r.lastSuccess = r.now()
	r.mu.Unlock()
	frameTicker := time.NewTicker(frameInterval(cfg.FPS))
	defer frameTicker.Stop()
	watchInterval := r.IdleTimeout / 4
	if watchInterval < 10*time.Millisecond {
		watchInterval = 10 * time.Millisecond
	}
	if watchInterval > time.Second {
		watchInterval = time.Second
	}
	watchdog := time.NewTicker(watchInterval)
	defer watchdog.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
			next, refresh := r.takePending()
			if next != nil {
				cfg = *next
				frameTicker.Reset(frameInterval(cfg.FPS))
			}
			if next != nil || refresh {
				r.tick(cfg, r.now())
			}
		case <-frameTicker.C:
			r.tick(cfg, r.now())
		case <-watchdog.C:
			r.mu.Lock()
			idle := r.now().Sub(r.lastSuccess) > r.IdleTimeout
			r.mu.Unlock()
			if idle {
				return ErrIdle
			}
		}
	}
}

func frameInterval(fps int) time.Duration {
	return time.Second / time.Duration(fps)
}

func (r *Runner) tick(cfg Config, now time.Time) error {
	c := NormalizeConfig(cfg)
	r.mu.Lock()
	gen := r.displaysGen
	displays := append([]Display(nil), r.displays...)
	r.mu.Unlock()
	for _, d := range selectedDisplays(displays, c.DisplayIndices) {
		img, err := r.capture(d)
		if err != nil || img == nil {
			continue
		}
		r.mu.Lock()
		if r.displaysGen != gen {
			r.mu.Unlock()
			continue
		}
		send, unchanged := r.tracker.Check(d.Index, img, now)
		r.mu.Unlock()
		if !send {
			continue
		}
		f := Frame{DisplayIndex: d.Index, Bounds: d.Bounds, Unchanged: unchanged}
		if !unchanged {
			f.Image = img
		}
		if err := r.send(f, c); err == nil {
			r.mu.Lock()
			r.lastSuccess = now
			r.mu.Unlock()
		}
	}
	return nil
}

func selectedDisplays(displays []Display, indices []int) []Display {
	if len(indices) == 0 {
		return displays
	}
	wanted := make(map[int]bool, len(indices))
	for _, i := range indices {
		wanted[i] = true
	}
	out := make([]Display, 0, len(indices))
	for _, d := range displays {
		if wanted[d.Index] {
			out = append(out, d)
		}
	}
	return out
}
