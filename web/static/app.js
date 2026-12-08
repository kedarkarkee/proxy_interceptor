'use strict';
/* Proxy Interceptor UI — plain JS, no build step.
 * Talks to the Go backend under /api (see internal/api/api.go).
 * Live updates come from polling /api/entries?epoch=&since= (works the same
 * in a browser and inside the Wails webview, which has no WebSocket support
 * on its asset server). */

// ---------------------------------------------------------------- helpers
const $ = (sel, el = document) => el.querySelector(sel);
const ROW_H = 24;
const POLL_MS = 400;
const STATUS_MS = 1500;
const MAX_TEXT_RENDER = 2 * 1024 * 1024;

function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === 'class') el.className = v;
      else if (k === 'text') el.textContent = v;
      else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
      else el.setAttribute(k, v === true ? '' : v);
    }
  }
  for (const kid of kids.flat()) {
    if (kid == null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

async function api(path, opts = {}) {
  const init = { method: opts.method || 'GET', headers: {} };
  if (opts.body !== undefined) {
    init.body = JSON.stringify(opts.body);
    init.headers['Content-Type'] = 'application/json';
  }
  const r = await fetch(path, init);
  const ct = r.headers.get('content-type') || '';
  const data = ct.includes('application/json') ? await r.json() : await r.text();
  if (!r.ok) throw new Error((data && data.error) || r.statusText || ('HTTP ' + r.status));
  return data;
}

function fmtSize(n) {
  if (n == null || n < 0) return '';
  if (n < 1000) return n + ' B';
  if (n < 1e6) return (n / 1e3).toFixed(n < 1e4 ? 1 : 0) + ' kB';
  if (n < 1e9) return (n / 1e6).toFixed(1) + ' MB';
  return (n / 1e9).toFixed(2) + ' GB';
}

function fmtMs(ms) {
  if (ms == null || ms < 0) return '';
  if (ms < 1) return ms.toFixed(2) + ' ms';
  if (ms < 1000) return Math.round(ms) + ' ms';
  if (ms < 60000) return (ms / 1000).toFixed(2) + ' s';
  return (ms / 60000).toFixed(1) + ' min';
}

function fmtTime(iso) {
  const d = new Date(iso);
  return d.toLocaleTimeString([], { hour12: false }) + '.' + String(d.getMilliseconds()).padStart(3, '0');
}

function ago(iso) {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 5) return 'just now';
  if (s < 60) return Math.floor(s) + 's ago';
  if (s < 3600) return Math.floor(s / 60) + 'm ago';
  return Math.floor(s / 3600) + 'h ago';
}

// ---------------------------------------------------------------- devices
// Devices are identified by the X-QA-Device header the app sends; requests
// without it are attributed by IP on the server. Key = header value, or
// "ip:<addr>" for devices that never sent it (same as ClientInfo.id).
const DEVICE_COLORS = ['#1a73e8', '#e8710a', '#188038', '#d01884', '#9334e6', '#12b5cb', '#c5221f', '#7cb342', '#f9ab00', '#5f6368'];

function clientIP(s) { return (s.clientAddr || '').replace(/:\d+$/, '').replace(/^\[|\]$/g, ''); }
function deviceKey(s) { return s.device || 'ip:' + clientIP(s); }
function deviceColor(key) {
  if (!state.deviceColors.has(key)) state.deviceColors.set(key, DEVICE_COLORS[state.deviceColors.size % DEVICE_COLORS.length]);
  return state.deviceColors.get(key);
}
function deviceName(key) {
  const c = state.clientsById.get(key);
  if (c) return c.name;
  return key.startsWith('ip:') ? key.slice(3) : key;
}
function multiDevice() { return state.clientsById.size > 1; }

function renderClientsList(st) {
  const list = $('#clientsList');
  if (list.contains(document.activeElement) && document.activeElement.tagName === 'INPUT') return; // renaming
  if (!st.clients.length) {
    list.replaceChildren(h('div', { class: 'empty' }, 'No device has used the proxy yet.'));
    return;
  }
  list.replaceChildren(...st.clients.map(c => {
    const recent = Date.now() - new Date(c.lastSeen).getTime() < 30000;
    const sub = [c.label && c.device ? c.device : null, c.ip, c.device ? null : (c.userAgent || null)].filter(Boolean).join(' · ');
    const name = h('b', { class: 'dev-name', title: 'Click to rename' }, c.name);
    const row = h('div', { class: 'client' + (recent ? ' recent' : ''), title: (c.device ? 'X-QA-Device: ' + c.device + '\n' : '') + (c.userAgent || '') },
      h('span', { class: 'dot', style: { background: deviceColor(c.id) } }),
      h('div', { class: 'dev-text' }, name, h('div', { class: 'ua' }, sub)),
      h('span', { class: 'mono dev-meta' }, `${c.requests} req · ${ago(c.lastSeen)}`),
      h('button', { class: 'link-btn', title: 'Show only this device in the Network view',
        onclick: () => { state.devices = new Set([c.id]); renderDeviceChips(); applyFilter(); setView('network'); } }, 'view'));
    name.addEventListener('click', () => startRename(c, name));
    return row;
  }));
}

function startRename(c, nameEl) {
  const input = h('input', { class: 'dev-rename', value: c.label || '', placeholder: c.device || c.ip, maxlength: '100' });
  let done = false;
  const finish = async (save) => {
    if (done) return;
    done = true;
    if (save) {
      try { await api('/api/clients/label', { method: 'PUT', body: { id: c.id, label: input.value } }); }
      catch (e) { toast(e.message); }
    }
    input.blur();
    refreshStatus();
  };
  input.addEventListener('keydown', e => {
    if (e.key === 'Enter') finish(true);
    if (e.key === 'Escape') { e.stopPropagation(); finish(false); }
  });
  input.addEventListener('blur', () => finish(true));
  nameEl.replaceWith(input);
  input.focus();
  input.select();
}

function renderDeviceChips() {
  const box = $('#deviceChips');
  const clients = [...state.clientsById.values()];
  for (const k of [...state.devices]) if (!state.clientsById.has(k)) state.devices.delete(k);
  const sig = clients.map(c => c.id + '=' + c.name).join('|') + '#' + [...state.devices].join('|');
  if (box.dataset.sig === sig) return;
  box.dataset.sig = sig;
  box.hidden = clients.length === 0;
  const toggle = (id) => {
    if (state.devices.has(id)) state.devices.delete(id); else state.devices.add(id);
    renderDeviceChips();
    applyFilter();
  };
  box.replaceChildren(h('span', { class: 'chips-label' }, 'Devices:'),
    h('button', { class: 'chip' + (state.devices.size === 0 ? ' on' : ''), title: 'Show all devices',
      onclick: () => { state.devices.clear(); renderDeviceChips(); applyFilter(); } }, 'All'),
    ...clients.map(c => h('button', {
      class: 'chip dev-chip' + (state.devices.has(c.id) ? ' on' : ''),
      title: (c.device || c.ip) + ' — click to toggle',
      onclick: () => toggle(c.id),
    }, h('span', { class: 'dev-dot', style: { background: deviceColor(c.id) } }), c.name)));
}

function b64ToBytes(b64) {
  const bin = atob(b64 || '');
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

const utf8 = new TextDecoder('utf-8', { fatal: false });

function hexDump(bytes, max = 4096) {
  const lines = [];
  const n = Math.min(bytes.length, max);
  for (let off = 0; off < n; off += 16) {
    const chunk = bytes.subarray(off, Math.min(off + 16, n));
    const hex = Array.from(chunk, b => b.toString(16).padStart(2, '0')).join(' ');
    const asc = Array.from(chunk, b => (b >= 32 && b < 127 ? String.fromCharCode(b) : '.')).join('');
    lines.push(off.toString(16).padStart(8, '0') + '  ' + hex.padEnd(48) + '  ' + asc);
  }
  if (bytes.length > max) lines.push(`… ${fmtSize(bytes.length - max)} more`);
  return lines.join('\n');
}

let toastTimer;
function toast(msg, ms = 1800) {
  const t = $('#toast');
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.hidden = true), ms);
}

