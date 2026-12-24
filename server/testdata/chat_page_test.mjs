// Functional test for server/static/index.html using a small DOM stub.
// Run: node server/testdata/chat_page_test.mjs
import fs from 'node:fs';
import vm from 'node:vm';
import assert from 'node:assert/strict';

class ClassList {
  constructor(el) { this.el = el; }
  _parts() { return this.el.className.split(/\s+/).filter(Boolean); }
  add(...names) {
    const parts = new Set(this._parts());
    for (const n of names) parts.add(n);
    this.el.className = [...parts].join(' ');
  }
  remove(...names) {
    this.el.className = this._parts().filter(p => !names.includes(p)).join(' ');
  }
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
    this.checked = false;
    this.disabled = false;
    this.hidden = false;
    this.scrollTop = 0;
    this.scrollHeight = 100;
    this.selectionStart = 0;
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
  appendChild(node) {
    if (node && node._isFragment) {
      for (const c of [...node._children]) { c._parent = this; this._children.push(c); }
      node._children = [];
      return node;
    }
    node._parent = this;
    this._children.push(node);
    return node;
  }
  append(...nodes) {
    for (const n of nodes) {
      if (typeof n === 'string') {
        const t = new El('span');
        t._text = n;
        this._children.push(t);
      } else {
        this.appendChild(n);
      }
    }
  }
  remove() {
    if (this._parent) this._parent._children = this._parent._children.filter(c => c !== this);
  }
  setAttribute(k, v) { this.attributes[k] = String(v); }
  getAttribute(k) { return this.attributes[k]; }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  dispatch(type, event = {}) {
    event.target = event.target || this;
    event.preventDefault = event.preventDefault || (() => {});
    event.stopPropagation = event.stopPropagation || (() => {});
    for (const fn of this.listeners[type] || []) fn(event);
  }
  click() { this.dispatch('click'); }
  focus() {}
  setSelectionRange() {}
  querySelector(sel) {
    if (!sel.startsWith('.')) return null;
    const name = sel.slice(1);
    const walk = node => {
      for (const c of node._children || []) {
        if (c.classList && c.classList.contains(name)) return c;
        const found = walk(c);
        if (found) return found;
      }
      return null;
    };
    return walk(this);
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

class Fragment extends El {
  constructor() { super('#fragment'); this._isFragment = true; }
}

function makeEnv(search = '') {
  const byId = new Map();
  const documentListeners = {};
  const document = {
    visibilityState: 'visible',
    addEventListener(type, fn) { (documentListeners[type] ||= []).push(fn); },
    getElementById(id) {
      if (!byId.has(id)) {
        const e = new El('div');
        e.id = id;
        byId.set(id, e);
      }
      return byId.get(id);
    },
    createElement(tag) { return new El(tag); },
    createElementNS(_ns, tag) { return new El(tag); },
    createDocumentFragment() { return new Fragment(); },
  };
  const store = new Map();
  const localStorage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: k => store.delete(k),
  };
  const sent = [];
  const sockets = [];
  class FakeWebSocket {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      sockets.push(this);
    }
    send(data) { sent.push({ socket: this, data }); }
    close() { this.readyState = 3; }
  }
  const fetchCalls = [];
  const fetch = async (url) => {
    fetchCalls.push(url);
    if (String(url).startsWith('/v1/turn-credentials')) {
      return { ok: true, json: async () => ({ ice_servers: [
        { urls: ['stun:stun.example.org'] },
        { urls: ['turn:turn.example.org:3478'], username: 'u', credential: 'c' },
      ] }) };
    }
    if (String(url).startsWith('/get-status')) {
      return {
        ok: true,
        json: async () => ({
          items: [{
            machine_id: 'm1', hostname: 'host-a', username: 'alice', ip: '1.2.3.4',
            country: 'TH', from: 'agent', status: 'online', version: '1.2.3',
            time: '2026-12-23T10:00:00Z',
          }],
        }),
      };
    }
    return { ok: false, json: async () => ({}) };
  };
  const blobUrls = [];
  const revoked = [];
  const timers = [];
  const windowObj = {
    localStorage,
    location: { protocol: 'http:', host: 'chat.example', search },
    crypto: globalThis.crypto,
    setTimeout: (fn, ms) => { timers.push({ fn, ms, interval: false }); return timers.length; },
    setInterval: (fn, ms) => { timers.push({ fn, ms, interval: true }); return timers.length; },
    addEventListener(type, fn) { (windowListeners[type] ||= []).push(fn); },
    open() {},
  };
  const windowListeners = {};
  const context = {
    window: windowObj,
    document,
    location: windowObj.location,
    localStorage,
    crypto: globalThis.crypto,
    URL: {
      createObjectURL: () => { const u = 'blob:live-' + (blobUrls.length + 1); blobUrls.push(u); return u; },
      revokeObjectURL: u => { revoked.push(u); },
    },
    Blob: globalThis.Blob,
    atob: globalThis.atob,
    btoa: globalThis.btoa,
    TextEncoder: globalThis.TextEncoder,
    TextDecoder: globalThis.TextDecoder,
    URLSearchParams: globalThis.URLSearchParams,
    WebSocket: FakeWebSocket,
    fetch,
    console,
    setTimeout: windowObj.setTimeout,
    setInterval: windowObj.setInterval,
    clearInterval: () => {},
    clearTimeout: () => {},
  };
  context.globalThis = context;
  return { byId, document, documentListeners, localStorage, sent, sockets, fetchCalls, context, windowObj, timers, windowListeners, blobUrls, revoked };
}

const html = fs.readFileSync(new URL('../static/index.html', import.meta.url), 'utf8');
assert.ok(html.includes('aria-label="Send message"'), 'send button has aria-label for mobile');
assert.ok(html.includes('href="/audio"'), 'link to global audio source page');
assert.ok(html.includes('1 Global chat'), 'page 1 nav label');
assert.ok(html.includes('href="/wall"'), 'link to thumbnail wall page');
assert.ok(html.includes('3 Thumbnail wall'), 'page 3 nav label');
assert.ok(html.includes('id="livePanel"') && html.includes('id="liveBtn"'), 'live panel and button exist');
assert.ok(html.includes('.live-panel[hidden]'), 'hidden rule overrides panel display');
assert.ok(html.includes('role="dialog"') && html.includes('aria-modal="true"') && html.includes('live-dialog'), 'live view uses modal dialog');
assert.ok(html.includes('flex: 1 0 100%'), 'telemetry info row uses full width');
assert.ok(!html.includes('max-height: 240px'), 'source list has no overflow scrollbar');
assert.ok(!html.includes('Active sessions'), 'active sessions zone removed');
assert.ok(html.indexOf('id="audioSources"') < html.indexOf('id="audioStopAll"'), 'stop all button follows the source list');
const match = html.match(/<script>([\s\S]*)<\/script>/);
assert.ok(match, 'inline script found');

const env = makeEnv();
vm.runInNewContext(match[1] + '\nglobalThis.__state = state;', env.context);

const $ = id => env.byId.get(id);
const socket = env.sockets[0];
assert.ok(socket, 'websocket created on load');
assert.equal(socket.url, 'ws://chat.example/ws?b=true');

