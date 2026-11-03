import { createEffect, For, onCleanup, Show } from 'solid-js';
import { pending } from '../held';
import { closeDetail, selectedFlow } from '../store';
import { dismissToast, toasts } from '../toast';
import { HeldPanel } from './HeldPanel';
import { MockDialogHost } from './MockDialog';
import { MocksPanel } from './MocksPanel';
import { StatusBar } from './StatusBar';
import { TrafficPanel } from './TrafficPanel';
import { WatchDialogHost } from './WatchDialog';

export function App() {
  createEffect(() => {
    const n = pending().length;
    document.title = n ? `(${n} held) mockctl` : 'mockctl';
  });

  // Esc closes the flow detail, unless the key is meant for a form field or a dialog.
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || !selectedFlow() || document.querySelector('dialog[open]')) return;
    if ((e.target as Element | null)?.closest?.('input, textarea, select')) return;
    closeDetail();
  };
  document.addEventListener('keydown', onKey);
  onCleanup(() => document.removeEventListener('keydown', onKey));

  return (
    <>
      <StatusBar />
      <main>
        <MocksPanel />
        <TrafficPanel />
        <HeldPanel />
      </main>
      <MockDialogHost />
      <WatchDialogHost />
      <div id="toasts" aria-live="polite">
        <For each={toasts()}>
          {(t) => (
            <div class={`toast ${t.kind}`} title="Click to dismiss" onClick={() => dismissToast(t.id)}>
              {t.msg}
              <Show when={t.action}>
                {(a) => (
                  <button
                    type="button"
                    class="mini"
                    onClick={(e) => {
                      e.stopPropagation();
                      dismissToast(t.id);
                      a().run();
                    }}
                  >
                    {a().label}
                  </button>
                )}
              </Show>
            </div>
          )}
        </For>
      </div>
    </>
  );
}
