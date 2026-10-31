// Feature check of the dashboard in Chrome, against a real `mock serve` started
// on a fresh root (see DEVELOPMENT.md). Needs `npm i --no-save puppeteer-core`.
// usage: node e2e/parity.mjs [root] [api] [proxyPort]
import fs from 'node:fs';
import http from 'node:http';
import puppeteer from 'puppeteer-core';

const ROOT = process.argv[2] ?? '/tmp/mockdev-ui';
const API = process.argv[3] ?? 'http://127.0.0.1:18890';
const PROXY_PORT = Number(process.argv[4] ?? 18899);
const TOKEN = fs.readFileSync(`${ROOT}/state/token`, 'utf8').trim();
const CHROME = process.env.CHROME ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';

const results = [];
const check = (name, ok, info = '') => {
  results.push({ name, ok });
  console.log(`${ok ? '✓' : '✗'} ${name}${!ok && info ? `\n    ${String(info).slice(0, 300)}` : ''}`);
};

async function apiCall(method, path, body) {
  const r = await fetch(API + path, {
    method,
    headers: { 'X-Mock-Token': TOKEN, 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
  });
  return r.json();
}

const agent = new http.Agent({ keepAlive: true, maxSockets: 32 });
function viaProxy(url, { method = 'GET', headers = {}, body } = {}) {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    const req = http.request({ host: '127.0.0.1', port: PROXY_PORT, method, path: url, headers: { Host: u.host, ...headers }, agent }, (res) => {
      let data = '';
      res.setEncoding('utf8');
      res.on('data', (c) => (data += c));
      res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, body: data }));
      res.on('error', reject);
    });
    req.on('error', reject);
    if (body) req.write(body);
    req.end();
  });
}

// An upstream that echoes the request, for request mocks and the diff view.
const echo = http.createServer((req, res) => {
  let body = '';
  req.on('data', (c) => (body += c));
  req.on('end', () => {
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ method: req.method, url: req.url, headers: req.headers, body }, null, 2));
  });
});
await new Promise((r) => echo.listen(18080, '127.0.0.1', r));

const browser = await puppeteer.launch({ executablePath: CHROME, headless: true, args: ['--no-first-run', '--no-default-browser-check'] });
const page = await browser.newPage();
await page.setViewport({ width: 1500, height: 950 });
const errors = [];
const dialogs = [];
page.on('console', (m) => m.type() === 'error' && errors.push(m.text()));
page.on('pageerror', (e) => errors.push(e.message));
page.on('dialog', (d) => {
  dialogs.push(d.message());
  d.accept();
});
await page.evaluateOnNewDocument(() => {
  window.__csp = [];
  document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
});

const text = (sel) => page.$eval(sel, (el) => el.textContent ?? '').catch(() => '');
const waitText = (sel, want, timeout = 4000) =>
  page.waitForFunction((sel, want) => document.querySelector(sel)?.textContent.includes(want), { timeout }, sel, want);
async function clickText(sel, want) {
  const ok = await page.evaluate(
    (sel, want) => {
      const el = [...document.querySelectorAll(sel)].find((e) => e.textContent.includes(want));
      el?.click();
      return !!el;
    },
    sel,
    want,
  );
  if (!ok) throw new Error(`no "${sel}" containing "${want}"`);
}
const setField = (sel, v) =>
  page.$eval(
    sel,
    (el, v) => {
      el.value = v;
      el.dispatchEvent(new Event('input', { bubbles: true }));
    },
    v,
  );
const clickRow = (want) => clickText('#log .row', want);

async function step(name, fn) {
  try {
    await fn();
  } catch (e) {
    check(name, false, e.message);
  }
}

await step('signed-out page is locked', async () => {
  const res = await page.goto(API + '/');
  check('signed-out page is locked', res.status() === 401 && (await page.content()).includes('mock open'));
});

await step('signs in and goes live', async () => {
  const { url } = await apiCall('POST', '/api/login-code');
  await page.goto(API + url, { waitUntil: 'domcontentloaded' });
  errors.length = 0; // the 401 of the locked page is expected
  await page.waitForSelector('.conn.live', { timeout: 5000 });
  check('signs in and goes live', true);
  check('status bar shows the proxy', (await text('#bar')).includes(`127.0.0.1:${PROXY_PORT}`), await text('#bar'));
});

