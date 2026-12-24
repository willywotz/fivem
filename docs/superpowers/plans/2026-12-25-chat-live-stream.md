# Chat Page Live Stream Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a low-footprint live screen stream to `/chat` with a hidden on-demand capture helper, selectable displays, size, fps, and quality.

**Architecture:** The browser sends stream control through the server to the machine service. The service starts one hidden helper in the user session with a job object. The helper connects to the server with its own WebSocket and sends small WebP frames only when a display changes. The server sends frames only to the owner browser. The service supervises the helper; it does not touch frames.

**Tech Stack:** Go 1.24 (client root package, `internal/stream`, `server`), gorilla/websocket, gen2brain/webp, kbinani/screenshot, Pion (existing, unchanged), Node.js test script for page automation.

**Spec:** `docs/superpowers/specs/2026-12-25-chat-live-stream-design.md`

## Global Constraints

- Reply and commit in ASD-STE100 Simplified Technical English.
- Commit each task. Merge with no ff when a branch is used.
- Write few lines. Comment only what is not obvious, and say why, not how.
- Tests: functional, race, failure, automation.
- Review code changes with `codex --dangerously-bypass-approvals-and-sandbox <PROMPT>` or `agy --dangerously-skip-permissions <PROMPT>`.
- Stream settings: display `all` (default), `single`, or `multiple`; `max_side` 360/480/640/960 (default 360); `fps` 1/2/5/10/15/30 (default 2); `quality` 1–100 (default 30).
- Frame header adds `stream_id`, `seq`, `unchanged`, `final`, `displays`; keep all existing `ShotHeader` fields and JSON names.
- No popup, no alert, no sound, no console window in the helper.
- P2P for streams is a follow-up change. This plan uses the WebSocket relay.
- Existing screenshot and wall flows must not change.

## Review Focus

- Server receives a stream frame from a connection that is not that stream's helper, or for an unknown `stream_id`: drop it, do not broadcast it to chat or wall pages.
- Old helper frames arrive after a new helper re-registers for the same `stream_id`: reject them; only the latest helper connection sends frames.
- A second browser starts a stream on the same machine: the old browser gets `stream_stop` with `replaced`, turns Live off, and cannot send updates for the new stream.
- `stream_update` arrives before `stream_register` (helper still starting): save it and send it to the helper at register time; do not drop the settings.
- Display list changes or a selected display is missing: helper skips the missing display and continues; page does not leak blob URLs when frames replace or stop.

---

### Task 1: `internal/stream` config, hash, tracker, and runner

**Files:**
- Create: `internal/stream/stream.go`
- Create: `internal/stream/stream_test.go`

**Interfaces:**
- Consumes: none.
- Produces:
  - `type Config struct { StreamID string; DisplayIndices []int; MaxSide int; FPS int; Quality int }` with JSON tags `stream_id`, `display_indices,omitempty`, `max_side`, `fps`, `quality`.
  - `func NormalizeConfig(c Config) Config`
  - `type Display struct { Index int `json:"index"`; Bounds image.Rectangle `json:"bounds"` }`
  - `func HashRGBA(img *image.RGBA) uint64`
  - `type Tracker struct`; `func NewTracker() *Tracker`; `func (t *Tracker) Reset()`; `func (t *Tracker) Check(displayIndex int, img *image.RGBA, now time.Time) (send bool, unchanged bool)`
  - `type Frame struct { DisplayIndex int; Bounds image.Rectangle; Image *image.RGBA; Unchanged bool }`
  - `type CaptureFunc func(Display) (*image.RGBA, error)`
  - `type SendFunc func(Frame, Config) error`
  - `type Runner struct { IdleTimeout time.Duration; ... }`; `func NewRunner(cfg Config, displays []Display, capture CaptureFunc, send SendFunc, now func() time.Time) *Runner`; `func (r *Runner) Update(cfg Config)`; `func (r *Runner) Run(ctx context.Context) error`
  - `var ErrIdle = errors.New("stream idle timeout")`

- [ ] **Step 1: Write the failing tests in `internal/stream/stream_test.go`**

```go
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
	}
}
```

- [ ] **Step 2: Run tests and verify they fail**

Run: `cd /home/foo/fivem && go test ./internal/stream -v`
Expected: build fails because package has no non-test files.

- [ ] **Step 3: Implement `internal/stream/stream.go`**