// Open: status becomes connected, audio_list is requested.
socket.onopen();
assert.equal($('connectionStatus').textContent, 'Connected');
assert.ok(env.sent.some(m => m.data === JSON.stringify({ action: 'audio_list' })));
assert.equal($('screenshotBtn').disabled, true, 'no machine yet');
assert.equal($('shellBtn').disabled, true, 'shell disabled with no machine');

const sendJSON = obj => socket.onmessage({ data: JSON.stringify(obj) });
const rawSent = () => env.sent.map(m => m.data).filter(d => typeof d === 'string');
const jsonSent = action => env.sent
  .map(m => { try { return typeof m.data === 'string' ? JSON.parse(m.data) : null; } catch { return null; } })
  .filter(d => d && d.action === action);
const findMachineButton = name => $('machineList').children.find(b => b.textContent.includes(name));
sendJSON({ action: 'hello', client_id: 'server-1' });

// Machines arrive: online first, auto-select online machine.
sendJSON({
  action: 'audio_machines',
  machines: [
    { machine_id: 'm2', hostname: 'host-b', username: 'bob', online: false, sources: [] },
    { machine_id: 'm1', hostname: 'host-a', username: 'alice', online: true, sources: [
      { id: 'ep1', name: 'Mic', kind: 'input', is_default: true },
      { id: 'ep2', name: 'Speakers', kind: 'output', is_default: false },
    ] },
  ],
});
const machineButtons = () => $('machineList').children;
assert.equal(machineButtons().length, 2);
assert.equal(findMachineButton('alice@host-a').classList.contains('selected'), true, 'online machine selected by default');
assert.equal($('machineName').textContent, 'alice@host-a');
assert.equal($('machinePill').textContent, 'Online');
assert.equal($('screenshotBtn').disabled, false);
assert.equal($('shellBtn').disabled, false);
assert.equal($('shellInput').disabled, false);
assert.equal($('messageInput').disabled, false);
const sourceButtons = () => $('audioSources').children;
assert.equal(sourceButtons().length, 2);
assert.ok(sourceButtons()[0].classList.contains('selected'), 'default source selected');
const listenBtns = () => $('audioSources').querySelectorAll('.source-listen');
assert.equal(listenBtns().length, 2, 'each source row has its own Listen button');
assert.equal(listenBtns()[0].textContent, 'Listen');
assert.equal(listenBtns()[0].disabled, false);
assert.ok(listenBtns()[0].getAttribute('aria-label').includes('Mic'));
// Row 1 is the name, row 2 has kind, default tag, and the toggle button.
const firstRow = sourceButtons()[0];
const firstMain = firstRow.querySelector('.source-main');
assert.equal(firstMain.querySelector('.source-name').textContent, 'Mic');
assert.ok(!firstMain.textContent.includes('input'), 'row 1 holds only the source name');
const firstMeta = firstRow.querySelector('.source-meta-row');
assert.equal(firstMeta.children.length, 3, 'kind, default tag, and button in row 2');
assert.equal(firstMeta.querySelector('.source-kind').textContent, 'input');
assert.equal(firstMeta.querySelector('.source-tag').textContent, 'default');
assert.equal(firstMeta.querySelector('.source-listen').textContent, 'Listen');
const secondMeta = sourceButtons()[1].querySelector('.source-meta-row');
assert.equal(secondMeta.querySelector('.source-kind').textContent, 'output');
assert.equal(secondMeta.querySelector('.source-tag'), null, 'non-default source has no default tag');
// Row 3 is the hidden audio player row.
const firstPlayer = firstRow.children[2];
assert.ok(firstPlayer.classList.contains('source-player'), 'row 3 is the player row');
assert.equal(firstPlayer.hidden, true, 'player hidden with no session');
assert.equal($('audioStopAll').hidden, false, 'stop all shown after sources');
sourceButtons()[1].click();
assert.ok(sourceButtons()[1].classList.contains('selected'), 'clicked source selected');
assert.ok(!sourceButtons()[0].classList.contains('selected'));
sourceButtons()[0].click();
assert.ok(sourceButtons()[0].classList.contains('selected'));

// Drafts stay per machine and switching machines never sends the wrong draft.
$('messageInput').value = 'draft for m1';
// Click offline machine: controls disable and audio panel reflects it.
findMachineButton('bob@host-b').click();
assert.equal($('machineName').textContent, 'bob@host-b');
assert.equal($('machinePill').textContent, 'Offline');
assert.equal($('screenshotBtn').disabled, true);
assert.equal($('shellBtn').disabled, true);
assert.equal($('shellInput').disabled, true);
assert.equal($('messageInput').disabled, true);
assert.equal($('messageInput').value, '', 'm2 has no draft');
assert.equal($('audioSourceEmpty').hidden, false, 'offline machine with no sources shows empty note');
assert.equal($('audioStopAll').disabled, true);
assert.equal($('audioStopAll').hidden, true, 'stop all hidden with no sources');
assert.equal($('commandHint').textContent, 'Machine is offline.');
findMachineButton('alice@host-a').click();
assert.equal($('machineName').textContent, 'alice@host-a');
assert.equal($('messageInput').value, 'draft for m1', 'draft restored on return');

// Registered machine without audio helper is visible in the sidebar.
sendJSON({ action: 'registered_machines', machines: [{ machine_id: 'm3', hostname: 'host-c', username: 'carol' }] });
assert.equal(machineButtons().length, 3);
const carol = findMachineButton('carol@host-c');
assert.ok(carol, 'registered-only machine shown');
carol.click();
assert.equal($('machineName').textContent, 'carol@host-c');
assert.equal($('machinePill').textContent, 'Online');
assert.equal($('screenshotBtn').disabled, false, 'registered machine supports screenshot');
assert.equal($('audioSourceEmpty').hidden, false, 'registered-only machine shows empty note');
findMachineButton('alice@host-a').click();

// Global chat: send, get echo, and show all machines in one feed.
$('messageInput').value = 'hello machine';
$('messageInput').dispatch('keydown', { key: 'Enter', shiftKey: false });
const chatSent = env.sent.map(m => { try { return JSON.parse(m.data); } catch { return null; } }).find(d => d && d.action === 'chat');
assert.ok(chatSent, 'chat message sent');
assert.equal(chatSent.machine_id, 'm1');
assert.equal(chatSent.text, 'hello machine');
assert.equal(chatSent.client_id, undefined, 'client id is assigned by the server');
assert.equal($('messageInput').value, '');

sendJSON({ action: 'chat', machine_id: 'm1', text: 'hello machine', client_id: 'server-1', time: '2026-12-23T10:01:00Z' });
sendJSON({ action: 'chat', machine_id: 'm2', text: 'other machine only', client_id: 'other', time: '2026-12-23T10:02:00Z' });
const texts = () => $('messages').children.map(c => c.textContent).join('|');
assert.ok(texts().includes('hello machine'));
assert.ok(texts().includes('other machine only'), 'global feed shows other machine chat');
assert.ok(texts().includes('alice@host-a'), 'chat rows show machine name');
const ownBubbles = $('messages').querySelectorAll('.msg');
assert.ok(ownBubbles.some(n => n.classList.contains('own')));

// Switching machine keeps the global feed visible.
findMachineButton('bob@host-b').click();
assert.ok(texts().includes('other machine only'));
assert.ok(texts().includes('hello machine'));
findMachineButton('alice@host-a').click();