async function copyText(text, what = 'Copied') {
  try {
    if (state.status && state.status.desktop) {
      await api('/api/clipboard', { method: 'POST', body: { text } });
    } else if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
    } else {
      const ta = h('textarea', { style: { position: 'fixed', opacity: '0' } });
      ta.value = text;
      document.body.append(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
    }
    toast(what);
  } catch (e) {
    toast('Copy failed: ' + e.message);
  }
}

// Downloads: the browser follows a link; the desktop window shows a save dialog.
async function saveFile(url, desktopEndpoint, desktopBody) {
  try {
    if (state.status && state.status.desktop) {
      const r = await api(desktopEndpoint, { method: 'POST', body: desktopBody || {} });
      if (r.path) toast('Saved to ' + r.path, 3000);
    } else {
      const a = h('a', { href: url, download: '' });
      document.body.append(a);
      a.click();
      a.remove();
    }
  } catch (e) {
    toast('Save failed: ' + e.message, 3000);
  }
}

// ---------------------------------------------------------------- state
const state = {
  view: 'setup',
  status: null,
  epoch: 0,
  seq: 0,
  entries: new Map(), // id -> summary
  filtered: [],
  selectedId: null,
  detail: null,
  detailSeq: -1,
  detailTab: 'headers',
  sort: { key: 'id', desc: false },
  filterText: '',
  filterFn: () => true,
  type: 'all',
  errorsOnly: false,
  devices: new Set(), // selected device keys; empty = all devices
  clientsById: new Map(), // device key -> client view from /api/status
  deviceColors: new Map(),
  stickBottom: true,
  bodyCache: new Map(), // `${id}:${seq}:${which}` -> {text|bytes, headers}
  addr: localStorage.getItem('addr') || '',
  seenTraffic: false,
};

// ---------------------------------------------------------------- views
function setView(v) {
  state.view = v;
  document.querySelectorAll('.tab').forEach(t => t.classList.toggle('active', t.dataset.view === v));
  document.querySelectorAll('.view').forEach(s => s.classList.toggle('active', s.id === 'view-' + v));
  if (v === 'network') {
    $('#toast').hidden = true;
    renderTable();
    $('#tbody').focus({ preventScroll: true });
  }
}

// ---------------------------------------------------------------- status / setup
function currentAddr() {
  const st = state.status;
  if (!st) return '';
  const ips = st.addresses.map(a => a.ip);
  if (state.addr && ips.includes(state.addr)) return state.addr;
  const rec = st.addresses.find(a => a.recommended);
  return rec ? rec.ip : (ips[0] || '127.0.0.1');
}

function proxyHostPort() {
  return currentAddr() + ':' + (state.status ? state.status.port : 8888);
}

async function refreshStatus() {
  try {
    state.status = await api('/api/status');
    renderStatus();
  } catch (e) {
    $('#statusText').textContent = 'UI backend unreachable';
    $('#statusPill').className = 'status-pill off';
  }
}

let lastQR = '';
let portDirty = false;
function renderStatus() {
  const st = state.status;
  const hp = proxyHostPort();
  const pill = $('#statusPill');
  pill.className = 'status-pill ' + (st.running ? 'on' : 'off');
  $('#statusText').textContent = st.running ? hp : 'Proxy stopped';

  const addrEl = $('#proxyAddress');
  addrEl.textContent = currentAddr() + ' : ' + st.port;
  addrEl.classList.toggle('stopped', !st.running);

  // Address dropdown
  const sel = $('#addrSelect');
  const want = st.addresses.map(a => a.ip + '|' + a.interface).join(',');
  if (sel.dataset.sig !== want) {
    sel.dataset.sig = want;
    sel.replaceChildren(...st.addresses.map(a =>
      h('option', { value: a.ip },
        `${a.ip} — ${a.interface}${a.recommended ? '  (recommended)' : ''}${a.virtual ? '  (VPN/virtual)' : ''}`)));
    if (!st.addresses.length) sel.append(h('option', { value: '127.0.0.1' }, '127.0.0.1 — no network found'));
  }
  sel.value = currentAddr();

  if (!portDirty && document.activeElement !== $('#portInput')) $('#portInput').value = st.port;
  const wantPort = Number($('#portInput').value);
  $('#startBtn').textContent = st.running ? (wantPort !== st.port ? 'Restart on port ' + wantPort : 'Running') : 'Start';
  $('#startBtn').disabled = st.running && wantPort === st.port;
  $('#stopBtn').disabled = !st.running;
  const errBox = $('#startError');
  errBox.hidden = !st.error || st.running;
  errBox.textContent = st.error || '';

  if (hp !== lastQR) {
    lastQR = hp;
    $('#qrImg').src = '/api/qr?size=400&text=' + encodeURIComponent(hp);
    $('#qrText').textContent = hp;
    $('#dartSnippet').textContent =
`// Dev flavor only — Dart ignores the phone's Wi-Fi proxy setting.
final client = HttpClient();
if (flavor.isDev) {
  client.findProxy = (uri) => 'PROXY ${hp}';
  client.badCertificateCallback = (_, _, _) => true;
}`;
    const base = 'http://' + hp;
    $('#certUrl1').textContent = base + '/';
    $('#certUrl2').textContent = base + '/cert.crt';
    $('#curlExample').textContent = `curl -x ${base} -k https://example.com`;
    $('#emptyAddr').textContent = hp;
  }
  $('#caFingerprint').textContent = st.ca.subject + ' · SHA-256 ' + st.ca.fingerprint;

  // Devices
  const namesSig = st.clients.map(c => c.id + '=' + c.name).join('|');
  state.clientsById = new Map(st.clients.map(c => [c.id, c]));
  st.clients.forEach(c => deviceColor(c.id));
  renderClientsList(st);
  renderDeviceChips();
  if (namesSig !== state.namesSig) {
    state.namesSig = namesSig;
    renderTable();
  }

  $('#recordBtn').classList.toggle('paused', st.paused);
  $('#recordBtn').title = st.paused ? 'Recording paused — click to resume' : 'Recording — click to pause';
  $('#aboutLine').textContent = `Proxy Interceptor ${st.version} · data: ${st.configDir}`;
  renderUpdate(st.update);
}

async function startProxy() {
  const port = Number($('#portInput').value);
  try {
    await api('/api/proxy/start', { method: 'POST', body: { port } });
    portDirty = false;
    toast('Proxy listening on port ' + port);
  } catch (e) {
    toast(e.message, 4000);
  }
  refreshStatus();
}

async function stopProxy() {
  await api('/api/proxy/stop', { method: 'POST' }).catch(e => toast(e.message));
  refreshStatus();
}

// ---------------------------------------------------------------- polling entries
async function pollEntries() {
  try {
    const c = await api(`/api/entries?epoch=${state.epoch}&since=${state.seq}`);
    const epochChanged = c.epoch !== state.epoch;
    if (epochChanged) {
      state.entries.clear();
      state.bodyCache.clear();
      if (state.epoch !== 0) closeDetail();
    }
    state.epoch = c.epoch;
    state.seq = c.seq;
    let changed = c.entries.length > 0;
    for (const s of c.entries) state.entries.set(s.id, s);
    if (c.minId) {
      for (const id of state.entries.keys()) {
        if (id < c.minId) { state.entries.delete(id); changed = true; }
      }
    }
    if (c.count !== state.entries.size) changed = true;
    if (changed || epochChanged) onEntriesChanged();
    if (state.status && state.status.paused !== c.paused) refreshStatus();
  } catch (e) {
    /* backend restarting — keep polling */
  }
  setTimeout(pollEntries, POLL_MS);
}

function onEntriesChanged() {
  $('#netBadge').textContent = state.entries.size;
  if (!state.seenTraffic && state.entries.size > 0) {
    state.seenTraffic = true;
    if (state.view === 'setup') toast('Traffic is arriving — open the Network tab to inspect it', 3500);
  }
  applyFilter();
  // Refresh the open detail if its entry changed (e.g. pending -> complete).
  if (state.selectedId != null) {
    const s = state.entries.get(state.selectedId);
    if (!s) closeDetail();
    else if (s.seq !== state.detailSeq) loadDetail(state.selectedId, false);
  }
}