Implement:
- `NormalizeConfig`: valid `MaxSide` set `{360,480,640,960}` else 360; `FPS` set `{1,2,5,10,15,30}` else 2; `Quality` 1..100 else 30; copy `DisplayIndices` slice.
- `HashRGBA`: FNV-1a 64 over `img.Pix` (write length `uint64(bounds.Dx())<<32 | uint64(bounds.Dy())` into the hash first).
- `Tracker`: `hashes map[int]uint64`, `sent map[int]time.Time`; `Check` rules from tests (heartbeat `HeartbeatInterval = 5 * time.Second`); add `func (t *Tracker) len() int` for the test.
- `Runner`: fields `cfg`, `displays`, `capture`, `send`, `now`, `tracker`, `mu`, `pending *Config`, `wake chan struct{}` (size 1). `Update` under `mu` calls `tracker.Reset()`, stores normalized config in `pending` (one slot, latest wins), and wakes non-blocking. `Run` restores `IdleTimeout` default `30 * time.Second`; selects frame ticker (`1/fps`), watchdog ticker `max(10ms, min(1s, IdleTimeout/4))`, wake (take pending cfg, reset frame ticker, tick at once), ctx. `tick` captures selected displays (all when `DisplayIndices` empty, else filter in `displays` order), skips capture errors, calls `tracker.Check(d.Index, img, now)`, sends `Frame{DisplayIndex: d.Index, Bounds: d.Bounds, Image: img(nil if unchanged), Unchanged}` with current cfg; send nil counts as success; after send success set `lastSuccess`. Watchdog returns `ErrIdle` when `now().Sub(lastSuccess) > IdleTimeout`. Capture and send are synchronous; one capture per display per tick. Add `func (r *Runner) tick(cfg Config, now time.Time) error` with the logic above.

- [ ] **Step 4: Run tests and race test**

Run: `cd /home/foo/fivem && go test -race ./internal/stream -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/stream/stream.go internal/stream/stream_test.go
git commit -m "feat(stream): capture runner with change detection"
```

---

### Task 2: Client capture and stream frame encoding

**Files:**
- Create: `stream_capture.go`
- Create: `stream_frames.go`
- Modify: `screenshot.go` (`ShotHeader` struct, around line 72)
- Create: `stream_test.go`

**Interfaces:**
- Consumes: `internal/stream` from Task 1.
- Produces:
  - `ShotHeader` extra fields: `StreamID string `json:"stream_id,omitempty"``, `Seq uint64 `json:"seq,omitempty"``, `Unchanged bool `json:"unchanged,omitempty"``, `Displays []stream.Display `json:"displays,omitempty"``.
  - `func listStreamDisplays() ([]stream.Display, error)`
  - `func captureStreamDisplay(d stream.Display, maxSide int) (*image.RGBA, error)`
  - `func encodeStreamFrame(h ShotHeader, img *image.RGBA, quality int) ([]byte, error)`

- [ ] **Step 1: Write failing root tests in `stream_test.go`**

```go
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
```

- [ ] **Step 2: Run test and verify it fails**

Run (Windows): `go test -run TestEncodeStreamFrame . -v`
On Linux: `GOOS=windows go test -c -o /tmp/fivem.test.exe . && echo compiled`
Expected: FAIL on Windows with "undefined: encodeStreamFrame".

- [ ] **Step 3: Implement fields, capture, and encode**

- Add the 4 `ShotHeader` fields in `screenshot.go`.
- `listStreamDisplays`: use `screenshot.NumActiveDisplays` and `screenshot.GetDisplayBounds`, return index + bounds.
- `captureStreamDisplay`: use `screenshot.CaptureRect(d.Bounds)`; if `max(w,h) > maxSide`, scale with `draw.CatmullRom.Scale` into `image.NewRGBA` using the same scale math as `encodeScreenshotWithOptions`; `maxSide` defaults via `stream.NormalizeConfig`.
- `encodeStreamFrame`: clamp `quality` to 1..100 (invalid → 30), encode `webp.Encode` with `webp.Options{Quality: q, Method: 4}`; set `h.Width`, `h.Height` from `img.Bounds()`; return `EncodeShotFrame(h, webpBytes)`.

- [ ] **Step 4: Verify on Windows (or compile cross)**

Run (Windows): `go test -run TestEncodeStreamFrame . -v`
Run (Linux compile): `GOOS=windows go build ./...`
Expected: PASS on Windows; build exits 0.

- [ ] **Step 5: Commit**

```bash
git add stream_capture.go stream_frames.go screenshot.go stream_test.go
git commit -m "feat(stream): capture display and encode stream frames"
```

---

### Task 3: Hidden stream helper process