// Screenshot: without RTCPeerConnection the page uses the relay command,
// then renders binary WebP frames pushed over the WebSocket.
const shotFrameBytes = (header, imageBytes = []) => {
  const hdr = new TextEncoder().encode(JSON.stringify(header));
  const out = new Uint8Array(2 + hdr.length + imageBytes.length);
  out[0] = (hdr.length >> 8) & 255;
  out[1] = hdr.length & 255;
  out.set(hdr, 2);
  out.set(imageBytes, 2 + hdr.length);
  return out;
};
const toArrayBuffer = u8 => u8.buffer.slice(u8.byteOffset, u8.byteOffset + u8.byteLength);

$('screenshotBtn').click();
const shotCmd = rawSent().find(d => d.startsWith('screenshot machine_id=m1 shot_id='));
assert.ok(shotCmd, 'relay screenshot command sent with shot_id');
const relayShotId = shotCmd.split('shot_id=')[1];
assert.ok(/^[a-z0-9]+$/i.test(relayShotId), 'shot_id is safe');
socket.onmessage({ data: toArrayBuffer(shotFrameBytes({
  shot_id: relayShotId, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, final: true,
}, new Uint8Array([1, 2, 3]))) });
const shotCards = () => $('messages').querySelectorAll('.shot-card');
assert.equal(shotCards().length, 1);
assert.equal(shotCards()[0].querySelector('.shot-mode').textContent, 'relay', 'relay mode badge');
const img = $('messages').querySelectorAll('img').find(i => i.src && i.src.startsWith('blob:'));
assert.ok(img, 'screenshot image rendered');
assert.ok(img.alt.includes('host-a'), 'image has alt text');

// A second display for the same shot updates the same row instead of adding one.
socket.onmessage({ data: toArrayBuffer(shotFrameBytes({
  shot_id: relayShotId, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 1, display_bounds: { x: 1920, y: 0, w: 1280, h: 720 }, final: true,
}, new Uint8Array([4, 5, 6]))) });
assert.equal(shotCards().length, 1, 'second display merged into one row');
assert.equal(shotCards()[0].querySelectorAll('img').length, 2, 'both displays shown');

// Monitor selector switches between individual displays and Both.
const viewBtns = () => shotCards()[0].querySelectorAll('.shot-view-btn');
assert.equal(viewBtns().length, 3, 'Both, Monitor 1, Monitor 2 buttons');
viewBtns().find(b => b.textContent === 'Monitor 2').click();
assert.equal(shotCards()[0].querySelectorAll('img').length, 1, 'Monitor 2 shows one image');
assert.ok(shotCards()[0].querySelectorAll('figcaption').every(f => f.textContent.includes('Display 1')), 'only Display 1 shown');
viewBtns().find(b => b.textContent === 'Both').click();
assert.equal(shotCards()[0].querySelectorAll('img').length, 2, 'Both restores all displays');

// Low-bandwidth toggle appends max_side and quality tokens to relay screenshot commands.
const rawCountBeforeLowBw = rawSent().length;
$('lowBandwidth').checked = true;
$('screenshotBtn').click();
const lowBwCmd = rawSent().slice(rawCountBeforeLowBw).find(d => d.startsWith('screenshot machine_id=m1 shot_id='));
assert.ok(lowBwCmd && lowBwCmd.endsWith(' max_side=960 quality=40'), 'low bandwidth relay tokens sent');
$('lowBandwidth').checked = false;

// Legacy JSON screenshot payload from an older agent still renders.
sendJSON({
  action: 'screenshot', machine_id: 'm1', hostname: 'host-a', username: 'alice',
  data: [{ display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, image: 'data:image/jpeg;base64,/9j/4AAQ' }],
});
assert.equal(shotCards().length, 2, 'legacy screenshot row rendered');

// Live stream: start with defaults, frames, updates, display modes, stop, visibility, error.
assert.equal($('livePanel').hidden, true, 'live panel hidden by default');
$('liveSize').value = '360';
$('liveRate').value = '2';
$('liveQuality').value = '30';
$('liveDisplayMode').value = 'all';
$('liveBtn').click();
assert.equal($('livePanel').hidden, false, 'live panel shown');
assert.equal($('liveBtn').textContent, 'Stop', 'live button text toggles');
const liveStart = jsonSent('stream_start').pop();
assert.ok(liveStart, 'stream_start sent');
assert.equal(liveStart.machine_id, 'm1');
assert.equal(liveStart.max_side, 360);
assert.equal(liveStart.fps, 2);
assert.equal(liveStart.quality, 30);
assert.deepEqual(liveStart.display_indices, []);
const liveId = liveStart.stream_id;
const liveFrameBytes = (header, imageBytes = []) => shotFrameBytes(header, imageBytes);
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({
  stream_id: liveId, seq: 1, display_index: 0,
  displays: [{ index: 0, bounds: { Min: { X: 0, Y: 0 }, Max: { X: 1920, Y: 1080 } } },
             { index: 1, bounds: { Min: { X: 1920, Y: 0 }, Max: { X: 3200, Y: 720 } } }],
}, new Uint8Array([1, 2]))) });
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 2, display_index: 1 }, new Uint8Array([3, 4]))) });
const liveImgs = () => $('liveImages').querySelectorAll('img');
assert.equal(liveImgs().length, 2, 'one image per display');
assert.ok(liveImgs().every(i => i.src && i.src.startsWith('blob:')), 'both displays have blob images');
assert.equal(env.context.__state.live.displays.length, 2, 'display list stored');
assert.equal($('liveDisplayList').querySelectorAll('input').length, 2, 'display checkboxes rendered');
const firstLiveSrc = liveImgs()[0].src;
const secondLiveSrc = liveImgs()[1].src;
const revokedBefore = env.revoked.length;
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 3, display_index: 0 }, new Uint8Array([5, 6]))) });
assert.notEqual(liveImgs()[0].src, firstLiveSrc, 'display 0 image replaced');
assert.equal(env.revoked.length, revokedBefore + 1, 'old blob URL revoked');
assert.equal(liveImgs()[1].src, secondLiveSrc, 'display 1 image unchanged');
const blobCount = env.blobUrls.length;
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 4, display_index: 0, unchanged: true })) });
assert.equal(env.blobUrls.length, blobCount, 'heartbeat creates no blob');
// A stale stream id is ignored.
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: 'stale-id', seq: 1, display_index: 0 }, new Uint8Array([9]))) });
assert.equal(env.blobUrls.length, blobCount, 'stale frame creates no blob');

$('liveSize').value = '640';
$('liveSize').dispatch('change');
let up = jsonSent('stream_update').pop();
assert.equal(up.max_side, 640);
assert.equal(up.fps, 2);
assert.equal(up.quality, 30);
$('liveRate').value = '15';
$('liveRate').dispatch('change');
$('liveQuality').value = '80';
$('liveQuality').dispatch('change');
up = jsonSent('stream_update').pop();
assert.equal(up.max_side, 640);
assert.equal(up.fps, 15);
assert.equal(up.quality, 80);

