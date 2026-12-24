package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/willywotz/fivem/internal/audiosignal"
	"github.com/willywotz/fivem/internal/stream"
)

type streamPending struct {
	frame stream.Frame
	cfg   stream.Config
}

type frameWriter struct {
	base     ShotHeader
	displays []stream.Display
	write    func([]byte) error

	mu            sync.Mutex
	pending       map[int]streamPending
	displaysDirty bool
	seq           uint64
	lastSuccess   atomic.Int64
	wake          chan struct{}
}

func newFrameWriter(base ShotHeader, displays []stream.Display, write func([]byte) error) *frameWriter {
	w := &frameWriter{
		base:     base,
		displays: displays,
		write:    write,
		pending:  make(map[int]streamPending),
		wake:     make(chan struct{}, 1),
	}
	w.lastSuccess.Store(time.Now().UnixNano())
	return w
}

func (w *frameWriter) Submit(f stream.Frame, cfg stream.Config) error {
	w.mu.Lock()
	w.pending[f.DisplayIndex] = streamPending{frame: f, cfg: cfg}
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
	return nil
}

func (w *frameWriter) SetDisplays(displays []stream.Display) {
	w.mu.Lock()
	w.displays = append([]stream.Display(nil), displays...)
	w.displaysDirty = true
	// Queued frames hold old bounds; drop them so new metadata never labels old images.
	w.pending = make(map[int]streamPending)
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *frameWriter) pendingCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pending)
}

func (w *frameWriter) nextSeq() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	return w.seq
}

func (w *frameWriter) takePending() []streamPending {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) == 0 {
		return nil
	}
	out := make([]streamPending, 0, len(w.pending))
	for k, p := range w.pending {
		out = append(out, p)
		delete(w.pending, k)
	}
	return out
}

func (w *frameWriter) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.wake:
			pending := w.takePending()
			if len(pending) == 0 {
				w.mu.Lock()
				dirty := w.displaysDirty
				displays := append([]stream.Display(nil), w.displays...)
				if dirty {
					w.displaysDirty = false
				}
				w.mu.Unlock()
				if dirty {
					h := w.base
					h.Seq = w.nextSeq()
					h.Displays = displays
					h.Unchanged = true
					if err := w.write(EncodeShotFrame(h, nil)); err != nil {
						return err
					}
					w.lastSuccess.Store(time.Now().UnixNano())
				}
				continue
			}
			for _, p := range pending {
				if p.cfg.StreamID == "" {
					p.cfg = stream.NormalizeConfig(p.cfg)
				}
				w.mu.Lock()
				dirty := w.displaysDirty
				displays := append([]stream.Display(nil), w.displays...)
				if dirty {
					w.displaysDirty = false
				}
				w.mu.Unlock()
				h := w.base
				h.Seq = w.nextSeq()
				h.DisplayIndex = p.frame.DisplayIndex
				h.DisplayBounds = p.frame.Bounds
				h.Displays = nil
				if h.Seq == 1 || dirty {
					h.Displays = displays
				}
				h.Unchanged = p.frame.Unchanged
				var raw []byte
				var err error
				if p.frame.Unchanged || p.frame.Image == nil {
					h.Unchanged = true
					raw = EncodeShotFrame(h, nil)
				} else {
					raw, err = encodeStreamFrame(h, p.frame.Image, p.cfg.Quality)
					if err != nil {
						return err
					}
				}
				if err := w.write(raw); err != nil {
					return err
				}
				w.lastSuccess.Store(time.Now().UnixNano())
			}
		}
	}
}

func (w *frameWriter) SendFinal(errMsg string) error {
	h := w.base
	h.Seq = w.nextSeq()
	h.Final = true
	h.Error = errMsg
	h.Unchanged = true
	return w.write(EncodeShotFrame(h, nil))
}

func (w *frameWriter) LastSuccess() time.Time {
	return time.Unix(0, w.lastSuccess.Load())
}

func streamConfigFromArgs(args []string) stream.Config {
	var cfg stream.Config
	for _, tok := range args {
		switch {
		case strings.HasPrefix(tok, "stream_id="):
			cfg.StreamID = strings.TrimPrefix(tok, "stream_id=")
		case strings.HasPrefix(tok, "max_side="):
			if n, err := strconv.Atoi(strings.TrimPrefix(tok, "max_side=")); err == nil {
				cfg.MaxSide = n
			}
		case strings.HasPrefix(tok, "quality="):
			if n, err := strconv.Atoi(strings.TrimPrefix(tok, "quality=")); err == nil {
				cfg.Quality = n
			}
		case strings.HasPrefix(tok, "fps="):
			if n, err := strconv.Atoi(strings.TrimPrefix(tok, "fps=")); err == nil {
				cfg.FPS = n
			}
		case strings.HasPrefix(tok, "displays="):
			raw := strings.TrimPrefix(tok, "displays=")
			if raw == "" || raw == "all" {
				continue
			}
			for _, part := range strings.Split(raw, ",") {
				if n, err := strconv.Atoi(part); err == nil {
					cfg.DisplayIndices = append(cfg.DisplayIndices, n)
				}
			}
		}
	}
	return stream.NormalizeConfig(cfg)
}

