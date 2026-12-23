// Functional test for server/static/wall.html using a small DOM stub.
// Run: node server/testdata/wall_page_test.mjs
import fs from 'node:fs';
import vm from 'node:vm';
import assert from 'node:assert/strict';

class ClassList {
  constructor(el) { this.el = el; }
  _parts() { return this.el.className.split(/\s+/).filter(Boolean); }
  add(...names) { const p = new Set(this._parts()); for (const n of names) p.add(n); this.el.className = [...p].join(' '); }
  remove(...names) { this.el.className = this._parts().filter(p => !names.includes(p)).join(' '); }
  contains(name) { return this._parts().includes(name); }
}

class El {
  constructor(tag) {
    this.tagName = String(tag).toUpperCase();
    this.className = '';
    this.id = '';
    this._text = '';
    this._children = [];
    this.attributes = {};
    this.listeners = {};
    this.style = {};
    this.value = '';
    this.src = '';
    this.disabled = false;
    this.hidden = false;
    this.classList = new ClassList(this);
  }
  get children() { return this._children; }
  get textContent() {
    if (!this._children.length) return this._text;
    return this._text + this._children.map(c => c.textContent).join('');
  }
  set textContent(v) { this._text = String(v); this._children = []; }
  get innerHTML() { return this._html || ''; }
  set innerHTML(v) { this._html = String(v); this._children = []; this._text = ''; }
  appendChild(node) { node._parent = this; this._children.push(node); return node; }
  setAttribute(k, v) {
    this.attributes[k] = String(v);
    if (k === 'src') this.src = String(v);
  }
  getAttribute(k) { return this.attributes[k]; }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  dispatch(type, event = {}) {
    event.target = event.target || this;
    event.preventDefault = event.preventDefault || (() => {});
    for (const fn of this.listeners[type] || []) fn(event);
  }
  click() { this.dispatch('click'); }
  querySelector(sel) {
    return this.querySelectorAll(sel)[0] || null;
  }
  querySelectorAll(sel) {
    const byClass = sel.startsWith('.');
    const name = byClass ? sel.slice(1) : sel.toUpperCase();
    const out = [];
    const walk = node => {
      for (const c of node._children || []) {
        if (byClass ? (c.classList && c.classList.contains(name)) : c.tagName === name) out.push(c);
        walk(c);
      }
    };
    walk(this);
    return out;
  }
}

function makeShotFrame(hdr, imgBytes) {
  const hb = Buffer.from(JSON.stringify(hdr), 'utf8');
  const out = Buffer.alloc(2 + hb.length + imgBytes.length);
  out.writeUInt16BE(hb.length, 0);
  hb.copy(out, 2);
  Buffer.from(imgBytes).copy(out, 2 + hb.length);
  return out.buffer.slice(out.byteOffset, out.byteOffset + out.byteLength);
}

function makeEnv(statusItems = []) {
  const byId = new Map();
  const document = {
    getElementById(id) {
      if (!byId.has(id)) {
        const e = new El('div');
        e.id = id;
        if (id === 'wallMode') e.value = 'auto';
        byId.set(id, e);
      }
      return byId.get(id);
    },
    createElement(tag) { return new El(tag); },
  };
  let nowMs = Date.parse('2026-12-23T12:00:00Z');
  class FakeDate extends Date {
    constructor(...args) { super(...(args.length ? args : [nowMs])); }
    static now() { return nowMs; }
    static parse(s) { return Date.parse(s); }
  }
  const sent = [];
  const sockets = [];
  class FakeWebSocket {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;
    constructor(url) { this.url = url; this.readyState = 1; sockets.push(this); }
    send(data) { sent.push({ socket: this, data }); }
    close() { this.readyState = 3; }
  }
  const createdURLs = [];
  const revokedURLs = [];
  const FakeURL = {
    createObjectURL(blob) {
      const u = 'blob:wall-' + (createdURLs.length + 1);
      createdURLs.push({ url: u, size: blob.size });
      return u;
    },
    revokeObjectURL(u) { revokedURLs.push(u); },
  };
  const timers = [];
  const fetch = async (url) => {
    if (String(url).startsWith('/get-status')) {
      return { ok: true, json: async () => ({ items: statusItems }) };
    }
    return { ok: false, json: async () => ({}) };
  };
  const windowObj = {
    location: { protocol: 'http:', host: 'chat.example', search: '' },
    crypto: globalThis.crypto,
    setTimeout: (fn, ms) => { timers.push({ fn, ms, interval: false }); return timers.length; },
    setInterval: (fn, ms) => { timers.push({ fn, ms, interval: true }); return timers.length; },
  };
  const context = {
    window: windowObj,
    document,
    location: windowObj.location,
    crypto: globalThis.crypto,
    Date: FakeDate,
    URL: FakeURL,
    Blob: globalThis.Blob,
    TextDecoder: globalThis.TextDecoder,
    WebSocket: FakeWebSocket,
    fetch,
    console,
    setTimeout: windowObj.setTimeout,
    setInterval: windowObj.setInterval,
    clearInterval: () => {},
    clearTimeout: () => {},
  };
  context.globalThis = context;
  return {
    byId, document, sent, sockets, context, timers, createdURLs, revokedURLs,
    advance(ms) { nowMs += ms; },
    now() { return nowMs; },
  };
}

