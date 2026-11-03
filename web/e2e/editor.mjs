// Checks the body editor and viewer in Chrome, under the real Content-Security-Policy,
// against a real `mock serve` started on a fresh root (see DEVELOPMENT.md).
// Needs `npm i --no-save puppeteer-core`.
// usage: node e2e/editor.mjs [root] [api] [proxyPort] [screenshotDir]
import fs from 'node:fs';
import http from 'node:http';
import puppeteer from 'puppeteer-core';

const ROOT = process.argv[2] ?? '/tmp/mockdev';
const API = process.argv[3] ?? 'http://127.0.0.1:18890';
const PROXY_PORT = Number(process.argv[4] ?? 18899);
const SHOTS = process.argv[5];
const TOKEN = fs.readFileSync(`${ROOT}/state/token`, 'utf8').trim();
const CHROME = process.env.CHROME ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';

const results = [];
const check = (name, ok, info = '') => {
  results.push({ name, ok });
  console.log(`${ok ? '✓' : '✗'} ${name}${!ok && info ? `\n    ${String(info).slice(0, 400)}` : ''}`);
};
const api = async (method, path, body) =>
  (await fetch(API + path, { method, headers: { 'X-Mock-Token': TOKEN, 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) })).json();

// An upstream with one body per language, reached through mock's proxy.
const BODIES = {
  '/page': ['text/html', '<!doctype html><html><head><title>Shop</title><style>a{color:red}</style></head><body><div class="x"><p>Hi <b>there</b></p><ul><li>a</li><li>b</li></ul></div></body></html>'],
  '/feed': ['application/xml', '<?xml version="1.0"?><feed><entry id="1"><title>One</title></entry><entry id="2"><title>Two</title></entry></feed>'],
  '/data': ['application/json', '{"id":12345678901234567890,"ok":true,"items":[{"name":"a","qty":1},null]}'],
};
const upstream = http.createServer((req, res) => {
  const [type, body] = BODIES[req.url] ?? ['text/plain', 'nope'];
  res.writeHead(200, { 'Content-Type': type });
  res.end(body);
});
await new Promise((r) => upstream.listen(0, '127.0.0.1', r));
const UP = `127.0.0.1:${upstream.address().port}`;
const viaProxy = (path) =>
  new Promise((resolve, reject) => {
    http
      .get({ host: '127.0.0.1', port: PROXY_PORT, path: `http://${UP}${path}`, headers: { Host: UP } }, (res) => {
        res.resume();
        res.on('end', resolve);
      })
      .on('error', reject);
  });

