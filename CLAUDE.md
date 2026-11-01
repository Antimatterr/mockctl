# mockctl: notes for Claude

`mock` (mockctl) is an HTTP mocking proxy. Use it whenever a feature needs mocked, changed or held traffic.
Everything is a **mock**: a pasted response, a request change, or a pause. There are no scenario/YAML files. The user sees and toggles the same mocks in the dashboard.

## Using it (from any repo)
- If the `mock` MCP tools are available (`mcp__mock__*`), prefer them to the CLI: same operations, typed JSON in and out. Set up with `claude mcp add --scope user mock -- "$(command -v mock)" mcp`. They don't cover macOS settings (proxy, trust, mode) or the background service; use the CLI for those, after asking.
- `gomock` prints every command with its description; start there if unsure which command fits.
- Start with `mock status`. If serve isn't running, run `mock restart` (or `mock setup agent` if no agent is installed).
- Return a pasted response:
  `mock mocks add --method POST --host <host> --path <path> --body @file|-|text [--status N] [--header 'K: V'] [--label …]`
- Change the outgoing request: `mock mocks add --kind request … [--header 'K: V'] [--rm-header K] [--body …]`
- List and manage: `mock mocks`, `mock mocks on|off|rm <id>`, `mock mocks update <id> …`, `mock mocks show <id>`.
- To change a request or response in flight:
  1. `mock mocks add --kind pause --phase request|response|both --host … --path …`
  2. `mock wait --timeout 5m` blocks until the user triggers the call.
  3. Inspect with `mock show <id> --json`.
  4. Change it with `mock edit <id> --json-set path=value` (also `--status`, `--set-header`, `--rm-header`, `--body`, `--from file`).
  5. Release with `mock resume <id>`, or `mock kill <id>` to simulate a network failure.

  `mock wait` exits with code 3 on timeout. Switch the pause mock off afterwards.
- To check what happened: `mock log -m` (only flows a mock touched) and `mock flow <id>` (full detail, including the original before changes).
- After a new mock is installed, macOS asks once whether it may use its signing key in the Keychain: the user chooses Always Allow. `mock setup agent` and `mock restart` trigger that question in the terminal session.
- `mock changes` lists recent changes and which program made them; your own CLI calls appear there too. Captured traffic hides cookie and authorization values unless the user ran `mock watch credentials on`.
- An app failing with a certificate error while mock is on: `mock status` lists hosts whose clients refused mock's certificate (pinned apps, VPN clients). Watched hosts are passed through after two refusals; mocked hosts are not.

## Modes
- `mock mode` shows the mode (charles or standalone) and checks every part of it; `mock status` shows a summary.
- Switching with `mock mode charles|standalone` (or `mock setup`) changes the macOS proxy, the keychain trust and Charles's config, so run it only when the user asks.

## Ask before
- `mock setup charles --apply|--disable|--restore` and `mock setup uninstall`: these quit Charles, and the user loses the unsaved session.
- `mock mode …`, `mock setup proxy --on|--off|--http on|off`, `mock setup trust`: these change macOS settings. Add `--dry-run` to preview `mock setup proxy`.
- `mock setup agent --uninstall`, or deleting or switching off mocks the user made.

## Developing mockctl
- Go module. Proxy engine: `internal/engine` (goproxy). Mocks store: `internal/uimocks`. Matching: `internal/rules`. Held-flow edits and JSON paths: `internal/hold`, `internal/actions`.
- `make test` runs vet and race tests; the engine tests do real TLS round trips through the proxy.
- `make restart` rebuilds `~/.local/bin/mock` and restarts the LaunchAgent.
- The dashboard is `web/`: SolidJS + TypeScript, built by Vite into `web/dist` and embedded (`make web`, or any `make build`/`install`).
  `make web-dev` + `mock open --dev` gives hot reload against the running `mock serve`. `make test` also runs the dashboard's typecheck and Vitest tests.
- Dashboard rules: the page's CSP blocks static `style="…"` in JSX (use classes; dynamic `style={{…}}` is fine); keep the traffic table virtualized, so only visible rows exist.
- The API contract is `docs/api.md`; keep it in sync with `internal/control`.
- `mock mcp` (`cmd/mock/mcp.go`) must not offer tools that change macOS (proxy, trust, mode, agent), keep credentials or create sign-in links; `TestMCPToolSet` checks the tool list. A new API operation Claude needs gets a tool there too.
