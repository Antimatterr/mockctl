import { describe, expect, it } from 'vitest';
import { arranged, layoutOf, moveGroup, moveMock, sameLayout } from './layout';

const show = (l: ReturnType<typeof layoutOf>) => l.items.map((x) => `${x.id}:${x.group}`).join(' ');
// g1: m1 m2 · g2: m3 · none: m4 m5
const start = layoutOf(
  [
    { id: 'm1', group: 'g1' },
    { id: 'm2', group: 'g1' },
    { id: 'm3', group: 'g2' },
    { id: 'm4' },
    { id: 'm5', group: '' },
  ],
  [{ id: 'g1' }, { id: 'g2' }],
);

describe('mock layout', () => {
  it('moves a mock within its group, in front of another', () => {
    expect(show(moveMock(start, 'm2', { group: 'g1', before: 'm1' }))).toBe('m2:g1 m1:g1 m3:g2 m4: m5:');
  });

  it('moves a mock into another group, at the end or before a mock', () => {
    expect(show(moveMock(start, 'm4', { group: 'g1' }))).toBe('m1:g1 m2:g1 m4:g1 m3:g2 m5:');
    expect(show(moveMock(start, 'm5', { group: 'g2', before: 'm3' }))).toBe('m1:g1 m2:g1 m5:g2 m3:g2 m4:');
  });

  it('moves a mock out of its group, and into an empty group', () => {
    expect(show(moveMock(start, 'm1', { group: '' }))).toBe('m2:g1 m3:g2 m4: m5: m1:');
    const empty = { ...start, groups: ['g1', 'g2', 'g3'] };
    expect(show(moveMock(empty, 'm4', { group: 'g3' }))).toBe('m1:g1 m2:g1 m3:g2 m4:g3 m5:');
  });

  it('dropping a mock where it is changes nothing', () => {
    expect(sameLayout(moveMock(start, 'm2', { group: 'g1', before: 'm2' }), start)).toBe(true);
    expect(sameLayout(moveMock(start, 'm2', { group: 'g1' }), start)).toBe(true);
  });

  it('reorders groups, taking their mocks along', () => {
    const l = moveGroup(start, 'g2', 'g1');
    expect(l.groups).toEqual(['g2', 'g1']);
    expect(show(l)).toBe('m3:g2 m1:g1 m2:g1 m4: m5:');
    expect(moveGroup(start, 'g1').groups).toEqual(['g2', 'g1']);
  });

  it('keeps the shown order: groups, then mocks in none', () => {
    const messy = { groups: ['g1'], items: [{ id: 'a', group: '' }, { id: 'b', group: 'g1' }, { id: 'c', group: 'gone' }] };
    expect(show(arranged(messy))).toBe('b:g1 a: c:gone');
  });
});
