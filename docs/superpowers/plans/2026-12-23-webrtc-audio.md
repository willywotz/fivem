# WebRTC/Opus Audio Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Stream any selected Windows audio endpoint (microphone, line-in, speaker loopback) one way from the agent to the `/chat` page over WebRTC/Opus, with direct P2P and TURN relay fallback.

**Architecture:** A console-session helper process (`exe -audio`) enumerates WASAPI endpoints, serves WebRTC audio sessions over a `pion/webrtc` PeerConnection, and encodes one Opus track per listened source with pure-Go `gopus`. A server audio hub relays JSON signalling over `/ws` and issues short-lived coturn credentials. The chat page lists machines and sources, offers a recvonly audio transceiver, and plays the selected source.

**Tech Stack:** Go 1.24.3 (agent and server), `pion/webrtc` v4, `thesyncim/gopus`, `gorilla/websocket`, `go-wca` (WASAPI), vanilla JS in `/chat`, coturn.

**Spec:** `docs/superpowers/specs/2026-12-23-webrtc-audio-design.md`

## Global Constraints

- Agent build stays cgo-free: `CGO_ENABLED=0`, `GOOS=windows`, `GOARCH=amd64`.
- Agent listens only on Windows, like the rest of the root module.
- Opus: 48000 Hz, 20 ms frames (960 samples per channel), about 64 kbit/s, `gopus.ApplicationAudio`.
- Output channels: 1 if input channels is 1, else 2. Format conversion and resampling happen in pure Go.
- WASAPI loopback flag: `AUDCLNT_STREAMFLAGS_LOOPBACK` = `0x00020000`. Render endpoints use it; capture endpoints do not.
- Helper single-instance mutex: `Global\FiveMToolsAudio`. Helper dies with the service via Job Object `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`.
- Helper and server base URL: `GetTxt("base_url", "http://localhost:8080")`; `http`→`ws`, `https`→`wss`; signalling path `/ws`.
- REST path: `/v1/turn-credentials`. Env vars: `STUN_URLS` (default `stun:stun.l.google.com:19302`), `TURN_URLS`, `TURN_SECRET`, `TURN_TTL` (default `3600s`). TURN credential = base64(HMAC-SHA1(secret, `<unix_expiry>:<random_id>`)). TLS TURN URLs use `turns:`.
- Signalling JSON fields: `action`, `machine_id`, `source_id`, `session_id`, `sdp`, `candidate`, `sources`, `machines`, `online`, `message`.
- Actions: browser `audio_list`, `audio_offer`, `audio_ice`, `audio_stop`; helper `audio_register`, `audio_sources`, `audio_answer`, `audio_ice`, `audio_error`; server replies `audio_machines`, `audio_sources`, `audio_error`.
- ICE: browser is offerer, helper is answerer. Default ICE transport policy. Direct (host/srflx) preferred, TURN relay fallback.
- Project rules: commit each task; no-ff merge; test levels functional/race/failure/automation; STE replies; review diff with `codex --dangerously-bypass-approvals-and-sandbox` or `agy --dangerously-skip-permissions`.

## Review Focus

- Short or empty WebSocket text frames: existing `p[:4]` and `p[:10]` slices panic on short payloads; every text frame must be length-guarded, and new audio JSON must not cause a panic.
- Odd WASAPI mix formats (extensible, 24-bit, mono, >2 channels, non-48 kHz) and loopback silence: no playback gives no packets; the stream must continue with silence, and wrong format parsing must not produce garbage noise or a stuck encoder.
- Duplicate or stale signalling (same `session_id` twice, helper re-register replacing old conn, close of replaced conn, duplicate stop): must not delete the live helper/session or deadlock.
- Endpoint unplug or WASAPI read error mid-session: session ends with `audio_error`, goroutine, audio client, and COM objects are released.
- Missing/unreachable TURN and blocked direct path: direct works without TURN; relay works when direct fails; credentials respect TTL and secret.

---

## File Structure

- Create `internal/audioformat/convert.go`, `internal/audioformat/frame.go`, tests: PCM conversion, resample, downmix, framing, silence.
- Create `internal/audiosignal/signal.go`, test: JSON signal types, URL builders, source diff.
- Create `internal/audiotransport/transport.go`, test: pion answer loopback, ICE server fetch.
- Create `server/ice.go`, `server/audio.go`, `server/wsconn.go`, tests in `server/`.
- Modify `server/main.go`: wsConn wrapping, audio hub wiring, `/v1/turn-credentials`.
- Modify `server/static/index.html`: audio panel and WebRTC receive JS.
- Create `server/turnserver.conf`; modify `server/readme`, `server/server.service`.
- Create `audio_capture.go`, `audio_helper.go`, `audio_stream.go`, `audio_supervisor.go`.
- Modify `main.go` (`-audio`), `service.go` (start supervisor), `helper.go` (`startInUserSession`).
- Modify `.github/workflows/golang.yml`: race tests for root/internal and server module.
- Modify `go.mod`/`go.sum`: `pion/webrtc/v4`, `thesyncim/gopus`.

---

### Task 1: PCM conversion and framing

