# Architecture

Bergfried runs Claude Code and OpenCode inside isolated Linux VMs (**sandboxes**) on your Mac. The assistants see nothing of your machine unless you approve it,
one request at a time. You control everything from a native macOS app. Claude is driven from the phone through Claude Code Remote Control, OpenCode from the OpenCode desktop app.

```mermaid
flowchart LR
  phone["Phone / claude.ai/code<br/>(Remote Control)"]
  desktop["OpenCode desktop app"]
  subgraph vm["Sandbox = Lima VM (Linux)"]
    claude["Claude per folder<br/>tmux window"]
    oc["OpenCode service<br/>(one per sandbox)"]
    mcp["bergfried-mcp<br/>(MCP server)"]
    claude --- mcp
    oc --- mcp
  end
  subgraph mac["Your Mac"]
    daemon["bergfriedd<br/>daemon"]
    app["Bergfried.app<br/>approvals · status"]
    data["Your files<br/>ssh-agent keys"]
    daemon <-->|"HTTP/JSON<br/>app.sock"| app
    daemon -.->|"only after approval"| data
  end
  phone <-->|"Anthropic cloud"| claude
  desktop <-->|"one-time link over Lima port forwarding<br/>(local only, no internet)"| oc
  mcp <-->|"gRPC over a per-sandbox<br/>unix socket (identity = socket)"| daemon
```

## Components

