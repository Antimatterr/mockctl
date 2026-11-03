import { createSignal, For, Match, Show, Switch } from 'solid-js';
import { detectLang } from '../code/lang';
import type { Message } from '../types';
import { fmtBytes, hdrPairs } from '../util';
import { CodeEditor } from './CodeEditor';

// Laying out a huge body takes long, so only this much is shown until asked.
const SHOWN = 100_000;

export function MessageView(props: { m: Message | null | undefined; empty?: string }) {
  return (
    <Show when={props.m} fallback={<p class="muted">{props.empty ?? 'Nothing captured.'}</p>}>
      {(m) => <MessageBody m={m()} />}
    </Show>
  );
}

function MessageBody(props: { m: Message }) {
  const [all, setAll] = createSignal(false);
  const pairs = () => hdrPairs(props.m.headers);
  const info = () => {
    const m = props.m;
    return [m.method ? `${m.method} ${m.url}` : m.status && `HTTP ${m.status}`, m.content_type, m.body_size != null && fmtBytes(m.body_size)]
      .filter(Boolean)
      .join(' · ');
  };
  const body = () => props.m.body ?? '';
  const cut = () => !all() && body().length > SHOWN;
  return (
    <div class="msg">
      <div class="mono small muted">{info()}</div>
      <Show when={pairs().length} fallback={<p class="muted">No headers.</p>}>
        <table class="hdrs">
          <tbody>
            <For each={pairs()}>
              {([k, v]) => (
                <tr>
                  <th>{k}</th>
                  <td>{v}</td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </Show>
      <Show when={props.m.truncated}>
        <div class="warn">⚠ Truncated: only the first 1 MiB of the body was captured.</div>
      </Show>
      <Switch fallback={<p class="muted">Empty body.</p>}>
        <Match when={props.m.body_base64}>
          <div class="note">binary, {props.m.body_size ?? '?'} bytes</div>
        </Match>
        <Match when={body()}>
          <CodeEditor
            value={cut() ? body().slice(0, SHOWN) : body()}
            lang={detectLang(props.m.content_type, body())}
            label={props.m.method ? 'Captured request body' : 'Captured response body'}
          />
          <Show when={cut()}>
            <div class="note">
              Showing the first {fmtBytes(SHOWN)} of {fmtBytes(props.m.body_size || body().length)}.{' '}
              <button type="button" class="mini" onClick={() => setAll(true)}>
                Show all
              </button>
            </div>
          </Show>
        </Match>
      </Switch>
    </div>
  );
}