**Files:**
- Create: `stream_helper.go`
- Modify: `main.go` (add `case "-stream": runStreamHelper(); return` next to `case "-screenshot"`)
- Modify: `stream_test.go` (add helper tests)

**Interfaces:**
- Consumes: Task 1 runner, Task 2 capture/encode.
- Produces:
  - `func streamConfigFromArgs(args []string) stream.Config` (tokens `stream_id=`, `max_side=`, `quality=`, `fps=`, `displays=0,1`; `displays=all` or no token = empty list = all displays)
  - `func runStreamHelper()`
  - `type frameWriter`; `func newFrameWriter(base ShotHeader, displays []stream.Display, write func([]byte) error) *frameWriter`
  - `func (w *frameWriter) Submit(f stream.Frame, cfg stream.Config) error` (one-slot per display: overwrite pending, signal wake, return nil)
  - `func (w *frameWriter) Run(ctx context.Context) error` (encode and write latest pending; assign `seq`; first written frame includes `Displays`; update `lastSuccess`)
  - `func (w *frameWriter) SendFinal(errMsg string) error`
  - `func (w *frameWriter) LastSuccess() time.Time`

- [ ] **Step 1: Write failing helper tests in `stream_test.go`**

```go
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
```

- [ ] **Step 2: Run test and verify it fails**

Run (Windows): `go test -run 'TestStreamConfigFromArgs|TestFrameWriter' . -v`
Expected: FAIL with undefined symbols.

- [ ] **Step 3: Implement writer**

- `frameWriter` fields: `base ShotHeader`, `displays []stream.Display`, `write func([]byte) error`, `mu sync.Mutex`, `pending map[int]streamPending`, `wake chan struct{}` (size 1), `seq uint64`, `lastSuccess atomic.Int64`.
- `streamPending` holds `frame stream.Frame` and `cfg stream.Config`.
- `Run(ctx)`: on wake, drain pending map, for each: build header from base + frame; assign next `seq`; if `seq == 1` set `Displays: w.displays`; if `frame.Unchanged` send header-only (`img nil`); else `encodeStreamFrame(h, frame.Image, cfg.Quality)`. Call `write`; nil updates `lastSuccess`. Return write error. Exit on ctx.
- `SendFinal(errMsg)`: header-only frame `Final: true, Error: errMsg`, `StreamID` set, next seq; write.
- `pendingCount()` test helper under lock.

- [ ] **Step 4: Implement helper session and `-stream` entry**

- `runStreamHelper`: parse `os.Args`; call `runStreamHelperSession(cfg)`; on error `slog.Error("stream helper failed", "err", err)` and `os.Exit(1)`. No stdout text, no UI.
- `runStreamHelperSession(cfg)`:
  - `base := GetTxt("base_url", "http://localhost:8080")`; `audiosignal.WSURL(base)`; `machineID()`; dial with 45s handshake; defer close.
  - `hostname, username := audioMachineIdentity()`; send JSON `{"action":"stream_register","stream_id":...,"machine_id":...,"hostname":...,"username":...}` with a write mutex.
  - `displays, err := listStreamDisplays()`; capture func finds display by index and calls `captureStreamDisplay(d, cfg.MaxSide)` using current cfg max side (pass cfg from Runner send callback: capture func needs current cfg; use a `cfgMu` holding latest full cfg; Runner passes cfg to send only, not capture. Store current cfg in a shared pointer updated on `Update`, read in capture.).
  - Create writer with `write` = locked `conn.WriteMessage(websocket.BinaryMessage, b)` + 5s write deadline; create runner `stream.NewRunner(cfg, displays, capture, writer.Submit, time.Now)`; run writer and runner goroutines.
  - Read loop: JSON into `streamControl{Action, StreamID, MaxSide, FPS, Quality, DisplayIndices}`; on `stream_update` with matching stream_id: merge full settings (use received values; zero stays zero then Normalize → defaults, so send all fields from server in updates), update shared cfg, call `runner.Update(cfg)`; on `stream_stop` with matching stream_id: cancel and return nil.
  - `SetReadDeadline` 60s refreshed on each read; default ping handler responds to server ping (do not override).
  - Watchdog ticker 1s: if `time.Since(writer.LastSuccess()) > 30*time.Second` return `stream.ErrIdle`; but allow startup grace: treat writer start as lastSuccess initial.
  - On stop/error: `writer.SendFinal(errText)` (empty for user stop, error text for failure), cancel, wait writer, return error.
  - No popup/alert/window: use existing `startInUserSessionPipe` hidden launch (Task 4).

- [ ] **Step 5: Verify**