// 1. HTML assertions.
const html = fs.readFileSync(new URL('../static/wall.html', import.meta.url), 'utf8');
assert.ok(html.includes('href="/chat"'), 'nav link to /chat');
assert.ok(html.includes('href="/audio"'), 'nav link to /audio');
assert.ok(html.includes('href="/wall"'), 'nav link to /wall');
assert.ok(html.includes('View-only'), 'header mentions View-only');

const statusFixture = [
  { machine_id: 'm1', hostname: 'pc-1', username: 'alice', status: 'away', time: '2026-12-23T11:55:00Z' },
];
const env = makeEnv(statusFixture);
const script = html.match(/<script>([\s\S]*)<\/script>/)[1];
vm.runInNewContext(script + '\nglobalThis.__wall = { state, pollTick, fetchStatus };', env.context);

const $ = id => env.byId.get(id);
const socket = env.sockets[0];
assert.ok(socket, 'websocket created');
assert.equal(socket.url, 'ws://chat.example/ws?b=true&page=wall');

// 2. Empty state initially (before fetchStatus resolves / registered_machines arrives).
assert.equal($('wallEmpty').hidden, false, 'empty state visible before any machine');

// Wait for initial fetchStatus promise to settle -> away badge from /get-status.
await new Promise(r => setImmediate(r));
assert.equal($('wallEmpty').hidden, true, 'empty state hidden after status machine loaded');
let tile1 = $('wallGrid').querySelector('.wall-tile');
assert.ok(tile1, 'tile created from status');
assert.ok(tile1.classList.contains('offline'), 'status-only machine starts offline');
assert.ok(tile1.querySelector('.tile-badges').textContent.includes('Away'), 'Away badge from /get-status');

// 3. registered_machines marks online and triggers screenshot poll command.
socket.onopen();
socket.onmessage({ data: JSON.stringify({
  action: 'registered_machines',
  machines: [{ machine_id: 'm1', hostname: 'pc-1', username: 'alice' }],
}) });
tile1 = $('wallGrid').querySelector('.wall-tile');
assert.ok(!tile1.classList.contains('offline'), 'tile online after registered_machines');
assert.ok(tile1.querySelector('.tile-name').textContent.includes('alice@pc-1'), 'tile name includes user@host');
assert.equal(env.sent.length, 1, 'poll command sent');
const cmd1 = env.sent[0].data;
assert.match(cmd1, /^screenshot machine_id=m1 shot_id=w-[0-9a-f]+ max_side=640 quality=45$/, 'high/auto initial tokens');
const shotId1 = cmd1.match(/shot_id=([^\s]+)/)[1];

// 4. Unknown shot_id frame is ignored; matching shot_id updates img and supports two displays.
socket.onmessage({ data: makeShotFrame({ shot_id: 'unknown-id', machine_id: 'm1', display_index: 0, final: true }, [1, 2, 3]) });
assert.equal(tile1.querySelectorAll('.wall-shot').length, 0, 'unknown shot_id ignored');

