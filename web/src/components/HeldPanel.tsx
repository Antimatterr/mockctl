// Held (paused) flows: resume, kill, or open one in the editor and change it first.
import { For, Show } from 'solid-js';
import {
  applyEdit,
  closeEditor,
  confirmDiscard,
  type Editing,
  editing,
  form,
  openHeld,
  pending,
  releaseHeld,
  resumeAll,
  setForm,
} from '../held';
import { ruleName } from '../store';
import { guard } from '../toast';
import type { Held } from '../types';
import { fmtBytes, statusClass } from '../util';
import { contentTypeIn, detectLang } from '../code/lang';
import { CodeEditor } from './CodeEditor';
import { Countdown } from './common';
import { MessageView } from './MessageView';

export function HeldPanel() {
  const n = () => pending().length;
  return (
    <section id="held-col" class="col" classList={{ hot: n() > 0, editing: !!editing() }} aria-label="Held flows">
      <div class="phead">
        <h2>Held</h2>
        <span id="held-n">{n()}</span>
        <span class="grow" />
        <button type="button" disabled={!n()} title="Resume every held flow" onClick={() => guard(resumeAll())}>
          Resume all
        </button>
      </div>
      <ul id="held-list">
        <For each={pending()} fallback={<li class="empty">Nothing held. Flows that match a pause rule wait here.</li>}>
          {(x) => <HeldItem x={x} />}
        </For>
      </ul>
      <Show when={editing()} keyed>
        {(e) => <HeldEditor e={e} />}
      </Show>
    </section>
  );
}

function HeldItem(props: { x: Held }) {
  const x = props.x;
  const release = (e: MouseEvent, verb: 'resume' | 'kill') => {
    e.stopPropagation();
    guard(releaseHeld(x.id, verb));
  };
  return (
    <li class="hitem" classList={{ sel: editing()?.d.id === x.id }} onClick={() => guard(openHeld(x.id))}>
      <div class="hrow">
        <span class="badge ph">{x.phase}</span>
        <Show when={x.edited}>
          <span class="badge a-EDITED">EDITED</span>
        </Show>
        <span class="mono small grow ell" title={x.rule}>
          {ruleName(x.rule)}
        </span>
        <Countdown deadline={x.deadline} />
        <button type="button" class="mini" title="Resume" onClick={(e) => release(e, 'resume')}>
          ▶
        </button>
        <button type="button" class="mini danger" title="Kill" onClick={(e) => release(e, 'kill')}>
          ✕
        </button>
      </div>
      <div class="mono small ell" title={x.url}>
        <Show when={x.phase !== 'request'}>
          <b class={statusClass(x.status)}>{x.status} </b>
        </Show>
        <b>{x.method}</b> {x.url}
      </div>
    </li>
  );
}

function HeldEditor(props: { e: Editing }) {
  const { d, req, binary } = props.e;
  const m = d.message;
  const text = (k: keyof typeof form) => (e: { currentTarget: { value: string } }) => setForm(k, e.currentTarget.value);
  return (
    <section id="editor" aria-label="Held flow editor">
      <div class="ehead">
        <span class="badge ph">{d.phase}</span>
        <b class="mono">{d.id}</b>
        <span class="mono small muted grow ell" title={d.rule}>
          {ruleName(d.rule)}
        </span>
        <Countdown deadline={d.deadline} />
        <button type="button" class="x" title="Close editor" onClick={() => confirmDiscard() && closeEditor()}>
          ×
        </button>
      </div>
      <Show
        when={req}
        fallback={
          <>
            <label class="erow">
              Status
              <input type="number" class="mono" min="100" max="999" aria-label="Status" value={form.status} onInput={text('status')} />
            </label>
            <Show when={d.request}>
              {(r) => (
                <details class="ctx">
                  <summary class="mono small ell">
                    for {r().method} {r().url}
                  </summary>
                  <MessageView m={r()} />
                </details>
              )}
            </Show>
          </>
        }
      >
        <div class="erow">
          <input class="mono" size={7} spellcheck={false} aria-label="Method" value={form.method} onInput={text('method')} />
          <input class="mono grow" spellcheck={false} aria-label="URL" value={form.url} onInput={text('url')} />
        </div>
      </Show>
      <div class="lbl">
        Headers <span class="muted">one "Key: Value" per line</span>
      </div>
      <textarea class="mono" rows={8} spellcheck={false} aria-label="Headers" value={form.headers} onInput={text('headers')} />
      <div class="lbl">
        Body <span class="muted">{[m?.content_type, m?.body_size != null && fmtBytes(m.body_size)].filter(Boolean).join(' · ')}</span>
      </div>
      <Show when={m?.truncated}>
        <div class="warn">⚠ Truncated to the first 1 MiB. A body edit replaces the whole body with this text.</div>
      </Show>
      <Show
        when={!binary}
        fallback={<div class="note">binary, {m?.body_size ?? '?'} bytes (not editable as text)</div>}
      >
        <CodeEditor
          value={form.body}
          onInput={(v) => setForm('body', v)}
          lang={detectLang(contentTypeIn(form.headers) ?? m?.content_type, form.body)}
          rows={14}
          label="Body"
        />
      </Show>
      <div class="ebtns">
        <button type="button" class="primary" onClick={() => guard(applyEdit())}>
          Apply edit
        </button>
        <button type="button" title="Resume (applies unsaved edits first)" onClick={() => guard(releaseHeld(d.id, 'resume'))}>
          ▶ Resume
        </button>
        <button type="button" class="danger" onClick={() => guard(releaseHeld(d.id, 'kill'))}>
          ✕ Kill
        </button>
      </div>
    </section>
  );
}