Run (Windows): `go test -run 'TestStream|TestFrameWriter' . -v`
Run (Linux compile): `GOOS=windows go build ./...`
Expected: PASS / compile ok.

- [ ] **Step 6: Commit**

```bash
git add stream_helper.go main.go stream_test.go
git commit -m "feat(stream): hidden per-stream helper process"
```

---

### Task 4: Service supervisor and client dispatch

**Files:**
- Create: `stream_supervisor.go`
- Modify: `client.go` (`wsRequest` struct around line 100; `runWebsocketSession` switch around line 259)
- Modify: `stream_test.go`

**Interfaces:**
- Consumes: Task 1 config, Task 2 capture/encode/writer, Task 3 `frameWriter`.
- Produces:
  - `wsRequest` extra fields: `StreamID string `json:"stream_id"``, `DisplayIndices []int `json:"display_indices,omitempty"``, `FPS int `json:"fps"``.
  - `func streamConfigFromRequest(req wsRequest) stream.Config`
  - `func streamHelperArgs(cfg stream.Config) string` (space-separated `-stream stream_id=... max_side=... quality=... fps=...` plus `displays=0,1` only when non-empty)
  - `func nextStreamRetry(attempt int, ranFor time.Duration) (retry bool, delay time.Duration, nextAttempt int)`
  - `type streamManager struct`; `func newStreamManager(sendJSON func(any) error, sendBinary func([]byte) error, inService bool) *streamManager`; `func (m *streamManager) Start(req wsRequest)`; `func (m *streamManager) Update(req wsRequest)`; `func (m *streamManager) Stop(streamID string)`; `func (m *streamManager) Close()`

- [ ] **Step 1: Write failing tests in `stream_test.go`**

```go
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
```

- [ ] **Step 2: Run test and verify it fails**

Run (Windows): `go test -run 'TestStreamHelperArgs|TestNextStreamRetry' . -v`
Expected: FAIL with undefined symbols.

- [ ] **Step 3: Implement supervisor**

- `streamConfigFromRequest`: map fields to `stream.Config`, normalize.
- `streamHelperArgs`: exact token order from test.
- `nextStreamRetry`: `ranFor >= 30*time.Second` resets attempt to 0; if attempt >= 3 no retry; else delay `1 << attempt` seconds and next `attempt+1`.
- `streamManager`: fields `mu`, `active map[string]*streamEntry`, `job windows.Handle`, `sendJSON`, `sendBinary`, `inService`, `local map[string]*localStream`.
- Manager creates Windows job object with `KILL_ON_JOB_CLOSE` once (same code as `audio_supervisor.go`) in `newStreamManager`; `Close` terminates all helpers and closes job.
- Service mode `Start`: `cfg`; create entry with `stream_id`, `success = false`. Launch goroutine `superviseStream(entry)`:
  - `sessionID := windows.WTSGetActiveConsoleSessionId()`; command = `"` + exe + `" ` + streamHelperArgs(cfg)`; `startInUserSessionPipe(command, false, job)`; store handle; `started := time.Now()`.
  - wait loop: select `done`, `entry.stop`, ticker 2s (console session changed → `windows.TerminateProcess(handle, 1)`).
  - on exit: close handle; if stopped return. `retry, delay, next := nextStreamRetry(entry.attempt, time.Since(started))`; update attempt; if !retry remove entry and `m.sendJSON(map[string]any{"action":"stream_error","stream_id":cfg.StreamID,"message":"stream helper failed"})`. Else sleep delay (select stop timer), relaunch.
- `Stop(streamID)`: mark stopped, terminate handle, close stop channel, delete entry. (Helper also exits itself on `stream_stop` from server; terminate is a guard.)
- `Update(streamID, req)`: update cfg only for local mode; service mode ignores (server sends update to helper).
- Local mode (`!inService`): `Start` lists displays, creates `frameWriter` with `sendBinary`, runner with capture; stores cancel/runner/writer; goroutine runs runner; on error (not stop): `sendJSON stream_error`. `Update`: runner.Update + update shared cfg for capture max side. `Stop`: send final, cancel, delete. This path can share a small `localStream` struct with mutex around cfg (same pattern as helper).
- Wire into `client.go`: create `/tmp`? No: in `runWebsocketSession` after `shotP2P`, `streamMgr := newStreamManager(sendJSON, sendBinary, inService)`; `defer streamMgr.Close()`; switch cases:
```go
case "stream_start":
    streamMgr.Start(req)
case "stream_update":
    streamMgr.Update(req)
case "stream_stop":
    streamMgr.Stop(req.StreamID)
