// Dashboard state and the live event stream.
//
// Performance: live events are queued and applied once per animation frame
// inside one batch(), so a burst of hundreds of events costs one render.
// Each flow is a signal holding its latest summary, so an update re-renders
// only the visible row that shows it (rows out of view do not exist).
import { type Accessor, batch, createMemo, createRoot, createSignal, type Setter, untrack } from 'solid-js';
import { createStore, reconcile } from 'solid-js/store';
import { api, whenSignedOut } from './api';
import { addHeld, forgetHeld, loadPending, removeHeld, resetFreshHeld } from './held';
import { guard, toast } from './toast';
import type { FlowSummary, Mock, Status } from './types';
import { ruleLabel } from './util';

export const MAX_ROWS = 500;

// ---------- connection ----------
export type Conn = 'connecting' | 'live' | 'reconnecting' | 'signedout';
const [conn, setConn] = createSignal<Conn>('connecting');
export { conn };

function signedOut() {
  if (conn() === 'signedout') return;
  setConn('signedout');
  toast('Signed out of the dashboard. Run `mock open` in a terminal to sign in again.');
}
whenSignedOut(signedOut);

// ---------- status ----------
const [status, setStatus] = createSignal<Status | null>(null);
export { status };

export async function loadStatus() {
  const s = await api<Status>('/api/status');
  const before = status()?.started_at;
  setStatus(s);
  if (before && s?.started_at && before !== s.started_at) serverRestarted();
}

// ---------- mocks ----------
const [mockState, setMockState] = createStore<{ list: Mock[] }>({ list: [] });
export const mocks = () => mockState.list;
const mockById = createRoot(() => createMemo(() => new Map(mockState.list.map((m) => [m.id, m]))));

export async function loadMocks() {
  const list = (await api<{ mocks: Mock[] }>('/api/mocks'))?.mocks ?? [];
  // reconcile keeps unchanged mocks as they are, so their rows do not re-render
  setMockState('list', reconcile(list, { key: 'id' }));
}

/** Shows "mock: <name>" for a rule key such as "ui/m3". */
export const ruleName = (key: string) => ruleLabel(key, (id) => mockById().get(id));

export function setMockEnabled(id: string, on: boolean) {
  const i = mockState.list.findIndex((m) => m.id === id);
  if (i >= 0) setMockState('list', i, 'enabled', on);
}

function debounce(fn: () => void, ms: number) {
  let t: ReturnType<typeof setTimeout> | undefined;
  return () => {
    clearTimeout(t);
    t = setTimeout(fn, ms);
  };
}
/** Reload mocks (hit counts, switches) and the status bar counts. */
export const refreshMocks = debounce(() => {
  guard(loadMocks());
  guard(loadStatus());
}, 80);
const refreshStatus = debounce(() => guard(loadStatus()), 80);

// ---------- traffic ----------
// A summary is a complete snapshot, so an update replaces it whole. (A store
// would merge it field by field, but its proxies cost more than they save here.)
const flowSigs = new Map<string, [Accessor<FlowSummary>, Setter<FlowSummary>]>();
/** Flow ids, oldest first (sorted by seq). */
const [flowIds, setFlowIds] = createSignal<string[]>([]);
export { flowIds };

/** The latest summary of a flow; reactive. */
export const flow = (id: string): FlowSummary | undefined => flowSigs.get(id)?.[0]();

let clearedSeq = -1; // "Clear view" hides everything up to here, now and in later snapshots
let maxSeq = -1;
let flowGen = 0;
// Flows updated live since the last (re)connect: a snapshot must not overwrite them with older data.
let fresh = new Set<string>();

const usesDashboardMock = (f: FlowSummary) => (f.rules ?? []).some((r) => r.startsWith('ui/'));

/** Adds or updates flows. The id list changes once per call, however many flows are new. */
export function upsertFlows(list: FlowSummary[], fromSnapshot = false) {
  let ids: string[] | undefined;
  batch(() =>
    untrack(() => {
      for (const f of list) {
        if (!f?.id || f.seq <= clearedSeq || (fromSnapshot && fresh.has(f.id))) continue;
        if (!fromSnapshot) fresh.add(f.id);
        maxSeq = Math.max(maxSeq, f.seq);
        const sig = flowSigs.get(f.id);
        if (f.state === 'done' && sig?.[0]().state !== 'done' && usesDashboardMock(f)) refreshMocks(); // hit counts changed
        if (sig) {
          sig[1](f);
          continue;
        }
        flowSigs.set(f.id, createSignal(f));
        ids ??= flowIds().slice();
        let i = ids.length; // flows nearly always arrive in order
        while (i > 0 && flow(ids[i - 1])!.seq > f.seq) i--;
        ids.splice(i, 0, f.id);
      }
      if (!ids) return;
      if (ids.length > MAX_ROWS) {
        for (const id of ids.splice(0, ids.length - MAX_ROWS)) {
          flowSigs.delete(id);
          fresh.delete(id);
        }
      }
      setFlowIds(ids);
    }),
  );
}

