// Held (paused) flows, and the editor for the one being changed.
import { batch, createSignal } from 'solid-js';
import { createStore } from 'solid-js/store';
import { api } from './api';
import { guard, toast } from './toast';
import type { Held, HeldDetail, Headers } from './types';
import { hdrLines, hdrPairs, heldEdit, plural } from './util';

const enc = encodeURIComponent;

const [pending, setPending] = createSignal<Held[]>([]);
export { pending };

// Released here or by an event: a snapshot that was already on its way must not bring them back.
const released = new Set<string>();
// Announced live since the last (re)connect, so newer than any snapshot.
let freshHeld = new Set<string>();
let pendGen = 0;

const bySince = (a: Held, b: Held) => Date.parse(a.since) - Date.parse(b.since) || (a.id < b.id ? -1 : 1);

export function resetFreshHeld() {
  freshHeld = new Set();
}

/** The server restarted: its held ids start again from h-000001. */
export function forgetHeld() {
  released.clear();
  freshHeld = new Set();
}

export function addHeld(h: Held) {
  freshHeld.add(h.id);
  if (released.has(h.id)) return;
  setPending((list) => {
    const i = list.findIndex((x) => x.id === h.id);
    return i < 0 ? [...list, h].sort(bySince) : list.map((x, j) => (j === i ? h : x));
  });
}

const RELEASE_REASON: Record<string, string> = {
  auto: 'auto-released (deadline passed)',
  client_gone: 'dropped: the client went away',
  gone: 'no longer held',
};

export function removeHeld(id: string, how?: string) {
  released.add(id);
  setPending((list) => list.filter((x) => x.id !== id));
  if (editing()?.d.id === id) {
    closeEditor();
    if (how) toast(`${id} was ${RELEASE_REASON[how] ?? `${how} elsewhere`}; editor closed.`, 'info');
  }
}

export async function loadPending() {
  const gen = ++pendGen;
  const list = (await api<{ pending: Held[] }>('/api/pending'))?.pending ?? [];
  if (gen !== pendGen) return; // a newer load is on its way
  const ids = new Set(list.map((x) => x.id));
  batch(() => {
    for (const h of pending()) if (!ids.has(h.id) && !freshHeld.has(h.id)) removeHeld(h.id, 'gone');
    const next = new Map(pending().map((h) => [h.id, h]));
    for (const h of list) if (!released.has(h.id) && !freshHeld.has(h.id)) next.set(h.id, h);
    setPending([...next.values()].sort(bySince));
  });
}

// ---------- editor ----------
export interface Editing {
  d: HeldDetail;
  req: boolean;
  binary: boolean;
  o: { method: string; url: string; status: number; headers: Headers; body: string };
}
const [editing, setEditing] = createSignal<Editing | null>(null);
export { editing };
/** What is typed in the editor; compared with `editing().o` to find the changes. */
export const [form, setForm] = createStore({ method: '', url: '', status: '', headers: '', body: '' });

function showEditor(d: HeldDetail) {
  const m = d.message ?? { headers: {}, body: '' };
  const o = { method: m.method || d.method || '', url: m.url || d.url || '', status: m.status || d.status || 0, headers: m.headers ?? {}, body: m.body || '' };
  batch(() => {
    setForm({ method: o.method, url: o.url, status: String(o.status), headers: hdrLines(hdrPairs(o.headers)), body: o.body });
    setEditing({ d, req: d.phase === 'request', binary: !!m.body_base64, o });
  });
}

export const closeEditor = () => setEditing(null);

function isDirty(): boolean {
  const e = editing();
  if (!e) return false;
  try {
    return Object.keys(heldEdit(e.o, form, e.req, e.binary)).length > 0;
  } catch {
    return true; // unparsable headers count as a change
  }
}

export const confirmDiscard = () => !isDirty() || confirm('Discard the edits you have not applied?');

export async function openHeld(id: string) {
  if (editing()?.d.id === id || !confirmDiscard()) return;
  const d = await api<HeldDetail>(`/api/pending/${enc(id)}`);
  if (d && !released.has(id)) showEditor(d);
}

export async function applyEdit() {
  const e = editing();
  if (!e) return;
  const edit = heldEdit(e.o, form, e.req, e.binary);
  if (!Object.keys(edit).length) return toast('Nothing changed.', 'info');
  const d = await api<HeldDetail>(`/api/pending/${enc(e.d.id)}/edit`, edit);
  if (!d) throw new Error('Edit returned no data.');
  const { message: _m, request: _r, ...summary } = d;
  setPending((list) => list.map((x) => (x.id === d.id ? { ...x, ...summary } : x)));
  if (editing() === e) showEditor(d);
  toast('Edit applied.', 'ok');
}

/** Apply what is typed but not applied yet, so releasing never loses it. */
async function flushEdit(id?: string) {
  const e = editing();
  if (e && (!id || e.d.id === id) && isDirty()) await applyEdit();
}

export async function releaseHeld(id: string, verb: 'resume' | 'kill') {
  if (verb === 'resume') await flushEdit(id);
  else {
    const x = pending().find((h) => h.id === id) ?? editing()?.d;
    if (!confirm(`Kill held flow ${id}?\n\n${x?.method ?? ''} ${x?.url ?? ''}\n\nThe client connection will be aborted.`)) return;
  }
  if (editing()?.d.id === id) closeEditor();
  try {
    await api(`/api/pending/${enc(id)}/${verb}`, {});
    removeHeld(id);
  } catch (err) {
    guard(loadPending());
    throw err;
  }
}

export async function resumeAll() {
  await flushEdit();
  closeEditor();
  const r = await api<{ resumed: number }>('/api/pending/resume-all', {});
  toast(`Resumed ${plural(r?.resumed ?? 0, 'flow')}.`, 'ok');
  await loadPending();
}
