// Calls to the control API. The session cookie authenticates; the custom
// header proves the call comes from this page (other sites cannot send it).

export class SignedOutError extends Error {
  constructor() {
    super('Signed out of the dashboard: run `mock open` in a terminal.');
  }
}

let onSignedOut = () => {};
export function whenSignedOut(fn: () => void) {
  onSignedOut = fn;
}

export async function api<T>(path: string, body?: unknown, method?: string): Promise<T> {
  method ??= body === undefined ? 'GET' : 'POST';
  const headers: Record<string, string> = { 'X-Mockctl-Csrf': '1' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  let res: Response;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch (e) {
    throw new Error(`Cannot reach mockctl (${method} ${path}): ${(e as Error).message}`);
  }
  if (res.status === 401) {
    onSignedOut();
    throw new SignedOutError();
  }
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    if (res.ok) throw new Error(`${method} ${path}: response is not JSON`);
  }
  if (!res.ok) {
    const msg = (data as { error?: string } | null)?.error || text.trim().slice(0, 200) || res.statusText;
    throw new Error(`${msg} (${method} ${path}: ${res.status})`);
  }
  return data as T;
}
