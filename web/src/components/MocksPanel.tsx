// The Mocks panel: groups (collapsible, named, switched on and off together)
// and the mocks in them, rearranged by drag and drop. The list order is the
// order mocks act in: the first switched-on match answers.
import { createMemo, createSignal, For, Show } from 'solid-js';
import { unwrap } from 'solid-js/store';
import { api } from '../api';
import type { Spot } from '../layout';
import {
  collapsed,
  createGroup,
  deleteGroup,
  dropGroup,
  dropMock,
  renameGroup,
  renaming,
  setGroupEnabled,
  setRenaming,
  toggleCollapsed,
  toggleMock,
  useInstead,
} from '../mocklist';
import { groups, mocks, refreshMocks, setMockDialog } from '../store';
import { guard, toast } from '../toast';
import type { Group, Mock } from '../types';
import { mockName, plural } from '../util';
import { Toggle } from './common';

const enc = encodeURIComponent;

/** Open the mock dialog on a copy, so a reload of the list cannot change the form. */
export const editMock = (m: Mock) => setMockDialog(structuredClone(unwrap(m)));

export async function deleteMock(m: Pick<Mock, 'id' | 'label' | 'method' | 'path'>): Promise<boolean> {
  if (!confirm(`Delete mock "${mockName(m)}"?`)) return false;
  await api(`/api/mocks/${enc(m.id)}`, undefined, 'DELETE');
  toast(`Deleted mock: ${mockName(m)}`, 'ok');
  refreshMocks();
  return true;
}

function kind(m: Mock): [string, string] {
  if (m.kind === 'response') return ['a-MOCK', `→ ${m.status} response`];
  if (m.kind === 'pause') return ['a-HELD', `⏸ pause ${m.phase}`];
  return ['a-REWRITE_REQ', '→ request edited'];
}

const shadowName = (id: string) => {
  const s = mocks().find((x) => x.id === id);
  return s ? mockName(s) : id;
};

// ---------- drag and drop ----------
// What is being dragged, and where it would land (with what to highlight).
type Drag = { kind: 'mock' | 'group'; id: string };
interface Target {
  spot?: Spot; // a mock's landing place
  groupBefore?: string | null; // a group's: before this group, or null for the end
  row?: { id: string; side: 'before' | 'after' }; // line above or below a mock
  into?: string; // a group ("" for none) highlighted as the place a mock goes in
  groupLine?: { id: string; side: 'before' | 'after' }; // line above or below a group
}
const [drag, setDrag] = createSignal<Drag | null>(null);
const [target, setTarget] = createSignal<Target | null>(null);
const endDrag = () => {
  setDrag(null);
  setTarget(null);
};

/** The mocks in a group ("" for none), in order. */
const membersOf = (group: string) => mocks().filter((m) => (m.group ?? '') === group);

function startDrag(e: DragEvent, d: Drag) {
  e.stopPropagation();
  e.dataTransfer?.setData(`application/x-mockctl-${d.kind}`, d.id); // some browsers start a drag only with data
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
  setDrag(d);
}

