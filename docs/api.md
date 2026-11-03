# mockctl control API

`mock serve` runs two listeners:

- **Proxy** on `127.0.0.1:8899`.
- **Control API + dashboard** on `127.0.0.1:8890`. This file documents that one.

The `mock` CLI and the dashboard both use this API.

## Auth

- **CLI:** every `/api/*` request sends the header `X-Mock-Token: <token>`. The token is in `<root>/state/token`, which only its owner
  can read, and exists only while `mock serve` runs: each start writes a new one (once it holds its ports, so a second
  `mock serve` started by accident can't replace it), and stopping deletes it. The CLI reads the file on every command.
  The CLI sends it only to this machine: an `--api` or `MOCKCTL_API` address that isn't `127.0.0.1`, `localhost` or `::1`
  is refused unless the `--allow-remote-api` flag is given (deliberately a flag, so a project's `.env` or CI config can't
  set it). The CLI never follows redirects, so whatever answers on the address can't pass the token on.
- **Dashboard sign-in** (the token never appears in a page):
  1. `mock open` calls `POST /api/login-code` with the token and gets `{url: "/login?code=…"}`. The code works once, for 60 s.
  2. The browser opens that URL.
  3. `GET /login?code=…` sets the HttpOnly, SameSite=Strict cookie `mockctl_session_<port>` (12 h) and redirects to `/`.
- **`GET /`:** serves the dashboard only with a valid session cookie. Otherwise it returns 401 with "run `mock open`".
- **Dashboard API calls:** they send the cookie plus the header `X-Mockctl-Csrf: 1`. Other websites cannot add that header without a CORS preflight, which the server never approves.
- **`GET /api/events`:** accepts the token header, or the cookie alone, because `EventSource` can't set headers. Query-string tokens are not accepted.
- **Host check:** the server rejects (`403`) any `Host` header other than `127.0.0.1:<port>`, `localhost:<port>` or `[::1]:<port>`.
- **Origin check:** a request with an `Origin` header is rejected (`403`) unless the origin is the dashboard itself
  (`http://` + one of the hosts above), signed in or not. Browsers send `Origin` on cross-origin requests and on
  same-origin POST, PUT and DELETE; the CLI sends none. This also covers other apps served from localhost:
  SameSite cookies ignore ports, so those count as same-site.
- **Security headers on every response:** `X-Frame-Options: DENY`, a `Content-Security-Policy` with `frame-ancestors 'none'`, and `X-Content-Type-Options: nosniff`.
- **Errors** come back as `{"error": "message"}` with a 4xx or 5xx status.

## Shared shapes

### Message

A request or response snapshot.

```json
{
  "method": "POST",                 // requests only
  "url": "https://h/p?q=1",         // requests only
  "status": 200,                    // responses only
  "headers": {"Content-Type": ["application/json"]},
  "body": "{\n  \"a\": 1\n}",        // UTF-8 text; JSON is pretty-printed; omitted if binary
  "body_base64": "",                // set instead of body when the body is not UTF-8
  "body_size": 1234,                // decoded size in bytes
  "truncated": false,               // true if only the first 1 MiB was captured
  "content_type": "application/json"
}
```

Bodies are always shown decoded: gzip/br/zstd/deflate have already been removed.

### FlowSummary

```json
{
  "id": "f-000042",
  "seq": 42,                        // monotonically increasing
  "start": "2026-10-30T10:00:00.123Z",
  "duration_ms": 120,               // 0 while in progress
  "method": "GET",
  "url": "https://h/p?q=1",
  "host": "h",
  "path": "/p",
  "status": 200,                    // 0 until a response exists
  "actions": ["MOCK"],              // see below
  "rules": ["ui/m3"],               // keys of the mocks that acted
  "error": "",
  "state": "active",                // active | held | done
  "content_type": "application/json", // response Content-Type, "" until there is a response
  "pinned": true                    // kept through Clear and new traffic; omitted when false
}
```

Bodies are kept in the log for textual content: JSON, XML, `text/*` except CSS, form data, and any other type whose body turns out to be text (UTF-8, no NUL bytes). Static assets and media (JS, CSS, images, fonts, audio, video, archives, PDFs) are logged without a body.

`actions` holds any of:

| Action | Meaning |
|---|---|
| `PASS` | no rule changed anything |
| `MOCK` | response came from a response mock; the server was never called |
| `REWRITE_REQ` | request was modified |
| `HELD` | was paused |
| `EDITED` | was edited while held |
| `KILLED` | connection aborted on purpose |
| `AUTO_RELEASED` | pause timed out |
| `ERROR` | upstream failure |

### FlowDetail

A `FlowSummary` plus four fields:

- `request`: Message
- `response`: Message or null
- `original_request`: Message or null. Set only when the request was rewritten or edited.
- `original_response`: Message or null. Set only when the response was rewritten or edited.

### Held

A paused flow.

```json
{
  "id": "h-000007",
  "flow_id": "f-000042",
  "phase": "request",               // request | response
  "rule": "ui/m4",                 
  "since": "2026-10-30T10:00:00Z",
  "deadline": "2026-10-30T10:05:00Z",   // auto-release time
  "method": "POST",
  "url": "https://h/api/machines/shutdown",
  "status": 0,                      // the held response's status (response phase only)
  "edited": false
}
```

### HeldDetail

A `Held` plus two fields:

- `message`: Message. The held message (the request or the response), including any edits.
- `request`: Message. Present in the response phase only, for context.

### Edit

Applied in this order: method/url/status → headers → body → JSON ops.

```json
{
  "method": "PUT",                  // request phase only
  "url": "https://...",             // request phase only
  "status": 503,                    // response phase only
  "set_headers": {"X-Foo": "bar"},
  "remove_headers": ["ETag"],
  "body": "replacement body",       // replaces the whole body; omit to keep it
  "body_base64": "",                // alternative to body for binary
  "json_set": [["resources[0].name", "New name"], ["error", true]],
  "json_remove": ["resources[1]"]
}
```

JSON paths use dots, with `[n]` for an array index and `[*]` for every element. A leading `$.` is optional.

## Endpoints

### Status

| Method | Path | Returns |
|---|---|---|
| GET | `/api/status` | `{version, mode, proxy_addr, control_addr, ports_held_by, upstream, ca, started_at, pending, flows, watching: [host patterns], mocks_total, mocks_enabled, pinned}`; `ports_held_by` is `launchd` (the LaunchAgent holds the ports, so a crash can't free them) or `mock`; `refused` lists hosts whose clients refused mock's certificate: `[{host, count, reason, last, passed_through}]` (watched hosts are passed through after two refusals, until mock restarts) |

`mode` is `charles`, `standalone`, or `""` before `mock setup` has run. `macos_proxy` says where macOS sends web
traffic: `{https, http, to_mock, http_to_mock}`, each address `direct` or `host:port`.

| Method | Path | Body | Returns |
|---|---|---|---|
| POST | `/api/macos-proxy` | `{on: bool}` | `{on, changed: [what changed], macos_proxy}`: what `mock setup proxy --on`/`--off` do (on refuses while mock's certificate isn't trusted; off puts back the settings from before mock). Standalone mode only: 400 in Charles mode or before a mode is chosen. macOS may show its password dialog, so the call can take as long as the user does. A `status` event follows. Not offered to the MCP tools |

### Settings

| Method | Path | Body | Returns |
|---|---|---|---|
| GET | `/api/settings` | | `{mode, watch: [host patterns], watch_charles, charles_hosts: [..]}` |
| PUT | `/api/settings` | any of `{mode, watch, watch_charles}` | the updated settings |

Notes:
- `keep_credentials` (off by default) keeps cookie and authorization values in the traffic log; off, they are replaced by `[hidden]` as traffic is captured.
- `watch` holds the user's watched hosts; it is empty by default (hosts with a mock are always decrypted). With `watch_charles` (off by default), the hosts in Charles's SSL Proxying list (`charles_hosts`, read-only) are watched too.
- Changes apply immediately and are saved in `state/config.json`.
- The `mode` field only records the mode. Switching modes for real (macOS proxy, keychain, Charles) is done by `mock mode` in a terminal.

### Mocks

Mocks are created in the dashboard or with `mock mocks add`. They are stored inline in `state/mocks.json`, never as separate files.

Groups (`{id: "g1", name: "Launch failures"}`) are named sets of mocks, shown as folders in the dashboard.

Rules:
- Enabled mocks run in list order: the groups in their order, each with its mocks in order, then the mocks in no group.
  New mocks go to the end of their group (or of the list).
- The first matching **response** mock answers the request; the server is never called.
- Every matching **request** mock changes the outgoing request.
- The first matching **pause** mock holds the flow (see "Held flows").
- Their rule keys are `ui/<id>`.

Mock:

```json
{
  "id": "m3",                       // assigned by the server
  "enabled": true,                  // default true on create
  "kind": "response",               // response | request | pause
  "label": "",                      // optional display name; UI falls back to "METHOD path"
  "method": "POST",                 // "" = any method
  "host": "api.example.com",        // glob, required
  "path": "/api/items",                    // glob, required, starts with "/"; * = within a segment, ** = across; case-insensitive; query ignored
  "status": 200,                    // response kind only (default 200)
  "headers": {"Content-Type": "application/json"},  // response kind: headers sent back; request kind: headers set on the request
  "remove_headers": ["X-Foo"],      // request kind only
  "body": "{...}",                  // response kind: the response body (null = empty); request kind: replacement body, null = keep the original
  "phase": "request",               // pause kind only: request | response | both (default request)
  "group": "g1",                    // the group it is in; omitted for none. In input: a group id, "" for none; left out on
                                    // update, the mock stays in its group. A mock that changes group goes to its end
  "hits": 3,                        // read-only
  "shadowed_by": "m2",              // read-only, omitted if none: an earlier switched-on mock of the same kind (response
                                    // or pause) that matches every request this one does, so this one never acts
  "created": "2026-10-31T10:00:00Z",// read-only
  "updated": "2026-10-31T10:00:00Z" // read-only
}
```

- The server drops `Content-Length`, `Transfer-Encoding`, `Content-Encoding`, `Connection` and `Keep-Alive` from response-mock headers. The body is sent as typed.
- If a response mock has no `Content-Type`, it is guessed from the body (JSON is detected).
- A request mock must change something: headers, remove_headers, or a non-null body.
- A pause mock has only a match and a phase.

| Method | Path | Body | Returns |
|---|---|---|---|
| GET | `/api/mocks` | | `{mocks: [Mock], groups: [Group]}`, mocks in the order they act (see below) |
| PUT | `/api/mocks/layout` | `{groups: [group ids], mocks: [{id, group}]}` | `{mocks, groups}`: rearranges everything at once (the dashboard's drag and drop). Must list every group and every mock exactly once; 400 otherwise |
| POST | `/api/groups` | `{name}` | the new `Group`, after the others (names are unique, any case, at most 60 characters) |
| PUT | `/api/groups/{id}` | `{name}` | the renamed `Group` |
| DELETE | `/api/groups/{id}` | | `{ok: true}`: the group goes, its mocks stay, in no group, where they were in the order |
| POST | `/api/groups/{id}/enabled` | `{enabled: bool}` | `{changed: [Mock]}`. Off: every mock in the group. On: every one except those that could never act beside the group's switched-on mocks (one an earlier member covers, or one that would cover a later member already on), so of two versions of one mock only one comes on |
| POST | `/api/mocks` | Mock (id/hits/created/updated ignored) | the created Mock |
| PUT | `/api/mocks/{id}` | Mock (full replacement; id/hits/created ignored) | the updated Mock |
| POST | `/api/mocks/{id}/enabled` | `{enabled: bool}` | the updated Mock |
| DELETE | `/api/mocks/{id}` | | `{ok: true}` |

Validation problems return 400 `{error}` and an unknown id returns 404.

### Flows (traffic log)

The log is a ring buffer holding the last 500 flows, plus any pinned ones.

| Method | Path | Body | Returns |
|---|---|---|---|
| GET | `/api/flows?since=<seq>&limit=<n>` | | `{flows: [FlowSummary], last_seq}`, oldest first, only `seq > since` |
| GET | `/api/flows/{id}` | | `FlowDetail` |
| DELETE | `/api/flows` | | `{cleared: n}`: deletes every finished flow and its bodies (the dashboard's **Clear**, `mock log --clear`). Pinned flows stay, and so do flows still in progress or held. Sequence numbers keep counting. |
| POST | `/api/flows/{id}/pin` | `{pinned: bool}` | the `FlowSummary`. A pinned flow stays through Clear and is never pushed out of the log by new traffic, until mock serve stops. At most 50 (400 beyond that); an unknown flow is 404. Dashboards get a `flow` event. |

### Held flows (pause & edit)

| Method | Path | Body | Returns |
|---|---|---|---|
| GET | `/api/pending` | | `{pending: [Held]}`, oldest first |
| GET | `/api/pending/{id}` | | `HeldDetail` |
| POST | `/api/pending/{id}/edit` | `Edit` | `HeldDetail` (updated) |
| POST | `/api/pending/{id}/resume` | | `{ok: true}` |
| POST | `/api/pending/{id}/kill` | | `{ok: true}`: aborts the connection |
| POST | `/api/pending/resume-all` | | `{resumed: n}` |
| GET | `/api/changes` | | `{changes: [{time, what, by, path}]}`, newest first: changes made through the API (mocks, settings, held flows, sign-in links) since mock serve started; `by` is `dashboard` or the calling program and its parents |
| GET | `/api/wait?timeout=120s&rule=<substr>` | | `HeldDetail` for the oldest pending flow (or the next one to arrive), or 204 on timeout |

### Live events (Server-Sent Events)

`GET /api/events` (token header, or the session cookie) sends these events:

| Event | Data |
|---|---|
| `flow` | `FlowSummary`, sent when a flow starts and again on every update or finish |
| `held` | `Held`, when a flow is paused |
| `released` | `{id, flow_id, how}`, where `how` is `resumed`, `killed`, `auto` or `client_gone` |
| `status` | `{}`; refetch `/api/status` (e.g. the watched hosts changed) |
| `mocks` | `{}`; refetch `/api/mocks` and `/api/status` |
| `change` | a `Change` as in `/api/changes`, when something changes mock through the API |
| `cleared` | `{cleared, kept}`: the traffic log was cleared; drop every flow and refetch `/api/flows` (what is left is still in progress) |

A `: ping` comment is sent every 15 s.

## Dashboard files

The dashboard is built by Vite into `web/dist` and embedded with `go:embed`:

- `GET /` → `web/dist/index.html`, for signed-in sessions only (`503` if the binary was built without the dashboard). Each load
  gets a fresh nonce, in `<meta name="csp-nonce">` and in the page's policy (`style-src 'self' 'nonce-…'`), so the body editor
  may add its `<style>` elements; every other response has the base policy, which allows no inline styles.
- `GET /assets/*` → `web/dist/assets/*`: JS and CSS whose file names carry a content hash, so they are sent with
  `Cache-Control: public, max-age=31536000, immutable`. Directories and unknown files are `404`.
