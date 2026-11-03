// Small pieces shared by several panels.
import { For } from 'solid-js';
import { now } from '../store';
import { fmtLeft } from '../util';

/** An on/off switch (a styled checkbox). */
export function Toggle(props: { checked: boolean; onChange: (on: boolean) => void; title?: string; label?: string; disabled?: boolean }) {
  return (
    <label class="switch" classList={{ busy: !!props.disabled }} title={props.title}>
      <input
        type="checkbox"
        checked={props.checked}
        disabled={props.disabled}
        aria-label={props.label}
        onChange={(e) => {
          const want = e.currentTarget.checked;
          // The switch shows the state, not the click: it moves when the state does
          // (at once for an optimistic change, later for a slow one, never for a failed one).
          e.currentTarget.checked = props.checked;
          props.onChange(want);
        }}
      />
      <span />
    </label>
  );
}

/** Action badges of a flow, e.g. MOCK or HELD. */
export function Badges(props: { list?: string[] }) {
  return <For each={props.list ?? []}>{(a) => <span class={`badge a-${a}`}>{a}</span>}</For>;
}

/** Time left before a held flow is released by itself. */
export function Countdown(props: { deadline: string }) {
  return (
    <span class="cd" classList={{ soon: Date.parse(props.deadline) - now() < 10000 }} title={`Auto-release at ${props.deadline}`}>
      {fmtLeft(props.deadline, now())}
    </span>
  );
}
