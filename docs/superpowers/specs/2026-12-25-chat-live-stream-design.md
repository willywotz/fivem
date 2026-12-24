# Chat Page Live Stream Design

Date: 2026-12-25

## Intent

Add a live screen stream to the chat page (`/chat`) for realtime monitoring of
one selected machine. The main limit is agent resource use (CPU and memory),
then network bandwidth. The stream runs as a hidden, silent background process:
no window, no popup, no alert. The user can select frame size and frame rate.

## Goals

- The chat page shows a live view of the selected machine and selected display.
- The stream is off by default and runs only when the user turns it on.
- Agent cost is low: no helper process start or temp file for each frame, and
  no helper process when no stream runs.
- Bandwidth is low: small frames, no frames when the screen does not change.
- The helper has no visible effect: no console window, no notification, no
  sound. Errors go to the event log only.
- The user can select displays, frame size, frames per second, and quality.

## Non-goals

- Audio (the audio page and audio tools stay as they are).
- Smooth video (more than 5 frames per second).
- Recording, playback history, or more than one viewer per stream.
- Changes to the live wall (`/wall`) or the one-shot screenshot flow.

## Constraints

- In Windows service mode, capture must run in the interactive user session.
  The service cannot capture the desktop directly.
- The existing one-shot screenshot path starts a helper process and writes a
  temp file for each screenshot. It is too heavy for repeated frames.
- The existing audio helper pattern applies: helper in user session, own
  WebSocket to the server, job object owned by the service.
- The existing frame format is 2-byte big-endian header length, JSON header,
  then WebP image bytes. Add fields only; do not change or remove fields.
- The chat page is one static HTML file with no build step.
- Server state is in memory, as in `shotHub` and `audioHub`. There is no
  database.

## Approaches

1. **Paced still frames (reuse the one-shot path).** The browser requests the
   next screenshot when the current one is shown.
   Strong: small change, no new agent code.
   Weak: each frame starts a helper process and writes a temp file. Agent CPU
   per frame is high.

2. **On-demand helper with change detection (chosen).** One hidden helper
   process runs per active stream in the user session. It connects directly to
   the server, captures, downscales, hashes, and encodes WebP only when the
   frame changes.
   Strong: no process start or temp file per frame; near zero traffic when the
   screen is static; service does no frame work; zero idle cost.
   Weak: new stream control messages and helper process lifetime management.

3. **Helper behind the service with loopback IPC.** The helper sends frames to
   the service, and the service sends them to the server.
   Strong: service stays the only network owner.
   Weak: one extra hop and process copy per frame, a new IPC protocol, more
   service CPU.

Approach 2 was selected by the user.

## Architecture

```
browser (/chat) ──WS── server ──WS── service (supervisor only)
                          │
                          └──WS── capture helper (hidden, per stream)
                                    capture → scale → hash → encode changed → send
```

- **Capture helper (user session):** one process per active stream. It owns
  capture, change detection, encode, the frame WebSocket, and optional P2P.
- **Agent service (SYSTEM):** supervisor only. It starts and stops the helper
  in the user session, watches its exit, retries with backoff, and watches the
  console session. It does not touch frames.
- **Server:** keeps an in-memory stream table (`stream_id` -> owner browser,
  helper connection, service connection) and routes frames to the owner
  browser only. No database, no outbox: this is an ephemeral real-time control
  path, not a durable domain event.
- **Browser:** one `<img>` element. Each frame replaces the object URL and
  revokes the old one. It keeps no frame history.

## Design

### Settings

- Display:
  - **All displays** (default): every active display.
  - **Single display**: one selected display index.
  - **Multiple displays**: a selected list of display indices.
  - Wire field: `display_indices` (array). An empty array means all displays.
- Frame size (`max_side`): 360, 480, 640, or 960 px. Default 360 px.
- Frame rate (`fps`): 1, 2, 5, 10, 15, or 30. Default 2 fps.
- Quality (`quality`): 1 to 100. Default 30. Streams use their own range
  1–100; the screenshot 10–90 range does not apply.

### Stream lifecycle

1. The user turns on **Live** (button next to **Take screenshot**) on the chat
   page. The page sends `stream_start` with `machine_id`, new `stream_id`, and
   the selected `display_indices`, `max_side`, `fps`, and `quality`.
2. The server finds the machine service WebSocket. If this machine already has
   a stream, the server sends `stream_stop` with message `replaced` to the old
   browser first. The old page turns Live off and shows "Replaced by another
   viewer". The server records the owner browser and sends `stream_start` to
   the service.