```
`inService, _ := svc.IsWindowsService()` computed at top of session.

- [ ] **Step 4: Verify**

Run (Windows): `go test -run 'TestStreamHelperArgs|TestNextStreamRetry|TestStream|TestFrameWriter' . -v`
Run (Linux compile): `GOOS=windows go build ./...`
Expected: PASS / compile ok.

- [ ] **Step 5: Commit**

```bash
git add stream_supervisor.go client.go stream_test.go
git commit -m "feat(stream): supervise helper process from service"
```

---

### Task 5: Server stream hub and frame routing

**Files:**
- Create: `server/streams.go`
- Create: `server/streams_test.go`
- Modify: `server/shots.go` (`shotSignal`, `parseShotFrame` header meta in `handleShotFrame`)
- Modify: `server/main.go` (`streamRelay` global, `wsHandler` defer, `handleText` dispatch)

**Interfaces:**
- Consumes: existing `wsConn`, `shotSignal`, `wsConnectionsMachineID`, `validShotID`, `parseShotFrame`.
- Produces:
  - `shotSignal` extra fields: `StreamID string `json:"stream_id,omitempty"``, `DisplayIndices []int `json:"display_indices,omitempty"``, `FPS int `json:"fps,omitempty"``.
  - `streamFrameMeta` struct parsed from shot header: `StreamID string`, `DisplayIndex int`, `Seq uint64`, `Final bool`.
  - `func newStreamHub() *streamHub`
  - `func (h *streamHub) Handle(c *wsConn, s shotSignal) bool`
  - `func (h *streamHub) RouteFrame(c *wsConn, streamID string, data []byte) bool`
  - `func (h *streamHub) Disconnect(c *wsConn)`
  - Actions: `stream_start`, `stream_register`, `stream_update`, `stream_stop`, `stream_error`.

- [ ] **Step 1: Write failing server tests in `server/streams_test.go`**

Use existing `wsPair(t)` helper from `chat_test.go`; register service machine with `handleText(svcS, []byte(`{"action":"register","machine_id":"m1",...}`))`. Read JSON with `SetReadDeadline(2s)`.

Tests to write:
- `TestStreamStartAndRegister`: browser sends `stream_start` via `handleText`; service reads `shotSignal` with `Action=="stream_start"`, `StreamID`, `MaxSide==360`, `FPS==2`, `Quality==30`; helper sends `stream_register`; server links without error. Unknown machine → browser gets `stream_stop` with `Message=="offline"`.
- `TestStreamDuplicateReplacesOld`: start s1, register helper1; start s2 from browser2 same machine; browser1 and helper1 get `stream_stop` with `Message=="replaced"`; service gets `stream_start` s2.
- `TestStreamUpdateQueuedBeforeRegister`: browser sends `stream_update` with `MaxSide:640, FPS:5, Quality:50` before helper register; then helper sends `stream_register`; helper reads `stream_update` with those values. After register, next update forwarded at once.
- `TestStreamFrameUnicastOnlyOwner`: helper1 sends binary frame with header `{"stream_id":"s1","machine_id":"m1"}` via `handleShotFrame(helperS, frame)`; owner browser reads binary equal to frame; second browser gets no data within 100ms; frame from non-helper conn is dropped; unknown stream_id frame is dropped (does not go to `wsChannel`).
- `TestStreamStopNotifiesBoth`: browser sends `stream_stop` message `"user"`; service and helper get `stream_stop`; session gone. Service conn disconnect → browser gets `stream_stop` `"machine"`, helper gets stop. Helper disconnect keeps stream; browser gets nothing; new helper `stream_register` replaces helper; frames from old helper dropped.
- `TestStreamErrorFromService`: service sends `stream_error`; browser gets `stream_error` with message; helper gets `stream_stop` `"error"`; session removed.
- `TestStreamRace`: concurrent browser updates, helper frames, and disconnect calls under `go test -race`.

- [ ] **Step 2: Run tests and verify they fail**

Run: `cd /home/foo/fivem/server && go test -run TestStream -v`
Expected: FAIL with undefined `newStreamHub`.

- [ ] **Step 3: Implement `server/streams.go`**

- `streamSession{ID, MachineID string; Browser, Service, Helper *wsConn; PendingUpdate *shotSignal}`.
- `streamHub{mu sync.Mutex; byID map[string]*streamSession; byMachine map[string]string}`.
- `Handle`:
  - `stream_start`: require valid `StreamID`, non-empty `MachineID`; find machine service conn via `wsConnectionsMachineID`; if missing send browser `stream_stop{StreamID, Message:"offline"}`. If machine has old stream: remove; send old browser `stream_stop{Message:"replaced"}`, old service and old helper `stream_stop{Message:"replaced"}`. Create session with copies; forward normalized signal to service; unlock before writes.
  - `stream_register`: find session by `StreamID`; check `s.MachineID == ses.MachineID`; if not send helper `stream_stop{Message:"offline"}`. If old helper differs send old helper `stream_stop{Message:"replaced"}`. Set helper. If `PendingUpdate != nil`, send it to helper, clear.
  - `stream_update`: only owner browser; copy fields into a new `shotSignal` with `Action:"stream_update"`, `StreamID`; if helper set send now, else store copy in `PendingUpdate`.
  - `stream_stop`: allowed from owner browser, session service, or session helper. Remove session. Send `stream_stop` with `Message` (default `"user"`) to the other two conns.
  - `stream_error`: only session service. Remove session; forward `stream_error{StreamID, Message}` to browser; send `stream_stop{Message:"error"}` to helper.
- `RouteFrame(c, streamID, data) bool`: if streamID == "" return false. Lock, find session; if nil or `ses.Helper != c` return true (drop). Copy browser pointer; unlock; `browser.WriteMessage(websocket.BinaryMessage, data)`; return true.
- `Disconnect(c)`: for each session: browser == c → remove, stop helper+service message `"user"`; service == c → remove, stop browser message `"machine"`, stop helper `"machine"`; helper == c → `ses.Helper = nil` (keep session for service retry); write outside lock.
- `server/shots.go`: in `handleShotFrame` meta struct add `StreamID string `json:"stream_id"``; after trusted check: `if meta.StreamID != "" && streamRelay.RouteFrame(c, meta.StreamID, p) { return }`. Keep wall/chat path for non-stream frames.
- `server/main.go`: add `streamRelay = newStreamHub()`; `defer streamRelay.Disconnect(c)` in `wsHandler`; in `handleText` after `shot` unmarshal: `if strings.HasPrefix(shot.Action, "stream_") && streamRelay.Handle(c, shot) { return }` before `shotRelay.Handle`.
- Helper JSON control messages use `shotSignal` field names; ensure `stream_register` includes `machine_id` and `stream_id`.

- [ ] **Step 4: Run server tests and race test**

Run: `cd /home/foo/fivem/server && go test -race ./... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add server/streams.go server/streams_test.go server/shots.go server/main.go
git commit -m "feat(server): route live stream control and frames"
```

---

### Task 6: Chat page live stream panel and automation test

**Files:**
- Modify: `server/static/index.html`
- Modify: `server/testdata/chat_page_test.mjs`

**Interfaces:**
- Consumes: server messages `stream_start`, `stream_update`, `stream_stop`, `stream_error`; binary frames with `stream_id`, `seq`, `unchanged`, `final`, `displays`, `display_index`.
- Produces DOM ids: `liveBtn`, `livePanel`, `liveDisplayMode`, `liveDisplayList`, `liveSize`, `liveRate`, `liveQuality`, `liveStopBtn`, `liveStatus`, `liveImages`.

- [ ] **Step 1: Extend `chat_page_test.mjs` harness and add failing assertions**

Harness changes:
- `El`: add `checked = false`; `select` value works with plain string. Keep.
- `document.addEventListener/store` with `documentListeners`, add `visibilityState = 'visible'` to `document`, and helper to dispatch `visibilitychange`.
- Track blob URLs: `URL.createObjectURL` returns `blob:live-N`; `URL.revokeObjectURL` pushes to `revoked` list. Return `blobUrls`, `revoked`, `documentListeners` from `makeEnv`.
- Add `selectOptions` not required; JS builds options.

Assertions to add after screenshot tests (machine `m1` online):
1. HTML includes `id="livePanel"` and `id="liveBtn"` and `hidden` on panel.
2. Set select values: `liveSize.value='360'`, `liveRate.value='2'`, `liveQuality.value='30'`, `liveDisplayMode.value='all'`. Click `liveBtn`.
   - Panel visible (`hidden === false`); one JSON sent with `action:'stream_start'`, `machine_id:'m1'`, `max_side:360`, `fps:2`, `quality:30`, `display_indices: []`.
3. Send stream frame seq 1 header with `displays:[{index:0,...},{index:1,...}]`, WebP bytes `[1,2]`. Two `.live-img` images (or `img` in `liveImages`); both blob URLs set; `state.live.displays.length===2`; display checkboxes rendered (`liveDisplayList.querySelectorAll('input').length===2`).
4. Send seq 2 for display 0 with new bytes: one old blob URL revoked, image src changed, display 1 img unchanged.
5. Send seq 3 with `unchanged:true` no image bytes: no new blob URL; `liveStatus` includes age/fps text.
6. Change `liveSize.value='640'`, dispatch change; sent JSON `action:'stream_update'`, `max_side:640`, other settings same. Change rate to 15, quality to 80 → update sent with all.
7. Set `liveDisplayMode.value='single'`, check display 1 checkbox then dispatch change → update `display_indices:[1]`. Set `multi`, check both → `display_indices:[0,1]`.
8. Send JSON `{action:'stream_stop',stream_id:<id>,message:'replaced'}`: panel shows "Replaced by another viewer", Live off, images removed or hidden, blob URLs revoked.
9. Click Live again, new stream id differs; dispatch `visibilitychange` with `visibilityState='hidden'`: sent `stream_stop` message `hidden`; then `visibilityState='visible'` dispatch: sends new `stream_start` with new stream_id.
10. Send `{action:'stream_error',stream_id:...,message:'helper failed'}`: panel status includes "Stream stopped: helper failed", Live off.
11. Machine switch turns Live off: start Live, click bob machine, assert sent `stream_stop` or state live off and panel hidden.
12. Failure: frame for stale/unknown `stream_id` ignored, no blob leak.

Run: `node server/testdata/chat_page_test.mjs`
Expected before implementation: FAIL (missing livePanel).

- [ ] **Step 2: Add markup and CSS to `server/static/index.html`**

- In `.commands` next to `screenshotBtn`:
```html
<button id="liveBtn" class="cmd-btn" type="button" aria-pressed="false" disabled>Live</button>
```
- Between `.machine-header` and `#conversation`:
```html
<section id="livePanel" class="live-panel" aria-label="Live view" hidden>
  <div class="live-head">
    <strong>Live view</strong>
    <select id="liveDisplayMode" aria-label="Display selection">
      <option value="all" selected>All displays</option>
      <option value="single">Single display</option>
      <option value="multi">Multiple displays</option>
    </select>
    <div id="liveDisplayList" class="live-display-list" hidden></div>
    <select id="liveSize" aria-label="Frame size">
      <option value="360" selected>360 px</option>
      <option value="480">480 px</option>
      <option value="640">640 px</option>
      <option value="960">960 px</option>
    </select>
    <select id="liveRate" aria-label="Frame rate">
      <option value="1">1 fps</option>
      <option value="2" selected>2 fps</option>
      <option value="5">5 fps</option>
      <option value="10">10 fps</option>
      <option value="15">15 fps</option>
      <option value="30">30 fps</option>
    </select>
    <select id="liveQuality" aria-label="Quality"></select>
    <button id="liveStopBtn" class="ghost-btn" type="button">Stop</button>
  </div>
  <div id="liveStatus" class="live-status" role="status" aria-live="polite">Waiting for frame...</div>
  <div id="liveImages" class="live-images"></div>
</section>
```
CSS: dark theme matching existing vars; `.live-panel` border/card; `.live-head` flex wrap gap; `.live-images` grid `repeat(auto-fit, minmax(220px, 1fr))`; `.live-images img` width 100%, border, radius; `.live-display-list` flex gap; keep panel compact.

