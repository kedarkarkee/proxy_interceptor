// Browser smoke test for the Proxy Interceptor UI.
//
// Usage (with the app running headless):
//   proxy-interceptor --headless --no-browser --port 18888 --ui-addr 127.0.0.1:18899 &
//   cd test/ui && npm install && node smoke.mjs
//
// Env: UI_URL (default http://127.0.0.1:18899/), PROXY (default 127.0.0.1:18888),
//      BROWSER (path to a Chromium-based browser; auto-detected otherwise).
// Starts a local upstream server, sends traffic through the proxy, then drives
// the UI and asserts what it shows. Screenshots go to ./screenshots/.

import http from 'node:http';
import zlib from 'node:zlib';
import fs from 'node:fs';
import path from 'node:path';
import puppeteer from 'puppeteer-core';

const UI_URL = process.env.UI_URL || 'http://127.0.0.1:18899/';
const [PROXY_HOST, PROXY_PORT] = (process.env.PROXY || '127.0.0.1:18888').split(':');
const SHOTS = path.join(path.dirname(new URL(import.meta.url).pathname), 'screenshots');

function findBrowser() {
  if (process.env.BROWSER) return process.env.BROWSER;
  const candidates = [
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge',
    '/Applications/Chromium.app/Contents/MacOS/Chromium',
    'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
    'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
    '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
  ];
  const found = candidates.find(p => fs.existsSync(p));
  if (!found) throw new Error('No Chromium-based browser found; set BROWSER=/path/to/chrome');
  return found;
}

let failures = 0;
function check(cond, msg) {
  if (cond) console.log('  ✓', msg);
  else { console.log('  ✗', msg); failures++; }
}

// ---- local upstream
const png = Buffer.from(await (await fetch(UI_URL + 'api/qr?text=smoke&size=64')).arrayBuffer());
const upstream = http.createServer((req, res) => {
  let body = '';
  req.on('data', c => (body += c));
  req.on('end', () => {
    const u = new URL(req.url, 'http://x');
    switch (u.pathname) {
      case '/api/users':
        res.setHeader('Content-Type', 'application/json');
        res.setHeader('Set-Cookie', 'session=abc123; Path=/; HttpOnly');
        res.end(JSON.stringify({ users: [{ id: 1, name: 'Ada' }, { id: 2, name: 'Linus' }], page: Number(u.searchParams.get('page')) }));
        break;
      case '/api/login':
        res.setHeader('Content-Type', 'application/json');
        res.end(JSON.stringify({ token: 'tok_' + JSON.parse(body || '{}').user }));
        break;
      case '/gz':
        res.setHeader('Content-Type', 'application/json');
        res.setHeader('Content-Encoding', 'gzip');
        res.end(zlib.gzipSync(JSON.stringify({ compressed: true, data: 'z'.repeat(500) })));
        break;
      case '/logo.png':
        res.setHeader('Content-Type', 'image/png');
        res.end(png);
        break;
      case '/page.html':
        res.setHeader('Content-Type', 'text/html');
        res.end('<h1>Hello page</h1><script>window.parent.pwned = true</script>');
        break;
      case '/fail':
        res.statusCode = 500;
        res.setHeader('Content-Type', 'application/json');
        res.end('{"error":"boom"}');
        break;
      case '/form':
        res.setHeader('Content-Type', 'application/json');
        res.end(JSON.stringify(Object.fromEntries(new URLSearchParams(body))));
        break;
      default:
        res.statusCode = 404;
        res.end('not found');
    }
  });
});
await new Promise(r => upstream.listen(0, '127.0.0.1', r));
const UP = `http://127.0.0.1:${upstream.address().port}`;

function viaProxy(method, url, body, headers = {}) {
  return new Promise((resolve, reject) => {
    const req = http.request({ host: PROXY_HOST, port: PROXY_PORT, method, path: url, headers }, res => {
      res.resume();
      res.on('end', () => resolve(res.statusCode));
    });
    req.on('error', reject);
    if (body) req.write(body);
    req.end();
  });
}