3. The service starts one hidden helper in the user session:
   `FiveMTools.exe -stream stream_id=<id> max_side=<n> quality=<n> fps=<n>`
   with `CREATE_NO_WINDOW`, redirected standard handles, and a job object.
   The initial display list goes to the helper after it registers, or as
   command-line indices. The service records the active stream in memory.
4. The helper connects to the server WebSocket and sends `stream_register`
   (`stream_id`, `machine_id`, `hostname`, `username`). The server links the
   helper connection to the stream.
5. The helper runs one capture loop for that stream. The first frame sends the
   display list (`displays`). The page builds the display selector from it.
6. A change in display, frame size, frame rate, or quality sends
   `stream_update` (`stream_id`, `display_indices`, `max_side`, `fps`,
   `quality`). The server sends it to the helper. The helper applies it without
   a process restart and sends one frame per selected display at once.
7. The stream stops on: user Stop, machine change, tab hidden, machine
   offline, WebSocket close, or a new stream for the same machine. On tab
   visible or WebSocket reconnect, the page sends a new `stream_start` with a
   new `stream_id` if Live is still on. A stream does not resume after a
   disconnect.

There is one active stream per browser page and one per machine.

### Capture helper

- Capture each selected display. No console window, no UI, no sound.
- For each display each tick: downscale to `max_side`, compute a hash of the
  scaled pixels, and compare with that display's previous hash. If equal, do
  not encode. Else encode WebP with `quality` and send.
- Max one capture per display per frame interval (`1/fps`). The loop never
  builds a backlog; one capture per display runs at a time.
- Heartbeat: per selected display, if no frame is sent for 5 seconds, send a
  header-only frame with `unchanged: true` and no image bytes.
- On `stream_update`, apply the new settings, reset all per-display hashes,
  and send the next frame per selected display without the hash check.
- The sender keeps only the newest pending frame per display (one-slot
  channel). A slow link must not block capture.
- Idle watchdog: the helper stops the stream and exits if no frame send
  succeeds for 30 seconds.
- On `stream_stop`, the helper exits at once.
- Helper logs go to the event log only (no console). No popup or alert.

### Frames

Use the existing `EncodeShotFrame` format. Add these header fields (JSON, omit
when zero):

- `stream_id` (string): stream this frame belongs to.
- `seq` (uint64): frame counter for this stream, starts at 1.
- `unchanged` (bool): true when no image bytes are sent.
- `final` (bool): true on the last frame before the stream stops.
- `error` (string): existing field, used for stream errors.
- `displays` (array of `{index, bounds}`): active displays. Send only on
  `seq: 1`.

Each display frame carries its own `display_index` and `display_bounds`.
`seq` is one counter per stream and increases per sent frame. Image bytes are
WebP when `unchanged` is false and the frame has no error.

### Service supervisor

- Start one helper per stream with `startInUserSessionPipe` and a job object
  (`KILL_ON_JOB_CLOSE`), as in `audio_supervisor.go`.
- Kill the helper if the active console session changes (`waitExited`).
- If the helper exits while the stream is active, restart it up to 3 times
  with exponential backoff (1 s, 2 s, 4 s). Reset the count after 30 seconds of
  a running stream. After the third fail, send `stream_error` to the server
  and stop supervising.
- On `stream_stop` from the server, mark the stream inactive and close the
  helper process handle. Helper exit is normal.
- Non-service debug mode runs the same capture loop in the process directly.

### Transport and server routing

- The helper has its own WebSocket connection to the server: the same pattern
  as the audio helper (`runAudioHelperSession`). The websocket carries the
  helper's JSON signals and binary frames.
- The server maps `stream_id` to the owner browser connection, the helper
  connection, and the service connection. It accepts binary frames only from
  the helper connection of that `stream_id` and sends them only to the owner
  browser.
- P2P data channel is an optional later upgrade. The helper owns it: reuse the
  existing `shot_offer` / `shot_answer` flow over the helper WebSocket, with
  `stream_id` on the data channel. If the channel does not open in 2 seconds,
  use the relay. Do not wait for P2P to start the stream.
- Server cleanup: when a browser, helper, or service disconnects, remove its
  streams and send `stream_stop` to the other side with reason `offline` or
  `machine`.

### Chat page UI

Add a **Live** toggle next to **Take screenshot**, and a collapsible stream
panel between the machine header and the conversation:

```
+---------------------------------------------------------------------------+
| Live view  [All displays v] [360 px v] [2 fps v] [Quality 30 v]  [Stop]  |
| 2.0 fps  14.2 KB/s  last frame 0.4s                                       |
| +-------------------------------+  +-------------------------------+      |
| |                               |  |                               |      |
| |       <img> display 1         |  |       <img> display 2         |      |
| |                               |  |                               |      |
| +-------------------------------+  +-------------------------------+      |
+---------------------------------------------------------------------------+
```

- Panel is hidden until Live is on.
- Controls:
  - Display select: "All displays" (default), each single display, or
    "Multiple displays..." with checkboxes.
  - Frame size select: 360 / 480 / 640 / 960 px. Default 360 px.
  - Frame rate select: 1 / 2 / 5 / 10 / 15 / 30 fps. Default 2 fps.
  - Quality select: 1 to 100. Default 30.
  - Stop button.
  - Status line: actual fps, bytes per second, last frame age.
- One `<img>` element per selected display in a responsive grid.
- Control changes send `stream_update`; the stream stays live.
- Empty and error states: "Waiting for frame...", "Machine offline",
  "Replaced by another viewer", "Stream stopped: <reason>".
- No dialog, popup, or sound. State stays in the panel.
- The still-screenshot flow does not change.

### Footprint targets

Typical changed frame size per display at quality 30. Multiply by the number
of selected displays.

| Frame size | Frame bytes | At 1 fps | At 2 fps (default) | At 15 fps | At 30 fps |
|---|---|---|---|---|---|
| 360 px (default) | 4–10 KB | 4–10 KB/s | 8–20 KB/s | 60–150 KB/s | 120–300 KB/s |
| 480 px | 8–20 KB | 8–20 KB/s | 16–40 KB/s | 120–300 KB/s | 240–600 KB/s |
| 640 px | 15–35 KB | 15–35 KB/s | 30–70 KB/s | 225–525 KB/s | 450–1050 KB/s |
| 960 px | 30–70 KB | 30–70 KB/s | 60–140 KB/s | 450–1050 KB/s | 900–2100 KB/s |

- Static screen: one header-only heartbeat of about 150 bytes per 5 seconds per
  selected display.
- No stream: no helper process, zero capture CPU.
- Active stream: one helper process, capture and scale once per frame per
  selected display, WebP encode only when that display changes.

### Failure handling

- Helper fails to start or exits: the service restarts it up to 3 times with
  backoff (1 s, 2 s, 4 s). After the third fail, the service sends
  `stream_error`. The browser turns Live off and shows "Stream stopped:
  <reason>". The browser does not retry by itself.
- Helper control socket or WebSocket fails: helper exits; the service sees the
  exit and applies the restart rule.
- Relay send fails or is slow: drop frames; the helper idle watchdog stops a
  stream that cannot send for 30 seconds.
- Machine reconnect: streams for that machine stop. The user can turn Live on
  again.

## Tests

Follow the project test levels:

- Functional: capture loop hashes per display, skips unchanged frames, sends
  heartbeat, applies `stream_update` for display, size, fps, and quality,
  handles all / single / multiple displays, respects limits; server routes
  frames only from the stream helper to the owner browser.
- Race: `go test -race` on helper loop and config update, service supervisor,
  server stream table, and helper start/stop paths.
- Failure: helper exits mid-stream, server disconnect, browser disconnect,
  machine disconnect, duplicate `stream_start` replaces the old stream, slow
  sender drops frames, retry backoff and reset.
- Automation: chat page test in `server/testdata/chat_page_test.mjs` starts and
  stops Live, changes display, size, fps, and quality with `stream_update`,
  shows all / single / multiple displays, replaces images without a blob URL
  leak, and handles hidden/visible tab.

## Calls made during review

- Architecture B: on-demand hidden helper in the user session, own WebSocket to
  the server. Service is supervisor only. No loopback IPC.
- Display list comes from the first frame (`displays`), not a separate query.
- Display select: all (default), single, or multiple displays.
- Frame size 360/480/640/960 (default 360), frame rate 1/2/5/10/15/30 (default
  2), quality 1–100 (default 30) are selectable.
- Setting and display changes use `stream_update`; the stream stays live.
- Each display has its own hash, heartbeat, and latest-frame slot.
- A reconnect or tab-visible action starts a new stream with a new `stream_id`.
- A new stream on the same machine replaces the old stream. The old page turns
  Live off.
- The service does helper retries. The browser does not retry.
- The 30-second idle watchdog runs in the helper.

## Left to the builder

- Hash algorithm and sample step, and the exact downscale filter.
- Exact CSS layout and mobile size of the stream panel.
- Server auth for the helper WebSocket (use the audio helper trust model).
- Whether P2P stream upgrade is in the first change or a follow-up change.