$('liveDisplayMode').value = 'single';
$('liveDisplayMode').dispatch('change');
let checks = $('liveDisplayList').querySelectorAll('input');
const check1 = checks.find(c => c.getAttribute('data-index') === '1');
assert.ok(check1, 'display 1 checkbox');
check1.checked = true;
check1.dispatch('change');
up = jsonSent('stream_update').pop();
assert.deepEqual(up.display_indices, [1], 'single display update');
assert.equal(liveImgs().length, 1, 'deselected display image removed');
assert.ok(liveImgs()[0].alt.includes('Display 1'), 'only selected display image remains');
$('liveDisplayMode').value = 'multi';
$('liveDisplayMode').dispatch('change');
checks = $('liveDisplayList').querySelectorAll('input');
for (const c of checks) {
  c.checked = true;
  c.dispatch('change');
}
up = jsonSent('stream_update').pop();
assert.deepEqual(up.display_indices, [0, 1], 'multi display update');
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 5, display_index: 0 }, new Uint8Array([1]))) });
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 6, display_index: 1 }, new Uint8Array([2]))) });
const revokedBeforeLayout = env.revoked.length;
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({
  stream_id: liveId, seq: 7, display_index: 0,
  displays: [{ index: 0, bounds: {} }, { index: 2, bounds: {} }],
}, new Uint8Array([1]))) });
assert.equal(env.context.__state.live.displays.length, 2, 'mid-stream display list accepted');
assert.equal($('liveDisplayList').querySelectorAll('input').length, 2, 'mid-stream checkboxes updated');
assert.equal(liveImgs().length, 1, 'removed display image dropped');
assert.ok(env.revoked.length > revokedBeforeLayout, 'removed display blob revoked');
$('liveDisplayMode').value = 'all';
$('liveDisplayMode').dispatch('change');
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 8, display_index: 2 }, new Uint8Array([3]))) });
assert.equal(liveImgs().length, 2, 'all mode shows frame for newly added display');
$('liveDisplayMode').value = 'single';
$('liveDisplayMode').dispatch('change');
checks = $('liveDisplayList').querySelectorAll('input');
const check2 = checks.find(c => c.getAttribute('data-index') === '2');
assert.ok(check2, 'new display checkbox');
check2.checked = true;
check2.dispatch('change');
assert.deepEqual(jsonSent('stream_update').pop().display_indices, [2], 'select new display');
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 9, display_index: 0, displays: [{ index: 0, bounds: {} }] }, new Uint8Array([4]))) });
assert.deepEqual(jsonSent('stream_update').pop().display_indices, [0], 'removed selected display falls back and updates helper');
$('liveDisplayMode').value = 'multi';
$('liveDisplayMode').dispatch('change');
const blobsBeforeAll = env.blobUrls.length;
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: liveId, seq: 10, display_index: 0 }, new Uint8Array([5]))) });
assert.equal(env.blobUrls.length, blobsBeforeAll + 1, 'empty multi selection accepts frames as all displays');
assert.equal(liveImgs().length, 1, 'empty multi selection shows current display');

sendJSON({ action: 'stream_stop', stream_id: liveId, message: 'replaced' });
assert.equal($('livePanel').hidden, false, 'replaced message keeps panel visible');
assert.ok($('liveStatus').textContent.includes('Replaced by another viewer'), 'replaced status');
assert.equal($('liveBtn').textContent, 'Live', 'live off after replace');
assert.equal(liveImgs().length, 0, 'live images cleared');

const liveStartsBefore = jsonSent('stream_start').length;
$('liveBtn').click();
const liveId2 = jsonSent('stream_start').pop().stream_id;
assert.notEqual(liveId2, liveId, 'new stream id on restart');
env.document.visibilityState = 'hidden';
for (const fn of env.documentListeners.visibilitychange || []) fn();
const hiddenStop = jsonSent('stream_stop').pop();
assert.equal(hiddenStop.message, 'hidden', 'hidden sends stop');
assert.equal(env.context.__state.live.active, false, 'inactive while hidden');
const startsWhileHidden = jsonSent('stream_start').length;
socket.onopen();
assert.equal(jsonSent('stream_start').length, startsWhileHidden, 'onopen while hidden does not restart live');
env.document.visibilityState = 'visible';
for (const fn of env.documentListeners.visibilitychange || []) fn();
const liveId3 = jsonSent('stream_start').pop().stream_id;
assert.equal(jsonSent('stream_start').length, liveStartsBefore + 2, 'visible restarts stream');
assert.notEqual(liveId3, liveId2, 'new stream id after visible');
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({
  stream_id: liveId3, seq: 1, display_index: 0,
  displays: [{ index: 0, bounds: {} }, { index: 1, bounds: {} }],
}, new Uint8Array([1]))) });
$('liveDisplayMode').value = 'multi';
$('liveDisplayMode').dispatch('change');
checks = $('liveDisplayList').querySelectorAll('input');
for (const c of checks) {
  c.checked = true;
  c.dispatch('change');
}
env.document.visibilityState = 'hidden';
for (const fn of env.documentListeners.visibilitychange || []) fn();
env.document.visibilityState = 'visible';
for (const fn of env.documentListeners.visibilitychange || []) fn();
const resumed = jsonSent('stream_start').pop();
assert.deepEqual(resumed.display_indices, [0, 1], 'display selection kept on resume');
sendJSON({ action: 'stream_error', stream_id: resumed.stream_id, message: 'helper failed' });
assert.ok($('liveStatus').textContent.includes('Stream stopped: helper failed'), 'error status');
assert.equal($('liveBtn').textContent, 'Live', 'live off after error');

// Final error frame before the first display list still stops Live.
$('liveBtn').click();
const preDisplayErrId = jsonSent('stream_start').pop().stream_id;
socket.onmessage({ data: toArrayBuffer(liveFrameBytes({ stream_id: preDisplayErrId, seq: 1, display_index: 0, final: true, error: 'capture failed' })) });
assert.ok($('liveStatus').textContent.includes('Stream stopped: capture failed'), 'error before display list is shown');
assert.equal(env.context.__state.live.enabled, false, 'live off after pre-display error');

// Escape closes the live modal.
$('liveBtn').click();
const escId = jsonSent('stream_start').pop().stream_id;
assert.ok(escId);
for (const fn of env.documentListeners.keydown || []) fn({ key: 'Escape' });
assert.equal(jsonSent('stream_stop').pop().message, 'user', 'escape stops live');
assert.equal($('livePanel').hidden, true, 'escape hides live modal');
assert.equal(env.context.__state.live.enabled, false, 'escape turns live off');

// Machine switch turns Live off.
$('liveBtn').click();
const liveId4 = jsonSent('stream_start').pop().stream_id;
assert.ok(liveId4);
findMachineButton('bob@host-b').click();
assert.equal(jsonSent('stream_stop').pop().message, 'machine', 'machine switch stops live');
assert.equal(env.context.__state.live.enabled, false, 'live disabled on machine switch');
assert.equal($('livePanel').hidden, true, 'panel hidden after machine switch');
findMachineButton('alice@host-a').click();

// Shell command sends as raw text and shows the administrator output.
$('shellInput').value = 'whoami /groups';
$('shellBtn').click();
assert.ok(env.sent.some(m => m.data === 'shell machine_id=m1 whoami /groups'), 'shell command sent');
assert.equal($('shellInput').value, '');
sendJSON({
  action: 'shell_result', machine_id: 'm1', command: 'whoami /groups',
  output: 'NT AUTHORITY\\SYSTEM', exit_code: 0, time: '2026-12-23T10:02:30Z',
});
assert.ok(texts().includes('NT AUTHORITY\\SYSTEM'), 'shell output rendered');
assert.ok($('messages').querySelectorAll('.msg').some(n => n.classList.contains('command') && n.classList.contains('ok')));

