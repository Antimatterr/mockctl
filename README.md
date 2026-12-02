<p align="center">
 <img width="120" height="120" alt="mocking-bird" src="https://github.com/user-attachments/assets/89db20ab-f73d-4fdd-812c-0a872a55958d" />
</p>

# Mockingbird
``` Let me know if you would like me to adjust any other visual detail!

An HTTP(S) mocking proxy with a web dashboard and a CLI (`mock`). You create **mocks** in the dashboard or the CLI, and each can be switched on and off. They are stored inline, with no mock files to manage. A mock does one of three things:

- **Response**: answer matching requests with a pasted response. The server is not called.
- **Request**: change matching requests (headers, body) before they reach the server.
- **Pause**: hold matching requests or responses so you can edit them by hand, then resume or kill them.

mock works in one of two **modes**, which you pick at setup and can switch any time:

```
charles mode:     Browser / app ──► Charles :8888 ──(External Proxy)──► mock :8899 ──► servers
standalone mode:  Browser / app ──────────────────────────────────────► mock :8899 ──► servers

                  dashboard + API: http://127.0.0.1:8890  ◄── `mock` CLI
```

- **charles**: Charles stays your system proxy and viewer, and forwards to mock.
- **standalone**: macOS sends traffic straight to mock, so Charles is not needed.

**What mock decrypts.** mock decrypts and shows these in the dashboard's Traffic panel:
- the **watched hosts**: your list (`mock watch`, or click "watching N hosts" in the dashboard), empty by default, plus Charles's SSL Proxying list only if you turn that on (`mock watch charles on`);
- every host an enabled mock targets.

**Everything else** is tunneled byte-for-byte, so apps with pinned certificates are never affected. With no mocks on, mock only observes. Bodies are logged for API content (JSON, XML, text, forms, and any other type that turns out to be text), not for static assets or media.

## Install

Requires macOS. Charles is optional.

**From the release file** (`mockctl-vX.Y.Z-darwin-universal.tar.gz`: one binary for Apple silicon and Intel). Put
`install.sh` (from the same release) next to it, for example both in Downloads, and run:

```sh
cd ~/Downloads
sh install.sh
```

It checks the file against `checksums.txt` when that is there too, installs `mock` in `~/.local/bin` (adding it to your
PATH if needed), and then runs `mock setup` on a first install, or restarts mock's background service on an update.
`sh install.sh --help` lists its options.

Or by hand, in the folder that has the file:

```sh
mkdir -p ~/.local/bin /tmp/mockctl
tar -xzf mockctl-v0.2.0-darwin-universal.tar.gz -C /tmp/mockctl
mv -f /tmp/mockctl/mock ~/.local/bin/mock
ln -sf mock ~/.local/bin/gomock
mock --version
```

- `~/.local/bin` must be on your `PATH`.
- If macOS says the developer can't be verified (the file came through a browser or a chat app), run `xattr -d com.apple.quarantine ~/.local/bin/mock`.
- Moving the new binary into place, rather than unpacking over the old one, is safe even while mock is running.

The first time on a Mac, run `mock setup`. It asks for a mode (charles or standalone) and runs that mode's steps. Afterwards `mock mode` checks that every part works, and `gomock` lists every command.

**Updating** an existing install: put the new binary in place as above, then:

```sh
mock setup agent
```

That reinstalls the background service and waits for mock. If macOS needs to ask whether the new mock may use its signing key, it asks right then: choose **Always Allow**. If mock doesn't come back, it turns the macOS proxy off itself so browsing keeps working, and says how to continue. A dashboard that was open opens again, signed in.

- **With Homebrew** (once the tap is published): `brew install Antimatterr/tap/mockctl`, then `mock setup`. To update, `brew upgrade mockctl`, then the update steps above.
- **From source** (only for working on mockctl itself, needs Go 1.25+ and Node 20.19+ for the dashboard): `git clone https://github.com/Antimatterr/mockctl && cd mockctl && make install`, then `mock setup`.
- **Data location:** mock keeps its data (mocks, settings, certificate, logs) in `~/.mockctl`.
- **Switching modes:** `mock mode charles` or `mock mode standalone`, any time. Steps that are already done are skipped.

### Standalone mode: the steps