**Files:**
- Create: `internal/audioformat/convert.go`
- Create: `internal/audioformat/frame.go`
- Test: `internal/audioformat/convert_test.go`, `internal/audioformat/frame_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `type Format struct { SampleRate, Channels, BytesPerSample int; Float bool }`
  - `const Rate = 48000`, `const FrameSamples = 960`
  - `func OutputChannels(inChannels int) int`
  - `type Converter struct{}`; `func NewConverter(f Format) *Converter`; `func (c *Converter) Write(pcm []byte) []int16`
  - `type Framer struct{}`; `func NewFramer(channels int) *Framer`; `func (f *Framer) Push(samples []int16, emit func(frame []int16))`; `func SilentFrame(channels int) []int16`

- [ ] **Step 1: Write failing tests**

`convert_test.go`:
- `TestOutputChannels`: 1→1, 2→2, 6→2.
- `TestConverterInt16Mono48kPassthrough`: Format{48000,1,2,false}, input int16 samples `[1000,-1000,32767]`; output has same length and values.
- `TestConverterFloat32Stereo44100Resampled`: 44100 Hz stereo float32 sine of 1000 samples; output stereo; length is `2 * floor(1000*48000/44100)` (±2 samples); no sample overflows.
- `TestConverterDownmixSixChannels`: 6-channel int16, channel 0=10000, others 0 → stereo output non-zero, magnitude <= 32767.
- `TestConverterInt24`: Format{48000,1,3,false}, bytes `{0x00,0x40,0x00}` (0x004000 = 16384) → output 16384.
- `TestConverterClamps`: float32 2.0 and -2.0 → 32767 and -32767 (or -32768; assert magnitude >= 32767 with sign).

`frame_test.go`:
- `TestFramerEmits20msFrames`: NewFramer(1), Push 959 samples → 0 frames, Pending()==959; Push 1 more → 1 frame of 960; Push 1920 → 2 frames; frame lengths are 960*channels.
- `TestFramerStereo`: NewFramer(2), 5000 samples → 2 frames of 1920 samples, Pending()==1160.
- `TestSilentFrame`: SilentFrame(2) has len 1920 and all zeros.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/foo/fivem && go test ./internal/audioformat -v`  
Expected: FAIL (package/symbols missing).

- [ ] **Step 3: Implement conversion and framing**

In `convert.go`: decode input samples to float64 in [-1,1] (int16 `/32768`, int24 sign-extended `/8388608`, int32 `/2147483648`, float32 from `math.Float32frombits`); downmix: mono stays mono, else stereo `L=mean(even channels)`, `R=mean(odd channels)`; resample with a stateful linear interpolator: keep fractional source position and previous source frame across `Write` calls, step = `f.SampleRate / 48000`, carry leftover source sample; clamp and scale to int16.

In `frame.go`: `Framer` keeps a slice of pending interleaved samples; `Push` appends and emits each complete `FrameSamples*channels` block to `emit` without reusing the slice between calls. `SilentFrame` returns a fresh zero slice of `FrameSamples*channels`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/foo/fivem && go test -race ./internal/audioformat -v`  
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/audioformat
git commit -m "feat: add pure-Go PCM conversion and framing"
```

---

### Task 2: Server ICE credentials and config

**Files:**
- Create: `server/ice.go`
- Test: `server/ice_test.go`
- Modify: `server/main.go` (route registration)
- Modify: `.github/workflows/golang.yml` (test steps)

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `type iceConfig struct { stunURLs, turnURLs []string; turnSecret string; turnTTL time.Duration }`
  - `func loadICEConfig(getenv func(string) string) iceConfig`
  - `type iceServer struct { URLs []string `json:"urls"`; Username string `json:"username,omitempty"`; Credential string `json:"credential,omitempty"` }`
  - `func (c iceConfig) servers(now time.Time, id string) []iceServer`
  - `func turnCredential(secret, username string) string`
  - `func (c iceConfig) handler(now func() time.Time) http.HandlerFunc`

- [ ] **Step 1: Write failing tests**

