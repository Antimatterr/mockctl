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
  document.addEventListener('securitypolicyviolation', (e) =>
    window.__csp.push(`${e.violatedDirective} ${e.blockedURI} ${e.sample} at ${e.sourceFile}:${e.lineNumber}:${e.columnNumber}`),
  );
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
// Body fields are CodeMirror editors (a textarea until the editor chunk arrives): read and
// type into the visible one the way a user would.
const editorText = (sel) =>
  page.evaluate((sel) => {
    const el = [...document.querySelectorAll(sel)].find((e) => e.offsetParent !== null) ?? document.querySelector(sel);
    if (!el) return '';
    return el.matches('.cm-content') ? [...el.querySelectorAll('.cm-line')].map((l) => l.textContent).join('\n') : el.value;
  }, sel);
async function setBody(sel, v) {
  for (const h of await page.$$(sel)) {
    if (!(await h.evaluate((e) => e.offsetParent !== null))) continue;
    await h.focus(); // not click(): a long body makes the content taller than the visible editor
    await page.keyboard.down('Meta');
    await page.keyboard.press('a');
    await page.keyboard.up('Meta');
    await page.keyboard.sendCharacter(v);
    return;
  }
  throw new Error(`no visible ${sel}`);
}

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
  await waitText('#bar', `127.0.0.1:${PROXY_PORT}`).catch(() => {});
  check('status bar shows the proxy', (await text('#bar')).includes(`127.0.0.1:${PROXY_PORT}`), await text('#bar'));
});