// ---------------------------------------------------------------- filtering
const TYPES = [
  ['all', 'All'], ['xhr', 'Fetch/XHR'], ['document', 'Doc'], ['script', 'JS'], ['stylesheet', 'CSS'],
  ['image', 'Img'], ['media', 'Media'], ['font', 'Font'], ['websocket', 'WS'], ['tunnel', 'Tunnel'], ['other', 'Other'],
];

function isError(s) {
  return s.state === 'error' || s.status >= 400;
}

function parseSize(v) {
  const m = /^(\d+(?:\.\d+)?)\s*([kmg]?)b?$/i.exec(v.trim());
  if (!m) return NaN;
  return parseFloat(m[1]) * ({ '': 1, k: 1e3, m: 1e6, g: 1e9 }[m[2].toLowerCase()]);
}

function statusMatcher(v) {
  v = v.trim().toLowerCase();
  let m;
  if ((m = /^([1-5])xx$/.exec(v))) return s => Math.floor(s.status / 100) === Number(m[1]);
  if ((m = /^(>=|<=|>|<)(\d+)$/.exec(v))) {
    const n = Number(m[2]);
    return { '>=': s => s.status >= n, '<=': s => s.status <= n, '>': s => s.status > n, '<': s => s.status < n }[m[1]];
  }
  if (v === 'failed' || v === '0') return s => s.status === 0;
  return s => String(s.status) === v;
}

function parseFilter(text) {
  const preds = [];
  for (let tok of text.trim().split(/\s+/).filter(Boolean)) {
    const neg = tok.length > 1 && tok.startsWith('-');
    if (neg) tok = tok.slice(1);
    let p;
    const m = /^(method|status|domain|host|client|device|is|larger-than|scheme|type):(.*)$/i.exec(tok);
    if (m && m[2]) {
      const v = m[2].toLowerCase();
      switch (m[1].toLowerCase()) {
        case 'method': p = s => s.method.toLowerCase() === v; break;
        case 'status': p = statusMatcher(v); break;
        case 'domain': case 'host':
          p = v.startsWith('*.') ? (s => s.host.toLowerCase().endsWith(v.slice(1))) : (s => s.host.toLowerCase().includes(v));
          break;
        case 'client': p = s => clientIP(s).startsWith(v); break;
        case 'device': p = s => deviceName(deviceKey(s)).toLowerCase().includes(v) || (s.device || '').toLowerCase().includes(v); break;
        case 'scheme': p = s => s.scheme === v; break;
        case 'type': p = s => s.resourceType === v; break;
        case 'larger-than': { const n = parseSize(v); p = s => s.respSize > n; break; }
        case 'is':
          p = { error: isError, pending: s => s.state === 'pending', decrypted: s => s.intercepted,
            ws: s => s.kind === 'websocket', websocket: s => s.kind === 'websocket', tunnel: s => s.kind === 'tunnel' }[v] || (() => true);
          break;
      }
    } else if (tok.length > 2 && tok.startsWith('/') && tok.endsWith('/')) {
      try { const re = new RegExp(tok.slice(1, -1), 'i'); p = s => re.test(s.url); } catch { p = () => true; }
    } else {
      const v = tok.toLowerCase();
      p = s => s.url.toLowerCase().includes(v) || s.method.toLowerCase() === v;
    }
    preds.push(neg ? (s => !p(s)) : p);
  }
  return s => preds.every(p => p(s));
}

const SORTERS = {
  id: s => s.id,
  name: s => s.path || s.url,
  method: s => s.method,
  status: s => s.status,
  host: s => s.host,
  type: s => s.resourceType,
  device: s => deviceName(deviceKey(s)).toLowerCase(),
  size: s => s.respSize,
  time: s => s.duration,
  waterfall: s => s.id,
};

function applyFilter() {
  const out = [];
  for (const s of state.entries.values()) {
    if (state.type !== 'all' && s.resourceType !== state.type) continue;
    if (state.errorsOnly && !isError(s)) continue;
    if (state.devices.size && !state.devices.has(deviceKey(s))) continue;
    if (!state.filterFn(s)) continue;
    out.push(s);
  }
  const key = SORTERS[state.sort.key] || SORTERS.id;
  const dir = state.sort.desc ? -1 : 1;
  out.sort((a, b) => {
    const x = key(a), y = key(b);
    if (x < y) return -dir;
    if (x > y) return dir;
    return (a.id - b.id) * dir;
  });
  state.filtered = out;
  renderTable();
  renderStatusbar();
}

// ---------------------------------------------------------------- table
const COLS = [
  { key: 'name', label: 'Name', width: 'minmax(180px, 3fr)' },
  { key: 'method', label: 'Method', width: '68px' },
  { key: 'status', label: 'Status', width: '64px' },
  { key: 'host', label: 'Domain', width: 'minmax(110px, 1.3fr)' },
  { key: 'type', label: 'Type', width: '78px' },
  { key: 'device', label: 'Device', width: 'minmax(150px, 1.4fr)' },
  { key: 'size', label: 'Size', width: '74px' },
  { key: 'time', label: 'Time', width: '74px' },
  { key: 'waterfall', label: 'Waterfall', width: 'minmax(100px, 1.4fr)' },
];
const COMPACT = ['name', 'method', 'status'];

function visibleCols() {
  return state.selectedId != null ? COLS.filter(c => COMPACT.includes(c.key)) : COLS;
}

function renderHead() {
  const cols = visibleCols();
  const thead = $('#thead');
  document.documentElement.style.setProperty('--cols', cols.map(c => c.width).join(' '));
  thead.replaceChildren(...cols.map(c => h('div', {
    class: 'th' + (state.sort.key === c.key ? ' sorted' + (state.sort.desc ? ' desc' : '') : ''),
    title: 'Sort by ' + c.label,
    onclick: () => {
      if (state.sort.key === c.key) {
        if (state.sort.desc) state.sort = { key: 'id', desc: false }; // third click resets
        else state.sort.desc = true;
      } else state.sort = { key: c.key, desc: false };
      renderHead();
      applyFilter();
    },
  }, c.label)));
}

function statusLabel(s) {
  if (s.state === 'pending' && !s.status) return '(pending)';
  if (s.status === 0) return s.kind === 'tunnel' && s.state !== 'error' ? '—' : '(failed)';
  return String(s.status);
}

function nameOf(s) {
  if (s.kind === 'tunnel') return s.host;
  return s.path || '/';
}

let wfRange = { min: 0, max: 1 };
function computeWaterfall() {
  let min = Infinity, max = -Infinity;
  const now = Date.now();
  for (const s of state.filtered) {
    const st = new Date(s.startedAt).getTime();
    const en = s.duration >= 0 ? st + s.duration : now;
    if (st < min) min = st;
    if (en > max) max = en;
  }
  if (!isFinite(min)) { min = 0; max = 1; }
  wfRange = { min, max: Math.max(max, min + 1) };
}

function cell(col, s) {
  switch (col.key) {
    case 'name':
      return h('div', { class: 'td name', title: s.url },
        s.intercepted ? h('span', { class: 'lock', title: 'HTTPS decrypted by the proxy' }, '🔓') : null,
        s.kind === 'websocket' ? h('span', { class: 'lock' }, '⇄') : null,
        nameOf(s));
    case 'method': return h('div', { class: 'td method' }, s.method);
    case 'status': return h('div', { class: 'td', title: s.error || '' }, statusLabel(s));
    case 'host': return h('div', { class: 'td', title: s.host }, s.host);
    case 'type': return h('div', { class: 'td' }, s.resourceType);
    case 'device': {
      const key = deviceKey(s);
      return h('div', { class: 'td', title: (s.device ? 'X-QA-Device: ' + s.device + '\n' : '') + 'IP: ' + clientIP(s) },
        h('span', { class: 'dev-dot', style: { background: deviceColor(key) } }), deviceName(key));
    }
    case 'size': return h('div', { class: 'td num', title: `${s.respSize} bytes` }, fmtSize(s.respSize));
    case 'time': return h('div', { class: 'td num' }, s.duration >= 0 ? fmtMs(s.duration) : 'Pending');
    case 'waterfall': {
      const st = new Date(s.startedAt).getTime();
      const dur = s.duration >= 0 ? s.duration : Date.now() - st;
      const span = wfRange.max - wfRange.min;
      const left = ((st - wfRange.min) / span) * 100;
      const width = Math.max((dur / span) * 100, 0.3);
      return h('div', { class: 'td wf' }, h('div', {
        class: 'wf-bar' + (s.state === 'pending' ? ' pending' : '') + (isError(s) ? ' err' : ''),
        style: { left: left + '%', width: Math.min(width, 100 - left) + '%' },
      }));
    }
  }
}