- [ ] **Step 3: Add page JS**

- In `els` add all ids; state add:
```js
live: { enabled: false, active: false, streamId: '', machineId: '', displays: [], frames: new Map(), stats: [], bytes: 0, lastFrameAt: 0, statTimer: null },
```
- Initialize quality options 1..100 in JS, set value `'30'` if empty; set size/rate defaults if empty.
- `function liveConfig()` returns `{ action, machine_id?, stream_id?, display_indices, max_side, fps, quality }`:
  - `display_indices`: mode `all` → `[]`; `single` → one checked index (if none, first display) as `[n]`; `multi` → all checked sorted.
  - parse numbers with fallbacks 360/2/30.
- `function renderLiveDisplays()`: build `liveDisplayList` checkboxes for `state.live.displays` (label `Display <index>`); hide when mode `all` or no displays; single mode acts like radio (check one clears others).
- `function showLivePanel(show)` sets `hidden`; `liveBtn` text `Stop` when enabled, `Live` when not; `aria-pressed`.
- `function startLive()`: if not online/ws return; `state.live.enabled=true; active=true; streamId=newShotId(); machineId=m.machine_id; frames.clear(); revoke old URLs; render empty imgs for known displays; send stream_start JSON; show panel; status "Waiting for frame..."`.
- `function stopLive(reason, disable, message)`:
  - if active && wsOpen() && reason is `user`/`hidden`/`machine`: send `{action:'stream_stop', stream_id, message: reason}`.
  - revoke all frame URLs; clear frames/images; active=false; if disable enabled=false; `showLivePanel(!disable || !!message)`; if message set status message; else hidden when disabled.
