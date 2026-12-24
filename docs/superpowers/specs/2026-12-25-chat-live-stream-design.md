# Chat Page Live Stream Design

Date: 2026-12-25

## Intent

Add a live screen stream to the chat page (`/chat`) for realtime monitoring of
one selected machine. The main limit is agent resource use (CPU and memory),
then network bandwidth. Smooth video is not necessary. A monitor view that
updates about 2 times per second is sufficient.

## Goals

- The chat page shows a live view of the selected machine and selected display.
- The stream is off by default and runs only when the user turns it on.
- Agent cost is low: no helper process start and no temp file for each frame.
- Bandwidth is low: small frames, no frames when the screen does not change.
- The user sees if the screen is static but the stream is still alive.

## Non-goals

- Audio (the audio page and audio tools stay as they are).
- Smooth video (more than 2 frames per second).
- Recording, playback history, or more than one viewer per stream.
- Changes to the live wall (`/wall`) or the one-shot screenshot flow.

## Constraints

- In Windows service mode, capture must run in the interactive user session.
  The service cannot capture the desktop directly.
- The existing one-shot screenshot path starts a helper process and writes a
  temp file for each screenshot. It is too heavy for repeated frames.
- The existing frame format is 2-byte big-endian header length, JSON header,
  then WebP image bytes. Add fields only; do not change or remove fields.
- The chat page is one static HTML file with no build step.
- Server state is in memory, as in `shotHub`. There is no database.

## Approaches

1. **Paced still frames (reuse the one-shot path).** The browser requests the
   next screenshot when the current one is shown.
   Strong: small change, no new agent code.
   Weak: each frame starts a helper process and writes a temp file. Agent CPU
   per frame is high.

2. **Persistent capture worker with change detection (chosen).** One helper
   process stays alive per active stream. It captures, downscales, and hashes
   the frame. It encodes and sends WebP only when the frame changes.
   Strong: no process start or temp file per frame; near zero traffic when the
   screen is static.
   Weak: new stream control messages and helper process lifetime management.

3. **WebRTC video track (VP8/H264).** Smooth video with adaptive bitrate.
   Strong: best motion.
   Weak: highest agent CPU (video encode), highest complexity. Not needed for
   monitoring.

Approach 2 was selected by the user.

## Design

### Stream lifecycle

1. The user turns on **Live** (button next to **Take screenshot**) on the chat
   page. The page sends `stream_start` for the selected machine and
   `display_index: 0`. Live always uses `max_side: 480` and `quality: 30`. The
   **Low bandwidth** checkbox controls still screenshots only.
2. The server finds the machine WebSocket and sends `stream_start` to the
   agent. The server records the stream owner (browser connection) by
   `stream_id`. If this machine already has a stream, the server sends
   `stream_stop` with message `replaced` to the old browser first. The old
   page turns Live off and shows "Replaced by another viewer".
3. The agent starts one capture loop. In Windows service mode it starts one
   persistent helper process in the user session and connects to it over a
   loopback TCP socket on `127.0.0.1` with port `0`. The helper writes
   `stream_listen:<port>` to stdout. The service reads this line from the
   helper output pipe, then connects. After that, the TCP socket carries JSON
   control lines (service to helper) and binary frames (helper to service).
   In non-service mode the capture loop runs in the process directly.
4. The first frame of each stream carries a `displays` list (index and bounds
   for each active display). The page builds the display selector from this
   list. To change display, it sends `stream_stop` then a new `stream_start`.
5. The browser shows each frame in one `<img>` element. It replaces the
   previous object URL and revokes it. It keeps no frame history.
6. The stream stops on: user Stop, display change, machine change, tab hidden,
   machine offline, WebSocket close, or a new stream for the same machine. On
   tab visible or WebSocket reconnect, the page sends a new `stream_start`
   with a new `stream_id` if Live is still on. A stream does not resume after a
   disconnect.

There is one active stream per browser page and one per machine. The agent
stops a stream if no frame send succeeds for 30 seconds.

### Capture loop (agent)

- Capture only the selected display. Config: `stream_id`, `display_index`,
  `max_side` (default 480), `quality` (default 30), max 2 frames per second.
- Downscale to `max_side`, then compute a hash of the scaled pixels. If the
  hash equals the previous hash, do not encode. Else encode WebP and send.
- Heartbeat: if no frame is sent for 5 seconds, send a header-only frame with
  `unchanged: true` and no image bytes. The browser updates the "alive" time
  and sends nothing back.
