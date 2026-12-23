# WebRTC/Opus one-way audio — design

Date: 2026-12-23

## Intent and why

An operator on the `/chat` page must hear live audio from a remote Windows
machine. Audio flows one way only: agent to chat page. The operator selects one
machine and one audio source. Sources include capture endpoints (microphone,
line-in) and render endpoints (loopback of audio out).

WebRTC carries the media. Opus is the codec. A coturn TURN server relays the
media when NAT or a firewall blocks a direct path.

## Goals

- The agent lists all active capture and render endpoints. Each endpoint has a
  stable ID, a name, and a kind (`input` or `output`).
- The chat page lists machines and their sources. The operator selects one
  source and hears it live in the browser.
- One Opus track per listened source session.
- ICE server config and short-lived TURN credentials come from the server.
- The agent keeps `CGO_ENABLED=0`. Use pure-Go libraries: `pion/webrtc` and
  `thesyncim/gopus`.
- Audio capture runs in the interactive user session, not in session 0.

## Non-goals

- Two-way talkback from browser to agent.
- Mixing sources into one track.
- Recording or server-side storage of audio.
- Several simultaneous sessions per browser.
- Authentication for `/ws`, `/status`, or signalling. It stays open, the same
  as today.

## Anti-goals

- A cgo dependency, or any change to the cgo-free build.
- PCM or base64 audio over the WebSocket.
- WASAPI capture inside the session-0 service process.
- TURN through the nginx HTTP proxy.

## Constraints found in the repo

- The service runs in Windows session 0 (`service.go`). WASAPI capture must run
  in the active console session. `runInUserSession` (`helper.go`) starts a
  child as the console user with `WTSQueryUserToken`; it waits for exit.
- The chat page (`server/static/index.html`) uses one WebSocket to `/ws?b=true`.
  The server hub is `gorilla/websocket` in `server/main.go`, with
  `wsConnectionsMachineID` keyed by `machine_id`. Both the service and the user
  process register the same `machine_id` today, so audio gets its own role key.
- Nginx terminates TLS for `fivem-tools.willywotz.com` and proxies `/ws` and
  `/`. coturn listens on its own ports and is not behind nginx.
- The client build is `CGO_ENABLED=0` on windows-latest. CI runs
  `go test ./internal/...`.
- Root project rules: 15-factor, event-driven consistency, REST-style paths,
  commit each task, no-ff merge, STE replies, and functional/race/failure/
  automation tests.

## Approaches considered

1. One mixed track. Mix all endpoints into one PCM stream and one Opus track.
   Small code. The operator cannot pick or mute a source.
2. Two tracks: one input mix and one output loopback. Small extra cost. The
   operator can mute the room or the machine, but cannot pick one endpoint.
3. One track per endpoint, selectable source. **Chosen.** The operator picks a
   source. Only the selected endpoint is captured and encoded, so CPU stays low.
   Each listened source has its own WebRTC track and Opus encoder.

## Processes and responsibilities

- **Service (session 0).** Keeps its current work. Also supervises the audio
  helper: start it in the active console session and restart it if it exits.
- **Audio helper (`fivem-windows-amd64.exe -audio`, console session).**
  Initializes COM on a locked OS thread. Enumerates audio endpoints. Opens its
  own WebSocket to `/ws` and registers with action `audio_register`. Handles
  audio signalling, WASAPI capture, Opus encoding, and one PeerConnection per
  session.
- **Server (`server/`).** Adds signalling relay, source list cache, session
  table, and `GET /v1/turn-credentials`. Keeps the existing status, screenshot,
  and chat functions.
- **coturn.** On the server host. Shared-secret TURN REST credentials.
- **Browser (`/chat`).** Adds a small audio panel and WebRTC receive logic.

## Helper start and supervision

Add a `startInUserSession` variant in `helper.go` (or reuse `runInUserSession`
in a supervisor loop) that starts the child in the active console session. The
existing function blocks until exit and reads the stdout pipe afterwards. A
long-running helper fills a 4 KB pipe if it writes often, so the variant must
drain stdout/stderr in a goroutine or the helper must not write to stdout in
steady state.

The service runs one supervisor goroutine: start helper, wait for exit, log,
sleep 5 s, start again. The helper reconnects its WebSocket on failure. If no
console session exists (`WTSGetActiveConsoleSessionId` fails), log and retry.

