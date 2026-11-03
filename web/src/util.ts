// Pure helpers: formatting, matching and the edit/diff logic behind forms.
import type { Edit, FlowSummary, Headers, Mock, MockInput, MockKind, PausePhase } from './types';

const pad = (n: number, w = 2) => String(n).padStart(w, '0');

export const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;

export function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1048576) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / 1048576).toFixed(1)} MiB`;
}

export function fmtTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${pad(d.getMilliseconds(), 3)}`;
}

export function fmtDuration(f: Pick<FlowSummary, 'state' | 'duration_ms'>): string {
  if (f.state !== 'done' && !f.duration_ms) return '…';
  const ms = f.duration_ms || 0;
  return ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(ms < 10000 ? 2 : 1)} s`;
}

/** Time left until an ISO deadline, e.g. "4:59"; "releasing…" once passed. */
export function fmtLeft(iso: string, now: number): string {
  const ms = Date.parse(iso) - now;
  if (Number.isNaN(ms)) return '';
  if (ms <= 0) return 'releasing…';
  const s = Math.ceil(ms / 1000);
  const m = Math.floor(s / 60);
  return `${m >= 60 ? `${Math.floor(m / 60)}:${pad(m % 60)}` : m}:${pad(s % 60)}`;
}

export const statusClass = (n: number) => `st st${n ? Math.floor(n / 100) : 0}`;

export function statusText(f: Pick<FlowSummary, 'status' | 'error' | 'state'>): string {
  if (f.status) return String(f.status);
  if (f.error) return 'ERR';
  return { held: 'held', done: '—', active: '…' }[f.state] ?? '…';
}

/** Sorted [name, value] pairs, one per header value. */
export function hdrPairs(h: Headers | Record<string, string> | undefined): [string, string][] {
  return Object.keys(h ?? {})
    .sort()
    .flatMap((k) => ([] as string[]).concat((h as Record<string, string | string[]>)[k] ?? []).map((v) => [k, String(v)] as [string, string]));
}

export const hdrLines = (pairs: [string, string][]) => pairs.map(([k, v]) => `${k}: ${v}`).join('\n');

export function parseHeaderLines(text: string): [string, string][] {
  return text
    .split('\n')
    .filter((l) => l.trim())
    .map((l) => {
      const i = l.indexOf(':');
      if (i < 1) throw new Error(`Header lines must look like "Key: Value": ${l.trim()}`);
      return [l.slice(0, i).trim(), l.slice(i + 1).trim()] as [string, string];
    });
}

/** lower-cased name → original spelling + values */
export function headerMap(pairs: [string, string][]): Map<string, { key: string; vals: string[] }> {
  const m = new Map<string, { key: string; vals: string[] }>();
  for (const [k, v] of pairs) {
    const lk = k.toLowerCase();
    if (!m.has(lk)) m.set(lk, { key: k, vals: [] });
    m.get(lk)!.vals.push(v);
  }
  return m;
}

/** One string per header; repeated lines are joined with ", ". */
export function joinHeaders(pairs: [string, string][]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const { key, vals } of headerMap(pairs).values()) out[key] = vals.join(', ');
  return out;
}

/** Which headers changed between two header lists (set + remove). */
export function headerChanges(before: [string, string][], afterText: string) {
  const now = headerMap(parseHeaderLines(afterText));
  const was = headerMap(before);
  const set: Record<string, string> = {};
  const remove: string[] = [];
  for (const [lk, { key, vals }] of now) {
    const prev = was.get(lk);
    if (prev?.vals.join('\n') !== vals.join('\n')) set[prev?.key ?? key] = vals.join(', ');
  }
  for (const [lk, { key }] of was) if (!now.has(lk)) remove.push(key);
  return { set, remove };
}

const normalizeNewlines = (s: string) => s.replace(/\r\n?/g, '\n');

/**
 * A request mock made from a captured request: only what the user changed,
 * so live Cookie/Authorization values are never frozen into the mock.
 */
export function requestMockChanges(base: [string, string][], baseBody: string, headersText: string, bodyText: string) {
  const { set, remove } = headerChanges(base, headersText);
  const body = bodyText !== normalizeNewlines(baseBody) ? bodyText : null;
  if (!Object.keys(set).length && !remove.length && body === null) {
    throw new Error('Change a header or the body first: a request mock has to change something.');
  }
  return { headers: set, remove_headers: remove, body };
}

/** The Edit for a held message: only what changed. */
export function heldEdit(
  orig: { method: string; url: string; status: number; headers: Headers; body: string },
  form: { method: string; url: string; status: string; headers: string; body: string },
  isRequest: boolean,
  binary: boolean,
): Edit {
  const e: Edit = {};
  if (isRequest) {
    const method = form.method.trim().toUpperCase();
    const url = form.url.trim();
    if (!method || !url) throw new Error('Method and URL are required.');
    if (method !== orig.method) e.method = method;
    if (url !== orig.url) e.url = url;
  } else {
    const status = Number(form.status);
    if (!Number.isInteger(status) || status < 100 || status > 999) throw new Error('Status must be a number from 100 to 999.');
    if (status !== orig.status) e.status = status;
  }
  const { set, remove } = headerChanges(hdrPairs(orig.headers), form.headers);
  if (Object.keys(set).length) e.set_headers = set;
  if (remove.length) e.remove_headers = remove;
  if (!binary && form.body !== normalizeNewlines(orig.body)) e.body = form.body;
  return e;
}

/** Server glob rules: * within a path segment, ** across, ? one character; case-insensitive. */
export function globRe(p: string): RegExp {
  let s = '';
  for (let i = 0; i < p.length; i++) {
    if (p[i] === '*' && p[i + 1] === '*') {
      s += '.*';
      i++;
    } else if (p[i] === '*') s += '[^/]*';
    else if (p[i] === '?') s += '[^/]';
    else s += p[i].replace(/[.+^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp(`^${s}$`, 'i');
}

export const mockName = (m: Pick<Mock, 'label' | 'method' | 'path'>) => m.label || `${m.method || 'ANY'} ${m.path}`;

/** Enabled mocks that match a request (method, host, path). */
export function mocksFor(mocks: Mock[], f: { method: string; host: string; path: string }): Mock[] {
  return mocks.filter(
    (m) => m.enabled && (!m.method || m.method === f.method) && globRe(m.host).test(f.host || '') && globRe(m.path).test(f.path || ''),
  );
}

/** "mock: <name>" for a dashboard mock's rule key ("ui/<id>"); other keys as they are. */
export function ruleLabel(key: string, find: (id: string) => Mock | undefined): string {
  const m = key.startsWith('ui/') ? find(key.slice(3)) : undefined;
  return m ? `mock: ${mockName(m)}` : key;
}

const STATIC_EXT = /\.(js|mjs|css|map|png|jpe?g|gif|svg|ico|webp|woff2?|ttf|otf)$/i;

export function isStatic(f: Pick<FlowSummary, 'path' | 'content_type'>): boolean {
  const ct = (f.content_type || '').toLowerCase();
  return STATIC_EXT.test(f.path || '') || /^(image|font)\//.test(ct) || ct.includes('javascript') || ct.includes('text/css');
}

export const METHODS = ['ANY', 'GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS', 'HEAD'];

/** Captured response headers that would be wrong or harmful to replay in a mock. */
export const SKIP_RESPONSE_HEADERS = /^(content-length|transfer-encoding|content-encoding|connection|keep-alive|date|set-cookie|x-mockctl-.*)$/i;

export interface MockForm {
  kind: MockKind;
  label: string;
  method: string;
  host: string;
  path: string;
  status: string;
  respHeaders: string;
  respBody: string;
  reqHeaders: string;
  reqRemove: string;
  replaceBody: boolean;
  reqBody: string;
  phase: PausePhase;
  /** Group id; "" for none. */
  group: string;
}

export function formFromMock(m: Partial<Mock>, fallbackHost = ''): MockForm {
  const kind = m.kind ?? 'response';
  const method = (m.method ?? '').toUpperCase();
  return {
    kind,
    label: m.label ?? '',
    method: METHODS.includes(method) ? method : 'ANY',
    host: m.host ?? fallbackHost,
    path: m.path ?? '',
    status: String(m.status ?? 200),
    respHeaders: kind === 'response' && m.id ? hdrLines(Object.entries(m.headers ?? {})) : 'Content-Type: application/json',
    respBody: kind === 'response' ? (m.body ?? '') : '',
    reqHeaders: kind === 'request' ? hdrLines(Object.entries(m.headers ?? {})) : '',
    reqRemove: (m.remove_headers ?? []).join(', '),
    replaceBody: kind === 'request' && m.body != null,
    reqBody: kind === 'request' ? (m.body ?? '') : '',
    phase: m.phase ?? 'request',
    group: m.group ?? '',
  };
}

export function matchFromForm(f: Pick<MockForm, 'method' | 'host' | 'path'>) {
  const r = { method: f.method === 'ANY' ? '' : f.method, host: f.host.trim(), path: f.path.trim() };
  if (!r.host || !r.path.startsWith('/')) throw new Error('Match needs a host and a path that starts with /.');
  return r;
}

export function responseFromForm(f: Pick<MockForm, 'status' | 'respHeaders' | 'respBody'>) {
  const status = Number(f.status);
  if (!Number.isInteger(status) || status < 100 || status > 999) throw new Error('Status must be a number from 100 to 999.');
  return { status, headers: joinHeaders(parseHeaderLines(f.respHeaders)), body: f.respBody };
}

/** The API input for a mock form; throws a readable Error when invalid. */
export function inputFromForm(f: MockForm): MockInput {
  const base: MockInput = { kind: f.kind, label: f.label.trim(), group: f.group, ...matchFromForm(f) };
  if (f.kind === 'response') return { ...base, ...responseFromForm(f) };
  if (f.kind === 'pause') return { ...base, phase: f.phase };
  return {
    ...base,
    headers: joinHeaders(parseHeaderLines(f.reqHeaders)),
    remove_headers: f.reqRemove.split(',').map((x) => x.trim()).filter(Boolean),
    body: f.replaceBody ? f.reqBody : null,
  };
}
