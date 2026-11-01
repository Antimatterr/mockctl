import { cleanup, render } from '@solidjs/testing-library';
import { afterEach, describe, expect, it } from 'vitest';
import { clampShare, DEFAULT_SHARE, DetailResizer, detailShare } from './DetailResizer';

// jsdom has no layout: the traffic column is 1000px tall, from y=100 to y=1100.
function mount() {
  const { container } = render(() => (
    <div id="traffic-col">
      <DetailResizer />
    </div>
  ));
  const col = container.querySelector('#traffic-col') as HTMLElement;
  col.getBoundingClientRect = () => ({ top: 100, bottom: 1100, height: 1000, left: 0, right: 0, width: 0, x: 0, y: 100, toJSON() {} }) as DOMRect;
  const handle = container.querySelector('.resizer') as HTMLElement;
  handle.dispatchEvent(new MouseEvent('dblclick', { bubbles: true })); // start from the default
  return handle;
}
const Pointer = (globalThis.PointerEvent ?? MouseEvent) as typeof MouseEvent;
const pointer = (type: string, clientY: number) => new Pointer(type, { bubbles: true, clientY, button: 0 });
const key = (k: string) => new KeyboardEvent('keydown', { key: k, bubbles: true });

// Each test renders into the page; remove it afterwards (ids must stay unique).
afterEach(cleanup);

describe('DetailResizer', () => {
  it('resizes the pane by dragging its top edge, within limits, and remembers it', () => {
    const h = mount();
    expect(detailShare()).toBe(DEFAULT_SHARE);
    h.dispatchEvent(pointer('pointerdown', 620));
    expect(document.body.classList.contains('resizing')).toBe(true);
    h.dispatchEvent(pointer('pointermove', 300)); // edge at y=300: the pane is 800 of 1000px
    expect(detailShare()).toBeCloseTo(0.8);
    h.dispatchEvent(pointer('pointermove', 1095)); // nearly closed: stops at the minimum
    expect(detailShare()).toBeCloseTo(0.12);
    h.dispatchEvent(pointer('pointermove', 120)); // nearly full: the table keeps its room
    expect(detailShare()).toBeCloseTo(0.86);
    h.dispatchEvent(pointer('pointerup', 120));
    expect(document.body.classList.contains('resizing')).toBe(false);
    expect(localStorage.getItem('mockctl.detailHeight')).toBe(String(detailShare()));
    h.dispatchEvent(pointer('pointermove', 500)); // no longer dragging
    expect(detailShare()).toBeCloseTo(0.86);
  });

  it('moves with the arrow keys and resets on double-click', () => {
    const h = mount();
    h.dispatchEvent(key('ArrowUp'));
    expect(detailShare()).toBeCloseTo(DEFAULT_SHARE + 0.05);
    h.dispatchEvent(key('ArrowDown'));
    h.dispatchEvent(key('ArrowDown'));
    expect(detailShare()).toBeCloseTo(DEFAULT_SHARE - 0.05);
    expect(h.getAttribute('aria-valuenow')).toBe(String(Math.round((DEFAULT_SHARE - 0.05) * 100)));
    h.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    expect(detailShare()).toBe(DEFAULT_SHARE);
  });

  it('keeps both the table and the pane usable at any height', () => {
    expect(clampShare(0.95, 1000)).toBeCloseTo(0.86);
    expect(clampShare(0.01, 1000)).toBeCloseTo(0.12);
    expect(clampShare(0.2, 400)).toBeCloseTo(0.3); // the pane keeps ~120px
    expect(clampShare(0.9, 400)).toBeCloseTo(0.65); // the table keeps ~140px
  });
});