// Command result failure and chat error show as error rows.
sendJSON({ action: 'command_result', machine_id: 'm1', ok: false, text: 'Machine ID not found', time: '2026-12-23T10:03:00Z' });
assert.ok(texts().includes('Machine ID not found'));
sendJSON({ action: 'chat_error', machine_id: 'm1', message: 'chat message is empty, too long, or has no machine' });
assert.ok(texts().includes('chat message is empty'));

// Status report broadcast updates header telemetry and feed.
sendJSON({
  machine_id: 'm1', hostname: 'host-a', username: 'alice', ip: '5.6.7.8',
  country: 'TH', from: 'agent', status: 'online', version: '9.9.9',
  time: '2026-12-23T10:05:00Z',
});
const telemetry = $('machineTelemetry').textContent;
assert.ok(telemetry.includes('5.6.7.8'), 'telemetry shows IP');
assert.ok(telemetry.includes('9.9.9'), 'telemetry shows version');
assert.ok(texts().includes('Status report'));

// An older HTTP status page must not overwrite the newer WebSocket report.
findMachineButton('bob@host-b').click();
findMachineButton('alice@host-a').click();
await new Promise(r => setImmediate(r));
await new Promise(r => setImmediate(r));
assert.ok($('machineTelemetry').textContent.includes('5.6.7.8'), 'newer status kept after fetch');

// Audio: listen starts a session and shows direct/relay mode from stats.
const pcInstances = [];
let pcStats = new Map();
class FakePC {
  constructor(cfg) { this.cfg = cfg; this.connectionState = 'new'; pcInstances.push(this); }
  addTransceiver() {}
  createDataChannel(name, opts) {
    this.dc = { name, opts, binaryType: '', onopen: null, onmessage: null };
    return this.dc;
  }
  async createOffer() { return { sdp: 'offer-sdp' }; }
  async setLocalDescription() {}
  async setRemoteDescription() { this.remoteDescription = true; }
  async addIceCandidate() {}
  close() { this.connectionState = 'closed'; }
  async getStats() { return pcStats; }
}
env.context.RTCPeerConnection = FakePC;
const statsFor = type => new Map([
  ['l1', { id: 'l1', type: 'local-candidate', candidateType: type }],
  ['r1', { id: 'r1', type: 'remote-candidate', candidateType: 'host' }],
  ['p1', { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'l1', remoteCandidateId: 'r1' }],
]);
const ticks = async () => { await new Promise(r => setImmediate(r)); await new Promise(r => setImmediate(r)); };
sourceButtons()[0].querySelectorAll('.source-listen')[0].click();
await ticks();
await ticks();
let sourceToggle = sourceButtons()[0].querySelectorAll('.source-listen')[0];
assert.equal(sourceToggle.textContent, 'Stop', 'listen button toggles to stop');
assert.ok(sourceToggle.getAttribute('aria-label').startsWith('Stop '));
const offer = env.sent.map(m => { try { return JSON.parse(m.data); } catch { return null; } }).find(d => d && d.action === 'audio_offer');
assert.ok(offer, 'audio offer sent');
assert.equal(offer.machine_id, 'm1');
assert.equal(offer.source_id, 'ep1');
let playerRow = sourceButtons()[0].children[2];
assert.equal(playerRow.hidden, false, 'player row shown for active source');
assert.equal(playerRow.querySelectorAll('audio').length, 1, 'audio tag in row 3');
assert.equal($('audioStopAll').disabled, false, 'stop all enabled with a session');

// Switching machines and back keeps the session bound to its source row.
findMachineButton('bob@host-b').click();
findMachineButton('alice@host-a').click();
sourceToggle = sourceButtons()[0].querySelectorAll('.source-listen')[0];
playerRow = sourceButtons()[0].children[2];
assert.equal(sourceToggle.textContent, 'Stop');
assert.equal(playerRow.hidden, false, 'player row restored after machine switch');
assert.equal(playerRow.querySelectorAll('audio').length, 1, 'one audio tag after machine switch');

const pc = pcInstances[0];
sendJSON({ action: 'audio_answer', session_id: offer.session_id, sdp: 'answer-sdp' });
await ticks();
assert.equal(pc.remoteDescription, true, 'answer applied');
pcStats = statsFor('host');
pc.connectionState = 'connected';
pc.onconnectionstatechange();
await ticks();
assert.equal(sourceButtons()[0].querySelector('.mode-badge').textContent, 'direct', 'direct mode shown');

const modeTimer = env.timers.filter(t => t.interval && t.ms === 2000).pop();
assert.ok(modeTimer, 'stats poll interval created');
pcStats = statsFor('relay');
modeTimer.fn();
await ticks();
assert.equal(sourceButtons()[0].querySelector('.mode-badge').textContent, 'relay', 'relay mode shown');
await ticks();
await ticks();

// A relayed session tries a direct-only connection in the background.
const audioUpgradeOffer = jsonSent('audio_offer').pop();
assert.equal(audioUpgradeOffer.direct, true, 'direct upgrade offer flagged');
assert.notEqual(audioUpgradeOffer.session_id, offer.session_id, 'upgrade uses its own session');
assert.equal(audioUpgradeOffer.machine_id, 'm1');
assert.equal(audioUpgradeOffer.source_id, 'ep1');
assert.ok(pc.cfg.iceServers.some(s => (s.urls || []).some(u => /^turns?:/i.test(u))), 'initial offer has TURN');
const upgradeAudioPC = pcInstances[pcInstances.length - 1];
assert.ok(upgradeAudioPC.cfg.iceServers.every(s => (s.urls || []).every(u => !/^turns?:/i.test(u))), 'direct attempt has no TURN');
assert.equal(sourceButtons()[0].querySelector('.mode-badge').textContent, 'relay', 'relay stays while upgrade connects');
sendJSON({ action: 'audio_answer', session_id: audioUpgradeOffer.session_id, sdp: 'direct-answer' });
await ticks();
assert.equal(upgradeAudioPC.remoteDescription, true, 'direct upgrade answer applied');
pcStats = statsFor('host');
upgradeAudioPC.connectionState = 'connected';
upgradeAudioPC.onconnectionstatechange();
await ticks();
await ticks();
assert.equal(sourceButtons()[0].querySelector('.mode-badge').textContent, 'direct', 'row switches to direct');
assert.equal(playerRow.querySelectorAll('audio').length, 1, 'one audio tag after switch');
assert.equal(pc.connectionState, 'closed', 'relayed pc closed after switch');
assert.ok(env.context.__state.sessions.length === 1 && env.context.__state.sessions[0].id === audioUpgradeOffer.session_id, 'direct session adopted');
assert.ok(jsonSent('audio_stop').some(s => s.session_id === offer.session_id), 'relayed session stopped');

// Failure: helper disconnect error ends session state and frees the toggle.
sendJSON({ action: 'audio_error', session_id: audioUpgradeOffer.session_id, message: 'helper disconnected' });
const stateText = sourceButtons()[0].querySelector('.source-state').textContent;
assert.ok(stateText.includes('helper disconnected'), 'row 3 shows error state');
assert.equal(playerRow.querySelectorAll('audio')[0].hidden, true, 'audio tag hidden on failure');
assert.equal(sourceToggle.textContent, 'Listen', 'failed session allows retry');