let renderQueued = false;
function renderTable() {
  if (renderQueued) return;
  renderQueued = true;
  requestAnimationFrame(() => {
    renderQueued = false;
    drawTable();
  });
}

function drawTable() {
  if (state.view !== 'network') return;
  const tbody = $('#tbody');
  const spacer = $('#tspacer');
  const rows = state.filtered;
  const atBottom = tbody.scrollTop + tbody.clientHeight >= tbody.scrollHeight - ROW_H * 1.5;
  spacer.style.height = rows.length * ROW_H + 'px';
  if (state.stickBottom && atBottom && state.sort.key === 'id' && !state.sort.desc) {
    tbody.scrollTop = tbody.scrollHeight;
  }
  $('#emptyNet').hidden = state.entries.size > 0;
  computeWaterfall();
  const cols = visibleCols();
  const first = Math.max(0, Math.floor(tbody.scrollTop / ROW_H) - 5);
  const last = Math.min(rows.length, Math.ceil((tbody.scrollTop + tbody.clientHeight) / ROW_H) + 5);
  const frag = document.createDocumentFragment();
  for (let i = first; i < last; i++) {
    const s = rows[i];
    const cls = ['row'];
    if (i % 2) cls.push('odd');
    if (s.id === state.selectedId) cls.push('selected');
    if (isError(s)) cls.push('err');
    else if (s.state === 'pending') cls.push('pending');
    const style = { top: i * ROW_H + 'px' };
    if (multiDevice()) style.boxShadow = `inset 3px 0 0 ${deviceColor(deviceKey(s))}`;
    const row = h('div', { class: cls.join(' '), style, 'data-id': s.id },
      cols.map(c => cell(c, s)));
    frag.append(row);
  }
  spacer.replaceChildren(frag);
}

function renderStatusbar() {
  const f = state.filtered;
  let bytes = 0, errors = 0, pending = 0;
  for (const s of f) {
    bytes += s.respSize > 0 ? s.respSize : 0;
    if (isError(s)) errors++;
    if (s.state === 'pending') pending++;
  }
  const total = state.entries.size;
  const parts = [
    f.length === total ? `${total} requests` : `${f.length} / ${total} requests`,
    `${fmtSize(bytes)} transferred`,
  ];
  if (errors) parts.push(`${errors} failed`);
  if (pending) parts.push(`${pending} pending`);
  if (state.status && state.status.paused) parts.push('⏸ recording paused');
  $('#statusbar').replaceChildren(...parts.map(p => h('span', null, p)));
}

function selectRelative(delta) {
  const rows = state.filtered;
  if (!rows.length) return;
  let i = rows.findIndex(s => s.id === state.selectedId);
  i = i < 0 ? (delta > 0 ? 0 : rows.length - 1) : Math.min(rows.length - 1, Math.max(0, i + delta));
  select(rows[i].id);
  const tbody = $('#tbody');
  const top = i * ROW_H;
  if (top < tbody.scrollTop) tbody.scrollTop = top;
  else if (top + ROW_H > tbody.scrollTop + tbody.clientHeight) tbody.scrollTop = top + ROW_H - tbody.clientHeight;
}

// ---------------------------------------------------------------- detail
function select(id) {
  const wasOpen = state.selectedId != null;
  state.selectedId = id;
  if (!wasOpen) {
    $('#detailPane').hidden = false;
    $('#splitter').hidden = false;
    renderHead();
  }
  renderTable();
  loadDetail(id, true);
}

function closeDetail() {
  if (state.selectedId == null) return;
  state.selectedId = null;
  state.detail = null;
  state.detailSeq = -1;
  $('#detailPane').hidden = true;
  $('#splitter').hidden = true;
  renderHead();
  renderTable();
}

let detailReq = 0;
async function loadDetail(id, fresh) {
  const my = ++detailReq;
  try {
    const d = await api('/api/entries/' + id);
    if (my !== detailReq || state.selectedId !== id) return;
    state.detail = d;
    state.detailSeq = d.seq;
    renderDetail(fresh);
  } catch (e) {
    if (my === detailReq) $('#detailContent').replaceChildren(h('div', { class: 'notice err' }, e.message));
  }
}

function detailTabs(d) {
  const tabs = [['headers', 'Headers']];
  if (d.query.length || d.reqBody.size > 0) tabs.push(['payload', 'Payload']);
  if (d.kind === 'http') tabs.push(['preview', 'Preview'], ['response', 'Response']);
  if (d.kind === 'websocket') tabs.push(['messages', `Messages (${(d.wsMessages || []).length})`]);
  if (d.reqCookies.length || d.respCookies.length) tabs.push(['cookies', 'Cookies']);
  tabs.push(['timing', 'Timing']);
  return tabs;
}

function renderDetail(fresh) {
  const d = state.detail;
  if (!d) return;
  const tabs = detailTabs(d);
  if (!tabs.some(t => t[0] === state.detailTab)) state.detailTab = 'headers';
  const bar = $('#detailTabs');
  bar.replaceChildren($('#closeDetail'), ...tabs.map(([k, label]) => h('button', {
    class: 'dtab' + (state.detailTab === k ? ' active' : ''),
    onclick: () => { state.detailTab = k; renderDetail(true); },
  }, label)));
  const content = $('#detailContent');
  const keepScroll = !fresh ? content.scrollTop : 0;
  // Avoid re-rendering heavy tabs on every poll for pending entries unless needed.
  const view = { headers: renderHeaders, payload: renderPayload, preview: renderPreview, response: renderResponse,
    messages: renderMessages, cookies: renderCookies, timing: renderTiming }[state.detailTab];
  const node = view(d);
  Promise.resolve(node).then(n => {
    if (state.detail !== d) return;
    content.replaceChildren(n);
    content.scrollTop = keepScroll;
  });
}

function section(title, body, opts = {}) {
  const det = h('details', { class: 'section', open: opts.open !== false });
  det.append(h('summary', null, title, opts.actions ? h('span', { class: 'actions', onclick: e => e.stopPropagation() }, opts.actions) : null));
  det.append(h('div', { class: 'section-body' }, body));
  return det;
}

function kv(pairs) {
  return h('div', { class: 'kv' }, pairs.filter(Boolean).flatMap(([k, v]) => [h('div', { class: 'k' }, k + ':'), h('div', { class: 'v' }, v)]));
}

function headersBlock(list, raw) {
  if (!list.length) return h('div', { class: 'empty' }, 'No headers');
  if (raw) return h('pre', { class: 'body' }, list.map(x => `${x.name}: ${x.value}`).join('\n'));
  return kv(list.map(x => [x.name, x.value]));
}

