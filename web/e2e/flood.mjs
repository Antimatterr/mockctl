// Floods a `mock serve` with mocked requests while measuring how the dashboard
// copes: frame times, long tasks, input delay, DOM size. Needs `npm i --no-save puppeteer-core`.
// usage: node e2e/flood.mjs <root> <api> <proxyPort> <label> [requests=3000] [cpuSlowdown=4] [perSecond=0 (burst)]
import fs from 'node:fs';
import http from 'node:http';
import puppeteer from 'puppeteer-core';

const [ROOT, API, PORT, LABEL] = process.argv.slice(2);
const N = Number(process.argv[6] ?? 3000);
const SLOW = Number(process.argv[7] ?? 4);
const RATE = Number(process.argv[8] ?? 0); // requests per second; 0 = as fast as possible
const TOKEN = fs.readFileSync(`${ROOT}/state/token`, 'utf8').trim();
const api = (m, p, b) =>
  fetch(API + p, { method: m, headers: { 'X-Mock-Token': TOKEN, 'Content-Type': 'application/json' }, body: b && JSON.stringify(b) }).then((r) => r.json());

const agent = new http.Agent({ keepAlive: true, maxSockets: 32 });
const get = (i) =>
  new Promise((resolve) => {
    const req = http.request(
      { host: '127.0.0.1', port: Number(PORT), path: `http://flood.test/api/items/${i}?page=${i % 7}`, headers: { Host: 'flood.test' }, agent },
      (res) => {
        res.resume();
        res.on('end', resolve);
      },
    );
    req.on('error', resolve);
    req.end();
  });

const browser = await puppeteer.launch({
  executablePath: process.env.CHROME ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  headless: true,
  args: ['--no-first-run', '--no-default-browser-check'],
});
const page = await browser.newPage();
await page.setViewport({ width: 1500, height: 950 });
const { url } = await api('POST', '/api/login-code');
await page.goto(API + url, { waitUntil: 'domcontentloaded' });
await page.waitForSelector('.conn.live', { timeout: 5000 });
await api('POST', '/api/mocks', { kind: 'response', host: 'flood.test', path: '/**', status: 200, headers: { 'Content-Type': 'application/json' }, body: '{"ok":true}' });
await new Promise((r) => setTimeout(r, 500));

const cdp = await page.createCDPSession();
await cdp.send('Emulation.setCPUThrottlingRate', { rate: SLOW });
await page.evaluate(() => {
  const p = (window.__perf = { long: [], frames: [], events: [], stop: false });
  new PerformanceObserver((l) => l.getEntries().forEach((e) => p.long.push(e.duration))).observe({ type: 'longtask' });
  new PerformanceObserver((l) => l.getEntries().forEach((e) => p.events.push({ name: e.name, d: e.duration }))).observe({
    type: 'event',
    durationThreshold: 16,
  });
  let last = performance.now();
  const tick = (t) => {
    p.frames.push(t - last);
    last = t;
    if (!p.stop) requestAnimationFrame(tick);
  };
  requestAnimationFrame(tick);
});

// The flood, plus a user clicking rows while it runs.
const t0 = Date.now();
let clicks = 0;
const clicking = setInterval(() => {
  clicks++;
  page.mouse.click(760, 300).catch(() => {});
}, 400);
let next = 0;
await Promise.all(
  Array.from({ length: 32 }, async () => {
    while (next < N) {
      const i = next++;
      const wait = RATE ? t0 + (i * 1000) / RATE - Date.now() : 0;
      if (wait > 0) await new Promise((r) => setTimeout(r, wait));
      await get(i);
    }
  }),
);
const floodMs = Date.now() - t0;
clearInterval(clicking);
// Let the page catch up, then stop measuring.
const settleStart = Date.now();
await page.waitForFunction(() => /(^|\D)500 flows|of 500 flows/.test(document.body.textContent), { timeout: 60000 }).catch(() => {});
const settleMs = Date.now() - settleStart;
await new Promise((r) => setTimeout(r, 500));

const m = await page.evaluate(() => {
  const p = window.__perf;
  p.stop = true;
  const f = p.frames.slice(1).sort((a, b) => a - b);
  const q = (x) => f[Math.min(f.length - 1, Math.floor(f.length * x))] ?? 0;
  const ev = p.events.map((e) => e.d).sort((a, b) => a - b);
  return {
    frames: f.length,
    p50: q(0.5),
    p95: q(0.95),
    max: f.at(-1) ?? 0,
    janky: f.filter((x) => x > 50).length,
    longTasks: p.long.length,
    longMs: p.long.reduce((a, b) => a + b, 0),
    longMax: Math.max(0, ...p.long),
    inputMax: ev.at(-1) ?? 0,
    inputs: ev.length,
    rowsInDom: document.querySelectorAll('#log .row, #flows tbody tr').length,
    elements: document.getElementsByTagName('*').length,
    heapMB: performance.memory ? performance.memory.usedJSHeapSize / 1048576 : 0,
  };
});
await browser.close();
agent.destroy();
const r = (x) => Math.round(x);
console.log(
  JSON.stringify({
    label: LABEL,
    requests: N,
    rate: RATE ? `${RATE}/s` : 'burst',
    cpu: `${SLOW}x slower`,
    floodSeconds: +(floodMs / 1000).toFixed(1),
    catchUpMs: settleMs,
    frameP50ms: r(m.p50),
    frameP95ms: r(m.p95),
    worstFrameMs: r(m.max),
    framesOver50ms: m.janky,
    longTasks: m.longTasks,
    longTaskTotalMs: r(m.longMs),
    worstLongTaskMs: r(m.longMax),
    clicks,
    slowInputs: m.inputs,
    worstInputMs: r(m.inputMax),
    rowsInDom: m.rowsInDom,
    domElements: m.elements,
    heapMB: +m.heapMB.toFixed(1),
  }),
);
