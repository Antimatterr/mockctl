// Line diff for "Original → Final". Runs in a Web Worker (diff.worker.ts),
// so even the slowest case never blocks the page.
import type { Message } from './types';
import { hdrPairs } from './util';

export const DIFF_CAP = 3000; // changed lines per side before falling back to side by side
const CONTEXT = 3;

export type Op = [' ' | '-' | '+' | '…', string];

export function messageLines(m: Message | null): string[] {
  if (!m) return ['(none)'];
  const body = m.body_base64 ? `[binary body, ${m.body_size} bytes]` : m.body || '';
  return [
    m.method ? `${m.method} ${m.url}` : `HTTP ${m.status}`,
    ...hdrPairs(m.headers).map(([k, v]) => `${k}: ${v}`),
    ...(body ? ['', ...body.split('\n')] : []),
  ];
}

/** LCS line diff; null when the changed middle exceeds DIFF_CAP lines. */
export function lineDiff(a: string[], b: string[]): Op[] | null {
  let p = 0;
  let s = 0;
  while (p < a.length && p < b.length && a[p] === b[p]) p++;
  while (s < a.length - p && s < b.length - p && a[a.length - 1 - s] === b[b.length - 1 - s]) s++;
  const n = a.length - p - s;
  const m = b.length - p - s;
  if (n > DIFF_CAP || m > DIFF_CAP) return null;
  const ids = new Map<string, number>();
  const id = (t: string) => ids.get(t) ?? (ids.set(t, ids.size), ids.size - 1);
  const A = a.slice(p, p + n).map(id);
  const B = b.slice(p, p + m).map(id);
  const w = m + 1;
  const L = new Uint16Array((n + 1) * w);
  for (let i = n - 1; i >= 0; i--)
    for (let j = m - 1; j >= 0; j--) L[i * w + j] = A[i] === B[j] ? L[(i + 1) * w + j + 1] + 1 : Math.max(L[(i + 1) * w + j], L[i * w + j + 1]);
  const out: Op[] = a.slice(0, p).map((t) => [' ', t]);
  for (let i = 0, j = 0; i < n || j < m; ) {
    if (i < n && j < m && A[i] === B[j]) {
      out.push([' ', a[p + i]]);
      i++;
      j++;
    } else if (i < n && (j >= m || L[(i + 1) * w + j] >= L[i * w + j + 1])) out.push(['-', a[p + i++]]);
    else out.push(['+', b[p + j++]]);
  }
  return out.concat(a.slice(a.length - s).map((t) => [' ', t] as Op));
}

/** Keep CONTEXT lines around changes; fold longer unchanged runs. */
export function collapse(ops: Op[]): Op[] {
  const out: Op[] = [];
  for (let i = 0; i < ops.length; ) {
    if (ops[i][0] !== ' ') {
      out.push(ops[i++]);
      continue;
    }
    let j = i;
    while (j < ops.length && ops[j][0] === ' ') j++;
    const head = i ? CONTEXT : 0;
    const tail = j < ops.length ? CONTEXT : 0;
    if (j - i > head + tail + 1) out.push(...ops.slice(i, i + head), ['…', `⋯ ${j - i - head - tail} unchanged lines`], ...ops.slice(j - tail, j));
    else out.push(...ops.slice(i, j));
    i = j;
  }
  return out;
}

export interface DiffResult {
  ops: Op[] | null; // null: too large, show side by side
  same: boolean;
  a: string[];
  b: string[];
}

export function diffMessages(a: Message | null, b: Message | null): DiffResult {
  const A = messageLines(a);
  const B = messageLines(b);
  const ops = lineDiff(A, B);
  return { ops: ops && collapse(ops), same: !!ops && ops.every(([op]) => op === ' '), a: A, b: B };
}