func sameStreamDisplays(a, b []stream.Display) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Index != b[i].Index || a[i].Bounds != b[i].Bounds {
			return false
		}
	}
	return true
}

type streamControl struct {
	Action         string `json:"action"`
	StreamID       string `json:"stream_id"`
	MaxSide        int    `json:"max_side"`
	FPS            int    `json:"fps"`
	Quality        int    `json:"quality"`
	DisplayIndices []int  `json:"display_indices"`
	Message        string `json:"message"`
}

func runStreamHelper() {
	cfg := streamConfigFromArgs(os.Args)
	if err := runStreamHelperSession(cfg); err != nil {
		slog.Error("stream helper failed", "err", err)
		os.Exit(1)
	}
}

func runStreamHelperSession(cfg stream.Config) error {
	base := GetTxt("base_url", "http://localhost:8080")
	wsURL, err := audiosignal.WSURL(base)
	if err != nil {
		return err
	}
	machineID, err := machineID()
	if err != nil {
		return err
	}
	hostname, username := audioMachineIdentity()
	dialer := websocket.Dialer{HandshakeTimeout: 45 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		return fmt.Errorf("stream helper dial: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}
	writeBinary := func(b []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteMessage(websocket.BinaryMessage, b)
	}
	if err := writeJSON(map[string]string{
		"action": "stream_register", "stream_id": cfg.StreamID,
		"machine_id": machineID, "hostname": hostname, "username": username,
	}); err != nil {
		return err
	}

	displays, err := listStreamDisplays()
	if err != nil {
		return err
	}
	var cfgMu sync.Mutex
	current := cfg
	capture := func(d stream.Display) (*image.RGBA, error) {
		cfgMu.Lock()
		maxSide := current.MaxSide
		cfgMu.Unlock()
		return captureStreamDisplay(d, maxSide)
	}
	w := newFrameWriter(ShotHeader{StreamID: cfg.StreamID, MachineID: machineID, Hostname: hostname, Username: username}, displays, writeBinary)
	runner := stream.NewRunner(cfg, displays, capture, w.Submit, time.Now)
	refreshDisplays := func() {
		next, err := listStreamDisplays()
		if err != nil || sameStreamDisplays(displays, next) {
			return
		}
		displays = next
		w.SetDisplays(next)
		runner.SetDisplays(next)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writerErr := make(chan error, 1)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		writerErr <- w.Run(ctx)
	}()
	runnerErr := make(chan error, 1)
	go func() { runnerErr <- runner.Run(ctx) }()

	const readTimeout = 60 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})
	type ctrlMsg struct {
		ctrl streamControl
		err  error
	}
	ctrlCh := make(chan ctrlMsg, 1)
	go func() {
		for {
			mt, p, err := conn.ReadMessage()
			if err != nil {
				ctrlCh <- ctrlMsg{err: err}
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
			if mt != websocket.TextMessage {
				continue
			}
			var m streamControl
			if json.Unmarshal(p, &m) != nil {
				continue
			}
			ctrlCh <- ctrlMsg{ctrl: m}
		}
	}()

	watchdog := time.NewTicker(time.Second)
	defer watchdog.Stop()
	displaysTicker := time.NewTicker(2 * time.Second)
	defer displaysTicker.Stop()
	var stopErr error
	for {
		select {
		case <-ctx.Done():
		case msg := <-ctrlCh:
			if msg.err != nil {
				stopErr = msg.err
				goto done
			}
			c := msg.ctrl
			if c.StreamID != cfg.StreamID {
				continue
			}
			switch c.Action {
			case "stream_stop":
				stopErr = nil
				goto done
			case "stream_update":
				refreshDisplays()
				next := stream.NormalizeConfig(stream.Config{
					StreamID: cfg.StreamID, DisplayIndices: c.DisplayIndices,
					MaxSide: c.MaxSide, FPS: c.FPS, Quality: c.Quality,
				})
				cfgMu.Lock()
				current = next
				cfgMu.Unlock()
				runner.Update(next)
			}
		case err := <-writerErr:
			if err != nil {
				stopErr = err
			}
			goto done
		case err := <-runnerErr:
			if err != nil {
				stopErr = err
			}
			goto done
		case <-displaysTicker.C:
			refreshDisplays()
		case <-watchdog.C:
			if time.Since(w.LastSuccess()) > stream.DefaultIdleTimeout {
				stopErr = stream.ErrIdle
				goto done
			}
		}
	}
done:
	cancel()
	<-writerDone
	finalErr := ""
	if stopErr != nil {
		finalErr = stopErr.Error()
	}
	_ = w.SendFinal(finalErr)
	if stopErr != nil {
		return stopErr
	}
	return nil
}
