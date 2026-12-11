<div align="center">

<p align="center">
 <img width="120" height="120" alt="mocking-bird" src="https://github.com/user-attachments/assets/89db20ab-f73d-4fdd-812c-0a872a55958d" />
</p>

# Mockingbird

**Mock, rewrite and pause real HTTPS traffic on your Mac, from a web dashboard, a CLI, or Claude Code.**

[![Platform: macOS](https://img.shields.io/badge/platform-macOS-lightgrey?logo=apple)](#supported-platforms)
[![Apple silicon + Intel](https://img.shields.io/badge/arch-arm64%20%7C%20amd64-blue)](#supported-platforms)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![Release](https://img.shields.io/badge/release-v0.3.2-green)](https://github.com/Antimatterr/mockctl/releases/latest)
[![MCP server](https://img.shields.io/badge/MCP-Claude%20Code-d97757)](#use-it-from-claude-code-mcp)

[Quick start](#quick-start) ·
[Install](#install) ·
[Dashboard](#the-dashboard) ·
[CLI](#the-cli) ·
[Claude Code](#use-it-from-claude-code-mcp) ·
[Security](#security) ·
[Contributing](#contributing)

</div>

---

## What is mockctl?

`mock` (mockctl) is a local HTTP(S) proxy for front-end and app developers. It lets you **fake an API response, change
a request before it is sent, or stop a call mid-flight and edit it by hand**, while you use the real app against the
real backend.

Everything is a **mock**, and each mock can be switched on and off:

| Kind | What it does | Example |
|---|---|---|
| **Response** | Answers matching requests with a response you pasted. The server is not called. | Return an empty list, a `503`, or a feature flag the backend doesn't send yet |
| **Request** | Changes matching requests (headers, body) before they reach the server. | Add a test header, force `"force": true` in a body |
| **Pause** | Holds matching requests or responses until you edit them, then resume or kill them. | Edit one response by hand, or make one call fail like a network error |

There are no mock files or YAML to manage. Mocks are stored inline, and the dashboard, CLI and Claude Code all see and
change the same list.

### Features

- 🎯 **Mock from real traffic.** Click a captured request, switch on **Mock this**, and edit the real response.
- ⏸ **Pause and edit live.** Hold requests or responses, change the status, headers or JSON fields, then resume or kill them.
- 📁 **Groups as scenarios.** Group mocks ("Launch failures", "Hibernate") and switch a whole scenario on with one click.
- 🔒 **Only what you ask for is decrypted.** Hosts with a mock, plus hosts you choose to watch. Everything else is tunneled byte-for-byte, so apps with pinned certificates keep working.
- 🧰 **Works with or without Charles.** Use it behind Charles Proxy, or on its own as the system proxy.
- 🤖 **Built for AI agents.** A built-in MCP server (`mock mcp`) gives Claude Code typed tools to add mocks, wait for a held call and edit it.
- 🛡 **Secure by default.** Listens on `127.0.0.1` only, token-protected API, signing key in the Keychain, credentials hidden in captured traffic.
- 📝 **Proper body editor.** Syntax colours, folding, search and pretty-printing for JSON, HTML, XML, CSS and JavaScript.

## How it works

mock runs as a background service on your Mac and works in one of two **modes**. You pick one at setup and can switch
any time.

```
charles mode:     Browser / app ──► Charles :8888 ──(External Proxy)──► mock :8899 ──► servers
standalone mode:  Browser / app ──────────────────────────────────────► mock :8899 ──► servers

                  dashboard + API: http://127.0.0.1:8890  ◄── `mock` CLI  ◄── `mock mcp` (Claude Code)
```

- **charles**: Charles stays your system proxy and viewer, and forwards traffic to mock.
- **standalone**: macOS sends HTTPS traffic straight to mock. Charles is not needed.

**What mock decrypts.** It decrypts, logs and shows in the dashboard:
- every host that a switched-on mock targets;
- the **watched hosts**: your own list (`mock watch`, or click "watching N hosts" in the dashboard), which is empty by
  default, plus Charles's SSL Proxying list if you turn that on (`mock watch charles on`).

**Everything else** is tunneled untouched. With no mocks on, mock only observes. Bodies are logged for API content
(JSON, XML, text, forms and other text types), not for static assets or media.

## Supported platforms

| Platform | Status |
|---|---|
| macOS on Apple silicon (arm64) | ✅ Supported |
| macOS on Intel (x86_64) | ✅ Supported |
| Linux | ❌ Not supported |
| Windows | ❌ Not supported |

Releases ship **one universal binary** that runs on both Mac architectures. mockctl depends on macOS features (system
proxy settings, Keychain, LaunchAgent), so it is macOS-only.

**Optional:** [Charles Proxy](https://www.charlesproxy.com/), if you want charles mode. Firefox keeps its own
certificate list, so see the [standalone notes](#standalone-mode) if you use it.

## Quick start

```sh
# 1. Download mockctl-vX.Y.Z-darwin-universal.tar.gz and install.sh from the latest release, then:
cd ~/Downloads && sh install.sh          # installs `mock` and runs `mock setup`

# 2. Mock an endpoint
mock mocks add --method GET --host api.example.com --path /v1/items --body '{"items":[]}'

# 3. Open the dashboard to see traffic and manage mocks
mock open
```

Reload your app: `GET https://api.example.com/v1/items` now returns `{"items":[]}`. Switch the mock off with
`mock mocks off <id>`, or with its switch in the dashboard.

## Install

### From a release (recommended)

1. Open the [latest release](https://github.com/Antimatterr/mockctl/releases/latest) and download:
   - `mockctl-vX.Y.Z-darwin-universal.tar.gz` (one binary for Apple silicon and Intel)
   - `install.sh`
   - `checksums.txt` (optional; the installer verifies the archive with it when it's present)
2. Put the files in the same folder (for example `~/Downloads`) and run:

   ```sh
   cd ~/Downloads
   sh install.sh
   ```

The installer puts `mock` (and `gomock`, the same binary) in `~/.local/bin` and adds that folder to your `PATH` if
needed. On a first install it then runs `mock setup`. On an update it restarts mock's background service.
`sh install.sh --help` lists its options (`--no-setup` only installs the program).

<details>
<summary><b>Install by hand instead</b></summary>

In the folder that has the archive:

```sh
mkdir -p ~/.local/bin /tmp/mockctl
tar -xzf mockctl-v0.3.2-darwin-universal.tar.gz -C /tmp/mockctl
mv -f /tmp/mockctl/mock ~/.local/bin/mock
ln -sf mock ~/.local/bin/gomock
mock --version
mock setup
```

- `~/.local/bin` must be on your `PATH`.
- If macOS says the developer can't be verified (the file came through a browser or a chat app), run
  `xattr -d com.apple.quarantine ~/.local/bin/mock`.
- Moving the new binary into place, rather than unpacking over the old one, is safe even while mock is running.

</details>

### With Homebrew

> The tap is not published yet. Once it is:

```sh
brew install Antimatterr/tap/mockctl
mock setup
```

### From source

For working on mockctl itself. Needs **Go 1.26+** and **Node 20.19+** (for the dashboard).

```sh
git clone https://github.com/Antimatterr/mockctl
cd mockctl
make install      # builds the dashboard and the binary into ~/.local/bin
mock setup
```

### First run

`mock setup` asks which mode you want (charles or standalone) and runs that mode's steps. Then:

- `mock mode` checks that every part of the mode works and says how to fix anything that doesn't.
- `gomock` lists every command with its description.
- mock keeps its data (mocks, settings, certificate, logs) in `~/.mockctl`.

> [!IMPORTANT]
> After installing a new version, macOS asks once whether mock may use its signing key in the Keychain. Choose
> **Always Allow**.

### Updating

Put the new binary in place (re-run `sh install.sh` with the new archive, `brew upgrade mockctl`, or the manual steps),
then:

```sh
mock setup agent
```

That reinstalls the background service and waits for mock. If mock doesn't come back, it turns the macOS proxy off so
browsing keeps working, and says how to continue. An open dashboard opens again, signed in.

## Setup modes in detail

Switch any time with `mock mode charles` or `mock mode standalone`. Steps that are already done are skipped.

### Standalone mode

`mock setup --mode standalone` runs these steps. Each is also a command of its own:

| # | Step | Command | Undo |
|---|---|---|---|
| 1 | Background service (LaunchAgent, starts at login) | `mock setup agent` | `mock setup agent --uninstall` |
| 2 | Trust mock's certificate (macOS asks for your password) | `mock setup trust` | `mock setup trust --remove` |
| 3 | Optional: hosts to see in Traffic without a mock | `mock watch add api.example.com` | `mock watch rm …` |
| 4 | Point macOS's HTTPS proxy at mock (the previous setting is saved) | `mock setup proxy --on` (preview with `--dry-run`) | `mock setup proxy --off` |

<details>
<summary><b>Standalone notes</b></summary>

- **On and off from the dashboard:** in standalone mode the status bar has a **traffic → mock** switch that does what
  `mock setup proxy --on` and `--off` do, with the same safety checks. Off puts back your settings from before mock.
  If macOS wants admin rights for the change, it shows its own password dialog.
- **Step 4** may ask for your password, because macOS can require admin rights to change the proxy. It refuses to start
  while mock isn't answering or its certificate isn't trusted, because either would break browsing. It changes only
  real network interfaces (Wi-Fi, Ethernet, …), never VPN services.
- **`mock setup proxy --off`** puts back the settings from before mock, except a proxy on this Mac that nothing listens
  on anymore (such as Charles's 127.0.0.1:8888 after Charles quit): that one goes direct.
- **Plain HTTP goes direct** by default, so only `https://` sites can be mocked. To mock plain `http://` sites too, run
  `mock setup proxy --http on`, and `mock setup proxy --http off` when you're done. For a one-off, point a single tool
  at mock instead: `curl -x 127.0.0.1:8899 http://…`.
- **Firefox** keeps its own certificate list, so import `~/.mockctl/state/ca-cert.pem` there if you use it.
- **Reusing Charles's certificate:** instead of step 2, run `mock setup ca --p12 charles.p12 && mock restart`. Get the
  `.p12` from Charles via Help → SSL Proxying → Export Charles Root Certificate and Private Key.

</details>

### Charles mode

`mock setup --mode charles` runs these steps:

| # | Step | Command |
|---|---|---|
| 1 | Background service | `mock setup agent` |
| 2 | Charles forwards to mock: quits and relaunches Charles, and backs up its config | `mock setup charles --apply` |
| 3 | macOS's proxy points at Charles | done by `mock mode charles` |

- **Step 2 by hand:** in Charles, open Proxy → External Proxy Settings and set Web Proxy (HTTP) and Secure Web Proxy
  (HTTPS) to `127.0.0.1:8899`. Undo with `mock setup charles --disable`.
- **Certificates:** the browser only sees Charles's certificate for hosts Charles decrypts, so nothing extra needs
  trusting.

## Usage

### The dashboard

Run `mock open`. It signs you in and opens the dashboard at `http://127.0.0.1:8890`.

1. **Use your app.** Its requests appear under **Traffic**. "hide static" hides JS, CSS and images.
2. **Mock a response.** Click a request, open the **Response** tab and switch on **Mock this**. The editor is prefilled
   with the real response. Edit it, adjust **Match** (method, host, path), and **Save response mock**.
3. **Change a request.** Do the same on the **Request** tab. Only your edits are applied, so live cookies and auth
   tokens are never frozen into the mock.
4. **Edit a call in flight.** Click **⏸ Pause these**. Matching flows wait in the **Held** panel until you edit and
   resume them, or kill them (the client then sees a network failure). Held flows release themselves after 5 minutes.
5. **Manage mocks.** The **Mocks** list on the left switches mocks on and off. Click one to edit it, or use **+ New**
   for a URL you haven't seen yet.

<details>
<summary><b>More dashboard features</b></summary>

- **Clear** deletes captured traffic from mock itself (the CLI and Claude see it gone too). **📌 Pin** keeps a request
  through Clear and new traffic, for example to compare before and after a change. The 📌 button in the Traffic header
  shows only pinned requests. Pins last until mock restarts.
- **Detail pane:** drag its top edge to resize, double-click the edge to reset.
- **Bodies** have syntax colours (picked from `Content-Type` or guessed; the menu above a body overrides it), line
  numbers, folding and ⌘F search. **Format** pretty-prints a body, as one ⌘Z-undoable step in an editor. JSON numbers
  keep every digit when formatted.
- **Groups:** **+ Group** makes a named, collapsible group (double-click its name to rename it). Drag mocks into, out of
  or within a group, or drag a group's header to move the whole group. A group's switch turns all its mocks on or off,
  so a group works as a scenario. Deleting a group keeps its mocks.
- Mocked responses carry an `X-Mockctl-Rule: ui/<id>` header, so you can spot them in Charles and devtools.
  Cross-origin callers get CORS headers automatically.

</details>

### The CLI

Run **`gomock`** to see every command with its description. `gomock <command>` works the same as `mock <command>`.

```sh
mock status                     # is mock running, which mode, any problems

# Mocks
mock mocks                                           # list (● on, ○ off)
mock mocks add --method POST --host api.example.com --path /api/items --body @items.json
mock mocks add --method GET  --host api.example.com --path /api/items --status 503 --body '{"error":"down"}'
mock mocks add --kind request --method POST --host '*.example.com' --path /api/shutdown --header 'X-Test: 1'
mock mocks add --kind pause --phase response --host '*.example.com' --path '/api/downloads/*'
mock mocks off m2 ; mock mocks update m1 --status 503 ; mock mocks rm m1
mock mocks use m7                                    # switch m7 on and the mocks in front of it off

# Groups (scenarios)
mock groups add 'Launch failures'
mock mocks move m3 'Launch failures'
mock groups off 'Launch failures'

# Traffic
mock watch add api.example.com  # show this host in Traffic without a mock
mock log -f                     # live traffic: MOCK / REWRITE_REQ / HELD / PASS
mock log -m                     # only flows a mock touched
mock flow 42                    # one flow in full, including the original before changes
mock pin 42                     # keep flow 42 through Clear

# Pause, edit, resume
mock wait                       # block until something is held, then show it
mock edit 7 --json-set 'resources[0].isHibernated=true' --set-header 'X-Test: 1'
mock edit 7 --status 503 --body '{"error":"maintenance"}'
mock resume 7                   # or: mock kill 7  (simulates a network failure)
```

### Match patterns and which mock wins

- In the host and path, `*` matches within one path segment and `**` matches across segments. Paths ignore case and the
  query string.
- Mocks run **in list order**: groups first (in order), then mocks in no group. For a request:
  - the **first** matching response mock answers;
  - **every** matching request mock applies;
  - the **first** matching pause mock holds.
- If two switched-on response mocks match the same request, only the higher one answers. The other shows
  **⚠ Never answers** with a **Use this one** button. In the CLI, `mock mocks` shows the same warning and
  `mock mocks use <id>` picks one.

### Use it from Claude Code (MCP)

`mock mcp` is an MCP server, so Claude Code can drive mock through typed tools instead of shell commands. Add it once:

```sh
claude mcp add --scope user mock -- "$(command -v mock)" mcp
```

Then ask things like *"mock GET api.example.com/v1/items to return an empty list"* or *"pause the next upload response
and make it fail with a 500"*.

- **Local only.** Claude Code starts `mock mcp` itself and talks to it over stdin/stdout. It opens no port.
- **What Claude can do:** read status, traffic, mocks, held flows and recent changes; add, update, switch or delete
  mocks; wait for a held flow, then edit, resume or kill it; change watched hosts; clear the traffic log.
- **What it can't do:** change macOS settings (proxy, certificate trust, mode), manage the background service, keep
  credentials in the log, or sign in to the dashboard. Those stay with you.
- **You stay in control.** Claude Code asks before each tool call unless you allow it. Changes appear in
  `mock changes` and as dashboard notices, made by `mock ← claude`.
- **What leaves your Mac:** whatever Claude reads becomes part of the conversation and is sent to Anthropic. Cookie and
  authorization values are hidden as traffic is captured, but bodies are not. Bodies are cut to 16 KB unless Claude
  asks for more.

## Troubleshooting

| Symptom | Check |
|---|---|
| Something is off | `mock mode` checks every part of the current mode and says how to fix it |
| `mock` can't reach serve | `mock status`; logs in `~/.mockctl/state/logs/serve.log`; `mock restart` |
| A mock doesn't fire | Is it on in the Mocks list? Does Traffic show the request? Check host and path patterns, and whether `mock mocks` says another mock matches first |
| Certificate errors in the browser | Standalone: `mock setup trust`. Charles mode: the host isn't in Charles's SSL Proxying list, so run `mock setup ca --p12 …` |
| `502` with `mockctl: upstream error` | The real server failed; the message says why (DNS, refused connection, untrusted certificate). For a server with an internal CA, trust that CA in Keychain Access. `serve --upstream-insecure` turns verification off for **every** host: last resort only |
| Browsing broken after standalone setup | `mock setup proxy --off` |
| A VPN client or other app fails with a certificate error | The app pins its certificate and that host is watched. After two refusals mock passes a watched host through; `mock status` lists such hosts. Retry, switch off the host's mock, or narrow the watch list with `mock watch rm` |
| Charles misbehaves after setup | `mock setup charles --restore ~/.mockctl/state/backups/<file>` |

## Security

mockctl intercepts HTTPS, so it is built to be safe on a developer machine:

- **Local only.** It listens on `127.0.0.1` and refuses other addresses unless you pass `--allow-remote`.
- **Ports can't be taken over.** launchd holds ports 8899 and 8890 while the service is loaded, so if mock crashes no
  other program can grab them. `mock status` names the program holding them if it isn't mock.
- **Plain HTTP stays direct** unless you turn it on, so a program holding mock's port would see site names, never content.
- **Token-protected API.** Each start of `mock serve` writes a new token to `~/.mockctl/state/token` (readable only by
  you) and deletes it on stop. `mock open` signs you in with a one-time link that sets an HttpOnly cookie; the
  dashboard page never contains the token. The CLI refuses to send the token to another machine unless you pass
  `--allow-remote-api`, and never follows redirects.
- **Web pages can't drive or embed it.** Requests from other origins and with foreign Host headers (DNS rebinding) are
  refused, and the dashboard can't be framed.
- **Credentials stay out of the log.** Cookie and authorization values, and headers named like a token or secret, are
  hidden as traffic is captured (`mock watch credentials on` keeps them, for new traffic only).
- **Every change is attributed.** Changes through the API are recorded with the program that made them
  (e.g. `mock ← zsh ← node`, or `dashboard`). See them with `mock changes`.
- **Signing key in the Keychain.** mock's CA key is created inside your login Keychain and never written to a file.
  mock is signed with the hardened runtime, so other programs can't inject code into it. The CA is trusted for HTTPS
  server certificates only and lasts 2 years; renew it with `mock setup ca --new`.
- **Private data.** Everything in `~/.mockctl` is readable only by you.

> [!WARNING]
> As with any HTTPS-intercepting proxy: anyone who gets your token can see decrypted traffic of watched hosts while mock
> runs, and the traffic log keeps cookies and tokens of watched hosts in memory. That's why nothing is watched by
> default. Watch only the hosts you need, and never sign-in pages.

## Uninstall

The release's `uninstall.sh` removes everything mock changed, then the program:

```sh
sh uninstall.sh              # add --keep-data to keep your mocks for a later reinstall
```

It works even if the `mock` program was already deleted.

<details>
<summary><b>Uninstall by hand</b></summary>

`mock setup uninstall` puts back the macOS proxy (and Charles's External Proxy, if it points at mock) and removes mock's
certificate trust and background service. `--purge` also deletes your mocks, settings and signing key. Run it
**before** deleting the program:

```sh
mock setup uninstall --purge
rm -f ~/.local/bin/mock ~/.local/bin/gomock     # or: brew uninstall mockctl
```

If you imported mock's certificate into Firefox, remove it in Firefox's settings.

</details>

## Contributing

Contributions are welcome. See **[DEVELOPMENT.md](DEVELOPMENT.md)** for the full guide: project layout, running a
separate dev server that never touches your installed mock, dashboard hot reload, and making releases.

```sh
make test        # Go vet + race tests (real TLS through the proxy), dashboard typecheck + Vitest
make restart     # rebuild, reinstall and restart the background service
make web-dev     # dashboard hot reload (sign in with `mock open --dev`)
```

**Tech stack:** Go ([goproxy](https://github.com/elazarl/goproxy)) for the proxy, CLI and API; SolidJS + TypeScript +
Vite for the dashboard, embedded in the binary; CodeMirror for body editing. The API contract is in
[`docs/api.md`](docs/api.md).

<details>
<summary><b>Releasing a version</b></summary>

1. `git tag v0.3.2 && git push origin v0.3.2`
2. `make release TAG=v0.3.2` builds `dist/mockctl-v0.3.2-darwin-universal.tar.gz` (universal binary), `install.sh`,
   `uninstall.sh` and `checksums.txt`.
3. `gh release create v0.3.2 dist/mockctl-v0.3.2-darwin-universal.tar.gz dist/install.sh dist/uninstall.sh dist/checksums.txt`
4. `make formula TAG=v0.3.2` writes `../homebrew-tap/Formula/mockctl.rb` with the new download and checksum.
5. Commit and push the tap.

</details>