`ice_test.go`:
- `TestTurnCredentialKnownVector`: `turnCredential("secret", "1700000000:abc") == "JHgegmW+/B84iarkT5SFAOC1Iqw="`.
- `TestLoadICEConfigDefaults`: empty getenv → `stunURLs == ["stun:stun.l.google.com:19302"]`, no turn URLs, `turnTTL == time.Hour`.
- `TestLoadICEConfigParsesLists`: `STUN_URLS="stun:a , stun:b "`, `TURN_URLS="turn:a:3478,turns:b:5349?transport=tcp"`, `TURN_SECRET=s`, `TURN_TTL=90s` → trimmed lists, 90s.
- `TestServersWithoutTURN`: no TURN → one server, no username/credential.
- `TestServersWithTURN`: now=unix 1700000000, id `"abc"`, secret `"secret"`, URL `turn:h:3478` → two servers; TURN entry username `"1700003600:abc"`, credential equals `turnCredential(secret, username)`; TURN_TTL 3600 → expiry now+3600.
- `TestCredentialsHandler`: GET returns 200 `application/json`, body decodes to `{"ice_servers":[...]}`; POST returns 405.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/foo/fivem/server && go test ./... -run 'ICE|Turn|Load|Servers|Credentials' -v`  
Expected: FAIL (symbols missing).

- [ ] **Step 3: Implement `server/ice.go` and route**

`loadICEConfig` splits comma lists with `strings.Split`, trims spaces, drops empty entries. Default STUN URL applies only when `STUN_URLS` is empty after trim. `turnTTL` parse with `time.ParseDuration`; non-positive or error → `time.Hour`. `servers` appends STUN entry always; if `turnURLs` and `turnSecret` are non-empty, appends TURN entry with username `fmt.Sprintf("%d:%s", now.Add(c.turnTTL).Unix(), id)` and base64 std encoding of HMAC-SHA1. Handler uses `crypto/rand` 8 bytes hex for id, only GET, JSON `{"ice_servers": ...}`.

In `server/main.go`: near other routes, `iceCfg := loadICEConfig(os.Getenv)` and `http.HandleFunc("/v1/turn-credentials", iceCfg.handler(time.Now))` (needs `os` import).

In `.github/workflows/golang.yml`: keep the release job on windows-latest and change its test step to `go test ./...` (the root package needs Windows). Add a second job `race` on ubuntu-latest (checkout, setup-go from `go.mod`) with `go test -race ./internal/...` and `cd server && go test -race ./...`. The race job uses Linux because `-race` on Windows needs cgo, and the client build stays cgo-free.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/foo/fivem/server && go test -race ./... -v`  
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add server/ice.go server/ice_test.go server/main.go .github/workflows/golang.yml
git commit -m "feat: add server TURN credentials endpoint"
```

---

### Task 3: Server signalling relay

**Files:**
- Create: `server/wsconn.go`
- Create: `server/audio.go`
- Test: `server/audio_test.go`
- Modify: `server/main.go` (wsConn, audio hub wiring, wsHandler dispatch, length guards)

**Interfaces:**
- Consumes: nothing from Task 2 except running in the same `main` package.
- Produces:
  - `type wsConn struct { *websocket.Conn; mu sync.Mutex }` with locked `WriteMessage`, `WriteJSON`
  - `type Source struct { ID, Name, Kind string; IsDefault bool }` (JSON tags `id`, `name`, `kind`, `is_default`)
  - `type Signal struct { Action, MachineID, SourceID, SessionID, SDP, Message string; Candidate json.RawMessage; Sources []Source; Machines []MachineAudio; Online bool }` with JSON tags matching Global Constraints
  - `type MachineAudio struct { MachineID string `json:"machine_id"`; Online bool `json:"online"`; Sources []Source `json:"sources"` }`
  - `type audioHub struct{}`; `func newAudioHub() *audioHub`; `func (h *audioHub) addBrowser(c *wsConn)`; `func (h *audioHub) removeBrowser(c *wsConn)`; `func (h *audioHub) Handle(c *wsConn, s Signal) bool`; `func (h *audioHub) Disconnect(c *wsConn)`

- [ ] **Step 1: Write failing tests**

`audio_test.go` needs two test helpers: `newTestHub(t)` and `wsPair(t) (*wsConn, *wsConn)` (httptest server upgrades, client dials, returns client and server `wsConn`). Tests drive the hub by calling `Handle` on the server side and reading/writing JSON over the client side, using goroutines with deadlines.

- `TestAudioListMachines`: helper registers and sends sources; browser `audio_list` gets `audio_machines` with that machine, `online:true`, same sources.
- `TestAudioSourcesBroadcast`: browser is added with `addBrowser`; helper sends `audio_sources`; browser receives `audio_sources` with same machine and sources.
- `TestAudioHelperDisconnectKeepsSources`: after helper `Disconnect`, `audio_list` returns machine `online:false` with sources kept.
- `TestAudioOfferAnswerIceStop`: browser offer forwarded to helper; helper `audio_answer` and `audio_ice` reach browser; browser `audio_stop` reaches helper; second `audio_stop` is ignored without panic.
- `TestAudioOfferOfflineMachine`: no helper → browser receives `audio_error` with same `session_id`.
- `TestAudioBrowserDisconnectSendsStop`: browser closes → helper receives `audio_stop`; session removed.
- `TestAudioHelperDisconnectErrorsSessions`: helper closes with open session → browser receives `audio_error`.
- `TestAudioStaleHelperClose`: helper A registers, helper B registers same machine, A closes → B stays registered and `online:true`.
- `TestAudioShortTextFrameNoPanic`: existing wsHandler path accepts `"p"` and `""` text frames without panic (call the message dispatch function directly; expose `handleText(c *wsConn, p []byte, b bool)` for this test if needed).

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/foo/fivem/server && go test -race ./... -run Audio -v`  
Expected: FAIL.

- [ ] **Step 3: Implement wsConn, audioHub, and wire into main.go**

`wsconn.go`: wrap `*websocket.Conn`; `WriteMessage` and `WriteJSON` lock `mu` around `Conn` calls.

`audio.go`:
- Hub state: `mu sync.Mutex`, `helpers map[string]*wsConn`, `helperByConn map[*wsConn]string`, `sources map[string][]Source`, `sessions map[string]*audioSession{browser, machineID, sourceID}`, `browsers map[*wsConn]bool`.
- Use a local `send(conn, Signal)` after releasing `h.mu`; never write to a websocket while holding `h.mu`.
- `Handle` returns false for non-`audio_` actions. Implement the action semantics from the spec: `audio_register` (replace and error old machine sessions), `audio_sources` (store only if `helpers[machineID]==c`, broadcast to browsers), `audio_list` (sorted machine list), `audio_offer` (bind session to `c`; offline → `audio_error` to `c`; forward to helper), browser `audio_ice`/`audio_stop` (only if session exists and `browser==c`), helper `audio_answer`/`audio_ice` (route to session browser), helper `audio_error` (route then delete session).
- `Disconnect`: helper branch deletes `helpers[machineID]` only when it still points to `c`; removes all sessions of that machine with `audio_error` to browsers; browser branch removes `browsers`, sends `audio_stop` to online helpers for its sessions, deletes the sessions.