const browser = await puppeteer.launch({ executablePath: CHROME, headless: true, args: ['--no-first-run', '--no-default-browser-check'] });
const page = await browser.newPage();
await page.setViewport({ width: 1500, height: 950 });
const errors = [];
page.on('console', (m) => m.type() === 'error' && errors.push(m.text()));
page.on('pageerror', (e) => errors.push(e.message));
page.on('dialog', (d) => d.accept());
await page.evaluateOnNewDocument(() => {
  window.__csp = [];
  document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI} ${e.sample}`));
});
const shot = async (name) => SHOTS && (await page.screenshot({ path: `${SHOTS}/${name}.png` }));
async function clickText(sel, want) {
  const ok = await page.evaluate((sel, want) => {
    const el = [...document.querySelectorAll(sel)].find((e) => e.textContent.includes(want));
    el?.click();
    return !!el;
  }, sel, want);
  if (!ok) throw new Error(`no "${sel}" containing "${want}"`);
}
/** Colour of the first token with this class inside sel, and the editor's text colour. */
const tokenColour = (sel, cls) =>
  page.evaluate((sel, cls) => {
    const tok = document.querySelector(`${sel} .${cls}`);
    const content = document.querySelector(`${sel} .cm-content`);
    return tok && content ? { tok: getComputedStyle(tok).color, text: getComputedStyle(content).color } : null;
  }, sel, cls);
/** Opens ⌘F search in the viewer and returns the contrast ratio of the search field's text, and of a button's. */
async function searchContrast() {
  await page.focus('#detail .cm-content');
  await page.keyboard.down('Meta');
  await page.keyboard.press('f');
  await page.keyboard.up('Meta');
  await page.waitForSelector('#detail .cm-search .cm-textfield', { timeout: 3000 });
  await page.keyboard.type('qty');
  return page.evaluate(() => {
    const rgb = (c) => c.match(/[\d.]+/g).slice(0, 3).map(Number);
    const lum = ([r, g, b]) => {
      const f = (v) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
      return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
    };
    const ratio = (el) => {
      const s = getComputedStyle(el);
      const [a, b] = [lum(rgb(s.color)), lum(rgb(s.backgroundColor))].sort((x, y) => y - x);
      return +((a + 0.05) / (b + 0.05)).toFixed(1);
    };
    return { field: ratio(document.querySelector('#detail .cm-search .cm-textfield')), button: ratio(document.querySelector('#detail .cm-search .cm-button')) };
  });
}
async function step(name, fn) {
  try {
    await fn();
  } catch (e) {
    check(name, false, e.message);
  }
}

try {
  await api('PUT', '/api/settings', { watch: ['127.0.0.1'] });
  const { url } = await api('POST', '/api/login-code');
  await page.goto(API + url, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('.conn.live', { timeout: 5000 });
  for (const p of Object.keys(BODIES)) await viaProxy(p);

  await step('page policy carries a nonce', async () => {
    const res = await page.goto(API + '/', { waitUntil: 'domcontentloaded' });
    const csp = res.headers()['content-security-policy'] ?? '';
    const meta = await page.$eval('meta[name="csp-nonce"]', (m) => m.content).catch(() => '');
    check('page policy carries a nonce', !!meta && csp.includes(`'nonce-${meta}'`) && !csp.includes('unsafe-inline'), csp);
    await page.waitForSelector('.conn.live', { timeout: 5000 });
  });

  await step('JSON response viewer', async () => {
    await clickText('#log .row', '/data');
    await clickText('#detail .tab', 'Response');
    await page.waitForSelector('#detail .cm-editor .tok-key', { timeout: 5000 });
    const styled = await page.$eval('#detail .cm-editor', (e) => getComputedStyle(e).display);
    check("CodeMirror's own styles apply (nonce accepted)", styled === 'flex', styled);
    const c = await tokenColour('#detail', 'tok-key');
    check('JSON keys are coloured', c && c.tok !== c.text, JSON.stringify(c));
    const kinds = await page.$$eval('#detail .cm-content [class^="tok-"]', (els) => [...new Set(els.map((e) => e.className))].sort());
    check('strings, numbers, true and null get their own colours', ['tok-const', 'tok-key', 'tok-str'].every((k) => kinds.includes(k)), kinds.join(' '));
    await shot('1-json-viewer');
  });

  await step('HTML viewer: Format and Raw', async () => {
    await clickText('#log .row', '/page');
    await clickText('#detail .tab', 'Response');
    await page.waitForSelector('#detail .cm-editor .tok-tag', { timeout: 5000 });
    const lines = () => page.$$eval('#detail .cm-content .cm-line', (l) => l.length);
    const before = await lines();
    await clickText('#detail .code-bar button', 'Format');
    await page.waitForFunction(() => [...document.querySelectorAll('#detail .code-bar button')].some((b) => b.textContent === 'Raw'), { timeout: 8000 });
    const after = await lines();
    check('Format lays the HTML out on many lines', after > before + 5, `${before} → ${after}`);
    await shot('2-html-formatted');
    await clickText('#detail .code-bar button', 'Raw');
    await page.waitForFunction((n) => document.querySelectorAll('#detail .cm-content .cm-line').length === n, { timeout: 3000 }, before);
    check('Raw shows the body as sent', true);
  });

  await step('XML viewer', async () => {
    await clickText('#log .row', '/feed');
    await clickText('#detail .tab', 'Response');
    await page.waitForSelector('#detail .cm-editor .tok-tag', { timeout: 5000 });
    await clickText('#detail .code-bar button', 'Format');
    await page.waitForFunction(() => document.querySelectorAll('#detail .cm-content .cm-line').length >= 9, { timeout: 4000 });
    check('XML is coloured and formats', true);
  });

  await step('mock editor: highlighting, Format, undo', async () => {
    await page.keyboard.press('Escape');
    await clickText('button', '+ New');
    await page.waitForSelector('dialog.dlg[open] .cm-editor', { timeout: 5000 });
    await page.click('dialog [aria-label="Response body"]');
    await page.keyboard.sendCharacter('{"id":12345678901234567890,"tags":["a","b"],"price":1.10}');
    await page.waitForSelector('dialog .cm-editor .tok-key');
    check('typed JSON is coloured', true);
    await clickText('dialog .code-bar button', 'Format');
    await page.waitForFunction(() => document.querySelectorAll('dialog .cm-content .cm-line').length > 5, { timeout: 3000 });
    const text = await page.$eval('dialog .cm-content', (e) => [...e.querySelectorAll('.cm-line')].map((l) => l.textContent).join('\n'));
    check('Format keeps 20-digit numbers and 1.10', text.includes('12345678901234567890') && text.includes('1.10'), text);
    await shot('3-mock-editor');
    await page.keyboard.down('Meta');
    await page.keyboard.press('z');
    await page.keyboard.up('Meta');
    await page.waitForFunction(() => document.querySelectorAll('dialog .cm-content .cm-line').length === 1, { timeout: 3000 });
    const undone = await page.$eval('dialog .cm-content', (e) => e.textContent);
    check('⌘Z undoes just the Format', undone === '{"id":12345678901234567890,"tags":["a","b"],"price":1.10}', undone);
    await clickText('dialog .code-bar button', 'Format');
    await page.click('dialog [aria-label=Host]', { clickCount: 3 });
    await page.keyboard.type('shop.test');
    await page.click('dialog [aria-label=Path]', { clickCount: 3 });
    await page.keyboard.type('/v1/item');
    await clickText('dialog button', 'Save mock');
    await page.waitForFunction(() => !document.querySelector('dialog[open]'), { timeout: 3000 });
    const saved = (await api('GET', '/api/mocks')).mocks.at(-1);
    check('the formatted body is what gets saved', saved?.body?.includes('\n  "id": 12345678901234567890'), saved?.body);
  });

  await step('invalid JSON: Format explains', async () => {
    await clickText('button', '+ New');
    await page.waitForSelector('dialog.dlg[open] .cm-editor', { timeout: 5000 });
    await page.click('dialog [aria-label="Response body"]');
    await page.keyboard.sendCharacter('{"a": }');
    await clickText('dialog .code-bar select option', 'JSON').catch(() => {});
    await page.select('dialog .code-bar select', 'json');
    await clickText('dialog .code-bar button', 'Format');
    await page.waitForSelector('dialog .code-bar .err', { timeout: 3000 });
    check('shows why it could not format', (await page.$eval('dialog .code-bar .err', (e) => e.textContent)).startsWith('Not valid JSON'));
    await page.keyboard.press('Escape');
  });

  await step('light mode colours', async () => {
    await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'light' }]);
    await clickText('#log .row', '/data');
    await clickText('#detail .tab', 'Response');
    await page.waitForSelector('#detail .cm-editor .tok-key', { timeout: 5000 });
    const bg = await page.$eval('#detail .cm-editor', (e) => getComputedStyle(e).backgroundColor);
    const c = await tokenColour('#detail', 'tok-key');
    check('the editor follows the light theme', bg === 'rgb(246, 248, 250)' && c?.tok === 'rgb(5, 80, 174)', `${bg} ${JSON.stringify(c)}`);
    await shot('5-light');
    const k = await searchContrast();
    check('search field and buttons are readable (light)', k.field >= 4.5 && k.button >= 4.5, JSON.stringify(k));
    await shot('5b-light-search');
    await page.keyboard.press('Escape');
  });

  await step('dark mode colours', async () => {
    await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'dark' }]);
    await clickText('#log .row', '/data');
    await clickText('#detail .tab', 'Response');
    await page.waitForSelector('#detail .cm-editor .tok-key', { timeout: 5000 });
    const bg = await page.$eval('#detail .cm-editor', (e) => getComputedStyle(e).backgroundColor);
    check('the editor follows the dark theme', bg === 'rgb(13, 17, 23)', bg);
    await shot('4-dark');
    const k = await searchContrast();
    check('search field and buttons are readable (dark)', k.field >= 4.5 && k.button >= 4.5, JSON.stringify(k));
    await shot('4b-dark-search');
    await page.keyboard.press('Escape');
  });

  const csp = await page.evaluate(() => window.__csp);
  check('no CSP violations', csp.length === 0, csp.join('\n'));
  check('no console errors', errors.length === 0, errors.join('\n'));
} finally {
  await browser.close();
  upstream.close();
}
const failed = results.filter((r) => !r.ok).length;
console.log(`\n${results.length - failed}/${results.length} passed`);
process.exit(failed ? 1 : 0);
