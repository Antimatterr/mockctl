import { cleanup, render } from '@solidjs/testing-library';
import { batch } from 'solid-js';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { flowIds, forgetFlows, setFilters, upsertFlow } from '../store';
import type { FlowSummary } from '../types';
import { ROW_H, TrafficPanel } from './TrafficPanel';

// Each test numbers its flows above the last test's, so no test sees another's.
let base = 0;
const flow = (n: number, over: Partial<FlowSummary> = {}): FlowSummary => ({
  id: `f-${base + n}`,
  seq: base + n,
  start: '2026-01-01T00:00:00Z',
  duration_ms: 0,
  method: 'GET',
  url: `https://api.example.com/items/${n}`,
  host: 'api.example.com',
  path: `/items/${n}`,
  status: 0,
  actions: ['PASS'],
  rules: [],
  error: '',
  state: 'active',
  content_type: 'application/json',
  ...over,
});

beforeAll(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 200 })));
});

beforeEach(() => {
  forgetFlows();
  base += 10_000;
  setFilters({ q: '', hidePass: false, hideStatic: true, autoscroll: false, pinnedOnly: false });
});

// jsdom has no layout: give the scroll box a size and a position by hand.
function scrollBox(box: HTMLElement, top: number, height: number) {
  Object.defineProperty(box, 'clientHeight', { configurable: true, value: height });
  Object.defineProperty(box, 'scrollHeight', { configurable: true, value: flowIds().length * ROW_H + 26 });
  Object.defineProperty(box, 'scrollTop', { configurable: true, writable: true, value: top });
  box.dispatchEvent(new Event('scroll'));
}

const rowPaths = (el: HTMLElement) => [...el.querySelectorAll('.row')].map((r) => r.children[3].textContent);

// Each test renders into the page; remove it afterwards (ids must stay unique).
afterEach(cleanup);

describe('TrafficPanel', () => {
  it('renders only the rows in view, however many flows there are', () => {
    batch(() => {
      for (let i = 1; i <= 500; i++) upsertFlow(flow(i));
    });
    const { container } = render(() => <TrafficPanel />);
    const box = container.querySelector('#log') as HTMLElement;
    scrollBox(box, 0, 20 * ROW_H);
    expect(container.querySelectorAll('.row').length).toBeLessThanOrEqual(40);
    expect(rowPaths(container)[0]).toBe('/items/1');

    scrollBox(box, 300 * ROW_H, 20 * ROW_H);
    const paths = rowPaths(container);
    expect(paths.length).toBeLessThanOrEqual(42);
    expect(paths).toContain('/items/301');
    expect(paths).not.toContain('/items/1');
    expect(container.textContent).toContain('500 flows');
  });

  it('updates a row in place when its flow changes', () => {
    upsertFlow(flow(1));
    upsertFlow(flow(2));
    const { container } = render(() => <TrafficPanel />);
    const first = container.querySelector('.row')!;
    upsertFlow(flow(1, { state: 'done', status: 503, duration_ms: 12 }));
    expect(container.querySelector('.row')).toBe(first); // same element, not re-created
    expect(first.textContent).toContain('503');
    expect(first.textContent).toContain('12 ms');
  });

  it('filters by URL and hides static files', () => {
    upsertFlow(flow(1));
    upsertFlow(flow(2, { path: '/app.js', url: 'https://api.example.com/app.js' }));
    upsertFlow(flow(3, { path: '/orders', url: 'https://api.example.com/orders' }));
    const { container } = render(() => <TrafficPanel />);
    expect(rowPaths(container)).toEqual(['/items/1', '/orders']);
    setFilters('q', 'ORDERS');
    expect(rowPaths(container)).toEqual(['/orders']);
    expect(container.textContent).toContain('1 of 3 flows');
  });

  it('shows pinned flows whatever the hide filters say, and can show only them', () => {
    setFilters({ hidePass: true });
    upsertFlow(flow(1)); // PASS: hidden by "hide PASS"
    upsertFlow(flow(2, { pinned: true })); // PASS too, but pinned
    upsertFlow(flow(3, { path: '/app.js', url: 'https://api.example.com/app.js', pinned: true })); // static, but pinned
    upsertFlow(flow(4, { actions: ['MOCK'] }));
    const { container } = render(() => <TrafficPanel />);
    expect(rowPaths(container)).toEqual(['/items/2', '/app.js', '/items/4']);
    expect(container.querySelectorAll('.row.pinned')).toHaveLength(2);
    const toggle = container.querySelector('button.pins') as HTMLButtonElement;
    expect(toggle.textContent).toContain('2');
    toggle.click();
    expect(rowPaths(container)).toEqual(['/items/2', '/app.js']);
    expect(toggle.getAttribute('aria-pressed')).toBe('true');
  });
});
