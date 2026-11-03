// "+ New" and editing a saved mock share this dialog.
import { For, Match, onMount, Show, Switch } from 'solid-js';
import { createStore } from 'solid-js/store';
import { api } from '../api';
import { latestHost, mockDialog, refreshMocks, setMockDialog } from '../store';
import { guard, toast } from '../toast';
import type { Mock, MockKind } from '../types';
import { formFromMock, inputFromForm, mockName } from '../util';
import { GroupSelect, MatchFields, PauseFields, RequestFields, ResponseFields } from './fields';
import { deleteMock } from './MocksPanel';

const KINDS: [MockKind, string, string][] = [
  ['response', 'Response', 'The app gets this response; the real server is not called.'],
  ['request', 'Request', 'Matching requests are changed like this before they go to the server.'],
  ['pause', 'Pause', 'Matching flows are held so you can edit them by hand.'],
];

export function MockDialogHost() {
  return (
    <Show when={mockDialog()} keyed>
      {(init) => <MockDialog init={init} />}
    </Show>
  );
}

function MockDialog(props: { init: Partial<Mock> }) {
  const init = props.init;
  const editing = !!init.id;
  const [form, setForm] = createStore(formFromMock(init, init.host ? '' : latestHost()));
  let dlg!: HTMLDialogElement;
  onMount(() => dlg.showModal());
  const close = () => dlg.close(); // the close event clears mockDialog

  const save = async () => {
    const input = inputFromForm(form);
    if (editing) input.enabled = init.enabled;
    const saved = editing
      ? await api<Mock>(`/api/mocks/${encodeURIComponent(init.id!)}`, input, 'PUT')
      : await api<Mock>('/api/mocks', input);
    toast(`${editing ? 'Mock updated' : 'Mock saved and switched on'}: ${mockName(saved)}`, 'ok');
    close();
    refreshMocks();
  };

  return (
    <dialog
      ref={dlg}
      class="dlg"
      aria-label="Mock editor"
      // "close" arrives a moment after close(): by then another dialog may be open, so only clear our own.
      onClose={() => mockDialog() === props.init && setMockDialog(null)}
    >
      <div class="mform">
        <div class="ehead">
          <b class="grow">{editing ? `Edit mock ${init.id}` : 'New mock'}</b>
          <button type="button" class="x" title="Close" onClick={close}>
            ×
          </button>
        </div>
        <div class="erow">
          <div class="seg" role="radiogroup" aria-label="Mock kind">
            <For each={KINDS}>
              {([k, text]) => (
                <button type="button" role="radio" aria-checked={form.kind === k} classList={{ on: form.kind === k }} onClick={() => setForm('kind', k)}>
                  {text}
                </button>
              )}
            </For>
          </div>
          <input class="grow" placeholder="label (optional)" aria-label="Label" value={form.label} onInput={(e) => setForm('label', e.currentTarget.value)} />
          <GroupSelect form={form} setForm={setForm} />
        </div>
        <MatchFields form={form} setForm={setForm} />
        <div class="mform">
          <div class="muted small">{KINDS.find(([k]) => k === form.kind)?.[2]}</div>
          <Switch>
            <Match when={form.kind === 'response'}>
              <ResponseFields form={form} setForm={setForm} />
            </Match>
            <Match when={form.kind === 'request'}>
              <RequestFields form={form} setForm={setForm} />
            </Match>
            <Match when={form.kind === 'pause'}>
              <PauseFields form={form} setForm={setForm} />
            </Match>
          </Switch>
        </div>
        <div class="ebtns">
          <button type="button" class="primary" onClick={() => guard(save())}>
            {editing ? 'Save changes' : 'Save mock'}
          </button>
          <Show when={editing}>
            <button type="button" class="danger" onClick={() => guard(deleteMock(init as Mock).then((gone) => gone && close()))}>
              Delete
            </button>
          </Show>
          <span class="grow" />
          <button type="button" onClick={close}>
            Cancel
          </button>
        </div>
      </div>
    </dialog>
  );
}