- Frame drop: the sender keeps only the newest pending frame (one-slot
  channel). A slow WebSocket or data channel must not block capture.
- Idle watchdog: the agent stops the stream if no frame send succeeds for 30
  seconds.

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

Image bytes are WebP when `unchanged` is false and the frame has no error.

### Transport and server routing

- Start with the existing WebSocket relay. Add stream actions to `shotSignal`:
  `stream_start`, `stream_stop`, and `stream_frame` (frames use the existing
  binary frame path with a `stream_id` header). `stream_stop` uses the existing
  `message` field for the reason: `user`, `replaced`, `machine`, `hidden`,
  `offline`, or `error`.
- The server keeps a stream table: `stream_id` -> owner browser and machine
  connection. It sends each frame only to the owner browser, not to all chat
  connections.
- The server relays all `shot_signal` messages between browser and agent as it
  does for P2P shots. Frames use the existing binary frame relay path, routed
  by `stream_id`.
- P2P data channel for streams is an optional later upgrade. Reuse the
  existing `shot_offer` / `shot_answer` flow with `stream_id` on the data
  channel if it opens before the first frame. If it does not open in 2
  seconds, use the relay. Do not wait for P2P to start the stream.
- Server cleanup: when a browser or machine disconnects, remove its streams and
  send `stream_stop` to the other side.

### Chat page UI

Add a **Live** toggle next to **Take screenshot**, and a collapsible stream
panel between the machine header and the conversation:

```
+----------------------------------------------------------+
| Live view  [Display 1 v]   [Stop]   2 fps  12.4 KB/s  2s |
| +------------------------------------------------------+ |
| |                                                      | |
| |                  <img> current frame                 | |
| |                                                      | |
| +------------------------------------------------------+ |
+----------------------------------------------------------+
```

- Panel is hidden until Live is on.
- Controls: display selector (if the machine has more than one display),
  Stop button, status line (frames per second, bytes per second, last frame
  age).
- Empty and error states: "Waiting for frame...", "Machine offline",
  "Stream stopped: <reason>".
- The still-screenshot flow does not change.

### Footprint targets

- Active screen change: 2 fps, typically 8-20 KB per frame at 480 px / q30,
  about 30 KB/s worst case.
- Static screen: one header-only heartbeat of about 150 bytes per 5 seconds.
- No stream: helper process stopped, zero capture CPU.
- Agent CPU: capture and scale once per frame; WebP encode only when the
  screen changes.

### Failure handling

- Helper fails to start or exits: the agent restarts the helper up to 3 times
  with exponential backoff (1 s, 2 s, 4 s) in the same stream. The retry count
  resets after 30 seconds of a running stream. After the third fail, the agent
  sends a `final` frame with `error`. The browser turns Live off and shows
  "Stream stopped: <reason>". The browser does not retry by itself.
- Helper control socket fails: stop the helper and treat as helper exit.
- Relay send fails or is slow: drop frames; use the idle watchdog to stop a
  stream that cannot send.
- Machine reconnect: streams for that machine stop. The user can turn Live on
  again.

## Tests

Follow the project test levels:

- Functional: capture loop hashes, skips unchanged frames, sends heartbeat,
  respects display selection, max_side and quality; server routes frames only
  to the owner browser.
- Race: `go test -race` on agent stream manager, server stream table, and
  helper start/stop and frame send paths.
- Failure: helper exits mid-stream, control socket closes, browser disconnects,
  machine disconnects, duplicate `stream_start` replaces the old stream, slow
  sender drops frames.
- Automation: chat page test in `server/testdata/chat_page_test.mjs` starts and
  stops the stream, selects a display, replaces the image without a blob URL
  leak, and handles hidden/visible tab.

## Calls made during review

- Display list comes from the first frame (`displays`), not a separate query.
- Live uses fixed 480 px / q30. Low bandwidth affects screenshots only.
- A reconnect or tab-visible action starts a new stream with a new `stream_id`.
  There is no keyframe request.
- A new stream on the same machine replaces the old stream. The old page turns
  Live off.
- The agent does helper retries. The browser does not retry.
- The 30-second idle watchdog runs in the agent.

## Left to the builder

- Exact helper auth for the loopback control socket, and how the service reads
  the `stream_listen:` line without blocking other helper output.
- Hash algorithm and sample step, and the exact downscale filter.
- Exact CSS layout and mobile size of the stream panel.
- Whether P2P stream upgrade is in the first change or a follow-up change.