`main.go`:
- Change `wsConnections` to `map[*wsConn]bool`, `wsConnectionsMachineID` to `map[string]*wsConn`; pass `&wsConn{Conn: conn}` everywhere; `defer delete(wsConnections, c)`; remove old `delete(wsConnections, conn)` key use.
- Add global `audioHub = newAudioHub()`. In `wsHandler`, when `b == true`, call `audioHub.addBrowser(c)` and on exit `audioHub.removeBrowser(c)`; always call `audioHub.Disconnect(c)` on exit.
- Extract text-frame dispatch so the existing ping/screenshot handling guards lengths (`len(p) >= 4`, `len(p) >= 10`, `len(parts[1]) >= 3/10`) and first unmarshals into `Signal`; if `strings.HasPrefix(sig.Action, "audio_")`, call `audioHub.Handle(c, sig)` and continue. Keep existing JSON status/screenshot parsing for non-audio actions.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/foo/fivem/server && go test -race ./... -v`  
Expected: PASS. Run twice to check no flake.

- [ ] **Step 5: Commit**

```bash
git add server/wsconn.go server/audio.go server/audio_test.go server/main.go
git commit -m "feat: add server audio signalling relay"
```

---

### Task 4: Helper lifecycle, URLs, and source reporting

**Files:**
- Create: `internal/audiosignal/signal.go`
- Test: `internal/audiosignal/signal_test.go`
- Create: `audio_capture.go` (endpoint enumeration part)
- Create: `audio_helper.go` (mutex, ws connect/register/source poll)
- Create: `audio_supervisor.go`
- Modify: `helper.go` (`startInUserSession`), `service.go` (start supervisor), `main.go` (`-audio`)

**Interfaces:**
- Consumes: nothing from earlier tasks.
- Produces:
  - `internal/audiosignal`: `Source`, `MachineAudio`, `Signal` (same JSON fields as server `Signal`), `func WSURL(base string) (string, error)`, `func CredentialsURL(base string) (string, error)`, `func SourcesChanged(prev, next []Source) bool`
  - `audio_capture.go`: `func listAudioEndpoints() ([]audiosignal.Source, error)`
  - `audio_helper.go`: `func runAudioHelper()`, `func acquireAudioInstanceMutex() (windows.Handle, bool)`
  - `helper.go`: `func startInUserSession(commandLine string) (windows.Handle, <-chan struct{}, error)`
  - `audio_supervisor.go`: `func startAudioHelperSupervisor()`

- [ ] **Step 1: Write failing tests for `internal/audiosignal`**

`signal_test.go`:
- `TestWSURL`: `http://localhost:8080` → `ws://localhost:8080/ws`; `https://fivem-tools.willywotz.com` → `wss://fivem-tools.willywotz.com/ws`; `https://host/` → `wss://host/ws`; `ftp://x` and `::bad` → error.
- `TestCredentialsURL`: `https://host/` → `https://host/v1/turn-credentials`; `http://localhost:8080` → `http://localhost:8080/v1/turn-credentials`.
- `TestSourcesChanged`: equal lists → false; reorder only → false (compare by ID set, not slice order); name/kind/default change → true; add or remove → true.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/foo/fivem && go test ./internal/audiosignal -v`  
Expected: FAIL.

- [ ] **Step 3: Implement `internal/audiosignal` and client lifecycle**

`signal.go`: structs with JSON tags matching server; `WSURL` parses with `url.Parse`, maps scheme, sets path `/ws`; `CredentialsURL` joins path `/v1/turn-credentials`; `SourcesChanged` builds maps by ID and compares fields.

`audio_capture.go`: `listAudioEndpoints` creates `IMMDeviceEnumerator`, enumerates `wca.ECapture` and `wca.ERender` with `DEVICE_STATE_ACTIVE`; for each reads device ID and `PKEY_Device_FriendlyName`; kind `"input"` or `"output"`; marks default using `GetDefaultAudioEndpoint` for that flow. COM is initialized by the caller (`runAudioHelper` locks OS thread and calls `CoInitializeEx`).

`audio_helper.go`: `acquireAudioInstanceMutex` creates mutex `Global\FiveMToolsAudio` with `windows.CreateMutex(nil, false, name)` and requires `windows.WaitForSingleObject(h, 0) == windows.WAIT_OBJECT_0`; otherwise returns false (helper calls `os.Exit(0)`). `runAudioHelper` locks OS thread, initializes COM (same tolerance for `S_FALSE`/`RPC_E_CHANGED_MODE` as `audioWorker` in `ui.go`), checks mutex, then loops: base := `GetTxt("base_url", "http://localhost:8080")`; wsURL from `audiosignal.WSURL(base)`; dial with 45s handshake; on connect send `audio_register` with `machine_id`; every 5s call `listAudioEndpoints`, if `SourcesChanged(last, next)` send `audio_sources` and update `last`; read messages and ignore non-audio ones; on error close and retry after 5s. This task sends source lists. It ignores `audio_offer`/`audio_ice`/`audio_stop` messages; Task 6 adds their handlers.

`helper.go`: factor token/session launch out of `runInUserSession` into `startInUserSession(commandLine string) (windows.Handle, <-chan struct{}, error)`: same `WTSGetActiveConsoleSessionId`, `WTSQueryUserToken`, `DuplicateTokenEx`, `CreateProcessAsUser`; starts a goroutine that drains the pipe line by line to `slog.Info("user session output", "output", line)` and waits for the process, then closes the returned channel; do NOT close the process handle before returning it. `runInUserSession` uses `startInUserSession`, waits on the done channel, and keeps reading? (If pipe is drained by the goroutine, change `runInUserSession` to capture output in a buffer protected by a mutex and return it after done; keep its existing behavior for screenshot.) Keep `screenshot:` stdout contract intact.

`audio_supervisor.go`: create job object once (`windows.CreateJobObject(nil, nil)`), set `JOBOBJECT_EXTENDED_LIMIT_INFORMATION` with `BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` via `windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, ...)`; loop: exe `os.Executable()`, command `"\"" + exe + "\" -audio"`, handle, done, err := `startInUserSession(command)`; on error log and sleep 5s; `windows.AssignProcessToJobObject(job, handle)`, close handle, wait `<-done`, log, sleep 5s.

`service.go`: in `Execute`, add `go startAudioHelperSupervisor()` next to existing goroutines.

`main.go`: add `case "-audio": runAudioHelper(); return` in the arg switch (before service check, after GOOS check).

- [ ] **Step 4: Verify tests and cross-build pass**

Run: `cd /home/foo/fivem && go test -race ./internal/... -v`  
Run: `cd /home/foo/fivem && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/opencode/fivem.exe .`  
Expected: tests PASS, build exit 0.

- [ ] **Step 5: Commit**

```bash
git add internal/audiosignal audio_capture.go audio_helper.go audio_supervisor.go helper.go service.go main.go
git commit -m "feat: add audio helper process and source reporting"
```

---

### Task 5: WASAPI capture and Opus encoding

**Files:**
- Modify: `go.mod`, `go.sum` (add `github.com/thesyncim/gopus v0.2.11`)
- Modify: `audio_capture.go` (capture client)
- Create: `audio_stream.go`
- Test: covered by `internal/audioformat` tests; no new pure package.

**Interfaces:**
- Consumes: `audioformat.Format`, `Converter`, `Framer`, `SilentFrame`, `OutputChannels`; `audiosignal.Source`.
- Produces:
  - `type audioCapture struct{}`; `func openAudioCapture(endpointID string, loopback bool) (*audioCapture, error)`; `func (c *audioCapture) Format() audioformat.Format`; `func (c *audioCapture) Read() (pcm []byte, ok bool, err error)`; `func (c *audioCapture) Close() error`
  - `type pcmSource interface { Format() audioformat.Format; Read() ([]byte, bool, error) }` (implemented by `*audioCapture`)
  - `type audioSender struct{}`; `func newAudioSender(src pcmSource, write func([]byte) error) (*audioSender, error)`; `func (s *audioSender) Run(ctx context.Context) error` (`write` writes one Opus packet; Task 6 passes `track.WriteSample` wrapped)
  - `func captureFormat(wfx *wca.WAVEFORMATEX, raw []byte) (audioformat.Format, error)` (reads extended fields from raw when `wFormatTag == 0xFFFE`)

- [ ] **Step 1: Add dependency and implement `openAudioCapture`**

Run: `cd /home/foo/fivem && go get github.com/thesyncim/gopus@v0.2.11`.

`openAudioCapture`: `IMMDeviceEnumerator` → get device by ID (`GetDevice`) → `Activate(IID_IAudioClient)` → `GetMixFormat` → read `WAVEFORMATEX` fields: `wFormatTag`, `nChannels`, `nSamplesPerSec`, `wBitsPerSample`, `cbSize`; for `0xFFFE`, read the extension bytes per `WAVEFORMATEXTENSIBLE` (SubFormat GUID first 2 bytes = format tag: 1 PCM, 3 IEEE float). Reject tags other than 1 and 3 with error. Build `audioformat.Format{SampleRate: nSamplesPerSec, Channels: nChannels, BytesPerSample: wBitsPerSample/8, Float: tag == 3}`. Initialize: `shareMode=wca.AUDCLNT_SHAREMODE_SHARED`, `flags=0` for input or `0x00020000` for loopback output, `buffer = 2000000` (200 ms in 100 ns units), periodicity 0, format `wfx`, session GUID `nil`. `GetService(wca.IID_IAudioCaptureClient, &cc)`; `Start()`. `Read`: `GetNextPacketSize`; if 0 return `nil,false,nil`; `GetBuffer(data, &frames, &flags, ...)`; if flags&0x2 (`AUDCLNT_BUFFERFLAGS_SILENT`) return zero bytes of `frames*blockAlign`; copy `data` bytes and `ReleaseBuffer(frames)`; return copy, true, nil. `Close`: `Stop()`, release capture client, audio client, device; idempotent.

- [ ] **Step 2: Implement `audio_stream.go`**

`newAudioSender`: `outCh := audioformat.OutputChannels(cap.Format().Channels)`; create `gopus.NewEncoder(gopus.EncoderConfig{SampleRate: 48000, Channels: outCh, Application: gopus.ApplicationAudio})`; `enc.SetBitrate(64000)`; create `Converter` and `Framer(outCh)`; keep `buf := make([]byte, 1500)`.

`Run(ctx)`: use a 10 ms ticker and track `lastFrame time.Time`. Each tick: loop `cap.Read()` while `ok`; convert with `conv.Write(pcm)`; `framer.Push(samples, emit)` where emit encodes one frame with `enc.EncodeInt16(frame, buf)`, copies packet bytes (`append([]byte(nil), buf[:n]...)`), calls `write(packet)`; after draining, if `time.Since(lastFrame) >= 20*time.Millisecond`, emit silence frame via `framer.Push(audioformat.SilentFrame(outCh), emit)` and update `lastFrame`; on `emit`, set `lastFrame = time.Now()`. Return on `ctx.Done()` (close capture in caller) or on capture error (`fmt.Errorf`). `write` error returns error.

- [ ] **Step 3: Add `audio_stream_test.go` with a fake source**

Test in package `main` (runs on windows-latest in CI):
- `TestAudioSenderSilenceFrames`: fake `pcmSource` with `Format()` 48000/1/2 PCM and `Read()` always `nil,false,nil`; `newAudioSender(fake, write)`; run `Run(ctx)` for 60 ms, cancel; expect at least 2 writes, each packet non-empty.
- `TestAudioSenderReadError`: fake source whose `Read` returns an error; `Run` returns that error within 100 ms.
- `TestAudioSenderEncodesReadPackets`: fake source returns 40 ms of int16 samples once then `ok=false`; expect one non-empty Opus packet per 20 ms frame (2 writes) and `write` receives packet length <= 1500.

- [ ] **Step 4: Verify compile and tests**

Run: `cd /home/foo/fivem && go test -race ./internal/...`  
Run: `cd /home/foo/fivem && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/opencode/fivem.exe .`  
Expected: PASS and exit 0. (Root tests run in CI on windows-latest: `GOOS=windows go test ./...` does not run here; verify locally on Windows or in CI.)

- [ ] **Step 5: Manual format smoke on Windows (record result in commit body)**

On a Windows machine with a speaker and mic: run a temporary call to `openAudioCapture` for each endpoint kind and confirm no error is logged for default endpoints, and that loopback produces non-silent packets while a sound plays (can be checked by logging `len(pcm)` and non-zero byte count in debug build). If a real format fails, handle it in `captureFormat` with a test in `internal/audioformat` for the pure sample parsing.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum audio_capture.go audio_stream.go audio_stream_test.go
git commit -m "feat: capture WASAPI endpoints and encode Opus"
```