`mock setup --mode standalone` runs these, and each is also a command of its own:

| # | Step | Command | Undo |
|---|---|---|---|
| 1 | Background service (LaunchAgent, starts at login) | `mock setup agent` | `mock setup agent --uninstall` |
| 2 | Trust mock's certificate (macOS asks for your password) | `mock setup trust` | `mock setup trust --remove` |
| 3 | Optional: hosts to see in Traffic without a mock (hosts with a mock are always decrypted; nothing else is by default) | `mock watch add api.example.com` | `mock watch rm …` |
| 4 | Point macOS's HTTPS proxy at mock (the previous setting is saved) | `mock setup proxy --on` (see first: `--dry-run`) | `mock setup proxy --off` |

Notes:
- **On and off from the dashboard:** in standalone mode the status bar has a **traffic → mock** switch that does what
  `mock setup proxy --on` and `--off` do, with the same safety checks; off puts back your settings from before mock.
  If macOS wants admin rights for the change, it shows its own password dialog.
- **Step 4** may ask for your password, because macOS can require admin rights to change the proxy. It refuses to start while mock isn't answering or its certificate isn't trusted, because either would break browsing. It changes only real network interfaces (Wi-Fi, Ethernet, …), never VPN services.
- **`mock setup proxy --off`** brings back the settings from before mock, except a proxy on this Mac that nothing listens on anymore (such as Charles's 127.0.0.1:8888 after Charles quit): that goes direct. Afterwards no network service points at mock, even if the saved settings are gone.
- **Plain HTTP goes direct** by default, so only `https://` sites can be mocked. To mock plain `http://` sites too, run `mock setup proxy --http on`, and `mock setup proxy --http off` when you're done; whatever holds mock's port can read and change plain HTTP, so direct is safer. For a one-off, point a single tool at mock instead: `curl -x 127.0.0.1:8899 http://…`.
- **Firefox** keeps its own certificate list, so import `state/ca-cert.pem` there if you use it.
- **Certificates:** mock signs with `state/ca.pem`, created on first run. To reuse Charles's already-trusted root instead of step 2, run `mock setup ca --p12 charles.p12 && mock restart`. You get that `.p12` from Charles via Help → SSL Proxying → Export Charles Root Certificate and Private Key.

### Charles mode: the steps

`mock setup --mode charles` runs these:

| # | Step | Command |
|---|---|---|
| 1 | Background service | `mock setup agent` |
| 2 | Charles forwards to mock: quits and relaunches Charles, and backs up its config | `mock setup charles --apply` |
| 3 | macOS's proxy points at Charles | done by `mock mode charles` |

Notes:
- **Step 2 by hand:** in Charles, open Proxy → External Proxy Settings and set Web Proxy (HTTP) and Secure Web Proxy (HTTPS) to `127.0.0.1:8899`.
- **Undo step 2:** `mock setup charles --disable`.
- **Certificates:** the browser only sees Charles's certificate for hosts Charles decrypts, so nothing extra needs trusting.

## Using the dashboard (`mock open`)

1. Use the app. Its requests appear under **Traffic**; "hide static" hides JS, CSS and images. **Clear** deletes the captured traffic from mock itself (so a reload, `mock log` and Claude see it gone too); requests still in progress stay. **📌 Pin** (in a request's detail) keeps a request through Clear and new traffic, e.g. to compare before and after a change; the **📌** button in the Traffic header shows only pinned requests. Pins last until mock restarts.
2. Click a request to open its details below the table (drag the pane's top edge to resize it; double-click the edge to reset). Open the **Response** tab and switch on **Mock this**. You get an editor prefilled with the real response. Paste or edit it, adjust **Match** (method, host, path), and **Save response mock**.
3. To change what is *sent*, do the same on the **Request** tab. Only your edits are applied, so live cookies and auth tokens are never frozen into the mock.
4. To edit a request by hand while it is in flight, click **⏸ Pause these**. Matching flows wait in the **Held** panel until you edit and resume them, or kill them (the client then sees a network failure). Held flows release themselves after 5 minutes.
5. The **Mocks** list on the left switches mocks on and off; click a mock to edit it, or use **+ New** for a URL you have not seen yet.

**Bodies** are shown and edited with syntax colours for JSON, HTML, XML, CSS and JavaScript (picked from the `Content-Type`, or guessed from the body; the menu above a body overrides it), with line numbers, folding and ⌘F search. **Format** pretty-prints a body: in an editor it is one ⌘Z-undoable step, in a captured request or response it is only for viewing (**Raw** goes back). JSON numbers keep every digit when formatted.

**Match patterns.** In the host and path, `*` matches within one path segment and `**` matches across segments. Paths ignore case and the query string.

**Groups.** **+ Group** makes a named, collapsible group (double-click its name to rename it). Drag mocks into a group,
out of it, or up and down; drag a group's header to move the whole group. A group's switch is on while any of its mocks
is (the count says how many), and turns the group off or on, so a group works as a scenario ("Launch failures",
"Hibernate"). Switching on brings on its mocks except ones that could never act: of two versions of one mock (V1, V2)
only the top one, or the one already chosen. It also switches off mocks outside the group with the same match, with
Undo. The mock editor's **Group** menu does the same without dragging. Deleting a group keeps
its mocks.

**Which mock acts.** Mocks run in list order, top first: the groups in order, then the mocks in no group (so dragging a
mock higher makes it win):
- the first matching response mock answers;
- every matching request mock applies;
- the first matching pause mock holds.

So two switched-on response mocks for the same request (say **V1** and **V2**) can't both answer: the one higher in the
list does. The other shows **⚠ Never answers: V1 matches these requests first** with a **Use this one** button, which
switches V1 off. Switching a mock on also switches off any mock with exactly the same match (method, host, path), and
the notice that says so has **Undo**. In a terminal, `mock mocks` shows the same warning and `mock mocks use m7` picks
m7 over the mocks in front of it.

Mocked responses carry an `X-Mockctl-Rule: ui/<id>` header, so you can spot them in Charles and devtools. Cross-origin callers get CORS headers automatically.

## Using the CLI

Run **`gomock`** to see every command and subcommand with its description. `gomock <command>` works the same as `mock <command>`.

```sh
mock mocks                                           # list (● on, ○ off)
mock mocks add --method POST --host api.example.com --path /api/items --body @items.json
mock mocks add --kind request --method POST --host '*.example.com' --path /api/machines/shutdown --body '{"force":true}'
mock mocks add --kind pause --phase response --host '*.example.com' --path '/api/downloads/*'
mock mocks off m2 ; mock mocks update m1 --status 503 ; mock mocks rm m1
mock groups add 'Launch failures' ; mock mocks move m3 'Launch failures' ; mock groups off 'Launch failures'
mock mocks add --group 'Launch failures' …        # straight into a group; `mock groups` lists them

mock watch                      # which hosts show in Traffic; mock watch add|rm <host>, mock watch charles on|off
mock log -f                     # live traffic: MOCK / REWRITE_REQ / HELD / PASS
mock log --clear                # delete the captured traffic (the dashboard's Clear); pinned flows stay
mock pin 42                     # keep flow 42 through Clear and new traffic; mock unpin 42 | --all, mock log --pinned
mock flow 42                    # one flow in full, including the original before changes

mock wait                       # blocks until something is held, then shows it
mock edit 7 --json-set 'resources[0].isHibernated=true' --set-header 'X-Test: 1'
mock edit 7 --status 503 --body '{"error":"maintenance"}'     # on a held response
mock resume 7                   # or: mock kill 7
```

## Using it from Claude Code (MCP)

`mock mcp` is an MCP server, so Claude Code can use mock through typed tools instead of shell commands. Add it once:

```sh
claude mcp add --scope user mock -- "$(command -v mock)" mcp
```

- **Local only.** Claude Code starts `mock mcp` itself and talks to it over stdin/stdout. It opens no port; like the CLI, it uses mock serve's API on `127.0.0.1` with the token in `~/.mockctl/state`.
- **What Claude can do:**
  - Read: status, traffic (`list_flows`, `get_flow`), mocks and held flows, and recent changes.
  - Change: add, update, switch or delete mocks; wait for a held flow, then edit, resume or kill it; change the watched hosts; clear the traffic log.
- **What it can't do:** turn the macOS proxy on or off, trust a CA, switch modes, manage the background service, keep credentials in the log, or sign in to the dashboard. Those stay with you, in a terminal.
- **You stay in control.** Claude Code asks before each tool call unless you allow it, and you can allow just the read-only ones. Changes show in `mock changes` and as dashboard notices, made by `mock ← claude`.
- **What leaves your Mac:** whatever Claude reads, a flow's bodies say, becomes part of the conversation and is sent to Anthropic. Cookie and authorization values are hidden as traffic is captured, but bodies are not. Bodies are cut to 16 KB unless Claude asks for more, and traffic lists carry no bodies.

## Troubleshooting

| Symptom | Check |
|---|---|
| Something is off | `mock mode` checks every part of the current mode and says how to fix it |
| `mock` cannot reach serve | `mock status`; logs in `state/logs/serve.log`; `mock restart` |
| A mock does not fire | Is it on in the Mocks list? Does Traffic show the request? Check the host and path patterns |
| Certificate errors in the browser | Standalone: `mock setup trust`. Charles mode: the host isn't in Charles's SSL Proxying list, so run `mock setup ca --p12 …` (see Install) |
| 502 with `mockctl: upstream error` | The real server failed. The message says why: DNS, a refused connection, or an untrusted certificate. For a server with an internal or self-signed certificate, trust its CA in Keychain Access (mock uses macOS's trust settings). `serve --upstream-insecure` turns verification off for **every** host, so use it only as a last resort |
| Browsing broken after standalone setup | `mock setup proxy --off` turns mock's proxy off (see Standalone mode notes) |
| A VPN client or another app fails with a certificate error while mock is on (for example a VPN client saying the certificate chain lacks a required certificate) | The app pins its server's certificate, and that host is watched (for example by a broad pattern like `*.example*.com`). After two refusals mock passes a watched host through untouched; `mock status` lists such hosts. Retry the app. If the host has a mock, switch the mock off, or narrow the watch list with `mock watch rm` |
| Charles misbehaves after setup | `mock setup charles --restore state/backups/<file>` |

## Security

- **Only on this Mac:** mock listens on `127.0.0.1` only. It refuses other addresses unless you pass `--allow-remote`, because an open proxy on the network would relay anyone's traffic.
- **Its ports can't be taken over:** macOS (or Charles) sends your traffic to port 8899. The background service has launchd hold ports 8899 and 8890 for as long as it's loaded, so if mock crashes, no other program can grab them and receive that traffic; launchd just starts mock again. `mock status` and `mock mode` say who holds the ports, and name the program if it isn't mock. `mock setup agent --uninstall` warns if traffic would still go to the freed port.
- **Plain HTTP stays direct** unless you turn it on (`mock setup proxy --http on`): only HTTPS goes to mock, so even a program holding mock's port would see site names, never content.
- **Signing in to the dashboard:** `mock open` signs you in. It reads the token from `~/.mockctl/state/token` (readable only by you) and opens a one-time link that sets an HttpOnly session cookie.
  - The dashboard page never contains the token, so other users or processes on the Mac get nothing from `http://127.0.0.1:8890`.
  - The CLI uses the token as a header.
- **The token only exists while mock runs:** each start of `mock serve` writes a new one, and stopping it deletes it. `mock restart` cuts off a leaked token at once (it also signs the dashboard out).
- **Credentials stay out of the traffic log:** cookie and authorization values, and headers named like a token or secret, are hidden as traffic is captured (`sid=[hidden]`, `Bearer [hidden]`), so nothing that reads the log can take them. `mock watch credentials on` keeps them, for new traffic only. Bodies are not changed.
- **Every change says who made it:** changes to mocks, settings and held flows through the API are recorded with the program that made them and the ones that started it (e.g. `mock ← zsh ← node`), or `dashboard`. See them with `mock changes`; the dashboard shows a notice for changes it didn't make, and the log has them too. Any program running as you can use mock's API, so this is how you spot one that did.
- **The token stays on this Mac:** the CLI refuses to send it to an `--api` or `MOCKCTL_API` address on another machine (say, one planted by a cloned project's `.env` file) unless you add `--allow-remote-api`, which only works as a flag. It never follows redirects, so nothing can pass the token on.
- **Web pages can't drive or embed it:** the API requires the token, or the session cookie plus a header other websites cannot send. Requests sent by any other web page, including other apps on localhost, are refused by their Origin header, and requests whose Host isn't this Mac are refused (DNS rebinding). The dashboard can't be framed by other sites.
- **The signing key is in the Keychain:** mock's CA key is made inside your login Keychain and never written to a file. Only mock may use it; any other program that tries gets a macOS prompt for your password. mock is signed with Apple's hardened runtime, so other programs can't inject code into it either. After you install a new version, macOS asks once whether it may use the key: choose **Always Allow** (`mock setup agent` and `mock restart` make it ask right away, in your terminal session). A CA made by an older mock keeps its key in a file, and `mock mode` says so; `mock setup ca --new` moves it (it turns the proxy off meanwhile, restarts mock, asks for your password to trust the new CA, and turns the proxy back on).
- **Your data is private:** everything in `~/.mockctl` is readable only by you: mocks, settings and logs.
- **Logs:** the log doesn't record every host you visit unless you run `serve --verbose`.
- **Certificate trust (standalone):** mock's CA is trusted for HTTPS only (`mock setup trust`), lasts 2 years, and may only issue server certificates. Renew it with `mock setup ca --new`.
- **Mocked responses and CORS:** a mocked response is readable by pages on the **same site**, e.g. `app.example.com` calling `api.example.com`, never by unrelated websites. Add `Access-Control-Allow-Origin` to the mock yourself if you need more.
- **Decompression limits:** compressed bodies are only decoded up to a size limit, and the traffic log keeps at most 64 MB of bodies.

**What comes with any HTTPS-intercepting proxy, mock included:**
- Anyone who gets your token can make mock show them decrypted traffic while it runs (`mock changes` shows what they changed). Code that runs as you can also do other harm, so don't run untrusted install scripts as yourself (`npm config set ignore-scripts true`).
- The traffic log keeps cookies and tokens of watched hosts in memory.
- So nothing is watched by default: only hosts with a mock are decrypted. Watch only hosts you need to see, and never sign-in pages, whose passwords would be readable in the log.

## Uninstall

The release's `uninstall.sh` does it all: `sh uninstall.sh` (add `--keep-data` to keep your mocks for a later
reinstall). It also works when the mock program was deleted first: it then switches off any network service whose
proxy points at mock, removes the background service and mock's certificate, and deletes `~/.mockctl` after asking.

By hand: `mock setup uninstall` puts back the macOS proxy (and Charles's External Proxy, if it points at mock), removes mock's
certificate trust and the background service. `--purge` also deletes your mocks, settings and mock's signing key
(`~/.mockctl` and the Keychain). Run it before deleting the program, which it needs:

```sh
mock setup uninstall --purge
rm -f ~/.local/bin/mock ~/.local/bin/gomock
```

With Homebrew, the second line is `brew uninstall mockctl` (uninstall prints the right one). If `install.sh` added
`~/.local/bin` to your PATH, that line in `~/.zshrc` can stay or go. Firefox keeps its own certificate list: if you
imported mock's certificate there, remove it in Firefox's settings.

## Development

See **[DEVELOPMENT.md](DEVELOPMENT.md)** for building, testing on a separate dev server, and making release executables.

```sh
make test        # Go: vet + race-enabled tests (real TLS through the proxy); dashboard: typecheck + tests
make restart     # rebuild, reinstall and restart the LaunchAgent
```

**Releasing a version** (the Homebrew tap lives in `github.com/Antimatterr/homebrew-tap`):
1. `git tag v0.2.0 && git push origin v0.2.0`
2. `make release TAG=v0.2.0` builds `dist/mockctl-v0.2.0-darwin-universal.tar.gz`: one binary for Apple silicon and Intel.
3. `gh release create v0.2.0 dist/mockctl-v0.2.0-darwin-universal.tar.gz` uploads it.
4. `make formula TAG=v0.2.0` writes `../homebrew-tap/Formula/mockctl.rb` with the new download and checksum.
5. Commit and push the tap. Teammates then get it with `brew upgrade mockctl`.

The API contract is in `docs/api.md`. The dashboard is a SolidJS + TypeScript app in `web/`, built with Vite and embedded into the binary.
