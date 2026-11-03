# Developing mockctl

## Prerequisites

- **macOS.** The system proxy, keychain and LaunchAgent features only exist there.
- **Go 1.25 or newer.** Check with `go version`; install with `brew install go`.
- **Node 20.19 or newer** (with npm), for the dashboard. `make` installs its packages with `npm ci` the first time.
  If that fails with `EACCES`, your npm cache belongs to root; fix it once with `sudo chown -R $(id -u):$(id -g) ~/.npm`.

Go alone still builds and tests everything except the dashboard: a binary built without `make web` says so on its dashboard page.

## Where things are

```
cmd/mock/            CLI commands and `mock serve`; reference.go builds the `gomock` listing; mcp.go is `mock mcp` (MCP tools over the same API)
internal/engine      the proxy (goproxy): decrypt or tunnel, apply mocks, pause, log traffic
internal/uimocks     the mocks store (state/mocks.json) → rules
internal/rules       matching on method, host and path globs
internal/control     HTTP API for the CLI and dashboard; contract in docs/api.md
internal/hold        held (paused) flows: wait, edit, resume, kill
internal/flowlog     traffic log and live events
internal/settings    mode and watched hosts (state/config.json)
internal/plumbing    macOS: LaunchAgent, CA and keychain, system proxy, Charles config
web/                 dashboard: SolidJS + TypeScript (src/), built by Vite into web/dist, which the binary embeds
packaging/, scripts/ Homebrew formula template and generator (not used yet)
```

An installed mockctl keeps its data in `~/.mockctl/state`: CA, mocks, settings, logs and backups, plus the API token while `mock serve` runs (a new one each start, deleted on stop).

## The everyday loop

**1. Change code, then run the tests.**

```sh
cd ~/sid-repos/mockctl
make test                 # Go: vet + race tests (real TLS through the proxy); dashboard: typecheck + Vitest
```

**2. Try it on a separate dev server.** It uses its own folder and ports, so it never touches your installed mock or your Mac's settings.

```sh
make web && go build -o /tmp/mockdev/mock ./cmd/mock
/tmp/mockdev/mock serve --root /tmp/mockdev --proxy 127.0.0.1:18899 --control 127.0.0.1:18890 --watch httpbin.org
```

In a second terminal:

```sh
alias mdev='/tmp/mockdev/mock --root /tmp/mockdev --api http://127.0.0.1:18890'
mdev status
mdev mocks add --host httpbin.org --path /json --body '{"hi":1}'
curl -x 127.0.0.1:18899 --cacert /tmp/mockdev/state/ca.pem https://httpbin.org/json   # → {"hi":1}
mdev log
mdev open                                                                             # dev dashboard (signs you in)
```

Stop it with Ctrl-C, and delete `/tmp/mockdev` to start fresh. The dashboard is embedded, so a rebuilt binary is needed to see dashboard changes there; for dashboard work, use hot reload instead (below).

**Working on the dashboard (hot reload).** Vite serves `web/src` on http://127.0.0.1:5173 and forwards API calls to a running `mock serve`; edits show up instantly.

```sh
make web-dev                                              # talks to the installed mock (127.0.0.1:8890)
MOCKCTL_API=http://127.0.0.1:18890 make web-dev           # or to the dev server above
mock open --dev                                           # signs the dev page in (use `mdev open --dev` for the dev server)
```

**3. Use your change for real.** This replaces the installed `mock`/`gomock` in `~/.local/bin` and restarts the background service.

```sh
make restart
```

That one command is all a rebuild needs. It installs the new binary, then restarts mock safely:
- macOS sees every build as a new program, so first it asks whether this build may use the CA key in the Keychain. Choose **Always Allow**; it may want your login password. It asks once per build.
- If mock doesn't come back, the macOS proxy goes off so browsing keeps working, and the command says how to continue.
- A dashboard that was open opens again, signed in.

To iterate without that question, try changes on a test server first (step 2): it keeps its own throwaway key and never uses the Keychain.

The very first time on a Mac, run `make install`, then `mock setup`.

## Building the release executable

```sh
make release TAG=v0.2.0
```

This replaces `dist/` with:
- `dist/mockctl-v0.2.0-darwin-universal.tar.gz`, the file teammates get;
- `dist/universal/mock`, one binary for Apple silicon and Intel;
- `dist/checksums.txt`;
- `dist/install.sh` and `dist/uninstall.sh`, copies of `scripts/`: attach them to the release next to the archive (README → Install, Uninstall).

To try that exact file on your Mac before publishing it, `make install-release TAG=v0.2.0` installs it the way a
teammate would (README → Install → "From the release file") and reinstalls the background service with it (macOS asks
once about the signing key: Always Allow). `make install` goes back to a build of your working tree.

To publish (run `make test` first, and build from a committed tree, so the tag matches the code):

```sh
git tag v0.2.0
make release TAG=v0.2.0
make install-release TAG=v0.2.0
git push origin main --tags
gh release create v0.2.0 dist/mockctl-v0.2.0-darwin-universal.tar.gz dist/checksums.txt dist/install.sh dist/uninstall.sh --title "mockctl v0.2.0" --generate-notes
```