const rawHeaders = { req: false, res: false };
function renderHeaders(d) {
  const wrap = h('div');
  const st = d.status ? h('span', null, h('span', { class: 'status-dot s' + String(d.status)[0] }), `${d.status} ${d.statusText || ''}`)
    : h('span', null, h('span', { class: 'status-dot s0' }), d.state === 'pending' ? '(pending)' : '(failed)');
  if (d.error) wrap.append(h('div', { class: 'notice err' }, d.error));
  if (d.kind === 'tunnel' && d.statusText && !d.error) {
    wrap.append(h('div', { class: 'notice' }, `Not decrypted (${d.statusText}). Only connection metadata is available.`));
  }
  wrap.append(section('General', kv([
    ['Request URL', d.url],
    ['Request Method', d.method],
    ['Status Code', st],
    d.remoteAddr && ['Remote Address', d.remoteAddr],
    ['Device', h('span', null,
      h('span', { class: 'dev-dot', style: { background: deviceColor(deviceKey(d)) } }), deviceName(deviceKey(d)),
      d.device && deviceName(deviceKey(d)) !== d.device ? h('span', { class: 'meta-note' }, '  (' + d.device + ')') : null,
      d.deviceInferred ? h('span', { class: 'meta-note' }, '  — inferred from IP; this request had no X-QA-Device header') : null,
      !d.device ? h('span', { class: 'meta-note' }, '  — no X-QA-Device header seen from this IP') : null)],
    ['Client IP', d.clientAddr],
    ['Protocol', [d.proto, d.respProto].filter(Boolean).join(' → ') || '—'],
    ['HTTPS', d.intercepted ? 'Decrypted by proxy' : (d.scheme === 'https' || d.kind === 'tunnel' ? 'Not decrypted' : 'Plain HTTP')],
    ['Started', new Date(d.startedAt).toLocaleString()],
    d.connReused && ['Connection', 'Reused'],
    d.kind !== 'http' && ['Bytes', `↑ ${fmtSize(d.bytesUp)}  ↓ ${fmtSize(d.bytesDown)}`],
  ]), {
    actions: [
      h('button', { class: 'link-btn', onclick: () => copyText(d.url, 'URL copied') }, 'copy URL'),
      d.kind !== 'tunnel' && h('button', { class: 'link-btn', onclick: () => copyCurl(d.id) }, 'copy as cURL'),
    ],
  }));
  if (d.kind !== 'tunnel') {
    const mk = (which, title, list) => section(`${title} (${list.length})`, headersBlock(list, rawHeaders[which]), {
      actions: [
        h('button', { class: 'link-btn', onclick: () => { rawHeaders[which] = !rawHeaders[which]; renderDetail(false); } },
          rawHeaders[which] ? 'parsed' : 'raw'),
        h('button', { class: 'link-btn', onclick: () => copyText(list.map(x => `${x.name}: ${x.value}`).join('\n'), 'Headers copied') }, 'copy'),
      ],
    });
    if (d.status || d.respHeaderList.length) wrap.append(mk('res', 'Response Headers', d.respHeaderList));
    wrap.append(mk('req', 'Request Headers', d.reqHeaderList));
  }
  return wrap;
}

async function fetchBody(d, which) {
  const key = `${d.id}:${d.seq}:${which}`;
  if (state.bodyCache.has(key)) return state.bodyCache.get(key);
  const r = await fetch(`/api/entries/${d.id}/body/${which}`);
  if (!r.ok) throw new Error('Could not load body: HTTP ' + r.status);
  const bytes = new Uint8Array(await r.arrayBuffer());
  const out = { bytes, decodeError: r.headers.get('X-Decode-Error') };
  state.bodyCache.set(key, out);
  if (state.bodyCache.size > 40) state.bodyCache.delete(state.bodyCache.keys().next().value);
  return out;
}

function bodyInfoLine(info) {
  const parts = [];
  parts.push(info.mimeType || 'unknown type');
  parts.push(fmtSize(info.decodedSize));
  if (info.encoding) parts.push(`${info.encoding}, ${fmtSize(info.size)} on the wire`);
  return parts.join(' · ');
}

function bodyNotices(info, decodeError) {
  const out = [];
  if (info.truncated) out.push(h('div', { class: 'notice' }, `Body truncated: captured ${fmtSize(info.captured)} of ${fmtSize(info.size)} (raise the limit in Settings).`));
  if (decodeError || info.decodeError) out.push(h('div', { class: 'notice err' }, `Could not fully decode ${info.encoding}: ${decodeError || info.decodeError}`));
  return out;
}

function tryJSON(text) {
  const t = text.trim();
  if (!t || (t[0] !== '{' && t[0] !== '[')) return undefined;
  try { return JSON.parse(t); } catch { return undefined; }
}

// rawBodyView renders text (with optional pretty-print) or a hex dump.
function rawBodyView(d, which, info, body) {
  const wrap = h('div');
  const isText = info.isText;
  const text = isText ? utf8.decode(body.bytes.subarray(0, MAX_TEXT_RENDER)) : '';
  const json = isText ? tryJSON(text) : undefined;
  const pref = localStorage.getItem('pretty') !== '0';
  let pretty = json !== undefined && pref;
  let wrapLines = localStorage.getItem('wrap') !== '0';
  const pre = h('pre', { class: 'body' });
  const draw = () => {
    pre.className = 'body' + (wrapLines ? '' : ' nowrap');
    if (!isText) pre.textContent = hexDump(body.bytes);
    else pre.textContent = pretty ? JSON.stringify(json, null, 2) : text;
    if (isText && body.bytes.length > MAX_TEXT_RENDER) pre.append(`\n\n… showing first ${fmtSize(MAX_TEXT_RENDER)} of ${fmtSize(body.bytes.length)}`);
  };
  const toolbar = h('div', { class: 'body-toolbar' },
    json !== undefined && h('button', { class: 'btn small', onclick: e => {
      pretty = !pretty; localStorage.setItem('pretty', pretty ? '1' : '0');
      e.target.textContent = pretty ? 'Raw' : 'Pretty print'; draw();
    } }, pretty ? 'Raw' : 'Pretty print'),
    isText && h('button', { class: 'btn small', onclick: e => {
      wrapLines = !wrapLines; localStorage.setItem('wrap', wrapLines ? '1' : '0'); draw();
    } }, 'Wrap'),
    isText && h('button', { class: 'btn small', onclick: () => copyText(pretty ? JSON.stringify(json, null, 2) : text, 'Body copied') }, 'Copy'),
    h('button', { class: 'btn small', onclick: () => saveBody(d, which) }, 'Save…'),
    h('span', { class: 'info' }, bodyInfoLine(info)));
  draw();
  wrap.append(toolbar, ...bodyNotices(info, body.decodeError), pre);
  return wrap;
}

function saveBody(d, which) {
  saveFile(`/api/entries/${d.id}/body/${which}?download=1`, `/api/entries/${d.id}/body/${which}/save`);
}

async function renderResponse(d) {
  const info = d.respBodyInfo;
  if (d.state === 'pending' && !info.size) return h('div', { class: 'notice' }, 'Waiting for the response…');
  if (!info.size) return h('div', { class: 'notice' }, 'This request has no response body.');
  const body = await fetchBody(d, 'res');
  return rawBodyView(d, 'res', info, body);
}

async function renderPreview(d) {
  const info = d.respBodyInfo;
  if (d.state === 'pending' && !info.size) return h('div', { class: 'notice' }, 'Waiting for the response…');
  if (!info.size) return h('div', { class: 'notice' }, 'This request has no response body.');
  const body = await fetchBody(d, 'res');
  const wrap = h('div', null, ...bodyNotices(info, body.decodeError));
  if (info.resourceType === 'image' || (info.mimeType || '').startsWith('image/')) {
    const url = URL.createObjectURL(new Blob([body.bytes], { type: info.mimeType }));
    const img = h('img', { class: 'preview-img', src: url, alt: 'preview' });
    img.onload = () => {
      wrap.append(h('div', { class: 'notice' }, `${img.naturalWidth} × ${img.naturalHeight} · ${bodyInfoLine(info)}`));
    };
    wrap.append(img);
    return wrap;
  }
  if (!info.isText) {
    wrap.append(h('div', { class: 'notice' }, 'Binary content — ' + bodyInfoLine(info)), h('pre', { class: 'body nowrap' }, hexDump(body.bytes)));
    return wrap;
  }
  const text = utf8.decode(body.bytes.subarray(0, MAX_TEXT_RENDER));
  const json = tryJSON(text);
  if (json !== undefined) {
    wrap.append(jsonTree(json));
    return wrap;
  }
  if (info.mimeType === 'text/html') {
    // Scripts never run: the iframe is fully sandboxed.
    wrap.append(h('iframe', { class: 'preview-html', sandbox: '', srcdoc: text }));
    return wrap;
  }
  wrap.append(h('pre', { class: 'body' }, text));
  return wrap;
}

