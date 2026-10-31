import { For, Show } from 'solid-js';
import { unwrap } from 'solid-js/store';
import { api } from '../api';
import { mocks, refreshMocks, setMockDialog, setMockEnabled } from '../store';
import { guard, toast } from '../toast';
import type { Mock } from '../types';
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

async function toggleMock(id: string, on: boolean) {
  setMockEnabled(id, on); // flip it at once; the reload puts it back if the call fails
  try {
    await api(`/api/mocks/${enc(id)}/enabled`, { enabled: on });
  } finally {
    refreshMocks();
  }
}

function kind(m: Mock): [string, string] {
  if (m.kind === 'response') return ['a-MOCK', `→ ${m.status} response`];
  if (m.kind === 'pause') return ['a-HELD', `⏸ pause ${m.phase}`];
  return ['a-REWRITE_REQ', '→ request edited'];
}

function MockRow(props: { m: Mock }) {
  const m = props.m; // a store item: its fields update in place
  return (
    <li class="mock" classList={{ off: !m.enabled }}>
      <Toggle
        checked={m.enabled}
        title={m.enabled ? 'Switch off' : 'Switch on'}
        label={`Mock ${mockName(m)}`}
        onChange={(on) => guard(toggleMock(m.id, on))}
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
      </div>
      <button type="button" class="x" title="Delete" onClick={() => guard(deleteMock(m))}>
        ×
      </button>
    </li>
  );
}

export function MocksPanel() {
  return (
    <section id="mock-col" class="col" aria-label="Mocks">
      <div class="phead">
        <h2 class="grow">Mocks</h2>
        <button type="button" class="primary" title="Create a mock for any URL" onClick={() => setMockDialog({})}>
          + New
        </button>
      </div>
      <ul id="mocks" class="scroll">
        <For each={mocks()} fallback={<li class="empty">No mocks yet. Click a request in Traffic and switch on "Mock this", or use + New.</li>}>
          {(m) => <MockRow m={m} />}
        </For>
      </ul>
    </section>
  );
}