---

### Task 6: Client WebRTC sessions

**Files:**
- Modify: `go.mod`, `go.sum` (add `github.com/pion/webrtc/v4 v4.2.30`)
- Create: `internal/audiotransport/transport.go`
- Test: `internal/audiotransport/transport_test.go`
- Modify: `audio_helper.go` (session handling, offer/answer/ICE/stop, credentials fetch)

**Interfaces:**
- Consumes: `audiosignal.Signal`, `audiosignal.CredentialsURL`, `openAudioCapture`, `newAudioSender`, `audioformat.OutputChannels`.
- Produces:
  - `internal/audiotransport`:
    - `func Answer(offer webrtc.SessionDescription, iceServers []webrtc.ICEServer, track *webrtc.TrackLocalStaticSample, onCandidate func(*webrtc.ICECandidate)) (*webrtc.PeerConnection, webrtc.SessionDescription, error)`
    - `func FetchICEServers(client *http.Client, credentialsURL string) ([]webrtc.ICEServer, error)`
  - `audio_helper.go`: `type audioHelper` with `send(audiosignal.Signal) error`, `handleOffer(sig audiosignal.Signal)`, `handleICE(sig audiosignal.Signal)`, `stopSession(id string)`, `stopAll()`

- [ ] **Step 1: Write failing `internal/audiotransport` tests**