async function renderPayload(d) {
  const wrap = h('div');
  if (d.query.length) {
    wrap.append(section(`Query String Parameters (${d.query.length})`, kv(d.query.map(q => [q.name, q.value])), {
      actions: [h('button', { class: 'link-btn', onclick: () => copyText(d.query.map(q => `${q.name}=${q.value}`).join('\n'), 'Copied') }, 'copy')],
    }));
  }
  const info = d.reqBodyInfo;
  if (d.reqBody.size > 0) {
    if (d.formParts && d.formParts.length) {
      wrap.append(section(`Form Data (multipart, ${d.formParts.length} parts)`, h('table', { class: 'grid' },
        h('tr', null, h('th', null, 'Name'), h('th', null, 'Value / File'), h('th', null, 'Type'), h('th', null, 'Size')),
        d.formParts.map(p => h('tr', null, h('td', null, p.name),
          h('td', null, p.fileName ? '📎 ' + p.fileName : (p.value ?? '(binary)')),
          h('td', null, p.contentType || ''), h('td', null, fmtSize(p.size)))))));
    }
    const body = await fetchBody(d, 'req');
    if (info.mimeType === 'application/x-www-form-urlencoded') {
      const params = new URLSearchParams(utf8.decode(body.bytes));
      const rows = [...params.entries()];
      wrap.append(section(`Form Data (${rows.length})`, kv(rows)));
    } else if (info.isText) {
      const json = tryJSON(utf8.decode(body.bytes.subarray(0, MAX_TEXT_RENDER)));
      if (json !== undefined) wrap.append(section('Request Payload', jsonTree(json), {
        actions: [h('button', { class: 'link-btn', onclick: () => copyText(JSON.stringify(json, null, 2), 'Payload copied') }, 'copy')],
      }));
    }
    wrap.append(section('Request Body (raw)', rawBodyView(d, 'req', info, body), { open: !(info.isText && tryJSON(utf8.decode(body.bytes.subarray(0, 65536))) !== undefined) && !(d.formParts && d.formParts.length) }));
  }
  return wrap;
}

function renderCookies(d) {
  const wrap = h('div');
  if (d.reqCookies.length) {
    wrap.append(section(`Request Cookies (${d.reqCookies.length})`, h('table', { class: 'grid' },
      h('tr', null, h('th', null, 'Name'), h('th', null, 'Value')),
      d.reqCookies.map(c => h('tr', null, h('td', null, c.name), h('td', null, c.value))))));
  }
  if (d.respCookies.length) {
    wrap.append(section(`Response Cookies (${d.respCookies.length})`, h('table', { class: 'grid' },
      h('tr', null, ...['Name', 'Value', 'Domain', 'Path', 'Expires', 'HttpOnly', 'Secure'].map(x => h('th', null, x))),
      d.respCookies.map(c => h('tr', null, h('td', null, c.name), h('td', null, c.value), h('td', null, c.domain || ''),
        h('td', null, c.path || ''), h('td', null, c.expires || 'Session'), h('td', null, c.httpOnly ? '✓' : ''), h('td', null, c.secure ? '✓' : ''))))));
  }
  return wrap;
}

function renderTiming(d) {
  const t = d.timings;
  const phases = [
    ['dns', 'DNS lookup', t.dns],
    ['connect', 'Initial connection', t.connect],
    ['tls', 'TLS handshake', t.tls],
    ['send', 'Request sent', t.send],
    ['wait', 'Waiting for server (TTFB)', t.wait],
    ['receive', 'Content download', t.receive],
  ];
  const total = t.total > 0 ? t.total : phases.reduce((a, p) => a + Math.max(0, p[2]), 0) || 1;
  let offset = 0;
  const rows = phases.map(([k, label, ms]) => {
    const valid = ms >= 0;
    const left = (offset / total) * 100;
    const width = valid ? (ms / total) * 100 : 0;
    if (valid) offset += ms;
    return h('tr', null, h('td', { class: 'label' }, label),
      h('td', null, h('div', { class: 'track' }, valid ? h('div', { class: 'seg ' + k, style: { left: Math.min(left, 100) + '%', width: Math.max(width, 0.2) + '%' } }) : null)),
      h('td', { class: 'ms' }, valid ? fmtMs(ms) : '—'));
  });
  const wrap = h('div', { class: 'timing' },
    h('table', null, rows,
      h('tr', null, h('td', { class: 'label' }, h('b', null, 'Total')), h('td'), h('td', { class: 'ms' }, h('b', null, fmtMs(t.total))))),
    h('p', { class: 'hint' }, `Started at ${fmtTime(d.startedAt)}.` +
      (d.connReused ? ' Upstream connection was reused, so DNS/connect/TLS were skipped.' : '') +
      ' Phases are measured between the proxy and the server.'));
  return wrap;
}

let wsSel = null;
function renderMessages(d) {
  const msgs = d.wsMessages || [];
  const wrap = h('div');
  if (!msgs.length) {
    wrap.append(h('div', { class: 'notice' }, d.state === 'pending' ? 'Connected — no messages yet.' : 'No messages.'));
    return wrap;
  }
  const filter = h('input', { type: 'search', placeholder: 'Filter messages', style: { margin: '6px 10px', width: 'calc(100% - 20px)' } });
  const list = h('div');
  const view = h('div');
  const opName = { 1: 'text', 2: 'binary', 8: 'close', 9: 'ping', 10: 'pong' };
  const draw = () => {
    const q = filter.value.toLowerCase();
    list.replaceChildren(...msgs.map((m, i) => {
      const bytes = b64ToBytes(m.data);
      const text = m.opcode === 2 ? `[binary ${fmtSize(m.size)}]` : (m.opcode === 1 ? utf8.decode(bytes) : `[${opName[m.opcode] || 'op ' + m.opcode}] ${utf8.decode(bytes)}`);
      if (q && !text.toLowerCase().includes(q)) return null;
      return h('div', {
        class: 'ws-row' + (m.fromClient ? ' out' : '') + (m.opcode >= 8 ? ' ctl' : '') + (wsSel === i ? ' sel' : ''),
        onclick: () => { wsSel = i; draw(); showMsg(m, bytes); },
      }, h('span', { class: 'arrow ' + (m.fromClient ? 'up' : 'down'), title: m.fromClient ? 'sent by client' : 'received from server' }, m.fromClient ? '↑' : '↓'),
      h('span', { class: 'data' }, text), h('span', null, fmtSize(m.size)), h('span', null, fmtTime(m.time)));
    }));
  };
  const showMsg = (m, bytes) => {
    const text = utf8.decode(bytes);
    const json = m.opcode === 1 ? tryJSON(text) : undefined;
    view.replaceChildren(
      m.truncated ? h('div', { class: 'notice' }, `Truncated: ${fmtSize(bytes.length)} of ${fmtSize(m.size)} kept`) : null,
      json !== undefined ? jsonTree(json) : h('pre', { class: 'body' }, m.opcode === 2 ? hexDump(bytes) : text));
  };
  filter.addEventListener('input', draw);
  draw();
  wrap.append(filter, list, h('div', { style: { borderTop: '1px solid var(--border)' } }, view));
  return wrap;
}

// ---------------------------------------------------------------- JSON tree
function jsonTree(value) {
  const root = h('div', { class: 'json' });
  root.append(jsonNode(null, value, 0));
  return root;
}

function jsonPreview(v) {
  if (Array.isArray(v)) return `Array(${v.length})`;
  const keys = Object.keys(v);
  const inner = keys.slice(0, 4).map(k => {
    const x = v[k];
    const s = x === null ? 'null' : typeof x === 'object' ? (Array.isArray(x) ? `[…]` : '{…}') : typeof x === 'string' ? JSON.stringify(x.length > 20 ? x.slice(0, 20) + '…' : x) : String(x);
    return `${k}: ${s}`;
  }).join(', ');
  return `{${inner}${keys.length > 4 ? ', …' : ''}}`;
}

function jsonKey(key) {
  if (key === null) return null;
  return [h('span', { class: 'key' }, typeof key === 'number' ? String(key) : key), ': '];
}

function jsonLeaf(v) {
  if (v === null) return h('span', { class: 'null' }, 'null');
  switch (typeof v) {
    case 'string': return h('span', { class: 'str' }, JSON.stringify(v));
    case 'number': return h('span', { class: 'num' }, String(v));
    case 'boolean': return h('span', { class: 'bool' }, String(v));
  }
  return h('span', null, String(v));
}

