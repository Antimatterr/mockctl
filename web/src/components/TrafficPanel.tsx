// The live traffic table. Only the rows in view (plus a margin) exist in the
// DOM, so 500 flows cost the same to render as 30, and new flows never re-render old rows.
import { batch, createEffect, createMemo, createSelector, createSignal, For, on, onCleanup, onMount, Show } from 'solid-js';
import { clearTraffic, filters, flow, flowIds, ruleName, selectedFlow, selectFlow, setFilters } from '../store';
import { guard } from '../toast';
import type { FlowSummary } from '../types';
import { fmtDuration, fmtTime, isStatic, plural, statusClass, statusText } from '../util';
import { Badges } from './common';
import { FlowDetail } from './FlowDetail';

export const ROW_H = 22; // px; must match .row in styles.css
const HEAD_H = 26; // px; must match .thead
const OVERSCAN = 10;

function visible(f: FlowSummary, q: string, hidePass: boolean, hideStatic: boolean, pinnedOnly: boolean): boolean {
  if (pinnedOnly && !f.pinned) return false;
  const acts = f.actions ?? [];
  // A pinned flow was kept on purpose: the hide-PASS and hide-static filters leave it.
  if (!f.pinned && hidePass && acts.length && acts.every((a) => a === 'PASS')) return false;
  if (!f.pinned && hideStatic && isStatic(f)) return false;
  return (
    !q ||
    (f.url ?? '').toLowerCase().includes(q) ||
    (f.rules ?? []).some((r) => r.toLowerCase().includes(q) || ruleName(r).toLowerCase().includes(q))
  );
}

export function TrafficPanel() {
  const shown = createMemo(() => {
    const q = filters.q.trim().toLowerCase();
    const { hidePass, hideStatic, pinnedOnly } = filters;
    return flowIds().filter((id) => visible(flow(id)!, q, hidePass, hideStatic, pinnedOnly));
  });
  const pinnedCount = createMemo(() => flowIds().filter((id) => flow(id)?.pinned).length);
  const count = () => {
    const n = shown().length;
    const total = flowIds().length;
    return n === total ? plural(n, 'flow') : `${n} of ${total} flows`;
  };
  return (
    <section id="traffic-col" class="col" aria-label="Traffic">
      <div class="phead">
        <h2>Traffic</h2>
        <input
          id="filter"
          type="search"
          placeholder="Filter by URL or rule"
          aria-label="Filter flows"
          value={filters.q}
          onInput={(e) => setFilters('q', e.currentTarget.value)}
        />
        <label>
          <input type="checkbox" checked={filters.hidePass} onChange={(e) => setFilters('hidePass', e.currentTarget.checked)} /> hide PASS
        </label>
        <label title="Hide JS, CSS, images and fonts">
          <input type="checkbox" checked={filters.hideStatic} onChange={(e) => setFilters('hideStatic', e.currentTarget.checked)} /> hide
          static
        </label>
        <label>
          <input type="checkbox" checked={filters.autoscroll} onChange={(e) => setFilters('autoscroll', e.currentTarget.checked)} /> auto-scroll
        </label>
        <Show when={pinnedCount() || filters.pinnedOnly}>
          <button
            type="button"
            class="pins"
            classList={{ on: filters.pinnedOnly }}
            aria-pressed={filters.pinnedOnly}
            disabled={!pinnedCount() && !filters.pinnedOnly}
            title={
              pinnedCount()
                ? 'Show only pinned requests. Pinned requests stay through Clear.'
                : 'No pinned requests yet: pin one from its detail pane to keep it through Clear.'
            }
            onClick={() => setFilters('pinnedOnly', (v) => !v)}
          >
            📌 {pinnedCount()}
          </button>
        </Show>
        <button
          type="button"
          title="Delete the captured traffic from mock: here, in `mock log` and for Claude. Pinned requests and requests still in progress stay."
          onClick={() => guard(clearTraffic())}
        >
          Clear
        </button>
        <span class="muted small">{count()}</span>
      </div>
      <FlowTable ids={shown} />
      <FlowDetail />
    </section>
  );
}