socket.onmessage({ data: makeShotFrame({ shot_id: shotId1, machine_id: 'm1', display_index: 0, final: false }, [10, 20, 30]) });
socket.onmessage({ data: makeShotFrame({ shot_id: shotId1, machine_id: 'm1', display_index: 1, final: true }, [40, 50, 60]) });
assert.equal(tile1.querySelectorAll('.wall-shot').length, 2, 'Both shows both monitors');
assert.equal(tile1.querySelectorAll('.wall-shot')[0].src, 'blob:wall-1');
assert.equal(tile1.querySelectorAll('.wall-shot')[1].src, 'blob:wall-2');
assert.equal(env.context.__wall.state.recentSamples.length, 1, 'multi-display shot records one adaptive sample');

// 5. Monitor buttons Both / Monitor 1 / Monitor 2 filtering.
const monBtns = tile1.querySelectorAll('.monitor-btn');
assert.equal(monBtns.length, 3, 'Both + Monitor 1 + Monitor 2 buttons');
assert.equal(monBtns[0].textContent, 'Both');
assert.equal(monBtns[1].textContent, 'Monitor 1');
assert.equal(monBtns[2].textContent, 'Monitor 2');
monBtns[1].click();
assert.equal(tile1.querySelectorAll('.wall-shot').length, 1, 'Monitor 1 shows 1 display');
assert.equal(tile1.querySelector('.wall-shot').src, 'blob:wall-1');
tile1.querySelectorAll('.monitor-btn')[2].click();
assert.equal(tile1.querySelectorAll('.wall-shot').length, 1, 'Monitor 2 shows 1 display');
assert.equal(tile1.querySelector('.wall-shot').src, 'blob:wall-2');
tile1.querySelectorAll('.monitor-btn')[0].click();
assert.equal(tile1.querySelectorAll('.wall-shot').length, 2, 'Both restores 2 displays');

// 6. Frozen detection: 3 identical frames sets frozen, change clears frozen.
for (let i = 0; i < 2; i++) {
  env.advance(3100);
  env.context.__wall.pollTick();
  const sid = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
  socket.onmessage({ data: makeShotFrame({ shot_id: sid, machine_id: 'm1', display_index: 0, final: true }, [10, 20, 30]) });
}
assert.ok(tile1.classList.contains('frozen'), 'frozen after 3 identical frames');
assert.ok(tile1.querySelector('.tile-badges').textContent.includes('Frozen'), 'Frozen badge shown');
assert.ok(env.revokedURLs.length >= 2, 'old blob URLs revoked');
assert.equal(env.context.__wall.state.machines.get('m1').displays.size, 1, 'display 1 pruned when absent from latest shot');
assert.ok(env.revokedURLs.includes('blob:wall-2'), 'pruned display blob URL revoked');

// A completed shot containing only a fresh display prunes the stale frozen display.
env.advance(3100);
env.context.__wall.pollTick();
const sidPrune = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
socket.onmessage({ data: makeShotFrame({ shot_id: sidPrune, machine_id: 'm1', display_index: 1, final: true }, [77, 78, 79]) });
assert.ok(!tile1.classList.contains('frozen'), 'pruning stale frozen display clears frozen state');
assert.equal(env.context.__wall.state.machines.get('m1').displays.has(0), false, 'stale display 0 pruned');

env.advance(3100);
env.context.__wall.pollTick();
const sidChange = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
socket.onmessage({ data: makeShotFrame({ shot_id: sidChange, machine_id: 'm1', display_index: 0, final: true }, [99, 98, 97]) });
assert.ok(!tile1.classList.contains('frozen'), 'frozen cleared after frame changes');

// 7. Auto downgrade after large frames (>250KB) -> 480/35/5000ms.
const bigBuf = new Uint8Array(260 * 1024);
bigBuf[0] = 1;
for (let i = 0; i < 3; i++) {
  env.advance(3100);
  env.context.__wall.pollTick();
  const sid = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
  bigBuf[1] = i;
  socket.onmessage({ data: makeShotFrame({ shot_id: sid, machine_id: 'm1', display_index: 0, final: true }, bigBuf) });
}
assert.equal(env.context.__wall.state.autoLevel, 1, 'auto stepped down to level 1 after large frames');
assert.ok($('wallModeInfo').textContent.includes('480px'), 'mode info shows 480px');
env.advance(5100);
env.context.__wall.pollTick();
assert.ok(env.sent[env.sent.length - 1].data.includes('max_side=480 quality=35'), 'downgraded command tokens');