// Retry: toggle starts a new session and replaces the failed player.
const offersBefore = jsonSent('audio_offer').length;
sourceToggle.click();
await ticks();
await ticks();
assert.equal(sourceToggle.textContent, 'Stop');
assert.equal(playerRow.querySelectorAll('audio').length, 1, 'one audio tag after retry');
assert.equal(playerRow.querySelectorAll('audio')[0].hidden, false);
const offersAfter = jsonSent('audio_offer').length;
assert.equal(offersAfter, offersBefore + 1, 'new offer sent on retry');

// Stop toggle hides row 3, removes the audio tag, and sends one audio_stop.
sourceToggle.click();
assert.equal(playerRow.hidden, true, 'player row hidden after stop');
assert.equal(playerRow.querySelectorAll('audio').length, 0, 'audio tag removed');
assert.equal(sourceToggle.textContent, 'Listen', 'toggle returns to listen');
assert.equal($('audioStopAll').disabled, true, 'stop all disabled with no sessions');
assert.equal(jsonSent('audio_stop').length, 2, 'one stop for the switch and one for the toggle');

// Failure: a direct upgrade that never connects is dropped; relay keeps playing.
sourceButtons()[1].querySelectorAll('.source-listen')[0].click();
await ticks();
await ticks();
const relayOnlyOffer = jsonSent('audio_offer').pop();
const relayOnlyPC = pcInstances[pcInstances.length - 1];
sendJSON({ action: 'audio_answer', session_id: relayOnlyOffer.session_id, sdp: 'relay-answer' });
await ticks();
pcStats = statsFor('relay');
relayOnlyPC.connectionState = 'connected';
relayOnlyPC.onconnectionstatechange();
await ticks();
await ticks();
const abandonedOffer = jsonSent('audio_offer').pop();
assert.equal(abandonedOffer.direct, true, 'second source also tries direct');
const abandonedPC = pcInstances[pcInstances.length - 1];
const abandonedTimer = env.timers.filter(t => !t.interval && t.ms === 4000).pop();
assert.ok(abandonedTimer, 'direct upgrade timer armed');
abandonedTimer.fn();
assert.equal(abandonedPC.connectionState, 'closed', 'timed out upgrade closed');
assert.ok(jsonSent('audio_stop').some(s => s.session_id === abandonedOffer.session_id), 'abandoned upgrade stopped');
assert.equal(sourceButtons()[1].querySelector('.mode-badge').textContent, 'relay', 'relay session kept');
assert.ok(env.context.__state.sessions.some(s => s.id === relayOnlyOffer.session_id && !s.ended), 'relay session still live');
assert.equal(env.context.__state.audioUpgrades.size, 0, 'no upgrade left behind');
sourceButtons()[1].querySelectorAll('.source-listen')[0].click();

// Screenshot P2P: offer goes out, answer and chunked data channel frames arrive.
const shotOffersBefore = jsonSent('shot_offer').length;
$('screenshotBtn').click();
await ticks();
await ticks();
const offers = jsonSent('shot_offer');
assert.equal(offers.length, shotOffersBefore + 1, 'shot_offer sent');
const p2pOffer = offers[offers.length - 1];
assert.equal(p2pOffer.machine_id, 'm1');
assert.equal(p2pOffer.sdp, 'offer-sdp');
const p2pPC = pcInstances[pcInstances.length - 1];
assert.equal(p2pPC.dc.name, 'shots');
assert.equal(p2pPC.dc.opts.ordered, true);
assert.equal(p2pPC.dc.binaryType, 'arraybuffer');

sendJSON({ action: 'shot_answer', shot_id: p2pOffer.shot_id, sdp: 'p2p-answer' });
await ticks();
assert.equal(p2pPC.remoteDescription, true, 'shot answer applied');

p2pPC.dc.onopen();
const p2pFrame = shotFrameBytes({
  shot_id: p2pOffer.shot_id, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, final: true,
}, new Uint8Array([7, 8, 9]));
const streamed = new Uint8Array(4 + p2pFrame.length);
new DataView(streamed.buffer).setUint32(0, p2pFrame.length);
streamed.set(p2pFrame, 4);
// Deliver in two chunks to exercise the stream reassembly.
p2pPC.dc.onmessage({ data: toArrayBuffer(streamed.slice(0, 10)) });
p2pPC.dc.onmessage({ data: toArrayBuffer(streamed.slice(10)) });
const p2pRow = shotCards().find(c => c.querySelector('.shot-mode')?.textContent === 'p2p');
assert.ok(p2pRow, 'p2p screenshot row rendered');
assert.ok(p2pRow.querySelectorAll('img').some(i => i.src.startsWith('blob:')));
assert.equal(p2pPC.connectionState, 'closed', 'p2p pc closed after final frame');
assert.ok(jsonSent('shot_stop').some(s => s.shot_id === p2pOffer.shot_id), 'shot_stop sent after final frame');

// Failure: P2P connect timeout falls back to the relay command.
$('screenshotBtn').click();
await ticks();
await ticks();
const timeoutOffer = jsonSent('shot_offer').pop();
const timeoutPC = pcInstances[pcInstances.length - 1];
const timeoutTimer = env.timers.filter(t => !t.interval && t.ms === 3000).pop();
assert.ok(timeoutTimer, 'p2p timeout timer armed');
timeoutTimer.fn();
assert.ok(rawSent().some(d => d === 'screenshot machine_id=m1 shot_id=' + timeoutOffer.shot_id), 'relay fallback sent');
assert.equal(timeoutPC.connectionState, 'closed', 'timed out pc closed');
assert.ok(jsonSent('shot_stop').some(s => s.shot_id === timeoutOffer.shot_id), 'stopped abandoned p2p session');
socket.onmessage({ data: toArrayBuffer(shotFrameBytes({
  shot_id: timeoutOffer.shot_id, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, final: true,
}, new Uint8Array([10, 11, 12]))) });
const fallbackRow = shotCards().find(c => c.querySelectorAll('figcaption').some(f => f.textContent.includes('Display 0')) && c.querySelector('.shot-mode')?.textContent === 'relay');
assert.ok(fallbackRow, 'relay fallback row rendered');
assert.ok(!env.context.__state.shotAttempts.has(timeoutOffer.shot_id), 'relay attempt cleaned after final frame');

// A relayed row tries P2P again in the background and replaces itself on success.
await ticks();
await ticks();
const upgradeOffer = jsonSent('shot_offer').pop();
assert.notEqual(upgradeOffer.shot_id, timeoutOffer.shot_id, 'upgrade uses a fresh shot id');
assert.equal(upgradeOffer.merge_id, timeoutOffer.shot_id, 'upgrade points at the relayed row');
const upgradePC = pcInstances[pcInstances.length - 1];
sendJSON({ action: 'shot_answer', shot_id: upgradeOffer.shot_id, sdp: 'upgrade-answer' });
await ticks();
assert.equal(upgradePC.remoteDescription, true, 'upgrade answer applied');
upgradePC.dc.onopen();
const upgradeFrame = shotFrameBytes({
  shot_id: timeoutOffer.shot_id, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, final: true,
}, new Uint8Array([14, 15, 16]));
const upgradeStream = new Uint8Array(4 + upgradeFrame.length);
new DataView(upgradeStream.buffer).setUint32(0, upgradeFrame.length);
upgradeStream.set(upgradeFrame, 4);
const rowCountBeforeUpgrade = shotCards().length;
upgradePC.dc.onmessage({ data: toArrayBuffer(upgradeStream) });
const lastCard = () => shotCards()[shotCards().length - 1];
assert.equal(lastCard().querySelector('.shot-mode').textContent, 'p2p', 'row switches to p2p');
assert.ok(lastCard().querySelectorAll('figcaption').some(f => f.textContent.includes('Display 0')), 'same display kept');
assert.equal(shotCards().length, rowCountBeforeUpgrade, 'upgrade reuses the relayed row');
assert.equal(stateShotAttempts(), 0, 'upgrade attempt cleaned after final frame');

