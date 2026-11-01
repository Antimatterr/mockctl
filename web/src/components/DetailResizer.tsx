// The draggable top edge of the flow detail pane. Its height is a share of
// the traffic column, remembered across reloads, so it fits any window size.
import { createSignal } from 'solid-js';

const KEY = 'mockctl.detailHeight';
export const DEFAULT_SHARE = 0.52;
const STEP = 0.05; // per arrow key

function saved(): number {
  const v = Number(globalThis.localStorage?.getItem(KEY));
  return v > 0 && v < 1 ? v : DEFAULT_SHARE;
}

const [share, setShare] = createSignal(saved());
/** The detail pane's height as a share (0–1) of the traffic column. */
export { share as detailShare };

function save(v: number) {
  setShare(v);
  globalThis.localStorage?.setItem(KEY, String(v));
}

/** Keeps both the table and the pane usable: at least ~140px for the table and its filters, ~120px for the pane. */
export function clampShare(v: number, columnHeight: number): number {
  const lo = Math.max(0.12, columnHeight ? 120 / columnHeight : 0);
  const hi = Math.min(0.88, columnHeight ? 1 - 140 / columnHeight : 1);
  return Math.min(Math.max(v, lo), Math.max(lo, hi));
}

export function DetailResizer() {
  const [dragging, setDragging] = createSignal(false);
  let column: DOMRect | undefined;
  const columnOf = (el: Element) => el.closest('#traffic-col')?.getBoundingClientRect();
  const stop = () => {
    if (!dragging()) return;
    setDragging(false);
    document.body.classList.remove('resizing');
    save(share()); // store once, at the end of the drag
  };
  return (
    <div
      class="resizer"
      classList={{ dragging: dragging() }}
      role="separator"
      aria-orientation="horizontal"
      aria-label="Resize the detail pane (drag, or ↑ / ↓; double-click resets)"
      aria-valuemin={12}
      aria-valuemax={88}
      aria-valuenow={Math.round(share() * 100)}
      tabIndex={0}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        column = columnOf(e.currentTarget);
        if (!column?.height) return;
        e.preventDefault();
        e.currentTarget.setPointerCapture?.(e.pointerId);
        setDragging(true);
        document.body.classList.add('resizing');
      }}
      onPointerMove={(e) => {
        if (!dragging() || !column?.height) return;
        setShare(clampShare((column.bottom - e.clientY) / column.height, column.height));
      }}
      onPointerUp={stop}
      onPointerCancel={stop}
      onLostPointerCapture={stop}
      onDblClick={() => save(DEFAULT_SHARE)}
      onKeyDown={(e) => {
        const step = e.key === 'ArrowUp' ? STEP : e.key === 'ArrowDown' ? -STEP : 0;
        if (!step) return;
        e.preventDefault();
        const height = columnOf(e.currentTarget)?.height ?? 0;
        save(clampShare(share() + step, height));
      }}
    />
  );
}
