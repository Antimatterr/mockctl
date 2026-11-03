// What the Mocks panel does: switch mocks and groups on and off, pick one
// version of a mock over another, and rearrange the list (which is also the
// order mocks act in: the first match answers).
import { createSignal } from 'solid-js';
import { unwrap } from 'solid-js/store';
import { api } from './api';
import { layoutOf, moveGroup, moveMock, sameLayout, type Layout, type Spot } from './layout';
import { groups, loadMocks, mocks, refreshMocks, setMockEnabled, showMocks } from './store';
import { guard, toast } from './toast';
import type { Group, Mock } from './types';
import { mockName } from './util';

const enc = encodeURIComponent;
const setEnabled = (id: string, on: boolean) => api<Mock>(`/api/mocks/${enc(id)}/enabled`, { enabled: on });

/** The list now (not after the debounced refresh), so notes and counts are right before any notice. */
async function reload() {
  await loadMocks().catch(() => {});
  refreshMocks(); // and the status bar's counts
}

/** Same kind and the same match: only the first one switched on can ever answer (or hold). */
export const twins = (a: Mock, b: Mock) =>
  a.id !== b.id &&
  a.kind === b.kind &&
  a.kind !== 'request' && // every matching request mock applies
  a.method.toUpperCase() === b.method.toUpperCase() &&
  a.host.toLowerCase() === b.host.toLowerCase() &&
  a.path.toLowerCase() === b.path.toLowerCase() &&
  (a.kind !== 'pause' || a.phase === b.phase);

const copy = (m: Mock): Mock => ({ ...unwrap(m) });

/** Puts mocks back as they were: each to its saved on/off state. */
async function restore(states: [string, boolean][]) {
  try {
    for (const [id, on] of states) await setEnabled(id, on);
  } finally {
    await reload();
  }
}

function announce(what: string, off: Mock[], undo: [string, boolean][]) {
  const names = off.map((x) => `"${mockName(x)}"`).join(', ');
  toast(`${what}; switched off ${names}: only one can answer the same requests.`, 'info', {
    label: 'Undo',
    run: () => guard(restore(undo)),
  });
}

/**
 * Switching a mock on switches off its twins (the same match), so mocks
 * kept as versions of one response (V1, V2) act as a choice of one.
 */
export async function toggleMock(m: Mock, on: boolean) {
  const off = on ? mocks().filter((x) => x.enabled && twins(x, m)).map(copy) : [];
  const me = copy(m);
  setMockEnabled(m.id, on); // flip at once; the reload puts it back if a call fails
  off.forEach((x) => setMockEnabled(x.id, false));
  try {
    await setEnabled(m.id, on);
    for (const x of off) await setEnabled(x.id, false);
  } finally {
    await reload();
  }
  if (off.length) announce(`"${mockName(me)}" answers these requests now`, off, [[me.id, false], ...off.map((x) => [x.id, true] as [string, boolean])]);
}

/** "Use this one": switch off the mocks that answer before this one. */
export async function useInstead(m: Mock) {
  const me = copy(m);
  const off: Mock[] = [];
  let by = m.shadowed_by;
  try {
    for (let i = 0; by && i < 10; i++) {
      const s = mocks().find((x) => x.id === by);
      if (!s) break;
      off.push(copy(s));
      setMockEnabled(s.id, false);
      await setEnabled(s.id, false);
      by = (await setEnabled(me.id, true))?.shadowed_by; // anything else still in front of it?
    }
  } finally {
    await reload();
  }
  if (off.length) announce(`"${mockName(me)}" answers these requests now`, off, off.map((x) => [x.id, true]));
}

// ---------- groups ----------

const COLLAPSED_KEY = 'mockctl.collapsedGroups';
const [collapsed, setCollapsed] = createSignal<Set<string>>(new Set(JSON.parse(globalThis.localStorage?.getItem(COLLAPSED_KEY) ?? '[]')));
export { collapsed };
export function toggleCollapsed(id: string) {
  const next = new Set(collapsed());
  if (!next.delete(id)) next.add(id);
  setCollapsed(next);
  globalThis.localStorage?.setItem(COLLAPSED_KEY, JSON.stringify([...next]));
}

/** The group currently being named in place (a new one, or after ✎). */
export const [renaming, setRenaming] = createSignal<string | null>(null);

export async function createGroup() {
  const taken = new Set(groups().map((g) => g.name.toLowerCase()));
  let name = 'New group';
  for (let i = 2; taken.has(name.toLowerCase()); i++) name = `New group ${i}`;
  const g = await api<Group>('/api/groups', { name });
  await reload();
  setRenaming(g.id);
}

export async function renameGroup(g: Group, name: string) {
  name = name.trim();
  if (!name || name === g.name) return;
  try {
    await api<Group>(`/api/groups/${enc(g.id)}`, { name }, 'PUT');
  } finally {
    await reload();
  }
}

export async function deleteGroup(g: Group) {
  const n = mocks().filter((m) => m.group === g.id).length;
  if (n && !confirm(`Delete the group "${g.name}"? Its ${n} mock${n === 1 ? '' : 's'} stay, outside any group.`)) return;
  try {
    await api(`/api/groups/${enc(g.id)}`, undefined, 'DELETE');
  } finally {
    await reload();
  }
}

/**
 * Switches a group off, or on. The switch shows on while any of its mocks is
 * on. Switching on, mock leaves off the group's mocks that could never act
 * (of V1 and V2, only one comes on), and the group takes over: mocks outside
 * it with the same match as one that came on are switched off (with Undo).
 */
export async function setGroupEnabled(g: Group, on: boolean) {
  const members = mocks().filter((m) => m.group === g.id).map(copy);
  if (!on) members.forEach((m) => setMockEnabled(m.id, false)); // at once; switching on waits for mock's choice
  let off: Mock[] = [];
  try {
    const r = await api<{ changed: Mock[] }>(`/api/groups/${enc(g.id)}/enabled`, { enabled: on });
    const cameOn = on ? (r?.changed ?? []) : [];
    off = mocks()
      .filter((x) => x.enabled && x.group !== g.id && cameOn.some((m) => twins(m, x)))
      .map(copy);
    for (const x of off) await setEnabled(x.id, false);
  } finally {
    await reload();
  }
  if (off.length) {
    const undo = [...members.map((m) => [m.id, m.enabled] as [string, boolean]), ...off.map((x) => [x.id, true] as [string, boolean])];
    announce(`Group "${g.name}" is on`, off, undo);
  }
}

// ---------- rearranging (drag and drop) ----------

/** Shows a new arrangement at once, then saves it; the list is reloaded either way. */
async function applyLayout(next: Layout) {
  const cur = layoutOf(mocks(), groups());
  if (sameLayout(cur, next)) return;
  const byId = new Map(mocks().map((m) => [m.id, unwrap(m)]));
  const gById = new Map(groups().map((g) => [g.id, { ...unwrap(g) }]));
  showMocks(
    next.items.map((it) => ({ ...byId.get(it.id)!, group: it.group || undefined })),
    next.groups.map((id) => gById.get(id)!),
  );
  try {
    await api('/api/mocks/layout', { groups: next.groups, mocks: next.items }, 'PUT');
  } finally {
    await reload();
  }
}

export const dropMock = (id: string, to: Spot) => applyLayout(moveMock(layoutOf(mocks(), groups()), id, to));
export const dropGroup = (id: string, before?: string) => applyLayout(moveGroup(layoutOf(mocks(), groups()), id, before));