function MockRow(props: { m: Mock }) {
  const m = props.m; // a store item: its fields update in place
  const mark = () => {
    const r = target()?.row;
    return r && r.id === m.id ? r.side : '';
  };
  const onDragOver = (e: DragEvent) => {
    const d = drag();
    if (d?.kind !== 'mock' || d.id === m.id) return; // a group drag is handled by its block
    e.preventDefault();
    e.stopPropagation();
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const after = e.clientY > r.top + r.height / 2;
    const group = m.group ?? '';
    const list = membersOf(group);
    const before = after ? list[list.findIndex((x) => x.id === m.id) + 1]?.id : m.id;
    setTarget({ spot: { group, before }, row: { id: m.id, side: after ? 'after' : 'before' } });
  };
  return (
    <li
      class="mock"
      data-mock={m.id}
      classList={{
        off: !m.enabled,
        shadowed: m.enabled && !!m.shadowed_by,
        dragging: drag()?.id === m.id,
        'drop-before': mark() === 'before',
        'drop-after': mark() === 'after',
      }}
      draggable={true}
      onDragStart={(e) => startDrag(e, { kind: 'mock', id: m.id })}
      onDragEnd={endDrag}
      onDragOver={onDragOver}
    >
      <span class="grip" title="Drag to move: into a group, or up and down (higher in the list wins)" aria-hidden="true">
        ⠿
      </span>
      <Toggle
        checked={m.enabled}
        title={m.enabled ? 'Switch off' : 'Switch on'}
        label={`Mock ${mockName(m)}`}
        onChange={(on) => guard(toggleMock(m, on))}
      />
      <div class="grow mbody" title="Click to edit" onClick={() => editMock(m)}>
        <Show when={m.label}>
          <b class="ell">{m.label}</b>
        </Show>
        <div class="mline mono">
          <b>{m.method || 'ANY'}</b>
          <span class="ell grow" title={m.path}>
            {m.path}
          </span>
        </div>
        <div class="mline small">
          <span class={`badge ${kind(m)[0]}`}>{kind(m)[1]}</span>
          <span class="mono muted ell grow" title={m.host}>
            {m.host}
          </span>
          <span class="muted" title="Times used since it was saved">
            {plural(m.hits ?? 0, 'hit')}
          </span>
        </div>
        <Show when={m.enabled && m.shadowed_by}>
          {(by) => (
            <div class="shadow-note small" onClick={(e) => e.stopPropagation()}>
              ⚠ Never {m.kind === 'pause' ? 'holds' : 'answers'}: <b>{shadowName(by())}</b> matches these requests first (mocks higher in the list
              win).{' '}
              <button type="button" class="mini" onClick={() => guard(useInstead(m))}>
                Use this one
              </button>
            </div>
          )}
        </Show>
      </div>
      <button type="button" class="x" title="Delete" onClick={() => guard(deleteMock(m))}>
        ×
      </button>
    </li>
  );
}

function GroupName(props: { g: Group }) {
  let cancelled = false;
  const done = (el: HTMLInputElement) => {
    setRenaming(null);
    if (!cancelled) guard(renameGroup(props.g, el.value));
  };
  return (
    <Show
      when={renaming() === props.g.id}
      fallback={
        <span class="gname" title="Double-click to rename" onDblClick={() => setRenaming(props.g.id)}>
          {props.g.name}
        </span>
      }
    >
      <input
        class="gname-input"
        aria-label="Group name"
        value={props.g.name}
        maxLength={60}
        ref={(el) =>
          queueMicrotask(() => {
            el.focus();
            el.select();
          })
        }
        onKeyDown={(e) => {
          if (e.key === 'Enter') e.currentTarget.blur();
          if (e.key === 'Escape') {
            cancelled = true;
            e.currentTarget.blur();
          }
        }}
        onBlur={(e) => done(e.currentTarget)}
      />
    </Show>
  );
}

