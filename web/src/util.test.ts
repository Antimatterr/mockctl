import { describe, expect, it } from 'vitest';
import type { Mock } from './types';
import {
  fmtDuration,
  fmtLeft,
  formFromMock,
  globRe,
  heldEdit,
  inputFromForm,
  isStatic,
  mocksFor,
  requestMockChanges,
  ruleLabel,
  statusText,
} from './util';

const mock = (over: Partial<Mock>): Mock => ({
  id: 'm1',
  enabled: true,
  kind: 'response',
  label: '',
  method: '',
  host: 'api.example.com',
  path: '/items',
  body: null,
  hits: 0,
  ...over,
});

describe('formatting', () => {
  it('counts down to a deadline', () => {
    const now = Date.parse('2026-01-01T00:00:00Z');
    expect(fmtLeft('2026-01-01T00:04:59Z', now)).toBe('4:59');
    expect(fmtLeft('2026-01-01T01:02:03Z', now)).toBe('1:02:03');
    expect(fmtLeft('2025-12-31T23:59:59Z', now)).toBe('releasing…');
    expect(fmtLeft('not a date', now)).toBe('');
  });

  it('shows durations and statuses', () => {
    expect(fmtDuration({ state: 'active', duration_ms: 0 })).toBe('…');
    expect(fmtDuration({ state: 'done', duration_ms: 950 })).toBe('950 ms');
    expect(fmtDuration({ state: 'done', duration_ms: 1500 })).toBe('1.50 s');
    expect(statusText({ status: 0, error: 'boom', state: 'done' })).toBe('ERR');
    expect(statusText({ status: 0, error: '', state: 'held' })).toBe('held');
    expect(statusText({ status: 204, error: '', state: 'done' })).toBe('204');
  });

  it('spots static files', () => {
    expect(isStatic({ path: '/app.js', content_type: '' })).toBe(true);
    expect(isStatic({ path: '/logo', content_type: 'image/png' })).toBe(true);
    expect(isStatic({ path: '/api/items', content_type: 'application/json' })).toBe(false);
  });
});

describe('matching', () => {
  it('follows the server glob rules', () => {
    expect(globRe('/a/*/c').test('/a/b/c')).toBe(true);
    expect(globRe('/a/*/c').test('/a/b/x/c')).toBe(false);
    expect(globRe('/a/**').test('/a/b/x/c')).toBe(true);
    expect(globRe('*.example.com').test('API.Example.com')).toBe(true);
    expect(globRe('/v1.0/items').test('/v1x0/items')).toBe(false);
  });

  it('finds the enabled mocks for a request', () => {
    const list = [mock({ id: 'a', method: 'POST' }), mock({ id: 'b' }), mock({ id: 'c', enabled: false })];
    expect(mocksFor(list, { method: 'GET', host: 'api.example.com', path: '/items' }).map((m) => m.id)).toEqual(['b']);
  });

  it('names dashboard rules after their mock', () => {
    const find = (id: string) => (id === 'm1' ? mock({ label: 'Empty list' }) : undefined);
    expect(ruleLabel('ui/m1', find)).toBe('mock: Empty list');
    expect(ruleLabel('ui/zz', find)).toBe('ui/zz');
    expect(ruleLabel('other', find)).toBe('other');
  });
});

describe('held edits', () => {
  const orig = { method: 'POST', url: 'https://x/a', status: 0, headers: { Accept: ['*/*'], 'X-Two': ['1', '2'] }, body: 'a\r\nb' };

  it('is empty when nothing changed (CRLF bodies included)', () => {
    const form = { method: 'post', url: 'https://x/a', status: '0', headers: 'Accept: */*\nX-Two: 1\nX-Two: 2', body: 'a\nb' };
    expect(heldEdit(orig, form, true, false)).toEqual({});
  });

  it('holds only what changed', () => {
    const form = { method: 'PUT', url: 'https://x/a', status: '0', headers: 'accept: text/html\nX-New: 1', body: 'c' };
    expect(heldEdit(orig, form, true, false)).toEqual({
      method: 'PUT',
      set_headers: { Accept: 'text/html', 'X-New': '1' },
      remove_headers: ['X-Two'],
      body: 'c',
    });
  });

  it('checks the status of a response', () => {
    const form = { method: '', url: '', status: '42', headers: '', body: '' };
    expect(() => heldEdit({ ...orig, status: 200 }, form, false, false)).toThrow(/100 to 999/);
  });

  it('never sends a binary body', () => {
    const form = { method: 'POST', url: 'https://x/a', status: '0', headers: 'Accept: */*\nX-Two: 1\nX-Two: 2', body: '' };
    expect(heldEdit(orig, form, true, true)).toEqual({});
  });
});

describe('mocks from forms', () => {
  it('keeps only the changes of a captured request', () => {
    const base: [string, string][] = [
      ['Authorization', 'Bearer secret'],
      ['X-Debug', '0'],
    ];
    const r = requestMockChanges(base, 'body', 'Authorization: Bearer secret\nX-Debug: 1', 'body');
    expect(r).toEqual({ headers: { 'X-Debug': '1' }, remove_headers: [], body: null });
    expect(() => requestMockChanges(base, 'body', 'Authorization: Bearer secret\nX-Debug: 0', 'body')).toThrow(/Change a header/);
  });

  it('round-trips a saved mock', () => {
    const m = mock({ kind: 'response', method: 'GET', status: 404, headers: { 'Content-Type': 'text/plain' }, body: 'gone' });
    const input = inputFromForm(formFromMock(m));
    expect(input).toMatchObject({ kind: 'response', method: 'GET', host: m.host, path: m.path, status: 404, body: 'gone' });
    expect(input.headers).toEqual({ 'Content-Type': 'text/plain' });
  });

  it('builds request and pause mocks', () => {
    const req = { ...formFromMock({ kind: 'request' }, 'h.example.com'), path: '/x', reqHeaders: 'X-A: 1', reqRemove: 'X-B, X-C' };
    expect(inputFromForm(req)).toMatchObject({ kind: 'request', host: 'h.example.com', headers: { 'X-A': '1' }, remove_headers: ['X-B', 'X-C'], body: null });
    const pause = { ...formFromMock({ kind: 'pause', phase: 'both', method: 'PROPFIND' }, 'h'), path: '/y' };
    expect(pause.method).toBe('ANY'); // not in the method list
    expect(inputFromForm(pause)).toMatchObject({ kind: 'pause', method: '', phase: 'both' });
  });

  it('rejects a match without a host or a path', () => {
    expect(() => inputFromForm({ ...formFromMock({}), host: '', path: '/x' })).toThrow(/host/);
    expect(() => inputFromForm({ ...formFromMock({}), host: 'h', path: 'x' })).toThrow(/starts with \//);
  });
});