await step('+ New creates a mock', async () => {
  await clickText('button', '+ New');
  await page.waitForSelector('dialog.dlg[open]');
  await setField('dialog [aria-label=Host]', 'shop.test');
  await setField('dialog [aria-label=Path]', '/api/items');
  await setBody('dialog [aria-label="Response body"]', '{"items":[1,2,3]}');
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
  await page.waitForFunction(() => document.querySelector('#detail .cm-content, #detail pre.body')?.textContent.includes('"items"'));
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
  check('dialog is prefilled', (await editorText('dialog [aria-label="Response body"]')) === '{"items":[1,2,3]}');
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
  const held = await editorText('#editor [aria-label=Body]');
  check('editor shows the held response (JSON pretty-printed by the API)', JSON.parse(held).ok === true, held);
  await setField('#editor [aria-label=Status]', '418');
  await setBody('#editor [aria-label=Body]', '{"ok":false}');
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
  const body = await editorText('#detail [aria-label="Response body"]');
  check('Mock this prefills the captured response', body.includes('"url": "/echo"'), body.slice(0, 80));
  const before = (await apiCall('GET', '/api/mocks')).mocks.length;
  await setBody('#detail [aria-label="Response body"]', '{"echo":"mocked"}');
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

await step('a pinned request stays through Clear and a reload', async () => {
  const before = (await apiCall('GET', '/api/flows')).flows;
  const keep = before.find((f) => f.path === '/api/items');
  await clickText('#log .row', '/api/items');
  await page.waitForSelector('#detail button.pin');
  await page.click('#detail button.pin');
  await page.waitForFunction(() => document.querySelector('#detail button.pin')?.getAttribute('aria-pressed') === 'true', { timeout: 3000 });
  check('Pin marks the row', await page.$eval('#log .row.sel', (r) => r.classList.contains('pinned')));
  await clickText('#traffic-col button', 'Clear');
  await page.waitForFunction((n) => document.querySelectorAll('#log .row').length === n, { timeout: 3000 }, 1);
  const left = (await apiCall('GET', '/api/flows')).flows;
  check('Clear keeps the pinned request, in mock too', left.length === 1 && left[0].id === keep.id && left[0].pinned, JSON.stringify(left.map((f) => f.id)));
  check('its detail stays open', !!(await page.$('#detail')));
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector('.conn.live', { timeout: 5000 });
  await page.waitForFunction(() => document.querySelectorAll('#log .row.pinned').length === 1, { timeout: 3000 });
  check('…and after a reload', true);
  await page.click('#traffic-col button.pins'); // only pinned
  await viaProxy('http://shop.test/api/items');
  await new Promise((r) => setTimeout(r, 300));
  check('📌 shows only pinned requests', (await page.$$('#log .row')).length === 1);
  await page.click('#traffic-col button.pins');
  await page.waitForFunction(() => document.querySelectorAll('#log .row').length === 2, { timeout: 3000 });
  await clickText('#log .row.pinned', '/api/items');
  await page.waitForSelector('#detail button.pin[aria-pressed="true"]');
  await page.click('#detail button.pin'); // unpin
  await page.waitForFunction(() => !document.querySelector('#log .row.pinned'), { timeout: 3000 });
  check('Unpin', true);
  await page.keyboard.press('Escape');
});

await step('Clear deletes the traffic', async () => {
  await clickText('#traffic-col button', 'Clear');
  await page.waitForFunction(() => document.querySelectorAll('#log .row').length === 0);
  const left = (await apiCall('GET', '/api/flows')).flows.length;
  check('Clear deletes the traffic in mock serve', left === 0, `${left} flows left`);
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector('.conn.live', { timeout: 5000 });
  await new Promise((r) => setTimeout(r, 500));
  check('a reload does not bring cleared traffic back', (await page.$$('#log .row')).length === 0);
  await viaProxy('http://shop.test/api/items');
  await page.waitForFunction(() => document.querySelectorAll('#log .row').length === 1, { timeout: 3000 });
  check('new flows still show after Clear', true);
  await apiCall('DELETE', '/api/flows'); // as `mock log --clear` or Claude would
  await page.waitForFunction(() => document.querySelectorAll('#log .row').length === 0, { timeout: 3000 });
  check('a clear from the CLI empties the open dashboard', true);
});

await step('two versions of one mock', async () => {
  const add = (label, body) =>
    apiCall('POST', '/api/mocks', { kind: 'response', label, method: 'POST', host: 'shop.test', path: '/api/version', body });
  const v1 = await add('V1', 'from v1');
  const v2 = await add('V2', 'from v2');
  const answer = async () => (await viaProxy('http://shop.test/api/version', { method: 'POST', body: '{}' })).body;
  const rowOf = (label) =>
    page.evaluateHandle((label) => [...document.querySelectorAll('#mocks .mock')].find((li) => li.querySelector('b')?.textContent === label), label);
  await page.waitForFunction(() => document.querySelector('#mocks .shadow-note'), { timeout: 3000 });
  const note = await page.$eval('#mocks .shadow-note', (n) => n.closest('.mock').querySelector('b').textContent + ': ' + n.textContent);
  check('the second one says it never answers, and why', note.startsWith('V2:') && note.includes('V1'), note);
  check('…and indeed V1 answers', (await answer()) === 'from v1');

  await page.click('#mocks .shadow-note button'); // Use this one
  await page.waitForFunction(() => !document.querySelector('#mocks .shadow-note'), { timeout: 3000 });
  let list = (await apiCall('GET', '/api/mocks')).mocks;
  check('"Use this one" switches V1 off and keeps V2 on', !list.find((m) => m.id === v1.id).enabled && list.find((m) => m.id === v2.id).enabled);
  check('…and V2 answers', (await answer()) === 'from v2');

  await clickText('#toasts .toast button', 'Undo');
  await page.waitForFunction(() => [...document.querySelectorAll('#mocks .mock')].filter((li) => !li.classList.contains('off')).length >= 1, { timeout: 3000 });
  await new Promise((r) => setTimeout(r, 300));
  list = (await apiCall('GET', '/api/mocks')).mocks;
  check('Undo puts things back as they were: V1 on (and V2, shadowed again)', list.find((m) => m.id === v1.id).enabled && list.find((m) => m.id === v2.id).enabled);
  await page.waitForSelector('#mocks .shadow-note', { timeout: 3000 });

  const v2row = await rowOf('V2');
  await (await v2row.$('.switch')).click(); // V2 off
  await page.waitForFunction(() => !document.querySelector('#mocks .shadow-note'), { timeout: 3000 });
  await (await v2row.$('.switch')).click(); // and on again, while V1 is on
  await page.waitForFunction(() => document.querySelector('#toasts .toast button'), { timeout: 3000 });
  await new Promise((r) => setTimeout(r, 300));
  list = (await apiCall('GET', '/api/mocks')).mocks;
  check('switching V2 on switches its twin V1 off', !list.find((m) => m.id === v1.id).enabled && list.find((m) => m.id === v2.id).enabled);
  check('…so V2 answers', (await answer()) === 'from v2');
  for (const m of [v1, v2]) await apiCall('DELETE', `/api/mocks/${m.id}`);
});

// Drag and drop as the browser does it: dragstart, dragover, drop, dragend, with the pointer
// at the top, middle or bottom of the target.
async function dragTo(srcSel, dstSel, where = 'middle') {
  await page.evaluate(
    (srcSel, dstSel, where) => {
      const src = document.querySelector(srcSel);
      const dst = document.querySelector(dstSel);
      if (!src || !dst) throw new Error(`no ${src ? dstSel : srcSel}`);
      const dt = new DataTransfer();
      const r = dst.getBoundingClientRect();
      const y = where === 'top' ? r.top + 2 : where === 'bottom' ? r.bottom - 2 : r.top + r.height / 2;
      const ev = (type) => new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: dt, clientX: r.left + 30, clientY: y });
      src.dispatchEvent(ev('dragstart'));
      dst.dispatchEvent(ev('dragenter'));
      dst.dispatchEvent(ev('dragover'));
      dst.dispatchEvent(ev('drop'));
      src.dispatchEvent(ev('dragend'));
    },
    srcSel,
    dstSel,
    where,
  );
}
const layout = async () => {
  const r = await apiCall('GET', '/api/mocks');
  return { groups: r.groups.map((g) => g.name), mocks: r.mocks.map((m) => `${m.label}:${(r.groups.find((g) => g.id === m.group) ?? {}).name ?? ''}`) };
};