`transport_test.go`:
- `TestAnswerLoopback`: create a pion offerer `PeerConnection` with default codecs; `AddTransceiverFromKind(webrtc.RTPKindAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})`; `CreateOffer`/`SetLocalDescription`; create `TrackLocalStaticSample` with `MimeTypeOpus`, 48000, 2 channels; call `Answer(offer, nil, track, candidateFunc)`; offerer `SetRemoteDescription(answer)`; exchange ICE candidates both ways (trickle through channels); wait both connections reach `webrtc.PeerConnectionStateConnected` within 5 s; register offerer `OnTrack`, answerer writes one 20 ms sample via `track.WriteSample(media.Sample{Data: []byte{0xF8, 0xFF, 0xFE}, Duration: 20*time.Millisecond})`; expect a packet on the offerer remote track within 5 s.
- `TestFetchICEServers`: httptest server returns `{"ice_servers":[{"urls":["turn:h:3478"],"username":"u","credential":"c"}]}`; result has one `webrtc.ICEServer{URLs:["turn:h:3478"], Username:"u", Credential:"c"}`; HTTP 500 returns error; invalid JSON returns error.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/foo/fivem && go get github.com/pion/webrtc/v4@v4.2.30 && go test ./internal/audiotransport -v`  
Expected: FAIL (package missing).

- [ ] **Step 3: Implement `internal/audiotransport/transport.go`**

`Answer`: `MediaEngine` with `RegisterDefaultCodecs()`; `api := webrtc.NewAPI(webrtc.WithMediaEngine(m))`; `pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})`; set `pc.OnICECandidate` forwarding non-nil candidates to `onCandidate`; `pc.SetRemoteDescription(offer)`; `pc.AddTrack(track)`; `answer, err := pc.CreateAnswer(nil)`; `pc.SetLocalDescription(answer)`; return pc, answer, nil. Use `SetICETransportPolicy(webrtc.ICETransportPolicyAll)` (default). Note: verify with the loopback test that the answer has one audio m-line; if `AddTrack` adds a second transceiver, reuse the remote recvonly transceiver: `t := pc.GetTransceivers()[0]; t.Sender().ReplaceTrack(track); t.Direction` set to sendonly before `CreateAnswer` — pick whichever the test proves correct.

`FetchICEServers`: GET with 10 s client timeout if client nil; non-200 error; decode `{"ice_servers": [{"urls": []string, "username": string, "credential": string}]}`; return `[]webrtc.ICEServer`; treat missing/empty `urls` as error.

- [ ] **Step 4: Wire sessions in `audio_helper.go`**

Add helper struct with `ws *websocket.Conn`, `writeMu sync.Mutex`, `baseURL string`, `sources []audiosignal.Source`, `sessions map[string]*audioSession`, `mu sync.Mutex`. Locked JSON writes on ws.

Session: `type audioSession struct { id, sourceID string; pc *webrtc.PeerConnection; capture *audioCapture; cancel context.CancelFunc; stopOnce sync.Once }`; `stop()` stops sender, closes pc, closes capture, deletes from map.

`handleOffer(sig)`: validate `session_id`, `source_id`; find source in current source list (unknown → send `audio_error` "source not found"); determine `loopback := source.Kind == "output"`; `openAudioCapture(source.ID, loopback)`; `outCh := audioformat.OutputChannels(cap.Format().Channels)`; `iceURL, _ := audiosignal.CredentialsURL(baseURL)`; `ice, err := audiotransport.FetchICEServers(nil, iceURL)` (on error log and continue with nil ICE, so direct mode still works); `track := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: uint16(outCh)}, "audio", sig.SessionID)`; parse `sig.SDP` into `webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sig.SDP}`; `pc, answer, err := audiotransport.Answer(offer, ice, track, func(c *webrtc.ICECandidate) { send audio_ice with c.ToJSON() as json.RawMessage })`; on error cleanup + `audio_error`; send `audio_answer` `{session_id, sdp: answer.SDP}`; `sender, err := newAudioSender(cap, func(p []byte) error { return track.WriteSample(media.Sample{Data: p, Duration: 20*time.Millisecond}) })`; start `go sender.Run(ctx)`; set `pc.OnConnectionStateChange` to stop session on `Failed`/`Closed`/`Disconnected`. Store session before starting sender; if same `session_id` exists, stop old first.

`handleICE(sig)`: parse `sig.Candidate` into `webrtc.ICECandidateInit`; call `pc.AddIceCandidate` on the session; ignore unknown session; log errors.

`audio_stop`: `stopSession(sig.SessionID)`.

Source poll: when a listened `sourceID` is no longer in the new source list, send `audio_error` "source removed" and stop that session. On ws read error, `stopAll()` then reconnect loop from Task 4.

- [ ] **Step 5: Run tests and cross-build**

Run: `cd /home/foo/fivem && go test -race ./internal/... -v`  
Run: `cd /home/foo/fivem && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/opencode/fivem.exe .`  
Expected: `TestAnswerLoopback` PASS; build exit 0. Run loopback test 5 times: `go test ./internal/audiotransport -run TestAnswerLoopback -count=5`.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/audiotransport audio_helper.go
git commit -m "feat: add WebRTC audio sessions to helper"
```

