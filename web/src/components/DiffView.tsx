// "Original → Final": what mocks and edits changed. The diff runs in a worker.
import { createResource, For, Match, Show, Switch } from 'solid-js';
import { DIFF_CAP, type Op } from '../diff';
import { diffInWorker } from '../diffClient';
import type { FlowDetail, Message } from '../types';

const CLS: Record<Op[0], string> = { '+': 'd-add', '-': 'd-del', ' ': 'd-ctx', '…': 'd-gap' };

export function DiffView(props: { d: FlowDetail }) {
  return (
    <>
      <Show when={props.d.original_request}>
        <DiffSection title="Request" a={props.d.original_request} b={props.d.request} />
      </Show>
      <Show when={props.d.original_response}>
        <DiffSection title="Response" a={props.d.original_response} b={props.d.response} />
      </Show>
    </>
  );
}

function DiffSection(props: { title: string; a: Message | null; b: Message | null }) {
  const [diff] = createResource(
    () => [props.a, props.b] as const,
    ([a, b]) => diffInWorker(a, b),
  );
  return (
    <div class="diffsec">
      <h4>{props.title}: original → final</h4>
      <Show when={diff()} fallback={<p class="muted">Comparing…</p>}>
        {(r) => (
          <Switch>
            <Match when={!r().ops}>
              <div class="note">More than {DIFF_CAP} changed lines: showing both sides instead of a diff.</div>
              <div class="sbs">
                <div>
                  <h5>Original</h5>
                  <pre>{r().a.join('\n')}</pre>
                </div>
                <div>
                  <h5>Final</h5>
                  <pre>{r().b.join('\n')}</pre>
                </div>
              </div>
            </Match>
            <Match when={r().same}>
              <p class="muted">No differences.</p>
            </Match>
            <Match when={r().ops}>
              {(ops) => (
                <pre class="diff">
                  <For each={ops()}>{([op, t]) => <div class={CLS[op]}>{op === '…' ? t : `${op} ${t}`}</div>}</For>
                </pre>
              )}
            </Match>
          </Switch>
        )}
      </Show>
    </div>
  );
}
