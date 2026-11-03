// A body editor (with onInput) or viewer (without): coloured by language,
// with a language picker and a Format button.
//
// The editor itself (CodeMirror) is a separate chunk, fetched in the background
// after the page starts (preloadEditor); until it arrives, a plain textarea or
// <pre> stands in, so nothing waits on it.
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show } from 'solid-js';
import type { Editor } from '../code/cm';
import { formatCode } from '../code/format';
import { type Lang, LANGS, langName } from '../code/lang';

type CM = typeof import('../code/cm');
let cm: CM | undefined;
let loading: Promise<CM> | undefined;

export function preloadEditor(): Promise<CM> {
  loading ??= import('../code/cm').then((m) => (cm = m));
  loading.catch(() => (loading = undefined)); // a later editor retries
  return loading;
}

const LINE_PX = 17.4; // 12px × 1.45

export function CodeEditor(p: {
  value: string;
  /** Present for an editor; absent for a read-only viewer. */
  onInput?: (text: string) => void;
  /** The detected language; the user may pick another. */
  lang: Lang;
  label: string;
  placeholder?: string;
  /** Editor height in lines (it can be dragged taller). Viewers grow with their text. */
  rows?: number;
  disabled?: boolean;
}) {
  const readOnly = !p.onInput;
  const [picked, setPicked] = createSignal<Lang | null>(null);
  const lang = createMemo(() => picked() ?? p.lang); // changes only when the language does, not on every keystroke
  const [ready, setReady] = createSignal(!!cm);
  if (!cm) preloadEditor().then(() => setReady(true), () => {});

  // A viewer shows the formatted text alongside the original: "Raw" goes back.
  const [formatted, setFormatted] = createSignal<string | null>(null);
  createEffect(on(() => p.value, () => setFormatted(null), { defer: true }));
  const shown = () => formatted() ?? p.value;

  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  let ed: Editor | undefined;

  const format = async () => {
    const text = ed ? ed.doc() : p.value;
    setBusy(true);
    try {
      const out = await formatCode(lang(), text);
      setError('');
      if (readOnly) setFormatted(out);
      else if (out !== text) ed ? ed.replaceAll(out) : p.onInput!(out);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div class="code">
      <div class="code-bar">
        <select aria-label={`${p.label}: language`} class="small" onChange={(e) => setPicked((e.currentTarget.value || null) as Lang | null)}>
          <option value="" selected={!picked()}>
            Auto ({langName(p.lang)})
          </option>
          <For each={LANGS}>
            {([k, name]) => (
              <option value={k} selected={picked() === k}>
                {name}
              </option>
            )}
          </For>
        </select>
        <Show
          when={readOnly && formatted() !== null}
          fallback={
            <button
              type="button"
              class="mini"
              title={readOnly ? 'Show this body formatted' : 'Format the body (undo with ⌘Z)'}
              disabled={busy() || p.disabled || lang() === 'text' || !p.value.trim()}
              onClick={() => void format()}
            >
              {busy() ? 'Formatting…' : 'Format'}
            </button>
          }
        >
          <button type="button" class="mini" title="Show the body as it was sent" onClick={() => setFormatted(null)}>
            Raw
          </button>
        </Show>
        <Show when={error()}>
          <span class="err small ell grow" title={error()}>
            {error()}
          </span>
        </Show>
      </div>
      <Show
        when={ready()}
        fallback={
          readOnly ? (
            <pre class="body">{shown()}</pre>
          ) : (
            <textarea
              class="mono"
              rows={p.rows}
              spellcheck={false}
              aria-label={p.label}
              placeholder={p.placeholder}
              disabled={p.disabled}
              value={p.value}
              onInput={(e) => p.onInput!(e.currentTarget.value)}
            />
          )
        }
      >
        <Host
          value={shown()}
          lang={lang()}
          readOnly={readOnly}
          disabled={p.disabled}
          label={p.label}
          placeholder={p.placeholder}
          rows={p.rows}
          onInput={(t) => {
            setError('');
            p.onInput?.(t);
          }}
          ref={(e) => (ed = e)}
        />
      </Show>
    </div>
  );
}

function Host(p: {
  value: string;
  lang: Lang;
  readOnly: boolean;
  disabled?: boolean;
  label: string;
  placeholder?: string;
  rows?: number;
  onInput: (text: string) => void;
  ref: (e: Editor | undefined) => void;
}) {
  let el!: HTMLDivElement;
  onMount(() => {
    let last = p.value; // the text the editor holds, as far as the form knows
    const ed = cm!.createEditor(el, {
      doc: p.value,
      lang: p.lang,
      readOnly: p.readOnly,
      disabled: p.disabled,
      label: p.label,
      placeholder: p.placeholder,
      onChange: (t) => {
        last = t;
        p.onInput(t);
      },
    });
    p.ref(ed);
    onCleanup(() => {
      p.ref(undefined);
      ed.destroy();
    });
    // Text set from outside (a form reset, a viewer's Format/Raw) replaces the editor's.
    createEffect(on(() => p.value, (v) => v !== last && ed.setDoc((last = v)), { defer: true }));
    createEffect(on(() => p.lang, (l) => ed.setLang(l), { defer: true }));
    createEffect(on(() => !!p.disabled, (d) => ed.setEditable(!d), { defer: true }));
  });
  return (
    <div
      ref={el}
      class="code-host"
      classList={{ fixed: !!p.rows }}
      style={p.rows ? { height: `${Math.round(p.rows * LINE_PX + 10)}px` } : undefined}
    />
  );
}