- `function sendLiveUpdate()`: if active and wsOpen send `{action:'stream_update', stream_id, ...liveConfig()}`.
- `function handleStreamSignal(data)`: `stream_stop`/`stream_error` matching `state.live.streamId`: message `Replaced by another viewer` for `replaced`, `Stream stopped: ` + message for error/stop with message; call `stopLive('remote', true, msg)`.
- `function handleStreamFrame(frame)`: header stream_id must equal active streamId; if `seq===1 && Array.isArray(header.displays)` set displays, render selector, ensure one img per display; for `header.display_index`: get/create entry `{img, url, lastAt}`; if image bytes and !header.unchanged: create Blob URL, revoke old, set `img.src`; update `lastAt`; push size to `state.live.stats`; if `header.error && header.final` → stopLive('remote', true, 'Stream stopped: '+header.error); update status line.
- Binary handler: in `ws.onmessage` non-string branch: parse once; if `frame.header.stream_id` call `handleStreamFrame(frame)` else existing `handleRelayShotFrame` path (avoid double parse or pass frame).
- In text handler: before `shot_` branch, `if (data.action === 'stream_stop' || data.action === 'stream_error') { handleStreamSignal(data); return; }`.
- Events:
  - `liveBtn` click: if enabled → stopLive('user', true, ''); else startLive().
  - `liveStopBtn` click: stopLive('user', true, '').
  - selects `liveSize`, `liveRate`, `liveQuality`, `liveDisplayMode` change: render checkbox list if needed; `sendLiveUpdate()`.
  - checkbox change in `liveDisplayList`: single mode uncheck others; `sendLiveUpdate()`.
  - `document.addEventListener('visibilitychange', ...)`: hidden & active → send stop message hidden via stopLive-like without disabling (`enabled` stays true, active false); visible & enabled & selected online & wsOpen → startLive().
  - `ws.onopen`: if `state.live.enabled` → startLive() (new stream id).
  - `ws.onclose`: if active → stop local state without sending (keep `enabled` true for reconnect; do not revoke panel? keep last image? spec not strict; set active false status "Disconnected").
  - machine switch function: when selected machine changes, `if (state.live.enabled || state.live.active) stopLive('machine', true, '')`.
  - when selected machine goes offline in render/header update: stopLive('offline', true, 'Machine offline').
  - `liveBtn.disabled` same condition as screenshotBtn (online machine); update it next to `els.screenshotBtn.disabled` in the existing render function.
  - stat timer 1s: compute frames/s and bytes/s from `state.live.stats` entries within last 1000ms; age = now - lastFrameAt; text `${fps.toFixed(1)} fps  ${(bytes/1024).toFixed(1)} KB/s  last frame ${age.toFixed(1)}s`; if waiting and no frames keep waiting text.

