# Bergfried

**Run Claude Code and OpenCode in isolated VMs on your Mac — and decide, one request at a time, what they may touch.**

![Bergfried app: sandbox list, Claude and OpenCode cards and the folders of the selected sandbox](docs/img/sandboxes.png)

<sub>Screenshot of the app with made-up data (try it without a daemon with [tools/demoapi](tools/demoapi/demoapi.py)).</sub>

Bergfried gives every project its own Linux VM (a **sandbox**) with Claude Code and the OpenCode service inside. Control Claude from your phone with Claude Code Remote Control and OpenCode from the OpenCode desktop app; the assistants
see nothing of your Mac until you say so: files, SSH access and GitHub access are **requests you approve in a native macOS app**.

## How it works in 30 seconds
1. **One sandbox = one project = one VM** (Lima, cloned from a base VM in seconds). Folders under `~/work` hold the code; Claude runs in the folder you choose, OpenCode runs once for the whole sandbox.
2. **The VM cannot see your Mac.** Only three folders are shared (the **Files** menu on a sandbox opens `in` and `out` in Finder): `shared/in` (read-only, files you approved), `shared/out` and the `skills` folder (read-only). The `skills` folder holds instructions for the assistants; it is one folder for all sandboxes, read-only in the VM. Change it on the Mac, or let an assistant propose a change that you review in the app with the full diff and then allow or deny. Whether the read-only mount is enforced on the host side still has to be verified with a real Lima VM.
3. **The assistant asks, you decide.** It calls tools like `request_file` or `request_ssh`; the app shows a notification; every answer is logged. On a denial you can add a short note (e.g. "use the staging host instead") that the assistant sees. Finished requests and active grants keep the assistant's reason, a folder the assistant's tool could not name ("unknown") is not shown at all, and the SSH sheet fits its content (max. height 720 px). SSH access is granted per task: the assistant asks once for a task and releases the grant when it is finished (`release_ssh`); the timer you choose stays as an upper limit.

![Open requests pinned on top: a GitHub action, a file, SSH access and git access, each with the time left](docs/img/requests.png)

![Active SSH grants, git grants and full repo access with remaining-time bars, and the collapsed history](docs/img/requests-grants.png)

<sub>Screenshots with made-up data (taken with [tools/demoapi](tools/demoapi/demoapi.py)).</sub>

4. **SSH keys never leave the Mac.** Bergfried signs *upstream with your real ssh-agent*, only during a grant you created (time window, key, target host key). For servers that only take a password you can approve with a password instead; that one **does** go into the VM for the length of the grant (see [docs/SECURITY.md](docs/SECURITY.md)).
5. **GitHub works through your own GitHub App.** The key stays on your Mac; for git an assistant asks for a time-limited grant per task, and merging and CI re-runs are asked every single time (opening a pull request needs no question while a git grant with write access is active). Plain `git push`/`pull` works during a grant.
6. **Claude and OpenCode are separate.** Each Claude entry is a folder with a Claude session (and Remote Control). OpenCode is one service for the whole sandbox, controlled from the desktop app; both can use the same folder, but not at the same time on the same files.

```mermaid
flowchart LR
  phone["Phone / claude.ai/code<br/>(Remote Control)"]
  desktop["OpenCode desktop app"]
  subgraph vm["Sandbox = Lima VM (Linux)"]
    claude["Claude per folder"]
    oc["OpenCode service"]
    mcp["bergfried-mcp"]
    claude --- mcp
    oc --- mcp
  end
  subgraph mac["Your Mac"]
    daemon["bergfriedd<br/>daemon"]
    app["Bergfried.app<br/>approve · monitor"]
    data["Your files · ssh-agent keys"]
    daemon <--> app
    daemon -.->|"only after you approve"| data
  end
  phone <--> claude
  desktop <-->|"one-time link, local only"| oc
  mcp <-->|"per-sandbox unix socket"| daemon
```
More: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## What the assistants can do

| | |
|---|---|
| Browse your files | Names, sizes and dates only; blocklisted places (`~/.ssh`, `~/Library`, `.env`, keys …) never appear |
| Get a file or folder | Only a read-only **copy**, after your approval |
| Use SSH | Only during a **grant** (duration, key, host key); the private key never leaves the Mac. Keys with a passphrase that are not loaded in your ssh-agent work too: you type the passphrase per grant, the key stays in memory until the grant ends. Password-only servers: approve with a password instead of a key; it is kept in the daemon's memory and handed to `ssh` in the VM while the grant lasts (the assistant can read it there) |
| Use GitHub | Only through your GitHub App: a short, narrow token during a git grant you approved (code, plus reading GitHub Actions: runs, logs, artifacts, via `bergfried-mcp gh`); merge, PR and CI actions are executed by the daemon after you allowed each one — or, if you open a **full repo access** (1–24 h for one repo), without asking each time (merge only if you tick it) |
| Know your Mac's network address | Yes, without asking: `get_host_address` returns the LAN IP and `.local` name (for links to open on your phone; a port served inside the VM is still only on `127.0.0.1` of the Mac, see [docs/ROADMAP.md](docs/ROADMAP.md)) |
| Change its own resources | No. You change the **RAM** of a sandbox on its card (pencil next to the value; a running VM restarts, with a warning first) |
| Use a browser | Only the sandbox's own **visible Chromium**, if you switched it on (Browser card): the assistant operates it through Playwright MCP and can use the logins you made in it. It reaches whatever the VM reaches. You watch it through noVNC on the Mac's loopback; ⌘V pastes your Mac's clipboard into it, and Chromium never offers to save passwords. Off by default; see [docs/SECURITY.md](docs/SECURITY.md) |
| Anything inside its VM | Yes — install packages (`sudo apt-get install`), run Docker, start servers (reachable on `127.0.0.1` of the Mac). The image has `git`, `gh`, `git-lfs`, `make`, Docker, headless Chromium (screenshots, rendered pages), Claude Code and OpenCode |