await step('groups and drag and drop', async () => {
  const add = (label, path) => apiCall('POST', '/api/mocks', { kind: 'response', label, method: 'GET', host: 'shop.test', path, body: label });
  const a = await add('A', '/api/a');
  const b = await add('B', '/api/b');
  await clickText('#mock-col button', '+ Group');
  await page.waitForSelector('#mocks .gname-input');
  await page.keyboard.type('Launch fails');
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => document.querySelector('#mocks .gname')?.textContent === 'Launch fails', { timeout: 3000 });
  const g1 = (await apiCall('GET', '/api/mocks')).groups[0];
  check('+ Group makes a group named in place', g1?.name === 'Launch fails');

  await dragTo(`#mocks li[data-mock="${a.id}"]`, `#mocks li[data-group="${g1.id}"] > .ghead`);
  await page.waitForSelector(`#mocks li[data-group="${g1.id}"] li[data-mock="${a.id}"]`, { timeout: 3000 });
  await dragTo(`#mocks li[data-mock="${b.id}"]`, `#mocks li[data-mock="${a.id}"]`, 'top');
  await page.waitForSelector(`#mocks li[data-group="${g1.id}"] li[data-mock="${b.id}"]`, { timeout: 3000 });
  let l = await layout();
  check('drag mocks into a group, and in front of each other', l.mocks.slice(0, 2).join(' ') === 'B:Launch fails A:Launch fails', l.mocks.join(' '));
  const r = await viaProxy('http://shop.test/api/a');
  check('a grouped mock still answers', r.body === 'A', r.body);

  await page.click(`#mocks li[data-group="${g1.id}"] > .ghead .switch`);
  await new Promise((res) => setTimeout(res, 400));
  let ms = (await apiCall('GET', '/api/mocks')).mocks.filter((m) => m.group === g1.id);
  check('the group switch turns its mocks off', ms.length === 2 && ms.every((m) => !m.enabled));
  await page.click(`#mocks li[data-group="${g1.id}"] > .ghead .switch`);
  await new Promise((res) => setTimeout(res, 400));
  ms = (await apiCall('GET', '/api/mocks')).mocks.filter((m) => m.group === g1.id);
  check('…and on again', ms.every((m) => m.enabled));

  await page.click(`#mocks li[data-group="${g1.id}"] .chev`);
  check('collapsing hides its mocks', !(await page.$(`#mocks li[data-group="${g1.id}"] li[data-mock]`)));
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector(`#mocks li[data-group="${g1.id}"]`, { timeout: 5000 });
  check('…and it stays collapsed after a reload', !(await page.$(`#mocks li[data-group="${g1.id}"] li[data-mock]`)));
  await page.click(`#mocks li[data-group="${g1.id}"] .chev`);

  const g2 = await apiCall('POST', '/api/groups', { name: 'Other' });
  await page.waitForSelector(`#mocks li[data-group="${g2.id}"]`, { timeout: 3000 });
  await dragTo(`#mocks li[data-group="${g2.id}"] > .ghead`, `#mocks li[data-group="${g1.id}"] > .ghead`, 'top');
  await new Promise((res) => setTimeout(res, 400));
  l = await layout();
  check('drag a group above another', l.groups.join(',') === 'Other,Launch fails', l.groups.join(','));

  await page.click(`#mocks li[data-mock="${a.id}"] .mbody`); // edit A: take it out of its group with the menu
  await page.waitForSelector('dialog.dlg[open] select[aria-label=Group]');
  await page.select('dialog.dlg[open] select[aria-label=Group]', '');
  await clickText('dialog button', 'Save changes');
  await page.waitForFunction(() => !document.querySelector('dialog[open]'), { timeout: 3000 });
  l = await layout();
  check('the Group menu in the editor moves a mock', l.mocks.includes('A:'), l.mocks.join(' '));

  dialogs.length = 0;
  await page.click(`#mocks li[data-group="${g1.id}"] > .ghead button.x`);
  await page.waitForFunction((id) => !document.querySelector(`#mocks li[data-group="${id}"]`), { timeout: 3000 }, g1.id);
  l = await layout();
  check('deleting a group asks first and keeps its mocks', dialogs.some((d) => d.includes('Launch fails')) && l.mocks.includes('B:'), l.mocks.join(' '));

  await apiCall('DELETE', `/api/groups/${g2.id}`);
  for (const m of [a, b]) await apiCall('DELETE', `/api/mocks/${m.id}`);
});

