import { createSignal, Match, Show, Switch } from 'solid-js';
import { api } from '../api';
import { pending } from '../held';
import { conn, loadStatus, status } from '../store';
import { guard, toast } from '../toast';
import { Toggle } from './common';
import { openWatchDialog } from './WatchDialog';

/**
 * Whether this Mac's traffic goes to mock: a switch in standalone mode (what
 * `mock setup proxy --on` / `--off` do). Off puts back the proxy settings
 * from before mock. macOS may show its password dialog.
 */
function TrafficSwitch() {
  const [busy, setBusy] = createSignal(false);
  const mp = () => status()?.macos_proxy;
  const flip = async (on: boolean) => {
    setBusy(true);
    try {
      await api('/api/macos-proxy', { on });
      toast(on ? 'This Mac now sends HTTPS to mock.' : "Traffic no longer goes to mock: this Mac's proxy settings are back as they were before.", 'ok');
    } finally {
      setBusy(false);
      await loadStatus().catch(() => {});
    }
  };
  return (
    <Switch>
      <Match when={status()?.mode === 'standalone' && mp()}>
        {(p) => (
          <span
            class="chip traffic-chip"
            classList={{ on: p().to_mock }}
            title={
              p().to_mock
                ? `macOS sends HTTPS to mock (${p().https})${p().http_to_mock ? ', and plain HTTP too' : '; plain HTTP goes direct'}.\nSwitch off to put back the proxy settings from before mock (mock setup proxy --off).`
                : `macOS doesn't send traffic to mock (HTTPS: ${p().https}).\nSwitch on to send HTTPS to mock (mock setup proxy --on). macOS may ask for your password.`
            }
          >
            <Toggle checked={p().to_mock} disabled={busy()} label="Send this Mac's traffic to mock" onChange={(v) => guard(flip(v))} />
            {busy() ? 'waiting for macOS…' : p().to_mock ? 'traffic → mock' : p().https === 'direct' ? 'traffic direct' : `traffic → ${p().https}`}
          </span>
        )}
      </Match>
    </Switch>
  );
}

const MODES: Record<string, [string, string]> = {
  charles: ['via Charles', 'Charles is the system proxy and forwards to mock.'],
  standalone: ['standalone', 'macOS sends traffic straight to mock; Charles is not used.'],
};

const CONN = {
  connecting: { text: '● connecting…', cls: '', title: 'Connecting to mock serve' },
  live: { text: '● live', cls: 'live', title: 'Live updates connected' },
  reconnecting: { text: '● reconnecting…', cls: 'down', title: 'Event stream lost; retrying' },
  signedout: { text: '● signed out: run `mock open`', cls: 'down', title: 'Run `mock open` in a terminal to sign in again' },
};

export function StatusBar() {
  const watching = () => status()?.watching ?? [];
  const mode = () => MODES[status()?.mode ?? ''];
  const held = () => pending().length;
  const c = () => CONN[conn()];
  return (
    <header id="bar">
      <b class="brand">mockctl</b>
      <span class="muted small">{status()?.version}</span>
      <span class="chip">
        proxy <code>{status()?.proxy_addr ?? '…'}</code>
      </span>
      <Show when={status()?.upstream}>
        {(up) => (
          <span class="chip">
            upstream <code>{up()}</code>
          </span>
        )}
      </Show>
      <span class="chip" title={`${status()?.mocks_enabled ?? 0} of ${status()?.mocks_total ?? 0} mocks switched on`}>
        <b>{status()?.mocks_enabled ?? 0}</b> mocks on
      </span>
      <button
        type="button"
        class="chip chip-btn"
        title={`${watching().length ? `Always shown in Traffic:\n${watching().join('\n')}` : 'No watched hosts'}\n\nClick to edit`}
        onClick={() => guard(openWatchDialog())}
      >
        watching <b>{watching().length}</b> {watching().length === 1 ? 'host' : 'hosts'}
      </button>
      <span class="chip" title={`${mode()?.[1] ?? 'No mode chosen yet.'}\nChange it in a terminal: mock mode charles | mock mode standalone`}>
        {mode()?.[0] ?? 'mode not set'}
      </span>
      <TrafficSwitch />
      <Show when={status()?.refused?.length}>
        <span
          class="chip warn-chip"
          title={`Clients refused mock's certificate for these hosts (apps that pin their certificate, like VPN clients):\n${(status()?.refused ?? [])
            .map((r) => `${r.host}: ${r.count}× (${r.reason}), ${r.passed_through ? 'now passed through untouched' : 'still decrypted: it has a mock'}`)
            .join('\n')}`}
        >
          ⚠ certificate refused: {(status()?.refused ?? []).map((r) => r.host).join(', ')}
        </span>
      </Show>
      <button
        type="button"
        class="pill"
        classList={{ hot: held() > 0 }}
        title="Held (paused) flows"
        onClick={() => document.getElementById('held-col')?.scrollIntoView({ behavior: 'smooth' })}
      >
        ⏸ {held()} held
      </button>
      <span class={`conn ${c().cls}`} title={c().title}>
        {c().text}
      </span>
    </header>
  );
}
