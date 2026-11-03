// The drawer under the traffic table: one flow's request, response and changes.
import { createEffect, createMemo, createSignal, Match, on, Show, Switch } from 'solid-js';
import { createStore } from 'solid-js/store';
import { api } from '../api';
import { openHeld, pending } from '../held';
import {
  closeDetail,
  detailTab,
  flow,
  mocks,
  mockThis,
  pinFlow,
  refreshMocks,
  ruleName,
  selectedFlow,
  setDetailTab,
  setMockDialog,
  setMockThis,
} from '../store';
import { guard, toast } from '../toast';
import type { FlowDetail as Detail, Message, Mock } from '../types';
import {
  fmtDuration,
  formFromMock,
  hdrLines,
  hdrPairs,
  matchFromForm,
  mockName,
  mocksFor,
  requestMockChanges,
  responseFromForm,
  SKIP_RESPONSE_HEADERS,
  statusClass,
} from '../util';
import { Badges } from './common';
import { DetailResizer, detailShare } from './DetailResizer';
import { DiffView } from './DiffView';
import { GroupSelect, MatchFields, RequestCopyFields, ResponseFields } from './fields';
import { MessageView } from './MessageView';
import { editMock } from './MocksPanel';

export function FlowDetail() {
  return (
    <Show when={selectedFlow()} keyed>
      {(id) => <DetailPane id={id} />}
    </Show>
  );
}

function DetailPane(props: { id: string }) {
  const id = props.id;
  const [d, setD] = createSignal<Detail | null>(null);
  // The live summary keeps the header current; the full detail is fetched again when the flow moves on.
  const s = () => flow(id) ?? d();
  createEffect(
    on(
      () => {
        const f = flow(id);
        return f ? `${f.state} ${f.status} ${f.actions?.join()}` : '';
      },
      () =>
        guard(
          api<Detail>(`/api/flows/${encodeURIComponent(id)}`).then((x) => {
            if (x && selectedFlow() === id) setD(x);
          }),
        ),
    ),
  );

  const hasDiff = () => !!(d()?.original_request || d()?.original_response);
  const tab = () => {
    const k = detailTab();
    return k === 'diff' && (!hasDiff() || mockThis()) ? (mockThis() ? 'resp' : 'req') : k;
  };
  const held = () => pending().find((x) => x.flow_id === id);
  const mocked = createMemo(() => {
    const f = s();
    return f ? mocksFor(mocks(), f) : [];
  });
  const rules = () => (s()?.rules ?? []).map(ruleName).join(', ');

  return (
    <section id="detail" aria-label="Flow detail" style={{ 'flex-basis': `${detailShare() * 100}%` }}>
      <DetailResizer />
      <div class="dhead">
        <b class="mono">{s()?.method}</b>
        <span class="mono grow ell" title={s()?.url}>
          {s()?.url}
        </span>
        <span class={statusClass(s()?.status ?? 0)}>{s()?.status || s()?.state}</span>
        <Badges list={s()?.actions} />
        <span class="mono muted">{s() ? fmtDuration(s()!) : ''}</span>
        <Show when={held()}>
          {(h) => (
            <button type="button" class="mini" onClick={() => guard(openHeld(h().id))}>
              ⏸ Edit held
            </button>
          )}
        </Show>
        <button
          type="button"
          class="mini pin"
          classList={{ on: !!s()?.pinned }}
          aria-pressed={!!s()?.pinned}
          title={
            s()?.pinned
              ? 'Pinned: this request stays through Clear and new traffic (until mock restarts). Click to unpin.'
              : 'Pin: keep this request through Clear and new traffic, e.g. to compare before and after a change'
          }
          onClick={() => guard(pinFlow(id, !s()?.pinned))}
        >
          {s()?.pinned ? '📌 Pinned' : '📌 Pin'}
        </button>
        <button type="button" class="x" title="Close (Esc)" onClick={closeDetail}>
          ×
        </button>
      </div>
      <Show when={rules() || s()?.error}>
        <div class="dsub mono small">
          {rules()}
          <Show when={s()?.error}>
            <span class="err"> {s()!.error}</span>
          </Show>
        </div>
      </Show>
      <div class="tabs" role="tablist">
        <Tab k="req" label="Request" on={tab() === 'req'} />
        <Tab k="resp" label="Response" on={tab() === 'resp'} />
        <Show when={hasDiff()}>
          <Tab k="diff" label="Original → Final" on={tab() === 'diff'} />
        </Show>
        <span class="grow" />
        <Show when={mocked()[0]}>
          {(m) => (
            <button type="button" class="mini mocked" title="Edit the mock that matches this request" onClick={() => editMock(m())}>
              Mocked by: {mockName(m())} ✎
            </button>
          )}
        </Show>
        <button
          type="button"
          class="mini"
          title="Hold requests like this one so you can edit them before they go on"
          onClick={() => {
            const f = s();
            if (f) setMockDialog({ kind: 'pause', method: f.method, host: f.host, path: f.path });
          }}
        >
          ⏸ Pause these
        </button>
        <label class="mt" classList={{ on: mockThis() }} title="Turn the open Request or Response tab into a mock editor">
          <span class="switch">
            <input type="checkbox" checked={mockThis()} onChange={(e) => setMockThis(e.currentTarget.checked)} />
            <span />
          </span>
          Mock this
        </label>
      </div>
      <div class="tabbody">
        <Show when={d()} fallback={<p class="muted">Loading…</p>}>
          {(det) => (
            <Show
              when={mockThis()}
              fallback={
                <Switch>
                  <Match when={tab() === 'req'}>
                    <MessageView m={det().request} />
                  </Match>
                  <Match when={tab() === 'resp'}>
                    <MessageView m={det().response} empty="No response yet." />
                  </Match>
                  <Match when={tab() === 'diff'}>
                    <DiffView d={det()} />
                  </Match>
                </Switch>
              }
            >
              {/* Both editors stay mounted while "Mock this" is on, so switching tabs keeps what was typed. */}
              <div hidden={tab() !== 'req'}>
                <MockThisForm d={det()} kind="request" />
              </div>
              <div hidden={tab() !== 'resp'}>
                <MockThisForm d={det()} kind="response" />
              </div>
            </Show>
          )}
        </Show>
      </div>
    </section>
  );
}

