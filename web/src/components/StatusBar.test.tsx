import { cleanup, render } from '@solidjs/testing-library';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

let to = false; // where the fake mock serve says macOS sends HTTPS
let refuse = '';
const posts: unknown[] = [];

beforeEach(() => {
  to = false;
  refuse = '';
  posts.length = 0;
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string, init?: RequestInit) => {
      if (input === '/api/macos-proxy') {
        posts.push(JSON.parse(String(init?.body)));
        if (refuse) return new Response(JSON.stringify({ error: refuse }), { status: 400 });
        to = JSON.parse(String(init?.body)).on;
        return new Response(JSON.stringify({ changed: [] }), { status: 200 });
      }
      const status = { mode: 'standalone', proxy_addr: '127.0.0.1:8899', watching: [], macos_proxy: { https: to ? '127.0.0.1:8899' : 'direct', http: 'direct', to_mock: to, http_to_mock: false } };
      return new Response(JSON.stringify(status), { status: 200 });
    }),
  );
});
afterEach(cleanup);

describe('traffic switch', () => {
  it('turns the macOS proxy to mock on and off, and shows what mock says', async () => {
    const { loadStatus } = await import('../store');
    const { StatusBar } = await import('./StatusBar');
    await loadStatus();
    const { container } = render(() => <StatusBar />);
    const chip = () => container.querySelector('.traffic-chip')!;
    const box = () => chip().querySelector('input') as HTMLInputElement;
    expect(chip().textContent).toContain('traffic direct');
    expect(box().checked).toBe(false);

    box().click();
    await vi.waitFor(() => expect(chip().textContent).toContain('traffic → mock'));
    expect(posts).toEqual([{ on: true }]);
    expect(box().checked).toBe(true);

    // A refusal (say the certificate isn't trusted): the switch stays where it was.
    refuse = "mock's certificate isn't trusted";
    box().click();
    expect(box().checked).toBe(true); // not flipped by the click itself
    await vi.waitFor(() => expect(posts).toHaveLength(2));
    await vi.waitFor(() => expect(box().disabled).toBe(false));
    expect(box().checked).toBe(true);
    const { toasts } = await import('../toast');
    expect(toasts().some((t) => t.msg.includes('certificate'))).toBe(true);
  });
});
