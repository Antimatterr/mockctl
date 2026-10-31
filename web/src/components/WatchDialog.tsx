// Watched hosts: decrypted and shown in Traffic even when no mock targets them.
import { createSignal, onMount, Show } from 'solid-js';
import { api } from '../api';
import { loadStatus } from '../store';
import { guard, toast } from '../toast';
import type { Settings } from '../types';
import { plural } from '../util';

const [watchDialog, setWatchDialog] = createSignal<Settings | null>(null);

export async function openWatchDialog() {
  setWatchDialog(await api<Settings>('/api/settings'));
}

export function WatchDialogHost() {
  return (
    <Show when={watchDialog()} keyed>
      {(v) => <WatchDialog v={v} />}
    </Show>
  );
}

function WatchDialog(props: { v: Settings }) {
  const charles = props.v.charles_hosts ?? [];
  const [hosts, setHosts] = createSignal((props.v.watch ?? []).join('\n'));
  const [useCharles, setUseCharles] = createSignal(!!props.v.watch_charles);
  const [keepCredentials, setKeepCredentials] = createSignal(!!props.v.keep_credentials);
  let dlg!: HTMLDialogElement;
  onMount(() => dlg.showModal());
  const close = () => dlg.close();

  const save = async () => {
    const watch = hosts()
      .split('\n')
      .map((h) => h.trim())
      .filter(Boolean);
    const r = await api<Settings>('/api/settings', { watch, watch_charles: useCharles(), keep_credentials: keepCredentials() }, 'PUT');
    toast(`Watching ${plural((r?.watch ?? []).length, 'host')}${r?.watch_charles ? " plus Charles's SSL hosts" : ''}.`, 'ok');
    close();
    guard(loadStatus());
  };

  return (
    <dialog ref={dlg} class="dlg" aria-label="Watched hosts" onClose={() => setWatchDialog(null)}>
      <div class="mform">
        <div class="ehead">
          <b class="grow">Watched hosts</b>
          <button type="button" class="x" title="Close" onClick={close}>
            ×
          </button>
        </div>
        <div class="muted small">
          Traffic for these hosts is decrypted and listed under Traffic, so you can see real responses and mock them. Everything else passes
          through untouched. One pattern per line; * matches any text, e.g. *.example.com. Hosts with a mock are always decrypted, so list only hosts you want to see without one, and never sign-in pages.
        </div>
        <textarea
          class="mono"
          rows={8}
          spellcheck={false}
          placeholder={'api.example.com\n*.example.com'}
          aria-label="Watched hosts"
          value={hosts()}
          onInput={(e) => setHosts(e.currentTarget.value)}
        />
        <label class="erow">
          <input type="checkbox" checked={useCharles()} disabled={!charles.length} onChange={(e) => setUseCharles(e.currentTarget.checked)} />
          Also watch the hosts in Charles's SSL Proxying list ({charles.length})
        </label>
        <Show when={charles.length} fallback={<div class="muted small">No Charles configuration found on this Mac.</div>}>
          <div class="mono small muted">{charles.join(', ')}</div>
        </Show>
        <label class="erow">
          <input type="checkbox" checked={keepCredentials()} onChange={(e) => setKeepCredentials(e.currentTarget.checked)} />
          Keep cookies and authorization headers in the traffic log
        </label>
        <div class="muted small">
          Off (the default), their values are hidden as traffic is captured, so nothing that reads the log can take them. Turning
          it on applies to new traffic only.
        </div>
        <div class="ebtns">
          <button type="button" class="primary" onClick={() => guard(save())}>
            Save
          </button>
          <span class="grow" />
          <button type="button" onClick={close}>
            Cancel
          </button>
        </div>
      </div>
    </dialog>
  );
}
