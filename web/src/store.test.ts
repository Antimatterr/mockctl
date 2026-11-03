import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { FlowSummary } from './types';

const flow = (seq: number, over: Partial<FlowSummary> = {}): FlowSummary => ({
  id: `f-${String(seq).padStart(6, '0')}`,
  seq,
  start: '2026-01-01T00:00:00Z',
  duration_ms: 0,
  method: 'GET',
  url: `https://api.example.com/items/${seq}`,
  host: 'api.example.com',
  path: `/items/${seq}`,
  status: 0,
  actions: [],
  rules: [],
  error: '',
  state: 'active',
  content_type: '',
  ...over,
});

// A fake EventSource the test can push events through.
class FakeES {
  static last: FakeES;
  listeners: Record<string, ((e: { data: string }) => void)[]> = {};
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  readyState = 1;
  constructor() {
    FakeES.last = this;
  }
  addEventListener(t: string, fn: (e: { data: string }) => void) {
    (this.listeners[t] ??= []).push(fn);
  }
  emit(t: string, data: unknown) {
    for (const fn of this.listeners[t] ?? []) fn({ data: JSON.stringify(data) });
  }
  close() {}
}

let store: typeof import('./store');
let frames: FrameRequestCallback[];

beforeEach(async () => {
  vi.resetModules(); // a fresh store per test
  frames = [];
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb));
  vi.stubGlobal('EventSource', FakeES);
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 200 })));
  store = await import('./store');
});

const runFrame = () => frames.splice(0).forEach((cb) => cb(0));

describe('traffic', () => {
  it('keeps flows in seq order and merges updates', () => {
    store.upsertFlow(flow(2));
    store.upsertFlow(flow(1));
    store.upsertFlow(flow(3));
    expect(store.flowIds()).toEqual(['f-000001', 'f-000002', 'f-000003']);
    store.upsertFlow(flow(2, { state: 'done', status: 201 }));
    expect(store.flowIds()).toHaveLength(3);
    expect(store.flow('f-000002')!.status).toBe(201);
  });

  it('keeps the newest MAX_ROWS flows', () => {
    for (let i = 1; i <= store.MAX_ROWS + 5; i++) store.upsertFlow(flow(i));
    expect(store.flowIds()).toHaveLength(store.MAX_ROWS);
    expect(store.flowIds()[0]).toBe('f-000006');
    expect(store.flow('f-000001')).toBeUndefined();
  });

  it('does not let a snapshot overwrite a newer live update', () => {
    store.upsertFlow(flow(1, { state: 'done', status: 200 }));
    store.upsertFlow(flow(1, { state: 'active' }), true);
    expect(store.flow('f-000001')!.state).toBe('done');
  });

  it('Clear deletes the traffic in mock serve, then shows what is left (pinned flows, flows in progress)', async () => {
    store.upsertFlow(flow(1, { state: 'done' }));
    store.upsertFlow(flow(2));
    store.upsertFlow(flow(3, { state: 'done', pinned: true }));
    store.selectFlow('f-000003');
    const fetchMock = vi.mocked(fetch);
    fetchMock.mockImplementation(async (_input, init) =>
      init?.method === 'DELETE'
        ? new Response(JSON.stringify({ cleared: 1 }), { status: 200 })
        : new Response(JSON.stringify({ flows: [flow(2)] }), { status: 200 }),
    );
    await store.clearTraffic();
    expect(fetchMock).toHaveBeenCalledWith('/api/flows', expect.objectContaining({ method: 'DELETE' }));
    expect(store.flowIds()).toEqual(['f-000003']); // at once: the pinned flow stays, and stays open
    expect(store.selectedFlow()).toBe('f-000003');
    await vi.waitFor(() => expect(store.flowIds()).toEqual(['f-000002', 'f-000003']));
  });
});

describe('live events', () => {
  it('applies a burst of events in one frame', () => {
    store.connect();
    const es = FakeES.last;
    for (let i = 1; i <= 300; i++) es.emit('flow', flow(i));
    expect(store.flowIds()).toHaveLength(0); // nothing rendered before the frame
    expect(frames).toHaveLength(1); // one frame requested for the whole burst
    runFrame();
    expect(store.flowIds()).toHaveLength(300);
  });

  it('applies only the last summary of a flow within a frame', () => {
    store.connect();
    const es = FakeES.last;
    es.emit('flow', flow(1));
    es.emit('flow', flow(1, { status: 200 }));
    es.emit('flow', flow(1, { state: 'done', status: 200, duration_ms: 5 }));
    runFrame();
    expect(store.flowIds()).toEqual(['f-000001']);
    expect(store.flow('f-000001')).toMatchObject({ state: 'done', duration_ms: 5 });
  });

  it('tells about changes made outside the dashboard, not its own', async () => {
    const { toasts } = await import('./toast');
    store.connect();
    const es = FakeES.last;
    es.emit('change', { what: 'added mock m1', by: 'dashboard' });
    es.emit('change', { what: 'added mock m2', by: 'mock (pid 1) ← node (pid 2)' });
    runFrame();
    expect(toasts().map((t) => t.msg)).toEqual(['added mock m2 (by mock (pid 1) ← node (pid 2))']);
  });

  it('empties on a "cleared" event, dropping updates from before it, but keeps a mock being typed', async () => {
    vi.mocked(fetch).mockImplementation(async () => new Response(JSON.stringify({ flows: [] }), { status: 200 }));
    store.connect();
    const es = FakeES.last;
    es.emit('flow', flow(1));
    es.emit('flow', flow(2));
    runFrame();
    es.emit('flow', flow(1, { state: 'done' })); // an update from before the clear, in the same frame
    es.emit('cleared', { cleared: 2 });
    runFrame();
    expect(store.flowIds()).toEqual([]);

    es.emit('flow', flow(3, { state: 'done' }));
    runFrame();
    store.selectFlow('f-000003');
    store.setMockThis(true);
    es.emit('cleared', { cleared: 1 }); // cleared from the CLI while a mock is being typed
    runFrame();
    expect(store.flowIds()).toEqual(['f-000003']);
    expect(store.mockThis()).toBe(true);
    store.setMockThis(false);
  });

  it('starts over when mock serve restarts (ids begin at 1 again)', async () => {
    const status = (started: string) => new Response(JSON.stringify({ started_at: started, watching: [] }), { status: 200 });
    const fetchMock = vi.mocked(fetch);
    fetchMock.mockResolvedValueOnce(status('2026-01-01T00:00:00Z'));
    await store.loadStatus();
    store.upsertFlow(flow(7, { state: 'done' }));
    store.upsertFlow(flow(8));
    fetchMock.mockImplementation(async (input) =>
      String(input).startsWith('/api/status')
        ? status('2026-01-01T01:00:00Z')
        : new Response(JSON.stringify({ flows: [], pending: [] }), { status: 200 }),
    );
    await store.loadStatus();
    expect(store.flowIds()).toEqual([]);
    store.upsertFlow(flow(1)); // seq 1 of the new process
    expect(store.flowIds()).toEqual(['f-000001']);
  });
});