function FlowTable(props: { ids: () => string[] }) {
  let box!: HTMLDivElement;
  const [scrollTop, setScrollTop] = createSignal(0);
  const [viewH, setViewH] = createSignal(0);
  let boxTop = 0; // the box's real scroll position, as last set or seen
  let pinned = true; // at the bottom: keep following new flows

  const range = createMemo(
    () => {
      const n = props.ids().length;
      const first = Math.max(0, Math.floor(scrollTop() / ROW_H) - OVERSCAN);
      const last = Math.min(n, Math.ceil((scrollTop() + viewH()) / ROW_H) + OVERSCAN);
      return { first, last };
    },
    { first: 0, last: 0 },
    { equals: (a, b) => a.first === b.first && a.last === b.last },
  );
  const windowIds = createMemo(() => props.ids().slice(range().first, range().last));

  // To scroll, set scrollTop(): the rows for the new position render first and
  // this effect (effects run after rendering) moves the box after them. Each
  // frame then needs one layout, and the new bottom never flashes empty.
  createEffect(() => {
    const top = scrollTop();
    if (Math.abs(top - boxTop) >= 1) {
      box.scrollTop = top;
      boxTop = box.scrollTop;
    }
  });
  const bottom = () => Math.max(0, HEAD_H + props.ids().length * ROW_H - viewH());
  const follow = () => {
    if (filters.autoscroll && pinned) setScrollTop(bottom());
  };

  onMount(() => {
    setViewH(box.clientHeight);
    const ro = new ResizeObserver(() => {
      batch(() => {
        setViewH(box.clientHeight);
        follow();
      });
    });
    ro.observe(box);
    onCleanup(() => ro.disconnect());
  });

  createEffect(on(() => props.ids().length, follow));
  createEffect(
    on(
      () => filters.autoscroll,
      (on) => {
        if (on) {
          pinned = true;
          follow();
        }
      },
      { defer: true },
    ),
  );

  // Keep the selected row in view, e.g. when the detail drawer opens over it.
  createEffect(
    on([selectedFlow, viewH], ([id, h]) => {
      const i = id ? props.ids().indexOf(id) : -1;
      if (i < 0 || !h) return;
      const top = i * ROW_H;
      if (top < scrollTop()) setScrollTop(top);
      else if (HEAD_H + top + ROW_H > scrollTop() + h) setScrollTop(HEAD_H + top + ROW_H - h);
    }),
  );

  const onScroll = () => {
    boxTop = box.scrollTop;
    setScrollTop(boxTop);
    pinned = boxTop >= bottom() - ROW_H;
  };

  const isSelected = createSelector(selectedFlow);
  return (
    <div id="log" ref={box} onScroll={onScroll} role="table" aria-label="Flows" aria-rowcount={props.ids().length}>
      <div class="thead" role="row">
        <span role="columnheader">Time</span>
        <span role="columnheader">Method</span>
        <span role="columnheader">Host</span>
        <span role="columnheader">Path</span>
        <span role="columnheader">Status</span>
        <span role="columnheader">Actions</span>
        <span role="columnheader">Rules</span>
        <span role="columnheader" class="num">
          Duration
        </span>
      </div>
      <div class="vbody" style={{ height: `${props.ids().length * ROW_H}px` }}>
        <For each={windowIds()}>{(id, i) => <Row id={id} top={(range().first + i()) * ROW_H} selected={isSelected(id)} />}</For>
      </div>
    </div>
  );
}

const GONE = { rules: [], actions: [], state: 'done' } as unknown as FlowSummary;

function Row(props: { id: string; top: number; selected: boolean }) {
  const f = () => flow(props.id) ?? GONE; // GONE only for the moment a dropped row is being removed
  const rules = createMemo(() => (f().rules ?? []).map(ruleName).join(', '));
  return (
    <div
      class="row"
      role="row"
      classList={{ held: f().state === 'held', error: !!f().error, sel: props.selected, pinned: !!f().pinned }}
      style={{ transform: `translateY(${props.top}px)` }}
      onClick={() => selectFlow(props.id)}
    >
      <span class="mono muted" title={f().pinned ? 'Pinned: stays through Clear' : undefined}>
        {fmtTime(f().start)}
      </span>
      <span class="mono">{f().method}</span>
      <span class="mono" title={f().host}>
        {f().host}
      </span>
      <span class="mono" title={f().url}>
        {f().path}
      </span>
      <span class={statusClass(f().status)} title={f().error || ''}>
        {statusText(f())}
      </span>
      <span>
        <Badges list={f().actions} />
      </span>
      <span class="mono small" title={rules()}>
        {rules()}
      </span>
      <span class="mono muted num">{fmtDuration(f())}</span>
    </div>
  );
}