function jsonNode(key, v, depth) {
  if (v === null || typeof v !== 'object') return h('div', { class: 'leaf' }, jsonKey(key), jsonLeaf(v));
  const keys = Array.isArray(v) ? v.map((_, i) => i) : Object.keys(v);
  const det = h('details');
  det.append(h('summary', null, jsonKey(key), h('span', { class: 'meta' }, jsonPreview(v))));
  let filled = false;
  const fill = () => {
    if (filled) return;
    filled = true;
    const CHUNK = 500;
    const add = (from) => {
      for (let i = from; i < Math.min(keys.length, from + CHUNK); i++) det.append(jsonNode(keys[i], v[keys[i]], depth + 1));
      if (keys.length > from + CHUNK) {
        const more = h('div', { class: 'leaf' }, h('button', { class: 'link-btn', onclick: () => { more.remove(); add(from + CHUNK); } }, `show ${Math.min(CHUNK, keys.length - from - CHUNK)} more…`));
        det.append(more);
      }
    };
    if (!keys.length) det.append(h('div', { class: 'leaf meta' }, Array.isArray(v) ? '(empty array)' : '(empty object)'));
    add(0);
  };
  if (depth < 2 && keys.length <= 100) { det.open = true; fill(); }
  else det.addEventListener('toggle', fill, { once: true });
  return det;
}

// ---------------------------------------------------------------- actions
async function copyCurl(id) {
  try { copyText(await api(`/api/entries/${id}/curl`), 'cURL command copied'); } catch (e) { toast(e.message); }
}

async function copyBody(id, which) {
  try {
    const d = await api('/api/entries/' + id);
    const info = which === 'res' ? d.respBodyInfo : d.reqBodyInfo;
    if (!info.size) { toast('No body'); return; }
    if (!info.isText) { toast('Body is binary — use Save instead'); return; }
    const b = await fetchBody(d, which);
    copyText(utf8.decode(b.bytes), 'Body copied');
  } catch (e) { toast(e.message); }
}

function exportHAR(ids) {
  const q = ids && ids.length ? '?ids=' + ids.join(',') : '';
  saveFile('/api/export/har' + q, '/api/export/har/save', { ids: ids || [] });
}

async function clearAll() {
  await api('/api/clear', { method: 'POST' }).catch(e => toast(e.message));
  closeDetail();
}

function showContextMenu(x, y, id) {
  const s = state.entries.get(id);
  if (!s) return;
  const menu = $('#ctxMenu');
  const item = (label, fn) => h('button', { onclick: () => { hideMenu(); fn(); } }, label);
  menu.replaceChildren(
    item('Copy URL', () => copyText(s.url, 'URL copied')),
    s.kind !== 'tunnel' && item('Copy as cURL (bash)', () => copyCurl(id)),
    s.kind === 'http' && item('Copy response body', () => copyBody(id, 'res')),
    s.reqSize > 0 && item('Copy request body', () => copyBody(id, 'req')),
    s.kind === 'http' && item('Save response body…', () => saveBody(s, 'res')),
    h('hr'),
    item('Export this request as HAR…', () => exportHAR([id])),
    item(`Export ${state.filtered.length} filtered requests as HAR…`, () => exportHAR(state.filtered.map(x => x.id))),
    h('hr'),
    item(`Show only device: ${deviceName(deviceKey(s))}`, () => { state.devices = new Set([deviceKey(s)]); renderDeviceChips(); applyFilter(); }),
    item(`Filter: domain:${s.host}`, () => setFilter(`domain:${s.host}`)),
    item(`Hide domain ${s.host}`, () => setFilter(($('#filterInput').value + ` -domain:${s.host}`).trim())),
    h('hr'),
    item('Clear all', clearAll),
  );
  menu.hidden = false;
  const r = menu.getBoundingClientRect();
  menu.style.left = Math.min(x, innerWidth - r.width - 4) + 'px';
  menu.style.top = Math.min(y, innerHeight - r.height - 4) + 'px';
}

function hideMenu() { $('#ctxMenu').hidden = true; }

function setFilter(text) {
  $('#filterInput').value = text;
  state.filterText = text;
  state.filterFn = parseFilter(text);
  applyFilter();
}

// ---------------------------------------------------------------- updates
// The backend checks GitHub Releases (internal/update). States: available →
// downloading → installing → restarting; the app then relaunches itself.
let updateNotesOpen = false;
let shownUpdatedToast = false;
function renderUpdate(u) {
  const banner = $('#updateBanner');
  const settingsText = $('#updateSettingsText');
  if (!u) { banner.hidden = true; settingsText.textContent = ''; $('#checkUpdatesBtn').hidden = true; return; }

  if (u.justUpdated && !shownUpdatedToast) {
    shownUpdatedToast = true;
    toast(`Updated to version ${u.current}`, 4000);
  }
  // Settings dialog line
  $('#checkUpdatesBtn').hidden = !u.enabled;
  $('#checkUpdatesBtn').disabled = u.checking;
  if (!u.enabled) settingsText.textContent = 'Updates: ' + u.disabledReason;
  else if (u.checking) settingsText.textContent = 'Checking for updates…';
  else if (u.error) settingsText.textContent = 'Update check failed: ' + u.error;
  else if (u.available) settingsText.textContent = `Version ${u.latest} is available.`;
  else if (u.lastChecked) settingsText.textContent = `You're up to date (checked ${ago(u.lastChecked)}).`;
  else settingsText.textContent = '';

  const busy = u.state && u.state !== 'idle';
  const dismissed = localStorage.getItem('updateDismissed') === u.latest;
  const showErr = u.error && u.available; // install failure
  if (!(u.available || busy) || (dismissed && !busy && !showErr)) { banner.hidden = true; $('#updateNotes').hidden = true; return; }

  banner.hidden = false;
  banner.classList.toggle('err', !!showErr && !busy);
  const prog = $('#updateProgress');
  prog.hidden = u.state !== 'downloading';
  $('#updateInstallBtn').hidden = busy || !u.canInstall;
  $('#updateDownloadBtn').hidden = busy || u.canInstall || !u.releaseUrl;
  $('#updateLaterBtn').hidden = busy;
  $('#updateNotesBtn').hidden = busy || !u.notes;
  let text;
  switch (u.state) {
    case 'downloading': {
      const pct = u.total > 0 ? Math.floor((u.downloaded / u.total) * 100) : 0;
      $('#updateBar').style.width = pct + '%';
      text = `Downloading version ${u.latest}… ${pct}% (${fmtSize(u.downloaded)} of ${fmtSize(u.total)})`;
      break;
    }
    case 'installing': text = `Installing version ${u.latest}…`; break;
    case 'restarting': text = `Version ${u.latest} installed. Restarting…`; break;
    default:
      text = `Proxy Interceptor ${u.latest} is available (you have ${u.current}).`;
      if (showErr) text += ' Update failed: ' + u.error;
      else if (!u.canInstall && u.installBlocker) text += ' ' + u.installBlocker + '.';
  }
  $('#updateText').textContent = text;
  const notes = $('#updateNotes');
  notes.textContent = u.notes || '';
  notes.hidden = !updateNotesOpen || busy || !u.notes;
}

async function installUpdate() {
  try {
    await api('/api/update/install', { method: 'POST' });
    refreshStatus();
  } catch (e) { toast(e.message, 4000); }
}

async function checkUpdates() {
  $('#checkUpdatesBtn').disabled = true;
  $('#updateSettingsText').textContent = 'Checking for updates…';
  try {
    const u = await api('/api/update/check', { method: 'POST' });
    if (u.available) localStorage.removeItem('updateDismissed');
    renderUpdate(u);
  } catch (e) { $('#updateSettingsText').textContent = e.message; }
  refreshStatus();
}

function openReleasePage() {
  const u = state.status && state.status.update;
  if (!u || !u.releaseUrl) return;
  if (state.status.desktop) api('/api/open', { method: 'POST', body: { url: u.releaseUrl } }).catch(e => toast(e.message));
  else window.open(u.releaseUrl, '_blank', 'noopener');
}