console.log('Sending traffic through proxy', `${PROXY_HOST}:${PROXY_PORT}`);
await fetch(UI_URL + 'api/clear', { method: 'POST' });
await fetch(UI_URL + 'api/clients/clear', { method: 'POST' });
const PIXEL = 'Pixel 7 - Android 15 - v2.3.1';
const IPHONE = 'iPhone 15 - iOS 18 - v2.3.1';
await viaProxy('GET', UP + '/api/users?page=2', null, { 'User-Agent': 'Dart/3.5 (dart:io)', Cookie: 'theme=dark', 'X-QA-Device': PIXEL });
await viaProxy('POST', UP + '/api/login', JSON.stringify({ user: 'qa', password: 'secret' }), { 'Content-Type': 'application/json', 'X-QA-Device': IPHONE });
await viaProxy('GET', UP + '/gz', null, { 'Accept-Encoding': 'gzip' });
await viaProxy('GET', UP + '/logo.png');
await viaProxy('GET', UP + '/page.html');
await viaProxy('GET', UP + '/fail');
await viaProxy('POST', UP + '/form', 'a=1&b=hello+world', { 'Content-Type': 'application/x-www-form-urlencoded' });
const SENT = 7;

// ---- drive the UI
fs.mkdirSync(SHOTS, { recursive: true });
const browser = await puppeteer.launch({
  executablePath: findBrowser(),
  headless: true,
  args: ['--no-first-run', '--no-default-browser-check'],
  defaultViewport: { width: 1440, height: 900 },
});
const page = await browser.newPage();
const errors = [];
page.on('pageerror', e => errors.push('pageerror: ' + e.message));
page.on('console', m => {
  // The sandboxed HTML preview blocking scripts is the desired behaviour.
  if (m.type() === 'error' && !m.text().includes('frame is sandboxed')) errors.push('console: ' + m.text());
});

