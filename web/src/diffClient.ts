// Runs diffs in a Web Worker so the page stays responsive.
import type { DiffResult } from './diff';
import type { Message } from './types';

let worker: Worker | undefined;
let seq = 0;
const waiting = new Map<number, (r: DiffResult) => void>();

export function diffInWorker(a: Message | null, b: Message | null): Promise<DiffResult> {
  worker ??= new Worker(new URL('./diff.worker.ts', import.meta.url), { type: 'module' });
  worker.onmessage = (e: MessageEvent<{ id: number; result: DiffResult }>) => {
    waiting.get(e.data.id)?.(e.data.result);
    waiting.delete(e.data.id);
  };
  const id = ++seq;
  return new Promise((resolve) => {
    waiting.set(id, resolve);
    worker!.postMessage({ id, a, b });
  });
}
