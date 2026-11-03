// The Mocks panel's layout: groups in order, each with its mocks in order,
// then the mocks in no group. This is also the order mocks act in (the first
// match answers), so every move here is a change of priority too. Pure
// functions, so drag and drop can be tested without a browser.
import type { Group, Mock } from './types';

export interface Layout {
  groups: string[]; // group ids, in order
  items: { id: string; group: string }[]; // every mock, in order; group "" for none
}

/** Where a dragged mock lands: in a group ("" for none), before a mock or (without one) at the end. */
export interface Spot {
  group: string;
  before?: string;
}

/** The layout of a list as the server sends it (already in order). */
export function layoutOf(mocks: Pick<Mock, 'id' | 'group'>[], groups: Pick<Group, 'id'>[]): Layout {
  return { groups: groups.map((g) => g.id), items: mocks.map((m) => ({ id: m.id, group: m.group ?? '' })) };
}

/** Items ordered as shown: by group order, then the ones in no group; otherwise as they were. */
export function arranged(l: Layout): Layout {
  const rank = (g: string) => (g && l.groups.includes(g) ? l.groups.indexOf(g) : l.groups.length);
  const items = l.items.map((it, i) => ({ it, i })).sort((a, b) => rank(a.it.group) - rank(b.it.group) || a.i - b.i);
  return { groups: l.groups, items: items.map((x) => x.it) };
}

/** Moves a mock to a spot. Dropping a mock right where it is changes nothing. */
export function moveMock(l: Layout, id: string, to: Spot): Layout {
  const it = l.items.find((x) => x.id === id);
  if (!it || to.before === id) return l;
  const rest = l.items.filter((x) => x.id !== id);
  const moved = { id, group: to.group };
  let at = to.before ? rest.findIndex((x) => x.id === to.before) : -1;
  if (at < 0) {
    // the end of the group: after its last mock, or where the group starts if it has none
    const last = rest.map((x) => x.group).lastIndexOf(to.group);
    at = last >= 0 ? last + 1 : rest.length;
  }
  rest.splice(at, 0, moved);
  return arranged({ groups: l.groups, items: rest });
}

/** Moves a group before another one, or (without one) to the end. */
export function moveGroup(l: Layout, id: string, before?: string): Layout {
  if (id === before || !l.groups.includes(id)) return l;
  const groups = l.groups.filter((g) => g !== id);
  const at = before ? groups.indexOf(before) : -1;
  groups.splice(at < 0 ? groups.length : at, 0, id);
  return arranged({ groups, items: l.items });
}

export const sameLayout = (a: Layout, b: Layout) =>
  a.groups.join() === b.groups.join() && a.items.map((x) => `${x.id}:${x.group}`).join() === b.items.map((x) => `${x.id}:${x.group}`).join();