try {
  console.log('Setup view');
  await page.goto(UI_URL, { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(() => /\d+\.\d+\.\d+\.\d+ : \d+/.test(document.querySelector('#proxyAddress').textContent), { timeout: 5000 });
  const addr = await page.$eval('#proxyAddress', el => el.textContent);
  check(addr.endsWith(': ' + PROXY_PORT), `proxy address shown (${addr})`);
  check(await page.$eval('#statusPill', el => el.classList.contains('on')), 'status pill says running');
  check(await page.$eval('#qrImg', el => el.complete && el.naturalWidth > 0), 'QR code rendered');
  check((await page.$eval('#dartSnippet', el => el.textContent)).includes(`'PROXY `), 'Dart snippet contains PROXY string');
  await page.waitForFunction(() => document.querySelectorAll('#clientsList .client').length === 2, { timeout: 4000 });
  check(true, 'both devices listed on setup screen');
  await page.screenshot({ path: path.join(SHOTS, '1-setup.png') });

  console.log('Network view');
  await page.click('.tab[data-view=network]');
  await page.waitForFunction(n => document.querySelectorAll('#tbody .row').length >= n, { timeout: 5000 }, SENT);
  check((await page.$$('#tbody .row')).length === SENT, `${SENT} rows in the table`);
  check(await page.$eval('#netBadge', el => el.textContent) === String(SENT), 'tab badge shows count');
  check((await page.$$('#tbody .row.err')).length === 1, 'failed (500) row highlighted');
  await page.screenshot({ path: path.join(SHOTS, '2-network.png') });

  // Filters
  await page.type('#filterInput', 'status:5xx');
  await page.waitForFunction(() => document.querySelectorAll('#tbody .row').length === 1, { timeout: 2000 });
  check(true, 'filter status:5xx leaves 1 row');
  await page.$eval('#filterInput', el => { el.value = ''; el.dispatchEvent(new Event('input')); });
  await page.type('#filterInput', 'method:POST');
  await page.waitForFunction(() => document.querySelectorAll('#tbody .row').length === 2, { timeout: 2000 });
  check(true, 'filter method:POST leaves 2 rows');
  await page.$eval('#filterInput', el => { el.value = ''; el.dispatchEvent(new Event('input')); });
  await page.click('.chip[data-type=image]');
  await page.waitForFunction(() => document.querySelectorAll('#tbody .row').length === 1, { timeout: 2000 });
  check(true, 'Img type chip leaves 1 row');
  await page.click('.chip[data-type=all]');
  await page.waitForFunction(n => document.querySelectorAll('#tbody .row').length === n, { timeout: 2000 }, SENT);

  // Click by coordinates like a user would (elements may be re-rendered).
  const clickAt = async (fn, arg) => {
    const box = await page.evaluate((src, a) => {
      const el = new Function('a', 'return (' + src + ')(a)')(a);
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { x: r.x + Math.min(40, r.width / 2), y: r.y + r.height / 2 };
    }, fn.toString(), arg);
    if (!box) throw new Error('element not found for ' + arg);
    await page.mouse.click(box.x, box.y);
  };
  const clickRow = async (needle) => {
    await clickAt(n => [...document.querySelectorAll('#tbody .row')].find(r => r.textContent.includes(n)), needle);
    await page.waitForFunction(n => document.querySelector('#detailPane:not([hidden]) .dtab') &&
      (document.querySelector('#tbody .row.selected') || {}).textContent?.includes(n), { timeout: 3000 }, needle);
    await new Promise(r => setTimeout(r, 150)); // let the detail fetch land
  };
  const clickTab = async (label) => {
    await clickAt(l => [...document.querySelectorAll('.dtab')].find(t => t.textContent.startsWith(l)), label);
  };

  console.log('Detail: /api/users');
  await clickRow('/api/users');
  const general = await page.$eval('#detailContent', el => el.textContent);
  check(general.includes('/api/users?page=2') && general.includes('Dart/3.5'), 'headers tab shows URL and request headers');
  check((await page.$$('#thead .th')).length === 3, 'table collapses to compact columns');
  await page.screenshot({ path: path.join(SHOTS, '3-headers.png') });
  await clickTab('Payload');
  await page.waitForFunction(() => document.querySelector('#detailContent').textContent.includes('Query String Parameters'));
  check(true, 'payload tab shows query params');
  await clickTab('Preview');
  await page.waitForSelector('#detailContent .json');
  check((await page.$eval('#detailContent .json', el => el.textContent)).includes('Linus'), 'preview renders JSON tree');
  await page.screenshot({ path: path.join(SHOTS, '4-preview.png') });
  await clickTab('Response');
  await page.waitForSelector('#detailContent pre.body');
  check((await page.$eval('#detailContent pre.body', el => el.textContent)).includes('"name": "Ada"'), 'response tab pretty-prints JSON');
  await clickTab('Cookies');
  await page.waitForFunction(() => document.querySelector('#detailContent').textContent.includes('session'));
  check(true, 'cookies tab shows request + response cookies');
  await clickTab('Timing');
  await page.waitForSelector('#detailContent .timing');
  check(true, 'timing tab renders');

  console.log('Detail: POST /api/login');
  await clickRow('/api/login');
  await clickTab('Payload');
  await page.waitForFunction(() => document.querySelector('#detailContent .json') && document.querySelector('#detailContent').textContent.includes('secret'));
  check(true, 'request JSON payload shown as tree');

  console.log('Detail: urlencoded form');
  await clickRow('/form');
  await clickTab('Payload');
  await page.waitForFunction(() => document.querySelector('#detailContent').textContent.includes('hello world'));
  check(true, 'urlencoded form decoded');

  console.log('Detail: gzip');
  await clickRow('/gz');
  await clickTab('Response');
  await page.waitForSelector('#detailContent pre.body');
  const gz = await page.$eval('#detailContent', el => el.textContent);
  check(gz.includes('"compressed": true') && gz.includes('gzip'), 'gzip body decoded and encoding noted');

  console.log('Detail: image');
  await clickRow('/logo.png');
  await clickTab('Preview');
  await page.waitForFunction(() => { const i = document.querySelector('#detailContent img'); return i && i.complete && i.naturalWidth > 0; }, { timeout: 3000 });
  check(true, 'image preview renders');

  console.log('Detail: html is sandboxed');
  await clickRow('/page.html');
  await clickTab('Preview');
  await page.waitForSelector('#detailContent iframe');
  await new Promise(r => setTimeout(r, 300));
  check(await page.evaluate(() => window.pwned !== true), 'scripts in previewed HTML do not run');

  console.log('Keyboard + context menu');
  await page.focus('#tbody');
  await page.keyboard.press('ArrowUp');
  await new Promise(r => setTimeout(r, 200));
  check(await page.$eval('#tbody .row.selected', el => el.textContent.includes('/logo.png')), 'ArrowUp selects previous request');
  const row = await page.$('#tbody .row');
  const box = await row.boundingBox();
  await page.mouse.click(box.x + 40, box.y + 10, { button: 'right' });
  await page.waitForSelector('#ctxMenu:not([hidden])');
  check((await page.$eval('#ctxMenu', el => el.textContent)).includes('Copy as cURL'), 'context menu offers Copy as cURL');
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await page.waitForSelector('#detailPane[hidden]');
  check(true, 'Escape closes the detail pane');

  console.log('Devices');
  // Requests 3..7 had no header: attributed to the last device seen from this IP (iPhone).
  await page.waitForFunction(() => document.querySelectorAll('#deviceChips .dev-chip').length === 2, { timeout: 4000 });
  check(true, 'two device chips shown');
  await page.waitForFunction(() => document.querySelector('#tbody .row').children.length === 9, { timeout: 2000 }); // redraw after closing detail
  const devCol = await page.$$eval('#tbody .row', rows => rows.map(r => r.textContent));
  check(devCol[0].includes('Pixel 7') && devCol[1].includes('iPhone 15') && devCol[6].includes('iPhone 15'),
    'Device column shows header names (and inferred device for header-less requests)');
  await clickAt(n => [...document.querySelectorAll('#deviceChips .dev-chip')].find(c => c.textContent.includes(n)), 'Pixel 7');
  await page.waitForFunction(() => document.querySelectorAll('#tbody .row').length === 1, { timeout: 2000 });
  check(true, 'device chip filters to one device');
  await page.click('#deviceChips .chip:not(.dev-chip)');
  await page.waitForFunction(n => document.querySelectorAll('#tbody .row').length === n, { timeout: 2000 }, SENT);
  await page.type('#filterInput', 'device:iphone');
  await page.waitForFunction(n => document.querySelectorAll('#tbody .row').length === n - 1, { timeout: 2000 }, SENT);
  check(true, 'device: filter token works');
  await page.$eval('#filterInput', el => { el.value = ''; el.dispatchEvent(new Event('input')); });
  await page.screenshot({ path: path.join(SHOTS, '6-devices.png') });

  console.log('Rename device');
  await page.click('.tab[data-view=setup]');
  await clickAt(n => [...document.querySelectorAll('#clientsList .dev-name')].find(c => c.textContent.includes(n)), 'Pixel 7');
  await page.waitForSelector('#clientsList input.dev-rename');
  await page.type('#clientsList input.dev-rename', "Ram's Pixel");
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => [...document.querySelectorAll('#clientsList .dev-name')].some(e => e.textContent === "Ram's Pixel"), { timeout: 4000 });
  check(true, 'device renamed on setup screen');
  await page.screenshot({ path: path.join(SHOTS, '7-setup-devices.png') });
  await page.click('.tab[data-view=network]');
  await page.waitForFunction(() => document.querySelector('#tbody .row').textContent.includes("Ram's Pixel"), { timeout: 3000 });
  check(true, 'label shown in Device column');
  await fetch(UI_URL + 'api/clients/label', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: PIXEL, label: '' }) });

  console.log('Settings + clear');
  await page.click('#settingsBtn');
  await page.waitForSelector('#settingsDlg[open]');
  check(await page.$eval('#settingsForm', f => f.interceptTLS.checked), 'settings dialog loads current settings');
  await page.screenshot({ path: path.join(SHOTS, '5-settings.png') });
  await page.click('#settingsForm button[value=cancel]');
  await page.click('#clearBtn');
  await page.waitForFunction(() => document.querySelectorAll('#tbody .row').length === 0, { timeout: 3000 });
  check(true, 'clear empties the table');

  console.log('Update banner (mocked /api/status)');
  {
    // The test build has no release version, so updates are disabled; fake an available update.
    let phase = 'available';
    const up = await browser.newPage();
    await up.setRequestInterception(true);
    up.on('request', async req => {
      const u = new URL(req.url());
      if (u.pathname === '/api/update/install' && req.method() === 'POST') {
        phase = 'downloading';
        return req.respond({ status: 202, contentType: 'application/json', body: '{"state":"downloading"}' });
      }
      if (u.pathname !== '/api/status') return req.continue();
      const st = await (await fetch(req.url())).json();
      st.update = {
        current: '1.0.0', enabled: true, latest: '1.1.0', available: true, notes: 'Faster tables\nBug fixes',
        releaseUrl: 'https://github.com/example/releases/tag/v1.1.0', canInstall: true,
        state: phase === 'downloading' ? 'downloading' : 'idle', downloaded: 5 << 20, total: 10 << 20,
      };
      req.respond({ status: 200, contentType: 'application/json', body: JSON.stringify(st) });
    });
    up.on('pageerror', e => errors.push('pageerror (update page): ' + e.message));
    await up.goto(UI_URL, { waitUntil: 'domcontentloaded' });
    await up.evaluate(() => localStorage.removeItem('updateDismissed'));
    await up.waitForSelector('#updateBanner:not([hidden])', { timeout: 5000 });
    check((await up.$eval('#updateText', el => el.textContent)).includes('1.1.0 is available'), 'banner announces the new version');
    check(await up.$eval('#updateInstallBtn', el => !el.hidden), '"Update & restart" button shown');
    await up.click('#updateNotesBtn');
    await up.waitForSelector('#updateNotes:not([hidden])', { timeout: 2000 });
    check((await up.$eval('#updateNotes', el => el.textContent)).includes('Bug fixes'), 'release notes expand');
    await up.screenshot({ path: path.join(SHOTS, '8-update-banner.png') });
    await up.click('#updateInstallBtn');
    await up.waitForFunction(() => document.querySelector('#updateText').textContent.includes('Downloading'), { timeout: 5000 });
    check(await up.$eval('#updateProgress', el => !el.hidden && el.querySelector('span').style.width === '50%'), 'download progress bar at 50%');
    phase = 'available';
    await up.waitForSelector('#updateLaterBtn:not([hidden])', { timeout: 5000 });
    await up.click('#updateLaterBtn');
    await up.waitForSelector('#updateBanner[hidden]', { timeout: 2000 });
    check(await up.evaluate(() => localStorage.getItem('updateDismissed') === '1.1.0'), '"Later" hides the banner for this version');
    await up.evaluate(() => localStorage.removeItem('updateDismissed'));
    await up.close();
  }

  check(errors.length === 0, 'no JS errors' + (errors.length ? ':\n    ' + errors.join('\n    ') : ''));
} catch (e) {
  console.error('FATAL:', e.message);
  await page.screenshot({ path: path.join(SHOTS, 'failure.png') }).catch(() => {});
  failures++;
} finally {
  await browser.close();
  upstream.close();
}

console.log(failures ? `\n${failures} check(s) FAILED` : '\nAll UI checks passed');
process.exit(failures ? 1 : 0);
