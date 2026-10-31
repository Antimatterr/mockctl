import { describe, expect, it } from 'vitest';
import { collapse, DIFF_CAP, diffMessages, lineDiff, messageLines } from './diff';
import type { Message } from './types';

const msg = (over: Partial<Message>): Message => ({ headers: {}, body: '', body_size: 0, truncated: false, content_type: '', ...over });

describe('lineDiff', () => {
  it('marks added and removed lines', () => {
    expect(lineDiff(['a', 'b', 'c'], ['a', 'x', 'c'])).toEqual([
      [' ', 'a'],
      ['-', 'b'],
      ['+', 'x'],
      [' ', 'c'],
    ]);
  });

  it('gives up on huge changes so the page never stalls', () => {
    const a = Array.from({ length: DIFF_CAP + 1 }, (_, i) => `a${i}`);
    const b = Array.from({ length: DIFF_CAP + 1 }, (_, i) => `b${i}`);
    expect(lineDiff(a, b)).toBeNull();
    // the same size is fine when only one line differs: common lines are trimmed first
    expect(lineDiff(a, [...a.slice(0, -1), 'z'])).not.toBeNull();
  });
});

describe('collapse', () => {
  it('keeps three lines of context and folds the rest', () => {
    const ops = lineDiff(
      Array.from({ length: 20 }, (_, i) => `l${i}`),
      Array.from({ length: 20 }, (_, i) => (i === 10 ? 'changed' : `l${i}`)),
    )!;
    const out = collapse(ops);
    expect(out[0]).toEqual(['…', '⋯ 7 unchanged lines']);
    expect(out.filter(([op]) => op === ' ')).toHaveLength(6);
    expect(out.at(-1)).toEqual(['…', '⋯ 6 unchanged lines']);
  });
});

describe('diffMessages', () => {
  it('compares the status line, headers and body', () => {
    const r = diffMessages(msg({ status: 200, body: '{"a":1}' }), msg({ status: 500, headers: { 'X-Mock': ['1'] }, body: '{"a":1}' }));
    expect(r.same).toBe(false);
    expect(r.ops).toContainEqual(['-', 'HTTP 200']);
    expect(r.ops).toContainEqual(['+', 'X-Mock: 1']);
  });

  it('says when nothing changed', () => {
    const m = msg({ method: 'GET', url: 'https://x/', body: Array.from({ length: 50 }, (_, i) => `${i}`).join('\n') });
    expect(diffMessages(m, { ...m }).same).toBe(true);
  });

  it('describes binary bodies instead of showing them', () => {
    expect(messageLines(msg({ status: 200, body_base64: 'AAAA', body_size: 3 }))).toContain('[binary body, 3 bytes]');
  });
});