Security model, trade-offs and known gaps: [docs/SECURITY.md](docs/SECURITY.md). Short version: the VM is the boundary; during a git grant the assistant holds a short-lived token that can push to any branch of the granted repo (deliberate trade-off).

## Get started
Requirements: Apple Silicon Mac, macOS 15+, [Lima](https://lima-vm.io) (`brew install lima`), Docker (only used to build the Go parts), Command Line Tools (`xcode-select --install`), and a Claude subscription and/or an OpenCode provider account.

```bash
git clone https://github.com/DevertNet/bergfried.git && cd bergfried
make build            # bin/bergfriedd, bin/bergfried-mcp
app/build.sh          # app/build/Bergfried.app
open app/build/Bergfried.app
```
In the app: **Settings → General → Install and start daemon**, **Settings → Base VM → Build now** (once, a few minutes), then **New sandbox**. With a Git repo or a folder as code source the sandbox starts with the folder `main`, an empty sandbox has no folders (and no Claude entries) yet; the **Folders** card of the sandbox lists everything in `~/work` – create a folder (empty or cloned from a Git URL), start Claude in any folder, copy or move a folder to another sandbox, or delete it – and OpenCode is a sandbox-wide service. Sign in once per runtime in the VM, then open Claude from your phone or OpenCode in the desktop app.
If something fails, the **Diagnostics** menu item shows the daemon log, the updater log and Lima's log per VM. Prefer the terminal? See [docs/testing/setup.md](docs/testing/setup.md). Released builds can update themselves from within the app ([docs/UPDATES.md](docs/UPDATES.md)).

### OpenCode desktop app
OpenCode is driven from the [OpenCode desktop app](https://opencode.ai/download), not from the phone. It is one service for the whole sandbox; the desktop app opens the folders as projects, even if Claude was never started.
1. Start the sandbox and sign in to OpenCode (button in the OpenCode card if needed).
2. Click **Start service** if it is not running (this installs OpenCode if needed). Only a running service shows **Connect desktop**.
3. Click **Connect desktop** (or **Shell / SSH → Connect desktop app …**), copy the one-time link (valid for 5 minutes) and paste it into the desktop app under **Add server**. Open the sandbox's folders as projects; Claude is not required.

The link uses a dedicated port per sandbox, works only on your Mac and is never exposed to the internet. A connection lasts 30 days; if a link expired, click Connect again. Claude keeps using Remote Control and is not listed in the desktop app. Use **Start service** and **Stop service** in the OpenCode card to control it (while a job runs the card shows a spinner and the step, like the Claude rows); **Restart service** in the card's ⋯ menu restarts it. **Connect desktop** appears only while the service runs. Stopping it does not stop Claude.

### Or install a release
Download `Bergfried-<version>-macos-arm64.zip` from [Releases](https://github.com/DevertNet/bergfried/releases), unzip, move `Bergfried.app` to `/Applications` and open it.

**Known error on first launch.** The app is ad-hoc signed and **not notarized**, so macOS blocks a copy downloaded in a browser:

> *"Bergfried" not opened — Apple could not verify "Bergfried" is free of malware that may harm your Mac or compromise your privacy.*
> (German: *„Bergfried“ nicht geöffnet – Apple konnte nicht überprüfen, ob „Bergfried“ frei von Schadsoftware ist …*)

Click **Done** (not "Move to Bin"), then use one of these:
- **System Settings → Privacy & Security**, scroll down right after the failed attempt and click **Open Anyway** (German: *Datenschutz & Sicherheit → „Trotzdem öffnen“*), then confirm.
- Or remove the quarantine flag once in a terminal:
  ```bash
  xattr -dr com.apple.quarantine /Applications/Bergfried.app
  ```

Updates installed from inside the app are not quarantined. Only do this if you trust the repository: releases are unsigned ([docs/SECURITY.md](docs/SECURITY.md)).

## Status
Built by and for the author on macOS; **young software, not audited**. Releases come in two channels (stable and dev, see [docs/UPDATES.md](docs/UPDATES.md)); open work is in [docs/ROADMAP.md](docs/ROADMAP.md). The app is ad-hoc signed, so macOS asks for folder access again after each update. A Debian VPS host is designed but postponed.

## Documentation
[Architecture](docs/ARCHITECTURE.md) · [Security](docs/SECURITY.md) · [GitHub access](docs/GITHUB.md) · [Updates](docs/UPDATES.md) · [Development](docs/DEVELOPMENT.md) · [Roadmap](docs/ROADMAP.md) · [Manual tests](docs/testing/) · [UI overview](docs/img/sandboxes.png) · [Folder browser](docs/design/claude-folder-browser-mockup.png) · [Settings overview](docs/design/settings-overview-mockup.png) · [Project rules](CLAUDE.md)

## License
Not chosen yet — until a license file is added, all rights are reserved.