// Failure: machine-side shot_error also falls back to the relay.
const offersBeforeError = jsonSent('shot_offer').length;
$('screenshotBtn').click();
await ticks();
await ticks();
const errorOffer = jsonSent('shot_offer')[offersBeforeError];
sendJSON({ action: 'shot_error', shot_id: errorOffer.shot_id, message: 'machine offline' });
assert.ok(rawSent().some(d => d === 'screenshot machine_id=m1 shot_id=' + errorOffer.shot_id), 'relay fallback after shot_error');
socket.onmessage({ data: toArrayBuffer(shotFrameBytes({
  shot_id: errorOffer.shot_id, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, final: true,
}, new Uint8Array([13]))) });
await ticks();
await ticks();
const retryOffer = jsonSent('shot_offer').pop();
assert.equal(retryOffer.merge_id, errorOffer.shot_id, 'background p2p tried after error fallback');
const retryPC = pcInstances[pcInstances.length - 1];
const retryTimer = env.timers.filter(t => !t.interval && t.ms === 3000).pop();
assert.ok(retryTimer, 'background upgrade timer armed');
// A failed background upgrade keeps the relayed row and does not relay again.
retryTimer.fn();
assert.equal(retryPC.connectionState, 'closed', 'failed upgrade closed');
assert.ok(!rawSent().some(d => d === 'screenshot machine_id=m1 shot_id=' + retryOffer.shot_id), 'failed upgrade does not relay again');
assert.equal(stateShotAttempts(), 0, 'upgrade attempt cleaned after failure');

// Low-bandwidth P2P offer carries max_side/quality and keeps them on relay fallback.
$('lowBandwidth').checked = true;
$('screenshotBtn').click();
await ticks();
await ticks();
const lowBwOffer = jsonSent('shot_offer').pop();
assert.equal(lowBwOffer.max_side, 960, 'p2p offer carries max_side');
assert.equal(lowBwOffer.quality, 40, 'p2p offer carries quality');
const lowBwTimer = env.timers.filter(t => !t.interval && t.ms === 3000).pop();
lowBwTimer.fn();
assert.ok(
  rawSent().some(d => d === 'screenshot machine_id=m1 shot_id=' + lowBwOffer.shot_id + ' max_side=960 quality=40'),
  'p2p relay fallback preserves low bandwidth tokens',
);
$('lowBandwidth').checked = false;
// Relay completion upgrades back to P2P using the original shot's low-bandwidth opts.
socket.onmessage({ data: toArrayBuffer(shotFrameBytes({
  shot_id: lowBwOffer.shot_id, machine_id: 'm1', hostname: 'host-a', username: 'alice',
  display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, final: true,
}, new Uint8Array([17, 18]))) });
await ticks();
await ticks();
const lowBwUpgrade = jsonSent('shot_offer').pop();
assert.equal(lowBwUpgrade.merge_id, lowBwOffer.shot_id, 'low-bw relay triggers p2p upgrade');
assert.equal(lowBwUpgrade.max_side, 960, 'upgraded p2p offer keeps max_side');
assert.equal(lowBwUpgrade.quality, 40, 'upgraded p2p offer keeps quality');
const lowBwUpgradeTimer = env.timers.filter(t => !t.interval && t.ms === 3000).pop();
lowBwUpgradeTimer.fn();

// File transfer: begin, chunk (base64), end, then success and failure results.
$('fileInput').files = [{
  name: 'hello.txt',
  size: 5,
  arrayBuffer: async () => new TextEncoder().encode('hello').buffer,
}];
$('filePathInput').value = 'C:\\Temp\\hello.txt';
$('fileSendBtn').click();
await ticks();
const fileBegin = jsonSent('file_begin').pop();
assert.ok(fileBegin, 'file_begin sent');
assert.equal(fileBegin.machine_id, 'm1');
assert.equal(fileBegin.name, 'hello.txt');
assert.equal(fileBegin.path, 'C:\\Temp\\hello.txt');
assert.equal(fileBegin.size, 5);
assert.ok(/^f[a-z0-9]+$/i.test(fileBegin.transfer_id), 'safe transfer_id');
const fileChunk = jsonSent('file_chunk').pop();
assert.ok(fileChunk, 'file_chunk sent');
assert.equal(fileChunk.transfer_id, fileBegin.transfer_id);
assert.equal(fileChunk.offset, 0);
assert.equal(fileChunk.data, 'aGVsbG8=');
const fileEnd = jsonSent('file_end').pop();
assert.ok(fileEnd && fileEnd.transfer_id === fileBegin.transfer_id, 'file_end sent');

sendJSON({ action: 'file_result', machine_id: 'm1', transfer_id: fileBegin.transfer_id, ok: true, path: 'C:\\Temp\\hello.txt', bytes: 5 });
assert.equal($('fileStatus').textContent, 'Saved C:\\Temp\\hello.txt (5 bytes)');
assert.ok(texts().includes('Saved C:\\Temp\\hello.txt (5 bytes)'), 'file success row added');

sendJSON({ action: 'file_result', machine_id: 'm1', transfer_id: 'ferr1', ok: false, error: 'disk full' });
assert.equal($('fileStatus').textContent, 'File error: disk full');
assert.ok(texts().includes('File error: disk full'), 'file error row added');

// Terminal: open, input, output, exit, and manual close.
$('termShell').value = 'powershell';
$('termOpenBtn').click();
const termOpen = jsonSent('term_open').pop();
assert.ok(termOpen, 'term_open sent');
assert.equal(termOpen.machine_id, 'm1');
assert.equal(termOpen.shell, 'powershell');
assert.ok(/^t[a-z0-9]+$/i.test(termOpen.session_id), 'safe session_id');
assert.equal($('termInput').disabled, false, 'termInput enabled when open');
assert.equal($('termSendBtn').disabled, false, 'termSendBtn enabled when open');
assert.equal($('termCloseBtn').disabled, false, 'termCloseBtn enabled when open');

$('termInput').value = 'Get-Date';
$('termInput').dispatch('keydown', { key: 'Enter' });
const termIn = jsonSent('term_input').pop();
assert.ok(termIn, 'term_input sent');
assert.equal(termIn.session_id, termOpen.session_id);
assert.equal(termIn.data, 'Get-Date\r\n');
assert.equal($('termInput').value, '');

sendJSON({ action: 'term_output', machine_id: 'm1', session_id: termOpen.session_id, data: 'hello terminal\n' });
assert.ok($('termOutput').textContent.includes('hello terminal'), 'term_output appended');

sendJSON({ action: 'term_exit', machine_id: 'm1', session_id: termOpen.session_id, exit_code: 0 });
assert.ok($('termOutput').textContent.includes('[exit 0]'), 'term_exit appended');
assert.equal($('termInput').disabled, true, 'termInput disabled after exit');
assert.equal($('termCloseBtn').disabled, true, 'termCloseBtn disabled after exit');

