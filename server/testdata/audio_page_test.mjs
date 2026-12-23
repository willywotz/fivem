// Functional test for server/static/audio.html using a small DOM stub.
// Run: node server/testdata/audio_page_test.mjs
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
  remove() { if (this._parent) this._parent._children = this._parent._children.filter(c => c !== this); }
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
  };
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
  const fetch = async (url) => {
    if (String(url).startsWith('/v1/turn-credentials')) {
      return { ok: true, json: async () => ({ ice_servers: [
        { urls: ['stun:stun.example.org'] },
        { urls: ['turn:turn.example.org:3478'], username: 'u', credential: 'c' },
      ] }) };
    }
    return { ok: false, json: async () => ({}) };
  };
  const timers = [];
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
  return { byId, document, sent, sockets, context, timers };
}

const html = fs.readFileSync(new URL('../static/audio.html', import.meta.url), 'utf8');
assert.ok(html.includes('href="/chat"'), 'link to global chat page');
assert.ok(html.includes('2 Global audio source'), 'page 2 nav label');
assert.ok(html.includes('href="/wall"'), 'link to thumbnail wall page');
assert.ok(html.includes('3 Thumbnail wall'), 'page 3 nav label');
assert.ok(!html.includes('max-height: 240px'), 'source list has no overflow scrollbar');
assert.ok(html.indexOf('id="audioList"') < html.indexOf('id="stopAll"'), 'stop all follows the source list');

const env = makeEnv();
vm.runInNewContext(html.match(/<script>([\s\S]*)<\/script>/)[1] + '\nglobalThis.__state = state;', env.context);
const $ = id => env.byId.get(id);
const socket = env.sockets[0];
assert.ok(socket, 'websocket created');
assert.equal(socket.url, 'ws://chat.example/ws?b=true&page=audio');

socket.onopen();
assert.equal($('connectionStatus').textContent, 'Connected');
assert.ok(env.sent.some(m => m.data === JSON.stringify({ action: 'audio_list' })));
assert.equal($('stopAll').hidden, true, 'stop all hidden with no sources');

const sendJSON = obj => socket.onmessage({ data: JSON.stringify(obj) });
const jsonSent = action => env.sent
  .map(m => { try { return JSON.parse(m.data); } catch { return null; } })
  .filter(d => d && d.action === action);
sendJSON({
  action: 'audio_machines',
  machines: [
    { machine_id: 'm1', hostname: 'host-a', username: 'alice', online: true, sources: [
      { id: 'ep1', name: 'Mic', kind: 'input', is_default: true },
      { id: 'ep2', name: 'Speakers', kind: 'output', is_default: false },
    ] },
    { machine_id: 'm2', hostname: 'host-b', username: 'bob', online: false, sources: [
      { id: 'ep3', name: 'Cam Mic', kind: 'input', is_default: true },
    ] },
  ],
});

const groups = $('audioList').children;
assert.equal(groups.length, 2, 'one section per machine with sources');
assert.ok($('machineSummary').textContent.includes('2 machines'));
assert.ok($('machineSummary').textContent.includes('3 audio sources'));
assert.equal($('emptyNote').hidden, true);

const rowsOf = group => group.querySelectorAll('.source-item');
const aliceRows = rowsOf(groups[0]);
assert.equal(aliceRows.length, 2);
assert.ok(aliceRows[0].classList.contains('selected'), 'default source selected');
// Row 1 name, row 2 kind/default/button, row 3 player.
assert.equal(aliceRows[0].children[0].querySelector('.source-name').textContent, 'Mic');
const meta = aliceRows[0].children[1];
assert.equal(meta.querySelector('.source-kind').textContent, 'input');
assert.equal(meta.querySelector('.source-tag').textContent, 'default');
assert.equal(meta.querySelector('.source-listen').textContent, 'Listen');
assert.ok(aliceRows[0].children[2].classList.contains('source-player'));
assert.equal(aliceRows[0].children[2].hidden, true);
assert.equal(rowsOf(groups[1])[0].querySelector('.source-listen').disabled, true, 'offline machine listen disabled');

// Listen starts a session and shows the player in row 3.
const pcInstances = [];
let pcStats = new Map();
class FakePC {
  constructor(cfg) { this.cfg = cfg; this.connectionState = 'new'; pcInstances.push(this); }
  addTransceiver() {}
  async createOffer() { return { sdp: 'offer-sdp' }; }
  async setLocalDescription() {}
  async setRemoteDescription() { this.remoteDescription = true; }
  async addIceCandidate() {}
  close() { this.connectionState = 'closed'; }
  async getStats() { return pcStats; }
}
env.context.RTCPeerConnection = FakePC;
const ticks = async () => { await new Promise(r => setImmediate(r)); await new Promise(r => setImmediate(r)); };
const toggle = aliceRows[0].querySelector('.source-listen');
toggle.click();
await ticks();
await ticks();
const offer = env.sent.map(m => { try { return JSON.parse(m.data); } catch { return null; } }).find(d => d && d.action === 'audio_offer');
assert.ok(offer, 'offer sent');
assert.equal(offer.machine_id, 'm1');
assert.equal(offer.source_id, 'ep1');
assert.equal(toggle.textContent, 'Stop');
assert.equal($('stopAll').hidden, false);
assert.equal($('stopAll').disabled, false);
const player = aliceRows[0].children[2];
assert.equal(player.hidden, false);
assert.equal(player.querySelectorAll('audio').length, 1, 'audio tag in row 3');