await step('a group of two versions', async () => {
  const g = await apiCall('POST', '/api/groups', { name: 'resource list' });
  const add = (label, enabled) =>
    apiCall('POST', '/api/mocks', { kind: 'response', label, method: 'POST', host: 'shop.test', path: '/api/resources', body: label, group: g.id, enabled });
  await add('V2', true);
  await add('V1', false);
  const sw = `#mocks li[data-group="${g.id}"] > .ghead .switch`;
  await page.waitForSelector(sw, { timeout: 3000 });
  // The group arrives before its mocks (two calls): wait for both.
  await page.waitForFunction((id) => document.querySelectorAll(`#mocks li[data-group="${id}"] li[data-mock]`).length === 2, { timeout: 3000 }, g.id);
  await page.waitForFunction((s) => document.querySelector(`${s} input`)?.checked, { timeout: 3000 }, sw).catch(() => {});
  const checked = () => page.$eval(`${sw} input`, (i) => i.checked);
  check('the group switch is on while one of its mocks is', await checked());
  await page.click(sw);
  await page.waitForFunction((s) => !document.querySelector(`${s} input`).checked, { timeout: 3000 }, sw);
  let ms = (await apiCall('GET', '/api/mocks')).mocks.filter((m) => m.group === g.id);
  check('clicking it switches the group off', ms.every((m) => !m.enabled));
  await page.click(sw);
  await page.waitForFunction((s) => document.querySelector(`${s} input`).checked, { timeout: 3000 }, sw);
  await new Promise((r) => setTimeout(r, 300));
  ms = (await apiCall('GET', '/api/mocks')).mocks.filter((m) => m.group === g.id);
  const on = ms.filter((m) => m.enabled).map((m) => m.label);
  check('switching it on brings on one version, not both', on.length === 1 && on[0] === ms[0].label, on.join(','));
  check('…so nothing in it is left unable to answer', !(await page.$(`#mocks li[data-group="${g.id}"] .shadow-note`)));
  await apiCall('DELETE', `/api/groups/${g.id}`);
  for (const m of ms) await apiCall('DELETE', `/api/mocks/${m.id}`);
});

// Shown only, never clicked: a click would really repoint this Mac's proxy.
await step('the traffic switch', async () => {
  check('no switch before a mode is chosen (a dev server never repoints the Mac)', !(await page.$('#bar .traffic-chip')));
  await apiCall('PUT', '/api/settings', { mode: 'standalone' });
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#bar .traffic-chip', { timeout: 5000 });
  const chip = await page.$eval('#bar .traffic-chip', (c) => ({ text: c.textContent, checked: c.querySelector('input').checked, title: c.title }));
  check('standalone: the status bar shows where traffic goes', chip.text.includes('traffic direct') && !chip.checked && chip.title.includes('mock setup proxy --on'), JSON.stringify(chip));
  await apiCall('PUT', '/api/settings', { mode: '' });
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