$('termOpenBtn').click();
const termOpen2 = jsonSent('term_open').pop();
$('termCloseBtn').click();
const termClose = jsonSent('term_close').pop();
assert.ok(termClose && termClose.session_id === termOpen2.session_id, 'term_close sent');
assert.ok($('termOutput').textContent.includes('[session closed]'), 'close notice appended');
assert.equal($('termInput').disabled, true, 'termInput disabled after close');

// Processes: list, kill, and error handling.
$('taskRefreshBtn').click();
const taskListReq = jsonSent('task_list').pop();
assert.ok(taskListReq && taskListReq.machine_id === 'm1', 'task_list sent');
sendJSON({
  action: 'task_result', machine_id: 'm1', request_id: taskListReq.request_id, kind: 'list', ok: true,
  tasks: [{ pid: 4242, name: 'notepad.exe', cpu: 1.5, mem_mb: 12.3 }],
});
assert.equal($('opsStatus').textContent, '1 processes');
const taskRows = $('taskList').querySelectorAll('.task-row');
assert.equal(taskRows.length, 1, 'one task row rendered');
assert.ok(taskRows[0].textContent.includes('notepad.exe') && taskRows[0].textContent.includes('4242'));

taskRows[0].querySelector('.task-kill-btn').click();
const taskKillReq = jsonSent('task_kill').pop();
assert.ok(taskKillReq && taskKillReq.pid === 4242, 'task_kill sent');
sendJSON({ action: 'task_result', machine_id: 'm1', request_id: taskKillReq.request_id, kind: 'kill', ok: true });
assert.equal($('opsStatus').textContent, 'Stopped PID 4242');

$('taskRefreshBtn').click();
const taskErrReq = jsonSent('task_list').pop();
sendJSON({ action: 'task_result', machine_id: 'm1', request_id: taskErrReq.request_id, kind: 'list', ok: false, error: 'access denied' });
assert.equal($('opsStatus').textContent, 'Error: access denied');

// Services: list, restart, and error handling.
$('serviceRefreshBtn').click();
const svcListReq = jsonSent('service_list').pop();
assert.ok(svcListReq && svcListReq.machine_id === 'm1', 'service_list sent');
sendJSON({
  action: 'service_result', machine_id: 'm1', request_id: svcListReq.request_id, ok: true,
  services: [{ name: 'Spooler', display_name: 'Print Spooler', status: 'Running' }],
});
assert.equal($('opsStatus').textContent, '1 services');
const svcRows = $('serviceList').querySelectorAll('.service-row');
assert.equal(svcRows.length, 1, 'one service row rendered');
assert.ok(svcRows[0].textContent.includes('Spooler') && svcRows[0].textContent.includes('Print Spooler'));

const restartBtn = svcRows[0].querySelectorAll('.service-action-btn').find(b => b.getAttribute('data-op') === 'restart');
assert.ok(restartBtn, 'restart button rendered');
restartBtn.click();
const svcActReq = jsonSent('service_action').pop();
assert.ok(svcActReq && svcActReq.name === 'Spooler' && svcActReq.op === 'restart', 'service_action restart sent');
sendJSON({ action: 'service_result', machine_id: 'm1', request_id: svcActReq.request_id, ok: true });
assert.equal($('opsStatus').textContent, 'Service Spooler: restart done');

const stopBtn = svcRows[0].querySelectorAll('.service-action-btn').find(b => b.getAttribute('data-op') === 'stop');
stopBtn.click();
const svcErrReq = jsonSent('service_action').pop();
sendJSON({ action: 'service_result', machine_id: 'm1', request_id: svcErrReq.request_id, ok: false, error: 'service locked' });
assert.equal($('opsStatus').textContent, 'Error: service locked');

// Machine scoping: switching machines closes active terminal, clears task/service lists,
// and ignores late results from the previous machine.
$('termOpenBtn').click();
const scopedTerm = jsonSent('term_open').pop();
$('taskRefreshBtn').click();
const lateTaskReq = jsonSent('task_list').pop();
$('serviceRefreshBtn').click();
const lateSvcReq = jsonSent('service_list').pop();
const termCloseBeforeSwitch = jsonSent('term_close').length;
findMachineButton('carol@host-c').click();
assert.equal(jsonSent('term_close').length, termCloseBeforeSwitch + 1, 'machine switch closes previous terminal');
assert.equal($('termInput').disabled, true, 'termInput disabled on other machine');
assert.equal($('termCloseBtn').disabled, true, 'termCloseBtn disabled on other machine');
assert.equal($('taskList').children.length, 0, 'taskList cleared on machine switch');
assert.equal($('serviceList').children.length, 0, 'serviceList cleared on machine switch');
sendJSON({ action: 'term_output', machine_id: 'm1', session_id: scopedTerm.session_id, data: 'stale output\n' });
assert.equal($('termOutput').textContent, '', 'stale term_output ignored on other machine');
sendJSON({ action: 'task_result', machine_id: 'm1', request_id: lateTaskReq.request_id, kind: 'list', ok: true, tasks: [{ pid: 1, name: 'stale' }] });
assert.equal($('taskList').children.length, 0, 'late task_result from other machine ignored');
sendJSON({ action: 'service_result', machine_id: 'm1', request_id: lateSvcReq.request_id, ok: true, services: [{ name: 'StaleSvc', status: 'Running' }] });
assert.equal($('serviceList').children.length, 0, 'late service_result from other machine ignored');
sendJSON({ action: 'file_result', machine_id: 'm1', transfer_id: 'other-f', ok: true, path: 'C:\\other', bytes: 1 });
assert.equal($('fileStatus').textContent, '', 'other machine file_result does not overwrite selected panel');

// Unload closes an open terminal cleanly.
$('termOpenBtn').click();
const unloadTerm = jsonSent('term_open').pop();
const termCloseBeforeUnload = jsonSent('term_close').length;
for (const fn of env.windowListeners.beforeunload || []) fn();
assert.equal(jsonSent('term_close').length, termCloseBeforeUnload + 1, 'beforeunload sends term_close');
assert.equal(jsonSent('term_close').pop().session_id, unloadTerm.session_id);
findMachineButton('alice@host-a').click();

// Deep link: ?machine=m2 selects m2 even when only registered (no audio helper).
const deepEnv = makeEnv('?machine=m2');
vm.runInNewContext(match[1] + '\nglobalThis.__state = state;', deepEnv.context);
const deepSocket = deepEnv.sockets[0];
deepSocket.onopen();
deepSocket.onmessage({ data: JSON.stringify({
  action: 'registered_machines',
  machines: [
    { machine_id: 'm1', hostname: 'host-a', username: 'alice' },
    { machine_id: 'm2', hostname: 'host-b', username: 'bob' },
  ],
}) });
assert.equal(deepEnv.context.__state.selectedId, 'm2', 'deep link selected m2');
assert.equal(deepEnv.byId.get('machineName').textContent, 'bob@host-b');
deepSocket.onmessage({ data: JSON.stringify({
  action: 'audio_machines',
  machines: [{ machine_id: 'm1', hostname: 'host-a', username: 'alice', online: true, sources: [] }],
}) });
assert.equal(deepEnv.context.__state.selectedId, 'm2', 'm2 stays selected after audio_machines');

function stateShotAttempts() {
  return env.context.__state.shotAttempts.size;
}

console.log('chat_page_test: all assertions passed');