function Tab(props: { k: 'req' | 'resp' | 'diff'; label: string; on: boolean }) {
  return (
    <button type="button" class="tab" role="tab" aria-selected={props.on} classList={{ on: props.on }} onClick={() => setDetailTab(props.k)}>
      {props.label}
    </button>
  );
}

const NOT_CAPTURED = 'The real body is binary or was not captured in full, so it is not prefilled.';
const usable = (m: Message | null | undefined): m is Message => !!m && !m.body_base64 && !m.truncated;

/** "Mock this": a mock editor prefilled from the captured request or response. */
function MockThisForm(props: { d: Detail; kind: 'request' | 'response' }) {
  const { d, kind } = props; // prefilled once; later refreshes of the flow do not reset what was typed
  const req = d.request;
  const resp = d.response;
  const [form, setForm] = createStore({
    ...formFromMock({ kind, method: d.method, host: d.host, path: d.path }),
    status: String(resp?.status || 200),
    respHeaders: resp ? hdrLines(hdrPairs(resp.headers).filter(([k]) => !SKIP_RESPONSE_HEADERS.test(k))) : 'Content-Type: application/json',
    respBody: usable(resp) ? resp.body : '',
    reqHeaders: hdrLines(hdrPairs(req?.headers)),
    reqBody: usable(req) ? req.body : '',
  });
  const note =
    kind === 'response'
      ? !resp
        ? 'No response was captured yet: type the response to return.'
        : !usable(resp)
          ? NOT_CAPTURED
          : undefined
      : req && !usable(req)
        ? NOT_CAPTURED
        : undefined;

  const save = async () => {
    const change =
      kind === 'response'
        ? responseFromForm(form)
        : requestMockChanges(hdrPairs(req?.headers), usable(req) ? req.body : '', form.reqHeaders, form.reqBody);
    const m = await api<Mock>('/api/mocks', { kind, label: form.label.trim(), group: form.group, ...matchFromForm(form), ...change });
    toast(`Mock saved and switched on: ${mockName(m)}`, 'ok');
    refreshMocks();
    setMockThis(false);
  };

  return (
    <div class="mform">
      <div class="muted small">
        {kind === 'response'
          ? 'Saving makes the app get this response instead of the real one. Edit it or paste your own below.'
          : 'Saving changes matching requests like this before they reach the server. Only your edits are applied.'}
      </div>
      <MatchFields form={form} setForm={setForm} />
      {kind === 'response' ? (
        <ResponseFields form={form} setForm={setForm} note={note} />
      ) : (
        <RequestCopyFields form={form} setForm={setForm} note={note} />
      )}
      <div class="ebtns">
        <input class="grow" placeholder="label (optional)" aria-label="Label" value={form.label} onInput={(e) => setForm('label', e.currentTarget.value)} />
        <GroupSelect form={form} setForm={setForm} />
        <button type="button" class="primary" onClick={() => guard(save())}>
          Save {kind} mock
        </button>
      </div>
    </div>
  );
}