Helper lifetime is tied to the service. Put the helper in a Job Object with
`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, so it exits when the service stops,
restarts, or exits for an update. Give the helper a named mutex
(`Global\FiveMToolsAudio`) so only one helper runs; a second helper exits at
once. Without this, an old helper sends to the server and can block the
self-updater.

The helper builds its WebSocket URL from `GetTxt("base_url",
"http://localhost:8080")`: `http` becomes `ws`, `https` becomes `wss`, path
`/ws`. It fetches `/v1/turn-credentials` from the same base URL. This works for
local tests and for production.

## Endpoint enumeration and source list

The helper enumerates `ECapture` and `ERender` endpoints in
`DEVICE_STATE_ACTIVE`. For each endpoint it reads the device ID, friendly name,
and default flags (`GetDefaultAudioEndpoint` for capture and render). Each
source ID is the WASAPI endpoint ID string. The helper re-enumerates every 5 s
and sends `audio_sources` when the list changes (add, remove, rename, default
change). The server caches the latest list per machine and returns it on
`audio_list`; it also broadcasts the update to chat connections.

## Signalling protocol on `/ws`

All messages are JSON text with an `action` field. `session_id` is a random
UUID generated by the browser. Signalling is best-effort and idempotent per
`session_id`: a repeated offer replaces the old session state, and a repeated
stop is a no-op.

Browser to server:

- `audio_list` — ask for machines, their source lists, and an `online` flag
  (helper connected or not).
- `audio_offer` `{machine_id, source_id, session_id, sdp}` — start a session.
  Server binds `session_id` to this browser connection, stores
  `{browser, machine_id, source_id}`, forwards to the machine's helper.
- `audio_ice` `{session_id, candidate}` — browser ICE candidate; forwarded to
  the helper.
- `audio_stop` `{session_id}` — server removes the session and forwards it.

Helper to server:

- `audio_register` `{machine_id}` — registers this connection in a new
  `wsAudioConnections` map, separate from `wsConnectionsMachineID`.
- `audio_sources` `{machine_id, sources}` — cache and broadcast.
- `audio_answer` `{session_id, sdp}`, `audio_ice` `{session_id, candidate}` —
  routed to the session's browser connection.
- `audio_error` `{session_id, message}` — routed to the browser; session
  removed.

Server cleanup: when a browser connection closes, remove its sessions and send
`audio_stop` to each helper. When a helper closes, remove its map entry, send
`audio_error` to open sessions, and remove them, but keep the cached source
list and mark the machine offline. A short reconnect then does not hide the
machine from the chat page. Only one audio helper connection per `machine_id`;
a new registration replaces the old one. The chat page disables `Listen` for
offline machines.

## WebRTC media

Browser is the offerer. It creates `RTCPeerConnection` with ICE servers from
`/v1/turn-credentials`, adds `addTransceiver('audio', {direction:'recvonly'})`,
creates an offer, and trickles candidates. The helper creates one
`PeerConnection` per `session_id`, sets the remote offer, adds a send-only audio
track for the selected source, creates the answer, and trickles candidates.

The helper uses a `pion/webrtc` `MediaEngine` with Opus registered. The track is
`TrackLocalStaticSample` with `MimeTypeOpus`, 48000 Hz. Each encoded 20 ms Opus
packet is one sample with `Duration: 20 * time.Millisecond`.

### Capture and encode pipeline (per session)

1. Find the `IMMDevice` by source ID; activate `IAudioClient`; call
   `GetMixFormat`.
2. Capture render endpoints with shared mode and
   `AUDCLNT_STREAMFLAGS_LOOPBACK` (0x00020000). Capture input endpoints with
   shared mode and no loopback flag. Buffer duration 200 ms.
3. Poll `GetNextPacketSize`/`GetBuffer`/`ReleaseBuffer` every 10 ms.
4. Convert the mix format to 48 kHz, 1 channel if the endpoint is mono and 2
   channels otherwise. Support 32-bit float and 16/24/32-bit PCM, and downmix
   more than 2 channels. Use linear interpolation for resampling.
5. Frame into 20 ms blocks (960 samples per channel). A loopback endpoint sends
   no packets while nothing plays; feed silence on a 20 ms timer so the stream
   stays continuous.
6. Encode with `gopus.NewEncoder` (`SampleRate: 48000`, channels as above,
   `ApplicationAudio`, about 64 kbit/s VBR). Write packets to the track.

On `audio_stop`, PeerConnection failure, browser close, or source removal:
close the PeerConnection, stop the audio client, release COM objects, and delete
the session. Only the selected source is captured.

## ICE and TURN

There are two transport modes. ICE selects them, without a manual switch:

1. **P2P direct.** Host candidates and server-reflexive (srflx) candidates from
   STUN. This is the preferred mode. Media goes directly between the agent and
   the browser.
2. **TURN relay.** Relay candidates from coturn. ICE uses this mode as the
   fallback when no direct path works.

Both sides get the same ICE server list: STUN and TURN. Because both sides
gather host, srflx, and relay candidates, ICE checks direct pairs first and
moves to relay pairs when direct checks fail. With no TURN configuration, the
client still works in direct mode only. The chat page shows the current mode
("direct" or "relay") from `RTCPeerConnection.getStats()`: a relay candidate
type on the selected candidate pair means relay, else direct. Use the default
ICE transport policy.

Add `GET /v1/turn-credentials`. It returns
`{"ice_servers":[...]}` with STUN and TURN entries. `STUN_URLS` (comma-separated,
default `stun:stun.l.google.com:19302`) always goes into `ice_servers`. If
`TURN_URLS` and `TURN_SECRET` are set, add a TURN entry with the coturn REST
scheme: `username = "<unix_expiry>:<random_id>"`,
`credential = base64(HMAC-SHA1(TURN_SECRET, username))`, with TTL from
`TURN_TTL` (default 3600 s). Use `turns:` for the TLS port, for example
`turns:152.42.209.242:5349?transport=tcp`. Without `TURN_URLS` or
`TURN_SECRET`, return STUN only. The browser fetches via a relative URL; the
helper fetches via `base_url`.

Server config comes from env vars: `STUN_URLS`, `TURN_URLS` (comma-separated,
for example
`turn:152.42.209.242:3478?transport=udp,turns:152.42.209.242:5349?transport=tcp`),
`TURN_SECRET`, `TURN_TTL`. Add `server/turnserver.conf` example and deploy steps
to `server/readme`: coturn with `use-auth-secret`, `static-auth-secret` equal to
`TURN_SECRET`, `realm`, `listening-port 3478`, `tls-listening-port 5349`,
`min-port`/`max-port`, cert paths, plus firewall ports for 3478 TCP/UDP, 5349,
and the relay UDP range. TURN is not proxied by Cloudflare or nginx.

## Chat page UI

Add an audio panel above or beside the message list:

- Machine dropdown (registered machines that have sources).
- Source dropdown for the selected machine (name plus `input`/`output` kind and
  a default mark).
- `Listen` and `Stop` buttons, one `<audio controls autoplay>` element, and a
  connection state line.

Starting a listen stops the current session first. On `audio_answer` and
`audio_ice`, apply to the PeerConnection. On `ontrack`, attach the stream to
the audio element. On `audio_error`, disconnect and show the message. A page
unload or WS close stops the session and closes the PeerConnection.

## Failure handling

- Helper WebSocket drops: reconnect loop (same pattern as the existing client).
  Server cleans sessions on disconnect and reports `audio_error` to browsers.
- Browser WebSocket drops: the browser reconnects; the server sends `audio_stop`
  to helpers for that browser's sessions.
- Selected device removed: helper sends `audio_error`, closes the session.
- A repeated or unknown `session_id` is ignored or replaced; no panic.
- TURN unreachable: ICE falls back to a direct path if it exists. Direct path
  blocked: ICE falls back to the TURN relay.

## Tests

- Unit: PCM format conversion, downmix, resampler, 20 ms framing, silence fill;
  put pure code in `internal/audioformat` so `go test ./internal/...` runs on CI.
- Unit: TURN credential HMAC and `ice_servers` response.
- Functional: server signalling relay over real gorilla WebSockets (browser,
  helper, offer/answer/ICE/stop, reconnect cleanup, source cache). These tests
  live in the `server` module; add a CI step to run `go test -race ./...` in
  `server/` (golang.yml).
- Race: `go test -race` for relay and helper session handling under concurrent
  connect/close/offer/stop.
- Failure: helper disconnect, browser disconnect, invalid source, duplicate
  session id, missing TURN env, no active console session.
- Automation/end-to-end: pion loopback test in Go with synthetic Opus source for
  the browser side; test both ICE modes: direct path (no TURN or local STUN) and
  forced relay (`SetICETransportPolicy(ICETransportPolicyRelay)` with coturn);
  manual smoke on Windows: select mic and speaker loopback, play a sound, hear
  it in `/chat`.
- Review the diff with `codex --dangerously-bypass-approvals-and-sandbox` or
  `agy --dangerously-skip-permissions`.

## What is left to the builder

- Exact Windows audio format edge cases (WAVE_FORMAT_EXTENSIBLE subformats,
  24-bit packing, device invalidation codes).
- Whether to keep `runInUserSession` as-is plus a drain goroutine or add
  `startInUserSession`.
- How long the server keeps a stale helper entry before expiry (suggest: on
  close only, no timer).
- Message shape details beyond action, session_id, machine_id, source_id.