---

### Task 7: Chat page audio panel

**Files:**
- Modify: `server/static/index.html`

**Interfaces:**
- Consumes: `/ws` audio actions and `/v1/turn-credentials` from Tasks 2, 3, 6.
- Produces: user-facing panel, no Go API.

- [ ] **Step 1: Add panel markup and styles**

Above the message box add: `select#audioMachine`, `select#audioSource`, `button#audioListen` ("Listen"), `button#audioStop` ("Stop"), `span#audioState`, `span#audioMode`, `audio#audioPlayer` with `controls autoplay`. Style with the existing inline CSS pattern (simple flex row, max-width 800px).

- [ ] **Step 2: Add JS state and WS handling**

In `index.html` script add `audio = { machines: [], pc: null, sessionId: null, pendingIce: [], statsTimer: null }`.
- In `ws.onopen`, send `JSON.stringify({action:"audio_list"})`.
- In `ws.onmessage` JSON block, handle before the screenshot branch:
  - `audio_machines`: replace `audio.machines` from `data.machines || []`, rebuild machine/source dropdowns; disable Listen when selected machine `online` is false.
  - `audio_sources`: upsert machine `{machine_id, online:true, sources:data.sources}`; rebuild dropdowns.
  - `audio_answer`: if `audio.pc` and `data.session_id === audio.sessionId`, `setRemoteDescription({type:'answer', sdp:data.sdp})`, then add queued `audio.pendingIce` and clear it.
  - `audio_ice`: if matching session; if `audio.pc.remoteDescription` addIceCandidate else push to `audio.pendingIce`.
  - `audio_error`: if matching session or no session id, set state text to `data.message`, call `stopAudio(false)`.
