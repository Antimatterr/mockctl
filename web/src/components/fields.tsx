// Form fields shared by the mock dialog and the "Mock this" editors.
import { For, Show } from 'solid-js';
import type { SetStoreFunction } from 'solid-js/store';
import { contentTypeIn, detectLang } from '../code/lang';
import { groups } from '../store';
import { METHODS, type MockForm } from '../util';
import { CodeEditor } from './CodeEditor';

type FormProps = { form: MockForm; setForm: SetStoreFunction<MockForm> };
type Key = { [K in keyof MockForm]: MockForm[K] extends string ? K : never }[keyof MockForm];

/** A text box bound to one form field. */
function Text(p: FormProps & { k: Key; class?: string; rows?: number; placeholder?: string; label: string; disabled?: boolean }) {
  const set = (e: { currentTarget: { value: string } }) => p.setForm(p.k, e.currentTarget.value);
  return p.rows ? (
    <textarea
      class={p.class ?? 'mono'}
      rows={p.rows}
      spellcheck={false}
      placeholder={p.placeholder}
      aria-label={p.label}
      disabled={p.disabled}
      value={p.form[p.k]}
      onInput={set}
    />
  ) : (
    <input class={p.class ?? 'mono'} spellcheck={false} placeholder={p.placeholder} aria-label={p.label} value={p.form[p.k]} onInput={set} />
  );
}

/** The group a mock goes in (shown once there are groups). */
export function GroupSelect(p: FormProps) {
  return (
    <Show when={groups().length}>
      <select aria-label="Group" title="The group this mock is in" onChange={(e) => p.setForm('group', e.currentTarget.value)}>
        <option value="" selected={!p.form.group}>
          No group
        </option>
        <For each={groups()}>
          {(g) => (
            <option value={g.id} selected={p.form.group === g.id}>
              {g.name}
            </option>
          )}
        </For>
      </select>
    </Show>
  );
}

export function MatchFields(p: FormProps) {
  return (
    <>
      <div class="erow">
        <span class="lbl">Match</span>
        <select aria-label="Method" onChange={(e) => p.setForm('method', e.currentTarget.value)}>
          <For each={METHODS}>
            {(m) => (
              <option value={m} selected={m === p.form.method}>
                {m}
              </option>
            )}
          </For>
        </select>
        <Text {...p} k="host" label="Host" placeholder="api.example.com or *.example.com" />
        <Text {...p} k="path" class="mono grow" label="Path" placeholder="/api/items" />
      </div>
      <div class="muted small">* = any text within a path segment, ** = across segments. The query string is ignored.</div>
    </>
  );
}

export function ResponseFields(p: FormProps & { note?: string }) {
  return (
    <>
      <label class="erow">
        <span class="lbl">Status</span>
        <input
          type="number"
          class="mono"
          min="100"
          max="999"
          aria-label="Status"
          value={p.form.status}
          onInput={(e) => p.setForm('status', e.currentTarget.value)}
        />
      </label>
      <div class="lbl">
        Headers <span class="muted">one "Key: Value" per line</span>
      </div>
      <Text {...p} k="respHeaders" rows={4} label="Response headers" placeholder="Content-Type: application/json" />
      <div class="lbl">Body</div>
      <Show when={p.note}>
        <div class="note">{p.note}</div>
      </Show>
      <CodeEditor
        value={p.form.respBody}
        onInput={(v) => p.setForm('respBody', v)}
        lang={detectLang(contentTypeIn(p.form.respHeaders), p.form.respBody)}
        rows={16}
        label="Response body"
        placeholder="Paste the response body here"
      />
    </>
  );
}

/** A request mock typed by hand: headers to set or remove, and maybe a new body. */
export function RequestFields(p: FormProps) {
  return (
    <>
      <div class="lbl">
        Set headers <span class="muted">one "Key: Value" per line</span>
      </div>
      <Text {...p} k="reqHeaders" rows={4} label="Headers to set" placeholder="X-Debug: 1" />
      <label class="erow">
        <span class="lbl">Remove headers</span>
        <Text {...p} k="reqRemove" class="mono grow" label="Headers to remove" placeholder="X-Foo, X-Bar" />
      </label>
      <label class="erow lbl">
        <input type="checkbox" checked={p.form.replaceBody} onChange={(e) => p.setForm('replaceBody', e.currentTarget.checked)} />
        Replace the body
      </label>
      <CodeEditor
        value={p.form.reqBody}
        onInput={(v) => p.setForm('reqBody', v)}
        lang={detectLang(contentTypeIn(p.form.reqHeaders), p.form.reqBody)}
        rows={12}
        label="Request body"
        placeholder="Replacement request body"
        disabled={!p.form.replaceBody}
      />
    </>
  );
}

/** A request mock made from a captured request: the user edits a copy of it. */
export function RequestCopyFields(p: FormProps & { note?: string }) {
  return (
    <>
      <div class="lbl">
        Headers <span class="muted">edit, add or delete lines; only your changes are applied</span>
      </div>
      <Text {...p} k="reqHeaders" rows={8} label="Request headers" />
      <div class="lbl">Body</div>
      <Show when={p.note}>
        <div class="note">{p.note}</div>
      </Show>
      <CodeEditor
        value={p.form.reqBody}
        onInput={(v) => p.setForm('reqBody', v)}
        lang={detectLang(contentTypeIn(p.form.reqHeaders), p.form.reqBody)}
        rows={12}
        label="Request body"
        placeholder="Request body"
      />
    </>
  );
}

const PHASES = [
  ['request', 'the request, before it goes to the server'],
  ['response', 'the response, before the app gets it'],
  ['both', 'both'],
] as const;

export function PauseFields(p: FormProps) {
  return (
    <>
      <label class="erow">
        <span class="lbl">Hold</span>
        <select aria-label="Pause phase" onChange={(e) => p.setForm('phase', e.currentTarget.value as MockForm['phase'])}>
          <For each={PHASES}>
            {([v, text]) => (
              <option value={v} selected={v === p.form.phase}>
                {text}
              </option>
            )}
          </For>
        </select>
      </label>
      <div class="muted small">Held flows wait in the Held panel (or `mock wait`) until you resume, edit or kill them.</div>
    </>
  );
}