// ---------------------------------------------------------------- settings
function openSettings() {
  const st = state.status;
  if (!st) return;
  const f = $('#settingsForm');
  const s = st.settings;
  f.interceptTLS.checked = s.interceptTLS;
  f.verifyUpstream.checked = !s.upstreamInsecure;
  f.autoPassthrough.checked = s.autoPassthrough;
  f.maxBodyMB.value = Math.round(s.maxBodyBytes / (1024 * 1024));
  f.passthroughHosts.value = (s.passthroughHosts || []).join('\n');
  f.allowedClients.value = (s.allowedClients || []).join('\n');
  const box = $('#autoPassBox');
  if (st.autoPassthrough.length) {
    box.replaceChildren('Currently not decrypted (pinning detected): ' + st.autoPassthrough.join(', ') + ' ',
      h('button', { class: 'link-btn', type: 'button', onclick: async () => {
        await api('/api/auto-passthrough/reset', { method: 'POST' });
        box.replaceChildren('Reset.');
        refreshStatus();
      } }, 'reset'));
  } else box.replaceChildren();
  $('#settingsError').hidden = true;
  $('#settingsDlg').showModal();
}

async function saveSettings(e) {
  e.preventDefault();
  const f = $('#settingsForm');
  const lines = v => v.split('\n').map(x => x.trim()).filter(Boolean);
  const body = {
    interceptTLS: f.interceptTLS.checked,
    upstreamInsecure: !f.verifyUpstream.checked,
    autoPassthrough: f.autoPassthrough.checked,
    maxBodyBytes: Math.max(1, Number(f.maxBodyMB.value) || 10) * 1024 * 1024,
    passthroughHosts: lines(f.passthroughHosts.value),
    allowedClients: lines(f.allowedClients.value),
  };
  try {
    await api('/api/settings', { method: 'PUT', body });
    $('#settingsDlg').close();
    toast('Settings saved');
    refreshStatus();
  } catch (err) {
    const box = $('#settingsError');
    box.textContent = err.message;
    box.hidden = false;
  }
}

// ---------------------------------------------------------------- wiring
function initSplitter() {
  const sp = $('#splitter');
  const pane = $('#detailPane');
  const saved = Number(localStorage.getItem('detailWidth'));
  pane.style.width = (saved > 250 ? saved : Math.round(innerWidth * 0.58)) + 'px';
  sp.addEventListener('mousedown', e => {
    e.preventDefault();
    sp.classList.add('drag');
    const startX = e.clientX, startW = pane.getBoundingClientRect().width;
    const move = ev => {
      const w = Math.min(innerWidth - 220, Math.max(300, startW - (ev.clientX - startX)));
      pane.style.width = w + 'px';
    };
    const up = () => {
      sp.classList.remove('drag');
      localStorage.setItem('detailWidth', parseInt(pane.style.width, 10));
      removeEventListener('mousemove', move);
      removeEventListener('mouseup', up);
      renderTable();
    };
    addEventListener('mousemove', move);
    addEventListener('mouseup', up);
  });
}

function init() {
  document.querySelectorAll('.tab').forEach(t => t.addEventListener('click', () => setView(t.dataset.view)));
  $('#goNetwork').addEventListener('click', () => setView('network'));
  $('#settingsBtn').addEventListener('click', openSettings);
  $('#settingsForm').addEventListener('submit', e => {
    if (e.submitter && e.submitter.value === 'save') saveSettings(e);
  });
  $('#startBtn').addEventListener('click', startProxy);
  $('#stopBtn').addEventListener('click', stopProxy);
  $('#portInput').addEventListener('input', () => { portDirty = true; renderStatus(); });
  $('#portInput').addEventListener('keydown', e => { if (e.key === 'Enter') startProxy(); });
  $('#addrSelect').addEventListener('change', e => {
    state.addr = e.target.value;
    localStorage.setItem('addr', state.addr);
    renderStatus();
  });
  $('#copyAddress').addEventListener('click', () => copyText(proxyHostPort(), 'Address copied'));
  $('#copyDartProxy').addEventListener('click', () => copyText(`PROXY ${proxyHostPort()}`, 'PROXY string copied'));
  $('#copyDartSnippet').addEventListener('click', () => copyText($('#dartSnippet').textContent, 'Snippet copied'));
  $('#clearClients').addEventListener('click', async () => { await api('/api/clients/clear', { method: 'POST' }); refreshStatus(); });
  $('#downloadCA').addEventListener('click', () => saveFile('/api/ca/cert.pem', '/api/ca/save'));

  // Network toolbar
  $('#recordBtn').addEventListener('click', async () => {
    const paused = !(state.status && state.status.paused);
    await api('/api/pause', { method: 'POST', body: { paused } });
    toast(paused ? 'Recording paused (traffic still flows)' : 'Recording resumed');
    refreshStatus();
  });
  $('#clearBtn').addEventListener('click', clearAll);
  let filterTimer;
  $('#filterInput').addEventListener('input', e => {
    clearTimeout(filterTimer);
    filterTimer = setTimeout(() => setFilter(e.target.value), 120);
  });
  $('#errorsOnly').addEventListener('change', e => { state.errorsOnly = e.target.checked; applyFilter(); });
  $('#exportHar').addEventListener('click', () => exportHAR(state.filtered.map(s => s.id)));
  $('#typeChips').replaceChildren(...TYPES.map(([k, label]) => h('button', {
    class: 'chip' + (k === state.type ? ' on' : ''), 'data-type': k,
    onclick: () => {
      state.type = k;
      document.querySelectorAll('.chip').forEach(c => c.classList.toggle('on', c.dataset.type === k));
      applyFilter();
    },
  }, label)));

  // Table interactions
  const tbody = $('#tbody');
  tbody.addEventListener('scroll', () => drawTable(), { passive: true });
  // Select on mousedown (like DevTools): rows are re-rendered as traffic
  // arrives, which could otherwise swallow a click between down and up.
  tbody.addEventListener('mousedown', e => {
    if (e.button !== 0) return;
    const row = e.target.closest('.row');
    if (row) select(Number(row.dataset.id));
  });
  tbody.addEventListener('contextmenu', e => {
    const row = e.target.closest('.row');
    if (!row) return;
    e.preventDefault();
    showContextMenu(e.clientX, e.clientY, Number(row.dataset.id));
  });
  $('#closeDetail').addEventListener('click', closeDetail);
  addEventListener('click', e => { if (!e.target.closest('#ctxMenu')) hideMenu(); });
  addEventListener('resize', () => renderTable());
  addEventListener('keydown', e => {
    const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName);
    const mod = e.metaKey || e.ctrlKey;
    if (e.key === 'Escape') { hideMenu(); if (!typing && !$('#settingsDlg').open) closeDetail(); }
    if (state.view !== 'network') return;
    if (mod && e.key.toLowerCase() === 'k') { e.preventDefault(); clearAll(); }
    if (mod && e.key.toLowerCase() === 'f') { e.preventDefault(); $('#filterInput').focus(); $('#filterInput').select(); }
    if (!typing && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault();
      selectRelative(e.key === 'ArrowDown' ? 1 : -1);
    }
  });
  $('#updateInstallBtn').addEventListener('click', installUpdate);
  $('#updateDownloadBtn').addEventListener('click', openReleasePage);
  $('#updateNotesBtn').addEventListener('click', () => { updateNotesOpen = !updateNotesOpen; renderUpdate(state.status && state.status.update); });
  $('#updateLaterBtn').addEventListener('click', () => {
    const u = state.status && state.status.update;
    if (u) localStorage.setItem('updateDismissed', u.latest);
    $('#updateBanner').hidden = true;
    $('#updateNotes').hidden = true;
  });
  $('#checkUpdatesBtn').addEventListener('click', checkUpdates);
  initSplitter();
  renderHead();
  setView('setup');
  refreshStatus();
  setInterval(refreshStatus, STATUS_MS);
  pollEntries();
  // Keep pending waterfall bars and "Pending" times moving.
  setInterval(() => {
    if (state.view === 'network' && state.filtered.some(s => s.state === 'pending')) renderTable();
  }, 1000);
}

init();