function GroupBlock(props: { g: Group; next?: string }) {
  const g = props.g;
  const members = createMemo(() => membersOf(g.id));
  const on = () => members().filter((m) => m.enabled).length;
  const isCollapsed = () => collapsed().has(g.id);
  const line = () => {
    const l = target()?.groupLine;
    return l && l.id === g.id ? l.side : '';
  };
  // Dragging a mock onto the header (or an empty group) puts it at the end of the group.
  const intoGroup = (e: DragEvent) => {
    if (drag()?.kind !== 'mock') return;
    e.preventDefault();
    e.stopPropagation();
    setTarget({ spot: { group: g.id }, into: g.id });
  };
  // Dragging a group over another one: above or below it.
  const overGroup = (e: DragEvent) => {
    const d = drag();
    if (d?.kind !== 'group' || d.id === g.id) return;
    e.preventDefault();
    e.stopPropagation();
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const after = e.clientY > r.top + Math.min(r.height / 2, 18);
    setTarget({ groupBefore: after ? (props.next ?? null) : g.id, groupLine: { id: g.id, side: after ? 'after' : 'before' } });
  };
  return (
    <li
      class="group"
      data-group={g.id}
      classList={{
        collapsed: isCollapsed(),
        dragging: drag()?.id === g.id,
        'drop-into': target()?.into === g.id,
        'gdrop-before': line() === 'before',
        'gdrop-after': line() === 'after',
      }}
      onDragOver={overGroup}
    >
      <div
        class="ghead"
        draggable={renaming() !== g.id}
        onDragStart={(e) => startDrag(e, { kind: 'group', id: g.id })}
        onDragEnd={endDrag}
        onDragOver={(e) => (drag()?.kind === 'mock' ? intoGroup(e) : overGroup(e))}
        onClick={(e) => {
          if (!(e.target as Element).closest('button, input, label')) toggleCollapsed(g.id);
        }}
      >
        <button
          type="button"
          class="chev"
          aria-expanded={!isCollapsed()}
          title={isCollapsed() ? 'Show its mocks' : 'Hide its mocks'}
          onClick={() => toggleCollapsed(g.id)}
        >
          {isCollapsed() ? '▸' : '▾'}
        </button>
        <Toggle
          checked={on() > 0}
          title={
            on() > 0
              ? `${on()} of ${members().length} on: switch the group off`
              : 'Off: switch the group on (of mocks with the same match, only the top one comes on)'
          }
          label={`Group ${g.name}`}
          onChange={(v) => guard(setGroupEnabled(g, v))}
        />
        <GroupName g={g} />
        <span class="muted small" title="Mocks switched on">
          {on()}/{members().length}
        </span>
        <button type="button" class="mini ghost" title="Rename" onClick={() => setRenaming(g.id)}>
          ✎
        </button>
        <button type="button" class="x" title="Delete the group (its mocks stay)" onClick={() => guard(deleteGroup(g))}>
          ×
        </button>
      </div>
      <Show when={!isCollapsed()}>
        <ul class="gbody">
          <For each={members()} fallback={<li class="gempty" onDragOver={intoGroup}>Drag mocks here</li>}>
            {(m) => <MockRow m={m} />}
          </For>
        </ul>
      </Show>
    </li>
  );
}

export function MocksPanel() {
  const loose = createMemo(() => membersOf(''));
  // Over empty space: a mock goes to the end, out of any group; a group goes last.
  const overList = (e: DragEvent) => {
    const d = drag();
    if (!d) return;
    e.preventDefault();
    if (d.kind === 'mock') setTarget({ spot: { group: '' }, into: '' });
    else {
      const last = groups()[groups().length - 1];
      setTarget({ groupBefore: null, groupLine: last && last.id !== d.id ? { id: last.id, side: 'after' } : undefined });
    }
  };
  const onDrop = (e: DragEvent) => {
    e.preventDefault();
    const d = drag();
    const t = target();
    endDrag();
    if (!d || !t) return;
    if (d.kind === 'mock' && t.spot) guard(dropMock(d.id, t.spot));
    if (d.kind === 'group' && t.groupBefore !== undefined) guard(dropGroup(d.id, t.groupBefore ?? undefined));
  };
  return (
    <section id="mock-col" class="col" aria-label="Mocks">
      <div class="phead">
        <h2 class="grow">Mocks</h2>
        <button type="button" title="A named group: drag mocks into it, switch them on and off together" onClick={() => guard(createGroup())}>
          + Group
        </button>
        <button type="button" class="primary" title="Create a mock for any URL" onClick={() => setMockDialog({})}>
          + New
        </button>
      </div>
      <ul id="mocks" class="scroll" onDragOver={overList} onDrop={onDrop}>
        <For each={groups()}>{(g, i) => <GroupBlock g={g} next={groups()[i() + 1]?.id} />}</For>
        <Show when={groups().length}>
          <li class="nogroup" classList={{ 'drop-into': target()?.into === '' }} onDragOver={overList}>
            Not in a group
            <Show when={!loose().length}>
              <span class="muted"> · drag a mock here to take it out of its group</span>
            </Show>
          </li>
        </Show>
        <For
          each={loose()}
          fallback={
            <Show when={!groups().length}>
              <li class="empty">No mocks yet. Click a request in Traffic and switch on "Mock this", or use + New.</li>
            </Show>
          }
        >
          {(m) => <MockRow m={m} />}
        </For>
      </ul>
    </section>
  );
}