| Component | Where | What it does |
|---|---|---|
| `bergfriedd` | Mac (LaunchAgent, started by the app) | One Go binary: SQLite state, file-name index, per-sandbox sockets, SSH broker, monitor, HTTP/JSON API for the app. |
| `Bergfried.app` | Mac | SwiftUI control app (built with `swiftc`, no Xcode): sandboxes, folders and Claude, requests, SSH grants, audit log, diagnostics (logs), settings, updates (stable/dev channel). |
| `bergfried-mcp` | inside each VM | MCP server for the assistants (`list_files`, `search_files`, `request_file`, `request_folder`, `request_ssh`, `release_ssh`, `request_github_token` (legacy), `request_git_access` (one or several repos), `release_git_access`, `github_create_pr`, `github_merge_pr`, `github_rerun_ci`, `github_pr_view`, `github_pr_comments`, `github_ci_status`, `github_ci_logs`, `propose_skill_change`, `get_host_address` (the Mac's LAN IP and `.local` name from the daemon, `daemon/internal/hostaddr`; no approval, audited as `host.address`)) plus the `ssh-hook`, `git-credential` (git credential helper) and `gh` (runs `gh` with the git grant's token, which can also read GitHub Actions) subcommands. |
| Lima VM | `~/.lima/bergfried-<name>` | One VM per sandbox, cloned from a base VM named after the hash of the template (seconds instead of minutes). |
| `tools/fakegithub` | dev only | Fake GitHub (REST + git over HTTP) for tests. |

## How a request flows

```mermaid
sequenceDiagram
  participant A as Assistant (VM)
  participant D as bergfriedd (Mac)
  participant U as You (app)
  A->>D: request_file("Documents/report.pdf", reason)
  D->>D: blocklist check, resolve path (no symlinks)
  D->>U: notification + request card
  U->>D: Allow / Deny (+ optional note)
  D-->>A: read-only copy in shared/in (or "denied" with the note)
  D->>D: audit log entry
```

SSH works the same way, but the daemon never hands out a key: it speaks the ssh-agent protocol to the VM and signs **upstream with your real ssh-agent**,
only while a grant is active (time window, key, target host key).
The exception is a **password grant** for servers without keys: the password lives in the daemon's memory and is handed to the VM's `ssh` through askpass (see [SECURITY.md](SECURITY.md)).

## Key design points

1. **One sandbox = one project = one Lima VM**, cloned from a base VM `bergfried-base-<hash of vm/bergfried.yaml>`. The base image contains `git`, `gh`, `git-lfs`, `make`, `jq`, `tmux`, Docker, headless `chromium`, Claude Code and OpenCode. The base VM is built on creation of the first sandbox with a new template hash or on "Build now"; existing sandboxes keep their image (the assistants are told to `sudo apt-get install` what is missing).
   The template is editable in the app and validated by `sandbox.CheckTemplate` (no mounts of your home, no `forwardAgent`, no Docker socket, both Bergfried sockets required). Your copy lives in `~/.bergfried/template/`:
   it is taken from the bundled template once, and at daemon start it is **replaced by a newer bundled template if you never edited it** (the copy equals the last adopted one, recorded in `seed.sha256`, or a known earlier bundled one; audit event `template.adopt`). An edited copy is kept and the app warns; "Reset template" adopts the bundled one.
2. **Three mounts per sandbox** (the sandbox header has a **Files** menu that opens `shared/in` and `shared/out` in Finder): `~/.bergfried/sandboxes/<name>/shared/in` (read-only), `shared/out` (read-write) and `~/.bergfried/skills` (read-only, the same path in every sandbox). The skills folder holds instructions for the assistants and is edited on the Mac only. Existing folders are *copied* in (`importer`), never mounted.
   Every skill folder with a `SKILL.md` is linked per folder into `~/.claude/skills` in the sandbox (OpenCode reads that folder too); a local skill of the VM with the same name wins, and the links are refreshed at every VM start and by the monitor when the skills folder changes.
3. **Identity of a sandbox = the socket.** For each running sandbox the daemon listens on `~/.lima/<vm>/sock/bergfried.sock` (gRPC `SandboxAPI`) and `ssh-agent.sock`.
   Lima forwards both into the VM (`/run/user/<uid>/bergfried.sock`, `bergfried-agent.sock`) with `reverse` port forwards. The *folder path* is only metadata claimed from inside the VM (same Linux user, not a security boundary), sent in the gRPC header `x-bergfried-folder`.
   Claude passes it via `BERGFRIED_FOLDER`; OpenCode's shared server starts one MCP process per project directory, so `bergfried-mcp` derives the folder from its working directory (`~/work/<folder>`) and only falls back to the environment variable.
4. **Files:** the index covers your home **minus the blocklist** (`~/.ssh`, `~/Library`, `~/.config`, `.env*`, keys, …). Requests for blocked paths are refused without asking. Approved files are copied to `shared/in/<sandbox>/…`.
   Building the index makes macOS ask for folder access (again after every update, because the app is ad-hoc signed), so the first build after an install or update waits behind `index.Gate`: the app explains it and the user confirms (`POST /v1/index/start`); the confirmed daemon version is stored in `~/.bergfried/index-ack`. A daemon not started from the app bundle is not gated. The build scans the folders macOS asks about (`index.ProtectedFirst`: Desktop, Documents, Downloads, Music, Movies, Pictures) **before everything else**, one after the other, so the permission prompts follow right after the explanation instead of appearing at random points of a long scan.
5. **SSH:** the broker implements the ssh-agent protocol with destination constraints (`session-bind@openssh.com`). It signs only with an active grant **and** a matching target host key (fingerprint recorded at grant time from `known_hosts`/`ssh-keyscan`).
   A root-owned `Match exec` hook in the VM turns a plain `ssh host` into a request; interactive `ssh` waits for your decision.
   Keys that are not in the ssh-agent (passphrase-protected key files in `~/.ssh`) are offered too: the passphrase typed for the grant decrypts the key into the daemon's memory for the length of the grant (`broker/localkeys.go`; see [SECURITY.md](SECURITY.md)).
   **Password grants:** `Decision{Auth: password, Password}` creates a grant with `auth=password` and no key (the password stays in `Broker.pw`, memory only, wiped on revoke/expiry; `store.SSHGrant.Auth`). The VM has root-owned wrappers `/usr/local/bin/{ssh,scp,sftp}` (`SSH_ASKPASS_REQUIRE=force`; `scp`/`sftp` get `-S` because they start `/usr/bin/ssh` by absolute path) and the helper `bergfried-mcp ssh-askpass`, which asks `SandboxAPI.SSHPassword` over the sandbox socket; `Service.PasswordFor` answers only for an active password grant of that sandbox for exactly that `user@host`. The grant's `Host` block sets `PubkeyAuthentication no`. No key signing ever happens for such a grant (`Conn.List`/`SignWithFlags` skip it).
   `RequestSSH` returns the grant id as `task_id`; one grant belongs to one task. When the task is finished the assistant calls `ReleaseSSH` (`release_ssh`) with that `task_id` and the daemon revokes exactly that grant of the calling sandbox (rewrite the VM config, terminate running `ssh`).
6. **GitHub:** the user's own GitHub App (`ghapp`, key on the Mac). Git works over HTTPS with time-limited **git grants** (`gitaccess`: `request_git_access` / `release_git_access`, credential helper `bergfried-mcp git-credential`, installation tokens narrowed per repo); merge, pull requests and CI re-runs are MCP tools executed by the daemon with a per-call token after your approval (or without asking inside a user-opened **full repo access**: a git grant with `is_window`/`can_merge`, up to 24 h). Older sandboxes may still hold a personal token. See [GITHUB.md](GITHUB.md).
   **Memory of a sandbox:** `POST /v1/sandboxes/memory` (`{name, memory_gib}`, job `sandbox.memory`; `sandbox.Manager.SetMemory`) runs `limactl edit --memory`. Lima changes only stopped instances, so a running VM is stopped, edited and started again; a stopped one stays stopped. Limits: 2 GiB up to the Mac's memory minus 2 GiB. If the VM does not start with the new value, the old one is restored and the VM started again (audit `sandbox.memory`, `sandbox.memory_restored`). The template only sets the value for new sandboxes.
7. **Claude works in folders:** a Claude entry is a folder under `~/work` (`main` = `~/work/main`) plus a Claude session. Creating a sandbox with a git repo or an imported folder registers `main` with Claude stopped; an empty sandbox has no folder and no entry (an entry for a missing folder could not be started); adding a Claude entry only selects an existing folder. Bergfried does **not** create git worktrees or branches.
   The database stores per entry whether Claude should run. Claude is started explicitly, then runs `cd ~/work/<folder> && claude --continue --remote-control '<sandbox>/<window>'` in a tmux window (tmux session `bf`); `COMPOSE_PROJECT_NAME=<sandbox>-<window>` separates Docker stacks.
   The **monitor** polls running VMs (login and installed state, Remote Control status and link per Claude entry, OpenCode installed/running, disk usage), restarts Claude entries after a Claude login, **Polling rhythm (energy):** the app polls the API every 2 s and every API call marks the app as connected (`Monitor.Touch`, active for 15 s). With the app connected a sandbox is probed every 5 s (unsettled) or 20 s (settled) with a *full* probe; without it only the Remote Control automation matters: every 5 s while a Claude window lacks RC, 20 s when all are settled, 60 s without any Claude window. A probe is *cheap* (file tests, `pgrep`, `df`, tmux scrollback) or *full* (additionally `claude auth status`, `opencode auth list`, `opencode --version`, which start Node/Bun processes); without the app a full probe runs at most every 5 min, the previous login/version values are kept in between, and the first call after a quiet period makes every sandbox due with a full probe. `limactl list` is cached for 5 s (app connected) or 15 s and dropped when a job starts or ends (`Monitor.VMs`, shared by the API handlers and the daemon's 5 s `Reconcile` loop; measured on a real VM without the app: about 28 listings per minute before, about 4 now).
   answers Claude onboarding prompts with Enter and activates Remote Control (confirmation `y`, restart or `/remote-control`, max. 3 attempts).
8. **OpenCode is a sandbox-level service:** one service and one desktop link per sandbox, not one per Claude folder. It can run without Claude; the desktop app opens the folders as projects.
   It is connected through a one-time local link (`opencode pair`, no internet): the OpenCode server listens on a stable per-sandbox port on `0.0.0.0` and Lima forwards it to `127.0.0.1` on the Mac.
   Before a link is created the daemon restarts the service so it really uses that port (the config may already be right while the running process is stale).
   OpenCode is installed on demand in older VMs with the official installer (latest version, user-local, no root/apt); leftovers of earlier attempts are removed first and the install log is in `/tmp/opencode-install.log`. **Start service / Stop service** in the app control the service; connecting installs it on demand if missing. The wanted state is stored per sandbox (`sandboxes.opencode`) and restored after a sandbox start.
   A tmux window that still runs an old OpenCode TUI or a manual start is killed when the sandbox starts and by the monitor if its entry has Claude stopped – this is how the migration terminates existing OpenCode TUI windows.
9. **Restart stamps:** whenever the daemon really starts Claude (per folder) or the OpenCode service, it stores a stamp in table `helper_stamps` – a hash of the guidance text and of `bergfried-mcp`. The sandbox list API reports `restart_reasons` / `opencode_restart_reasons` (`unknown`, `guidance`, `mcp`) for running assistants whose stamp is missing or differs from what would be installed now; the app shows an orange **Restart needed** label and nothing restarts automatically. `opencode_restart_reasons` is only reported when the service is wanted (the sandbox's `opencode` flag, i.e. Bergfried started it), not for an OpenCode process started by hand.
10. **UI:** the sandbox overview is a master-detail view: an alphabetical sandbox list on the left (state dot, one-line status, open-request badge) and the selected sandbox on the right with the state/actions, a compact metadata line, a Claude card (installed, signed in) and an OpenCode card side by side (explanatory texts are tooltips). Until the sandbox is fully started (running, no start/stop job, VM probe answered) the cards and the folder list say "Sandbox is starting …" instead of showing assistant state, and the folder list is loaded only then (with quiet retries); the cards are dimmed and locked during start/stop. The cards: Claude (installed, signed in), OpenCode (installed, signed in, service running, Connect desktop; **Stop service** and **Restart service** in its ellipsis menu; Start service when stopped). The OpenCode card shows progress like the Claude rows: while a job runs it shows a spinner plus the step text instead of its buttons. The **Folders** card follows (see 13). OpenCode is restarted with **Restart service** (it calls the start endpoint, which stops a running instance first), no longer by stopping the service and starting it again. There is no separate worktree table or runtime column; the RC link stays in the row's ellipsis menu. Settings has a secondary sidebar: General, Updates, Base VM, Notifications, Files & index, Terminal, Advanced (template editor behind Advanced). Base-build output follows new lines while the view is at the bottom. Skill proposals appear as request cards that open a review sheet with the complete diff per file (operation plus path, `+`/`-`/`@@` coloured, selectable, no truncation) and Allow/Deny; there is no menu bar item; the window must be opened because the diff must be seen. A running sandbox without the shared-skills mount shows an orange hint to stop and start it once (the mount is added automatically).
11. **App ↔ daemon** speak HTTP/JSON over `~/.bergfried/app.sock` (0600). gRPC is used VM ↔ daemon and CLI ↔ daemon. The app is the decision maker; the daemon runs with `--no-dialog`.
12. **Shared skills:** `~/.bergfried/skills` is one folder for all sandboxes, mounted read-only at the same path into every VM. Every skill folder with a `SKILL.md` is linked into `~/.claude/skills` (a local skill with the same name wins); the monitor refreshes the links when the folder changes, and shared skills apply in running assistants without a restart. Assistants propose changes with `propose_skill_change` (`skills.Service`): a request of kind `skill` appears in the app with the full diff, and `POST /v1/skills/decide` allows or denies it. On allow the daemon applies a proposal only if the files still have the hash recorded at proposal time (base-hash conflict check); limits are 30 files, 128 KB per file and 512 KB in total, plain text only.

## Browser service
`daemon/internal/sandbox/browser.go`: one optional service per sandbox, in the style of the OpenCode service (own ports, DB table `browsers`, restarted after a VM start while enabled, audit events `browser.start|stop|reset`). Start installs Xvfb, openbox, x11vnc, noVNC/websockify, Chromium, Node 20 and `@playwright/mcp` (pinned) on demand, writes six systemd units (`bergfried-browser-*`: display, window manager, VNC server on a socket, clipboard helper, noVNC web page on `127.0.0.1:<port>`, Chromium with `--remote-debugging-port`) and registers `playwright-mcp --cdp-endpoint` for Claude. The Mac port of the DevTools port is occupied by the daemon (`holdPort`), so Lima cannot forward it. The web page is a copy of the Debian noVNC page (`~/.bergfried-browser/web`) with one added script, `browser_paste.js`: ⌘V (Ctrl+V elsewhere) pastes the local clipboard: one line of ASCII is typed as key events, anything else is sent as VNC clipboard (the UTF-8 bytes, because x11vnc's clipboard is Latin-1 on the wire) followed by Ctrl+V. Chromium misses most changes x11vnc makes to the X clipboard, so the unit `bergfried-browser-clipboard` (`browser_clipboard.sh`) takes that text over with `xclip`. The script also waits out x11vnc's first seconds in which it drops clipboard text. It uses three private noVNC 1.6 members (`_keyboard`, `_allKeysUp`, the clipboard capabilities): check it when Debian ships a new noVNC. A managed Chromium policy (`/etc/chromium/policies/managed/bergfried.json`) turns password saving off. An earlier Neko (WebRTC) version is removed on the next start. API `POST /v1/browser/start|stop|reset`, CLI `bergfriedd browser start|stop|reset <sandbox>`; `GET /v1/sandboxes` carries `browser_enabled` and the login URL. Details: [design/browser.md](design/browser.md), [testing/browser-spike.md](testing/browser-spike.md) (Neko spike); security: [SECURITY.md](SECURITY.md).

## Data on your Mac

`~/.bergfried` (0700): `bergfried.db`, `github-app/` (`app.json`, `private-key.pem`), `blocklist.json`, `hosts.json`, `settings.json` (update channel), `template/` (`bergfried.yaml`, `revision`, `seed.sha256`), `index-ack`, `update/` (staged releases, backups, `update.log`), `skills/` (instructions for the assistants, mounted read-only into every sandbox), `sandboxes/<name>/{shared/{in,out},github-token}`, `admin.sock`, `app.sock`, `daemon.log` (see [DEVELOPMENT.md](DEVELOPMENT.md#logs)).
Naming: VMs are `bergfried-<sandbox>` (≤ 24 characters, `base` reserved), base VMs `bergfried-base-<hash>`.

## Code layout

```
daemon/cmd/bergfriedd        CLI + serve
daemon/internal/             access, api (+monitor), broker, ghapp, gitaccess, ghtoken (legacy), github, importer, index, lima, notify, rpc, sandbox, store, update
mcp/cmd/bergfried-mcp        MCP server + ssh-hook (runs in the VM)
proto/                       protobuf definitions; generated code in proto/gen (checked in)
app/                         SwiftUI app sources, build.sh, icon
vm/bergfried.yaml            default Lima template
tools/fakegithub             test double for GitHub
```
13. **Folders:** the app lists all folders directly under `~/work` of a running VM (`GET /v1/folders`: name, git branch, uncommitted changes, change time) and merges them with the Claude entries, so a folder works with or without Claude; entries for nested folders (older installs, the folder browser) still show as rows. Actions run as jobs: create (`/v1/folders/create`, empty or `git clone` of an https URL without credentials), delete (`/v1/folders/delete`, unpushed git work is reported first like at sandbox deletion; a Claude entry is stopped and removed) and **copy / move** (`/v1/folders/transfer`, `sandbox.FolderTransfer`). A transfer pipes `tar` from the source VM into the target VM (`limactl shell … | limactl shell …`, `lima.Client.ShellPipe`), so nothing is stored on the Mac. The data is unpacked into a hidden `.bf-incoming.*` folder and renamed at the end, so a break never leaves a half-filled folder under the real name, and an existing target name is refused (never overwritten, also checked in the sheet). Source and target must be running. After the copy the number of files and bytes is compared with the source; on a mismatch the copy is removed. **Move** stops and removes the source Claude entry first and deletes the source folder only after that verification. Everything is copied (hidden files, `.env`, keys, `.git`, `node_modules`); Docker volumes and processes are not. Names are validated (`^[A-Za-z0-9._-]{1,64}$`, one level below `~/work`). There is deliberately no MCP tool for this: only the user can move data between sandboxes.