// 8. Auto downgrade after slow response (>3500ms latency) -> level 2 (360/25/8000ms).
for (let i = 0; i < 3; i++) {
  env.advance(5100);
  env.context.__wall.pollTick();
  const sid = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
  env.advance(4000);
  socket.onmessage({ data: makeShotFrame({ shot_id: sid, machine_id: 'm1', display_index: 0, final: true }, [5, 6, i]) });
}
assert.equal(env.context.__wall.state.autoLevel, 2, 'auto stepped down to level 2 after slow responses');
assert.ok($('wallModeInfo').textContent.includes('360px'), 'mode info shows 360px');

// 8b. 5 good small+fast samples step up one level (2 -> 1).
for (let i = 0; i < 5; i++) {
  env.advance(8100);
  env.context.__wall.pollTick();
  const sid = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
  env.advance(200);
  socket.onmessage({ data: makeShotFrame({ shot_id: sid, machine_id: 'm1', display_index: 0, final: true }, [7, 8, i]) });
}
assert.equal(env.context.__wall.state.autoLevel, 1, 'auto stepped up to level 1 after 5 good samples');

// 8c. command_result ok:false clears inFlight and shotIndex without auto downgrade.
env.advance(5100);
env.context.__wall.pollTick();
const m1State = env.context.__wall.state.machines.get('m1');
assert.ok(m1State.inFlight, 'm1 has inFlight shot');
assert.equal(env.context.__wall.state.shotIndex.size, 1, 'shotIndex has pending shot');
socket.onmessage({ data: JSON.stringify({ action: 'command_result', machine_id: 'm1', ok: false, text: 'Machine ID not found' }) });
assert.equal(m1State.inFlight, null, 'inFlight cleared on command_result ok:false');
assert.equal(env.context.__wall.state.shotIndex.size, 0, 'shotIndex cleared on command_result ok:false');
assert.equal(env.context.__wall.state.autoLevel, 1, 'command_result ok:false does not downgrade autoLevel');

// 8d. Timeout steps back down to level 2.
env.advance(5100);
env.context.__wall.pollTick();
env.advance(8100);
env.context.__wall.pollTick();
assert.equal(env.context.__wall.state.autoLevel, 2, 'auto stepped down to level 2 after timeout');

// 8e. At lowest level, exceeding downgrade thresholds resets goodStreak before returning.
for (let i = 0; i < 2; i++) {
  env.advance(8100);
  env.context.__wall.pollTick();
  const sid = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
  env.advance(200);
  socket.onmessage({ data: makeShotFrame({ shot_id: sid, machine_id: 'm1', display_index: 0, final: true }, [7, 8, i]) });
}
assert.equal(env.context.__wall.state.goodStreak, 2, 'two good samples at lowest level');
env.advance(8100);
env.context.__wall.pollTick();
const sidSlowAtMin = env.sent[env.sent.length - 1].data.match(/shot_id=([^\s]+)/)[1];
env.advance(11000);
socket.onmessage({ data: makeShotFrame({ shot_id: sidSlowAtMin, machine_id: 'm1', display_index: 0, final: true }, bigBuf) });
assert.equal(env.context.__wall.state.autoLevel, 2, 'stays at lowest level');
assert.equal(env.context.__wall.state.goodStreak, 0, 'goodStreak reset at lowest level on downgrade condition');

// 9. Low mode explicitly emits 360/25 tokens.
$('wallMode').value = 'low';
$('wallMode').dispatch('change');
assert.ok($('wallModeInfo').textContent.includes('Low'), 'mode info shows Low');
assert.ok($('wallModeInfo').textContent.includes('360px'), 'Low mode 360px');
const lastCmd = env.sent[env.sent.length - 1].data;
assert.ok(lastCmd.includes('max_side=360 quality=25'), 'Low mode tokens sent: ' + lastCmd);

// 10. Offline retention when machine disappears from registered_machines.
socket.onmessage({ data: JSON.stringify({ action: 'registered_machines', machines: [] }) });
assert.equal($('wallGrid').querySelectorAll('.wall-tile').length, 1, 'offline machine tile retained');
assert.ok(tile1.classList.contains('offline'), 'tile marked offline');
assert.ok(tile1.querySelector('.tile-badges').textContent.includes('Offline'), 'Offline badge shown');

console.log('wall_page_test.mjs: all assertions passed');