- In `ws.onclose`: call `stopAudio(false)`.
- Add `stopAudio(sendStop = true)`: send `audio_stop` if `sendStop` and `ws` open and `sessionId`; clear `statsTimer`; close pc; clear `audioPlayer.srcObject`; set `audio.pc = null`, `audio.sessionId = null`, `audio.pendingIce = []`; state "Stopped"; mode "".
- Add `listenSelected()`: stopAudio(); need selected machine online and source; `sessionId = crypto.randomUUID()`; `const resp = await fetch('/v1/turn-credentials'); const cfg = await resp.json();` if fetch fails use `{iceServers: []}`; `audio.pc = new RTCPeerConnection({iceServers: cfg.ice_servers || []})`; `addTransceiver('audio', {direction:'recvonly'})`; `onicecandidate` sends `audio_ice` with `session_id` and `candidate: e.candidate.toJSON()`; `ontrack` sets `audioPlayer.srcObject = e.streams[0] || new MediaStream([e.track])`; `onconnectionstatechange` updates state and starts/stops stats polling; createOffer, setLocalDescription, send `audio_offer` with `machine_id`, `source_id` from selected dropdowns, `session_id`, `sdp`.
- Add `showAudioMode()`: `await pc.getStats()`; find report `type === 'candidate-pair' && state === 'succeeded' && (nominated || selected)`; look up local/remote candidate reports; if either `candidateType === 'relay'` set text "relay", else "direct"; run every 2 s while connected. Use `statsTimer`.
- Wire buttons `onclick`, dropdown `onchange` (rebuild sources when machine changes).

- [ ] **Step 3: Verify syntax and server tests**

Run: `cd /home/foo/fivem/server && go test -race ./...`  
Run: `node --check` is not available for inline HTML; open the page and check the browser console has no syntax error (or extract script to temp file and `node --check /tmp/opencode/index.js` if node exists).  
Expected: server tests PASS; no console errors.

- [ ] **Step 4: Manual smoke with local server (record results in commit body)**

Run server locally with `TURN_*` unset; run the Windows agent with `-audio` against `base_url` local; connect two tabs (or browser + agent) and check: machine and source lists load; selecting microphone plays audio; selecting speaker loopback plays music; mode shows "direct" when local; Stop closes the session and releases the helper (`audio_stop` logged); closing the browser tab stops the helper session.

- [ ] **Step 5: Commit**

```bash
git add server/static/index.html
git commit -m "feat: add audio panel to chat page"
```

---

### Task 8: coturn configuration and deploy docs

**Files:**
- Create: `server/turnserver.conf`
- Modify: `server/readme`, `server/server.service`

**Interfaces:**
- Consumes: env vars from Task 2.
- Produces: deploy steps and example config.

- [ ] **Step 1: Add `server/turnserver.conf` example**

Include: `listening-port=3478`, `tls-listening-port=5349`, `fingerprint`, `lt-cred-mech`, `use-auth-secret`, `static-auth-secret=CHANGE_ME`, `realm=fivem-tools.willywotz.com`, `external-ip=CHANGE_ME`, `min-port=49152`, `max-port=65535`, `cert=/opt/server/cert.pem`, `pkey=/opt/server/privkey.pem`, `no-cli`, `no-multicast-peers`, `no-loopback-peers`, with a short comment that `static-auth-secret` must equal server `TURN_SECRET`.

- [ ] **Step 2: Update `server/server.service` and `server/readme`**

Add `EnvironmentFile=-/opt/server/server.env` under `[Service]`. In `server/readme` add deploy steps: install `coturn`; copy `turnserver.conf` to `/etc/turnserver.conf` and set secret/external IP; enable and start `coturn`; open TCP/UDP 3478, TCP 5349, and UDP 49152-65535 (TURN not behind nginx or Cloudflare proxy); write `/opt/server/server.env` with `STUN_URLS`, `TURN_URLS` (for example `turn:152.42.209.242:3478?transport=udp,turns:152.42.209.242:5349?transport=tcp`), `TURN_SECRET`, `TURN_TTL`; restart `server.service`; check `curl https://fivem-tools.willywotz.com/v1/turn-credentials` returns `ice_servers` with a TURN entry. Include the relay fallback test: block direct path or use a test with forced relay policy and confirm the chat page shows "relay".

- [ ] **Step 3: Verify config syntax and commit**

Run: `cd /home/foo/fivem && git diff --check` and, if coturn is installed locally, `turnserver -c server/turnserver.conf --check`; otherwise inspect the file.  
Commit:

```bash
git add server/turnserver.conf server/readme server/server.service
git commit -m "docs: add coturn config and audio deploy steps"
```

---

### Final verification

- Run: `cd /home/foo/fivem && go test -race ./internal/... && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/opencode/fivem.exe .`
- Run: `cd /home/foo/fivem/server && go test -race ./...`
- Review the full diff with `codex --dangerously-bypass-approvals-and-sandbox "review the webrtc audio changes in this repo"` or `agy --dangerously-skip-permissions "review the webrtc audio changes in this repo"`.
- Fix review findings, re-run tests, then commit.
