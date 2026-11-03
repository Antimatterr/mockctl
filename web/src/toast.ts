// Short messages at the bottom of the page; errors stay longer.
import { createSignal } from 'solid-js';
import { SignedOutError } from './api';

export interface Toast {
  id: number;
  msg: string;
  kind: 'err' | 'ok' | 'info';
  /** A button in the toast, e.g. Undo. */
  action?: { label: string; run: () => void };
}

const [toasts, setToasts] = createSignal<Toast[]>([]);
export { toasts };
let toastSeq = 0;

export function toast(msg: string, kind: Toast['kind'] = 'err', action?: Toast['action']) {
  const id = ++toastSeq;
  setToasts((list) => [...list.slice(-4), { id, msg, kind, action }]);
  setTimeout(() => dismissToast(id), kind === 'err' || action ? 10000 : 4000);
}

export const dismissToast = (id: number) => setToasts((list) => list.filter((t) => t.id !== id));

/** Report a failed promise as a toast. Being signed out has its own message. */
export function guard(p: Promise<unknown>) {
  p.catch((e: unknown) => {
    if (!(e instanceof SignedOutError)) toast((e as Error)?.message ?? String(e));
  });
}