export const upsertFlow = (f: FlowSummary, fromSnapshot = false) => upsertFlows([f], fromSnapshot);

export async function loadFlows() {
  const gen = ++flowGen;
  const since = clearedSeq >= 0 ? `&since=${clearedSeq}` : '';
  const r = await api<{ flows: FlowSummary[] }>(`/api/flows?limit=${MAX_ROWS}${since}`);
  if (gen === flowGen) upsertFlows(r?.flows ?? [], true); // else a newer load is on its way
}

function dropAllFlows() {
  setFlowIds([]);
  flowSigs.clear();
  fresh = new Set();
  setSelectedFlow(null);
  setMockThis(false);
}

export function clearView() {
  batch(() => {
    clearedSeq = maxSeq;
    dropAllFlows();
  });
}

/** A new `mock serve` numbers flows and held ids from 1 again: start over. */
function serverRestarted() {
  batch(() => {
    clearedSeq = -1;
    maxSeq = -1;
    dropAllFlows();
    forgetHeld();
  });
  [loadFlows(), loadPending()].forEach(guard);
}

// ---------- page state ----------
export const [selectedFlow, setSelectedFlow] = createSignal<string | null>(null);
/** The flow detail shows editors that turn the request or response into a mock. */
export const [mockThis, setMockThis] = createSignal(false);
export const [detailTab, setDetailTab] = createSignal<'req' | 'resp' | 'diff'>('req');
export const [mockDialog, setMockDialog] = createSignal<Partial<Mock> | null>(null);
export const [filters, setFilters] = createStore({ q: '', hidePass: false, hideStatic: true, autoscroll: true });

const discardMock = () => !mockThis() || confirm('Discard the mock you are editing?');

export function selectFlow(id: string) {
  if (selectedFlow() === id || !discardMock()) return;
  batch(() => {
    setMockThis(false);
    setSelectedFlow(id);
  });
}

export function closeDetail() {
  if (!discardMock()) return;
  batch(() => {
    setMockThis(false);
    setSelectedFlow(null);
  });
}

/** The newest flow's host: a sensible default for a new mock. */
export const latestHost = () => {
  const ids = flowIds();
  return (ids.length && flow(ids[ids.length - 1])?.host) || '';
};

/** One clock for every countdown on the page. */
const [now, setNow] = createSignal(Date.now());
export { now };
setInterval(() => setNow(Date.now()), 1000);

// ---------- live events ----------
type Event = { type: string; data: any };
let queue: Event[] = [];
let scheduled = false;

function enqueue(ev: Event) {
  queue.push(ev);
  if (scheduled) return;
  scheduled = true;
  // Background tabs get no animation frames; flush on a timer instead.
  if (document.hidden) setTimeout(flush, 250);
  else requestAnimationFrame(flush);
}

/** Apply every queued event in one batch, so the page renders once. */
export function flush() {
  scheduled = false;
  const q = queue;
  queue = [];
  // A flow's summaries are complete snapshots: within one frame only its last one counts.
  const latest = new Map<string, FlowSummary>();
  batch(() => {
    for (const ev of q) {
      if (ev.type === 'flow') latest.set(ev.data.id, ev.data);
      else apply(ev);
    }
    upsertFlows([...latest.values()]);
  });
}

function apply({ type, data }: Event) {
  switch (type) {
    case 'held':
      addHeld(data);
      break;
    case 'released':
      removeHeld(data.id, data.how);
      break;
    case 'mocks':
      refreshMocks();
      break;
    case 'status':
      refreshStatus();
      break;
    case 'change':
      // Changes made here are visible anyway; others are worth knowing about.
      if (data.by !== 'dashboard') toast(`${data.what} (by ${data.by})`, 'info');
      break;
  }
}

export function loadAll() {
  [loadStatus(), loadMocks(), loadPending(), loadFlows()].forEach(guard);
}

let everOpen = false;

export function connect() {
  const es = new EventSource('/api/events');
  for (const t of ['flow', 'held', 'released', 'mocks', 'status', 'change']) {
    es.addEventListener(t, (e) => {
      try {
        enqueue({ type: t, data: JSON.parse((e as MessageEvent).data || '{}') });
      } catch (err) {
        toast(`Could not handle "${t}" event: ${(err as Error).message}`);
      }
    });
  }
  es.onopen = () => {
    everOpen = true;
    fresh = new Set();
    resetFreshHeld();
    setConn('live');
    loadAll(); // resync whatever changed while we were not listening
  };
  es.onerror = () => {
    if (conn() === 'signedout') return es.close();
    setConn('reconnecting');
    if (es.readyState === EventSource.CLOSED) {
      // The browser gave up (e.g. HTTP 401): find out whether we are signed out before retrying.
      fetch('/api/status', { headers: { 'X-Mockctl-Csrf': '1' } }).then(
        (r) => (r.status === 401 ? signedOut() : setTimeout(connect, 3000)),
        () => setTimeout(connect, 3000),
      );
    }
  };
}

export function start() {
  connect();
  setTimeout(() => everOpen || loadAll(), 1500); // don't wait forever if the event stream is slow to open
}