Teammates then download it (`gh release download v0.2.0 -R Antimatterr/mockctl -p '*.tar.gz'`, or from the release
page) and follow README → Install.

## Make targets

| Target | Does |
|---|---|
| `make build` | builds the dashboard (if its sources changed) and `bin/mock` for this Mac |
| `make web` | builds only the dashboard into `web/dist` |
| `make web-dev` | dashboard with hot reload on http://127.0.0.1:5173 |
| `make install` | builds and installs `~/.local/bin/mock` plus the `gomock` link |
| `make restart` | `install`, then restarts the background service safely: asks macOS up front if the new build may use the CA key (choose Always Allow), turns the macOS proxy off if mock doesn't come back, and opens the dashboard again if it was open |
| `make test` | `test-go` (`go vet`, race-enabled tests) and `test-web` (typecheck, Vitest) |
| `make release TAG=vX.Y.Z` | universal macOS binary and `.tar.gz` in `dist/` |
| `make formula TAG=vX.Y.Z` | writes the Homebrew formula (for later; see README) |

## Debugging

- `mock status` gives an overview. `mock mode` checks the current mode and says how to fix anything broken.
- Server log: `~/.mockctl/state/logs/serve.log`. A dev server logs to its terminal.
- `mock log -f` shows live traffic; `mock flow <id>` shows one request and response in full.
- The main install's CA key lives in the login Keychain (`internal/plumbing/keychain_darwin.go`, Security.framework through purego). Only mock may use it; a test server's `--root` keeps a throwaway file key instead. `make build`/`install`/`release` sign mock ad-hoc with the hardened runtime (`codesign -o runtime`), so no other code can be injected into it. Two tests use the real Keychain and run only when asked: `MOCKCTL_KEYCHAIN_TEST=1 go test ./internal/plumbing -run KeychainKey` (adds a test key and removes it), and `MOCKCTL_KEYCHAIN_GUARD_TEST=1 go test ./internal/plumbing -run KeychainCAKey -v` (another program tries the real CA key: answer **Deny** in the macOS dialog; the test passes when it is stopped).
- The LaunchAgent has launchd hold ports 8899 and 8890 (its `Sockets`), and `mock serve` takes them over (`internal/plumbing/launchd.go`, without cgo through purego). Started by hand, as a dev server, it listens itself. `mock status` shows which (`ports`).
- To call the API directly: `curl -H "X-Mock-Token: $(cat ~/.mockctl/state/token)" http://127.0.0.1:8890/api/status`

## Conventions

- `docs/api.md` is the contract between the server and the dashboard and CLI. Update it together with `internal/control`.
- In the dashboard, JSX inserts server data as text; never use `innerHTML`. Its CSP blocks static `style="…"` attributes, so style with classes (a dynamic `style={{…}}` is fine).
- New CLI commands appear in `gomock` automatically, and a test fails if one is missing.
- The engine tests run real TLS round trips through the proxy. Add one there for any behaviour change in the proxy.

## The dashboard

`web/src`: `store.ts` holds the state and the live event stream, `held.ts` the held flows and their editor, `components/` the panels. It has to stay smooth with a lot of traffic:

- Live events are queued and applied once per animation frame, in one batch; within a frame only the last update of each flow counts.
- Each flow is its own signal, so an update re-renders only the row that shows it.
- The traffic table is virtualized with fixed-height rows (`ROW_H` in `TrafficPanel.tsx` must match `.row` in `styles.css`): only the rows in view exist.
- Big bodies are shown cut to 100 KB until asked; diffs run in a Web Worker.
- Bodies use CodeMirror (`src/code/cm.ts`, `components/CodeEditor.tsx`), which draws only the lines in view. It is a separate chunk fetched once the page is idle, so it never delays startup; Prettier (HTML/CSS/JS **Format**) is fetched only on first use. JSON and XML are formatted by `src/code/format.ts` itself.
- CSP: the page's policy allows `<style>` elements only with a per-load nonce (`<meta name="csp-nonce">`, set by the server); CodeMirror uses it for its layout styles. Token colours are classes in `styles.css` (`.tok-*`), so they follow the light/dark theme.

Tests: `make test-web` runs the unit and component tests (`web/src/**/*.test.ts(x)`). Three browser scripts check the real thing in Chrome; they need `npm i --no-save puppeteer-core` in `web/` and a dev server started on an empty `/tmp/mockdev` (step 2):

```sh
cd web
node e2e/parity.mjs /tmp/mockdev http://127.0.0.1:18890 18899             # every dashboard feature, CSP violations, console errors
node e2e/editor.mjs /tmp/mockdev http://127.0.0.1:18890 18899 [shots/]    # body colours, Format, undo, light/dark, under the real CSP
node e2e/flood.mjs /tmp/mockdev http://127.0.0.1:18890 18899 new 3000 4    # 3000 requests at once, CPU 4x slower
node e2e/flood.mjs /tmp/mockdev http://127.0.0.1:18890 18899 new 3000 4 300  # 300 requests/s for 10 s, clicking rows
```

`flood.mjs` reports frame times, long tasks (over 50 ms) and DOM size. On a recent Mac with the CPU slowed 4x, the dashboard should keep 60 fps (frame p95 about 17 ms) under the sustained flood, with no long tasks.