await step('+ New creates a mock', async () => {
  await clickText('button', '+ New');
  await page.waitForSelector('dialog.dlg[open]');
  await setField('dialog [aria-label=Host]', 'shop.test');
  await setField('dialog [aria-label=Path]', '/api/items');
  await setField('dialog [aria-label="Response body"]', '{"items":[1,2,3]}');
  await clickText('dialog button', 'Save mock');
  await page.waitForFunction(() => document.querySelectorAll('#mocks .mock').length === 1 && !document.querySelector('dialog[open]'));
  await waitText('#bar', '1 mocks on');
  check('+ New creates a mock', true);
});

await step('mocked request shows in Traffic', async () => {
  const r = await viaProxy('http://shop.test/api/items');
  check('the proxy returns the mock', r.status === 200 && r.body === '{"items":[1,2,3]}', `${r.status} ${r.body}`);
  await page.waitForFunction(() => [...document.querySelectorAll('#log .row')].some((r) => r.textContent.includes('/api/items')));
  const row = await page.evaluate(() => [...document.querySelectorAll('#log .row')].find((r) => r.textContent.includes('/api/items')).textContent);
  check('row shows MOCK and the mock name', row.includes('MOCK') && row.includes('mock: ANY /api/items'), row);
  await waitText('#mocks', '1 hit');
  check('hit count updates', true);
});

await step('flow detail', async () => {
  await clickRow('/api/items');
  await page.waitForSelector('#detail');
  await clickText('#detail .tab', 'Response');
  await page.waitForFunction(() => document.querySelector('#detail pre.body')?.textContent.includes('"items"'));
  check('detail shows the mocked response', true);
  check('"Mocked by" names the mock', (await text('#detail button.mocked')).includes('Mocked by: ANY /api/items'));
  check('selected row is highlighted', await page.$eval('#log .row.sel', (r) => r.textContent.includes('/api/items')).catch(() => false));
  await page.keyboard.press('Escape');
  await page.waitForFunction(() => !document.querySelector('#detail'), { timeout: 2000 });
  check('Esc closes the detail', true);
});

await step('switch a mock off and on', async () => {
  await page.click('#mocks .mock .switch');
  await waitText('#bar', '0 mocks on');
  check('switch turns the mock off', (await apiCall('GET', '/api/mocks')).mocks[0].enabled === false);
  await page.click('#mocks .mock .switch');
  await waitText('#bar', '1 mocks on');
  check('switch turns it back on', (await apiCall('GET', '/api/mocks')).mocks[0].enabled === true);
});

await step('edit a mock in the dialog', async () => {
  await page.click('#mocks .mock .mbody');
  await page.waitForSelector('dialog.dlg[open]');
  check('dialog is prefilled', (await page.$eval('dialog [aria-label="Response body"]', (e) => e.value)) === '{"items":[1,2,3]}');
  await setField('dialog [aria-label=Status]', '201');
  await clickText('dialog button', 'Save changes');
  await page.waitForFunction(() => !document.querySelector('dialog[open]'));
  await waitText('#mocks', '→ 201 response');
  check('saved changes show in the list', true);
});

await step('held flow: edit and resume', async () => {
  await apiCall('POST', '/api/mocks', { kind: 'response', host: 'shop.test', path: '/api/held', status: 200, headers: { 'Content-Type': 'application/json' }, body: '{"ok":true}' });
  await apiCall('POST', '/api/mocks', { kind: 'pause', phase: 'response', host: 'shop.test', path: '/api/held' });
  const pending = viaProxy('http://shop.test/api/held');
  await page.waitForSelector('#held-list .hitem', { timeout: 4000 });
  await page.waitForFunction(() => document.title === '(1 held) mockctl', { timeout: 2000 });
  check('title counts held flows', true);
  check('countdown runs', /^\d+:\d\d$/.test((await text('#held-list .cd')).trim()), await text('#held-list .cd'));
  await page.click('#held-list .hitem');
  await page.waitForSelector('#editor');
  const held = await page.$eval('#editor [aria-label=Body]', (e) => e.value);
  check('editor shows the held response (JSON pretty-printed by the API)', JSON.parse(held).ok === true, held);
  await setField('#editor [aria-label=Status]', '418');
  await setField('#editor [aria-label=Body]', '{"ok":false}');
  await clickText('#editor button', 'Resume'); // applies the unsaved edit first
  const r = await pending;
  check('resume applies unsaved edits', r.status === 418 && r.body === '{"ok":false}', `${r.status} ${r.body}`);
  await page.waitForFunction(() => !document.querySelector('#held-list .hitem') && document.title === 'mockctl', { timeout: 3000 });
  check('held list and title clear', true);
});