- [ ] **Step 4: Run page test**

Run: `node server/testdata/chat_page_test.mjs`
Expected: `chat_page_test: all assertions passed`.

- [ ] **Step 5: Commit**

```bash
git add server/static/index.html server/testdata/chat_page_test.mjs
git commit -m "feat(chat): live stream panel with display, size, rate, quality controls"
```

---

### Task 7: Verification and review gate

**Files:** none (fix files from findings).

- [ ] **Step 1: Run full test matrix**

Run:
```bash
cd /home/foo/fivem && go test -race ./internal/...
cd /home/foo/fivem && GOOS=windows go build ./...
cd /home/foo/fivem/server && go test -race ./...
cd /home/foo/fivem && node server/testdata/chat_page_test.mjs
```
On Windows also run: `go test ./...` (root package tests).
Expected: all pass.

- [ ] **Step 2: Review with codex**

Run:
```bash
codex --dangerously-bypass-approvals-and-sandbox "Review the live stream branch diff against docs/superpowers/specs/2026-12-25-chat-live-stream-design.md and docs/superpowers/plans/2026-12-25-chat-live-stream.md. Check race, failure, and footprint behavior. Report bugs only."
```
Fix real findings; rerun Step 1; commit fixes with `fix(stream): ...`.

- [ ] **Step 3: Commit any review fixes (if needed)**

```bash
git add -u
git commit -m "fix(stream): address review findings"
```