const pc = pcInstances[0];
sendJSON({ action: 'audio_answer', session_id: offer.session_id, sdp: 'answer-sdp' });
await ticks();
assert.equal(pc.remoteDescription, true);
pcStats = new Map([
  ['l1', { id: 'l1', type: 'local-candidate', candidateType: 'relay' }],
  ['r1', { id: 'r1', type: 'remote-candidate', candidateType: 'host' }],
  ['p1', { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'l1', remoteCandidateId: 'r1' }],
]);
pc.connectionState = 'connected';
pc.onconnectionstatechange();
await ticks();
assert.equal(aliceRows[0].querySelector('.mode-badge').textContent, 'relay', 'relay mode shown');
await ticks();
await ticks();

// A relayed source tries a direct-only connection in the background.
const upgradeOffer = jsonSent('audio_offer').pop();
assert.equal(upgradeOffer.direct, true, 'direct upgrade offer');
assert.notEqual(upgradeOffer.session_id, offer.session_id);
assert.ok(pc.cfg.iceServers.some(s => (s.urls || []).some(u => /^turns?:/i.test(u))), 'initial offer has TURN');
const upgradePC = pcInstances[pcInstances.length - 1];
assert.ok(upgradePC.cfg.iceServers.every(s => (s.urls || []).every(u => !/^turns?:/i.test(u))), 'no TURN in upgrade');
sendJSON({ action: 'audio_answer', session_id: upgradeOffer.session_id, sdp: 'direct-answer' });
await ticks();
assert.equal(upgradePC.remoteDescription, true, 'upgrade answer applied');
pcStats = new Map([
  ['l1', { id: 'l1', type: 'local-candidate', candidateType: 'host' }],
  ['r1', { id: 'r1', type: 'remote-candidate', candidateType: 'host' }],
  ['p1', { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'l1', remoteCandidateId: 'r1' }],
]);
upgradePC.connectionState = 'connected';
upgradePC.onconnectionstatechange();
await ticks();
await ticks();
assert.equal(aliceRows[0].querySelector('.mode-badge').textContent, 'direct', 'switches to direct');
assert.equal(aliceRows[0].children[2].querySelectorAll('audio').length, 1, 'one audio tag after switch');
assert.equal(pc.connectionState, 'closed', 'relayed pc closed');
assert.ok(env.context.__state.sessions.length === 1 && env.context.__state.sessions[0].id === upgradeOffer.session_id, 'direct session adopted');
assert.ok(jsonSent('audio_stop').some(m => m.session_id === offer.session_id), 'relayed session stopped');

// Second source gets its own independent toggle and row 3.
const speakersToggle = aliceRows[1].querySelector('.source-listen');
speakersToggle.click();
await ticks();
await ticks();
assert.equal(speakersToggle.textContent, 'Stop');
assert.equal(aliceRows[1].children[2].querySelectorAll('audio').length, 1);

// Stop all stops both sessions.
$('stopAll').click();
assert.equal(aliceRows[0].children[2].hidden, true);
assert.equal(aliceRows[1].children[2].hidden, true);
assert.equal($('stopAll').disabled, true);
const stopCount = jsonSent('audio_stop').length;
assert.equal(stopCount, 3, 'one stop for the switch and two for stop all');

// Failure on a single source keeps row 3 error state and allows retry.
toggle.click();
await ticks();
await ticks();
const offer2 = env.sent.map(m => { try { return JSON.parse(m.data); } catch { return null; } }).filter(d => d && d.action === 'audio_offer').pop();
sendJSON({ action: 'audio_error', session_id: offer2.session_id, message: 'helper disconnected' });
assert.ok(aliceRows[0].querySelector('.source-state').textContent.includes('helper disconnected'));
assert.equal(toggle.textContent, 'Listen', 'retry available after failure');
toggle.click();
assert.equal(toggle.textContent, 'Stop', 'retry starts a new session');
await ticks();
await ticks();

// A failed background direct attempt leaves the relayed session playing.
const retryOffer = jsonSent('audio_offer').pop();
const retryPC = pcInstances[pcInstances.length - 1];
sendJSON({ action: 'audio_answer', session_id: retryOffer.session_id, sdp: 'retry-answer' });
await ticks();
pcStats = new Map([
  ['l1', { id: 'l1', type: 'local-candidate', candidateType: 'relay' }],
  ['r1', { id: 'r1', type: 'remote-candidate', candidateType: 'host' }],
  ['p1', { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'l1', remoteCandidateId: 'r1' }],
]);
retryPC.connectionState = 'connected';
retryPC.onconnectionstatechange();
await ticks();
await ticks();
const failedOffer = jsonSent('audio_offer').pop();
assert.equal(failedOffer.direct, true, 'retry also tries direct');
const failedPC = pcInstances[pcInstances.length - 1];
const failedTimer = env.timers.filter(t => !t.interval && t.ms === 4000).pop();
assert.ok(failedTimer, 'direct upgrade timer armed');
failedTimer.fn();
assert.equal(failedPC.connectionState, 'closed', 'failed upgrade closed');
assert.ok(jsonSent('audio_stop').some(m => m.session_id === failedOffer.session_id), 'failed upgrade stopped');
assert.equal(aliceRows[0].querySelector('.mode-badge').textContent, 'relay', 'relay mode kept');
assert.equal(aliceRows[0].children[2].querySelectorAll('audio').length, 1, 'relay audio kept');
assert.ok(env.context.__state.sessions.some(s => s.id === retryOffer.session_id && !s.ended), 'relay session still live');
assert.equal(env.context.__state.audioUpgrades.size, 0, 'upgrade removed');

console.log('audio_page_test: all assertions passed');
