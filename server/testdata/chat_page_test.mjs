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

function makeEnv() {
  const byId = new Map();
  const document = {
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
  const timers = [];
  const windowObj = {
    localStorage,
    location: { protocol: 'http:', host: 'chat.example', search: '' },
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
    URL: { createObjectURL: () => 'blob:fake-' + Math.random().toString(16).slice(2), revokeObjectURL: () => {} },
    Blob: globalThis.Blob,
    atob: globalThis.atob,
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
  return { byId, document, localStorage, sent, sockets, fetchCalls, context, windowObj, timers, windowListeners };
}

const html = fs.readFileSync(new URL('../static/index.html', import.meta.url), 'utf8');
assert.ok(html.includes('aria-label="Send message"'), 'send button has aria-label for mobile');
assert.ok(html.includes('href="/audio"'), 'link to global audio source page');
assert.ok(html.includes('1 Global chat'), 'page 1 nav label');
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

// Legacy JSON screenshot payload from an older agent still renders.
sendJSON({
  action: 'screenshot', machine_id: 'm1', hostname: 'host-a', username: 'alice',
  data: [{ display_index: 0, display_bounds: { x: 0, y: 0, w: 1920, h: 1080 }, image: 'data:image/jpeg;base64,/9j/4AAQ' }],
});
assert.equal(shotCards().length, 2, 'legacy screenshot row rendered');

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

function stateShotAttempts() {
  return env.context.__state.shotAttempts.size;
}

console.log('chat_page_test: all assertions passed');