await step('held flow: kill asks first', async () => {
  const pending = viaProxy('http://shop.test/api/held').then(
    () => 'answered',
    () => 'aborted',
  );
  await page.waitForSelector('#held-list .hitem', { timeout: 4000 });
  dialogs.length = 0;
  await page.click('#held-list .hitem button.danger');
  const outcome = await pending;
  check('kill confirms and aborts the client', dialogs.some((d) => d.includes('Kill held flow')) && outcome === 'aborted', `${dialogs} ${outcome}`);
});

await step('request mock and the diff', async () => {
  await apiCall('POST', '/api/mocks', { kind: 'request', host: 'localhost', path: '/echo', headers: { 'X-Added': 'yes' } });
  const r = await viaProxy('http://localhost:18080/echo');
  check('request mock changes the request', JSON.parse(r.body).headers['x-added'] === 'yes', r.body);
  await page.waitForFunction(() => [...document.querySelectorAll('#log .row')].some((r) => r.textContent.includes('/echo') && r.textContent.includes('REWRITE_REQ')));
  await clickRow('/echo');
  await page.waitForFunction(() => [...document.querySelectorAll('#detail .tab')].some((t) => t.textContent.includes('Original')));
  await clickText('#detail .tab', 'Original');
  await page.waitForFunction(() => document.querySelector('#detail pre.diff .d-add')?.textContent.includes('X-Added: yes'), { timeout: 4000 });
  check('diff tab shows the added header (computed in a worker)', true);
});

await step('Mock this', async () => {
  await page.click('#detail .mt');
  await clickText('#detail .tab', 'Response');
  const body = await page.$eval('#detail [aria-label="Response body"]', (e) => e.value);
  check('Mock this prefills the captured response', body.includes('"url": "/echo"'), body.slice(0, 80));
  const before = (await apiCall('GET', '/api/mocks')).mocks.length;
  await page.$$eval('#detail [aria-label="Response body"]', (els) => {
    const el = els.find((e) => e.offsetParent !== null);
    el.value = '{"echo":"mocked"}';
    el.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await clickText('#detail button', 'Save response mock');
  await page.waitForFunction(() => !document.querySelector('#detail .mt.on'), { timeout: 3000 });
  const after = (await apiCall('GET', '/api/mocks')).mocks;
  check('Mock this saves a response mock', after.length === before + 1 && after.some((m) => m.body === '{"echo":"mocked"}'));
  const r = await viaProxy('http://localhost:18080/echo');
  check('the new mock answers', r.body === '{"echo":"mocked"}', r.body);
});

await step('watched hosts dialog', async () => {
  await clickText('#bar button', 'watching');
  await page.waitForSelector('dialog.dlg[open] [aria-label="Watched hosts"]');
  check('watched hosts dialog opens', (await page.$eval('dialog [aria-label="Watched hosts"]', (e) => e.value)).length >= 0);
  await clickText('dialog button', 'Cancel');
  await page.waitForFunction(() => !document.querySelector('dialog[open]'));
});

await step('delete a mock', async () => {
  const before = (await apiCall('GET', '/api/mocks')).mocks.length;
  dialogs.length = 0;
  await page.click('#mocks .mock button.x');
  await page.waitForFunction((n) => document.querySelectorAll('#mocks .mock').length === n - 1, { timeout: 3000 }, before);
  check('delete asks first and removes the mock', dialogs.some((d) => d.startsWith('Delete mock')));
});

await step('clear view', async () => {
  await clickText('#traffic-col button', 'Clear view');
  await page.waitForFunction(() => document.querySelectorAll('#log .row').length === 0);
  await viaProxy('http://shop.test/api/items');
  await page.waitForFunction(() => document.querySelectorAll('#log .row').length === 1, { timeout: 3000 });
  check('clear view empties the table and new flows still show', true);
});

const csp = await page.evaluate(() => window.__csp);
check('no CSP violations', csp.length === 0, csp.join('\n'));
check('no console errors', errors.length === 0, errors.join('\n'));

await browser.close();
echo.close();
agent.destroy();
const failed = results.filter((r) => !r.ok);
console.log(`\n${results.length - failed.length}/${results.length} passed`);
process.exit(failed.length ? 1 : 0);
