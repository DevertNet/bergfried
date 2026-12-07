# Roadmap

Living to-do list. `[x]` done, `[ ]` open. Order inside a section is rough priority.

## Done
- [x] Lima template, base VM cloning, `bergfriedd` CLI (create/start/stop/delete/list), Remote Control from the phone
- [x] File requests: name index with blocklist, `bergfried-mcp`, copy to `shared/in`, folder import
- [x] SSH broker: ssh-agent protocol with destination constraints, grants with expiry, `ssh` hook with interactive wait
- [x] macOS control app (SwiftUI, no Xcode): sandboxes, Claude folders, requests, grants, audit log, VM template editor, notifications, menu bar
- [x] Claude entries per sandbox (folder + session), Remote Control monitor/automation
- [x] GitHub: one fine-grained token per sandbox in the VM, guided creation, `request_github_token` (legacy since the GitHub App)
- [x] Full repo access: allow everything for one repo for 1–24 h (merge optional), several per sandbox ([GITHUB.md](GITHUB.md))
- [x] GitHub App per user: manifest setup, time-limited git grants with a credential helper, merge/PR/CI actions executed by the daemon per approval (not yet verified against real GitHub)
- [x] Shared skills: one folder for all sandboxes, read-only in the VM, links into `~/.claude/skills`; assistants can propose changes (`propose_skill_change`) that the user approves with a diff
- [x] Rename "session" → "sandbox" everywhere, migration of existing installs
- [x] English repository, app in English and German
- [x] Updates from GitHub releases (build by CI, install button in the app, step-by-step progress and errors)
- [x] Release channels stable/dev, CI on every branch, `scripts/` (PR, CI status, release), rollback; developing Bergfried inside a sandbox ([design/develop-in-sandbox.md](design/develop-in-sandbox.md), [design/release-channels.md](design/release-channels.md)); no rulesets by decision
- [x] First end-to-end runs confirmed by the maintainer (2026-11-09): real GitHub with a fine-grained token, published release, in-app update via the dev channel, rollback, app UI
- [x] VM image with `make`, `chromium` (headless), `gh`, `git-lfs`; assistant hints for browser, apt and `gh`; unedited template updates are adopted automatically
- [x] Index explanation before the first index build after an install or update (`index.Gate`); Diagnostics pane in the app
- [x] OpenCode as a sandbox-level service: one service per sandbox, on-demand install in older VMs, desktop app connection (one-time local link, dedicated port, Connect/Start/Stop in the app)
- [x] Sandbox overview with Claude card (+ Claude and folder list) and OpenCode card (service, Start/Stop, Connect); settings with a secondary sidebar and cards
- [x] Update checks show the download size; base-build output follows new lines but pauses when scrolling up
- [x] Claude works in chosen folders: no new git worktrees/branches; existing worktrees remain as folders; OpenCode is one sandbox service
- [x] Folders card: all folders of `~/work` with or without Claude, create (empty/clone), delete, copy and move between sandboxes (VM to VM, verified)
- [x] Documentation refresh; assistants must update README/docs in the same change (rule in `CLAUDE.md`)

## Next
- [ ] Make a service in a sandbox reachable from the phone: `get_host_address` (done) gives the Mac's LAN address, but Lima forwards guest ports only to `127.0.0.1`, so a link `http://<lan-ip>:<port>` does not open yet. Options: an approval-gated "expose port N on the LAN" (daemon-side TCP proxy from `0.0.0.0:<port>` to `127.0.0.1:<port>`, time-limited, shown in the app) or Lima `hostIP: 0.0.0.0` per port
- [ ] Port overview per sandbox ("open shop on localhost:8080") — Lima already forwards guest ports to `127.0.0.1`
- [ ] Resource limits and idle auto-stop, `caffeinate` option
- [ ] Update Claude Code in all VMs from the app
- [ ] Update OpenCode in all VMs from the app (installs use the latest version, existing v2 installs are kept)
- [ ] Scheduled tasks (recurring assistant jobs per sandbox, e.g. cron-like prompts; design open: where the schedule lives, what happens while the VM is stopped, approvals for unattended runs)

## Later
- [ ] VPS host (Debian, SSH link, KVM check): [design/vps-host.md](design/vps-host.md)
- [ ] macOS sandboxes / second VM template (postponed; CI builds replace it for now): [design/macos-sandboxes.md](design/macos-sandboxes.md)
- [ ] Assistant template proposals: [design/template-proposals.md](design/template-proposals.md)
- [x] Browser for the assistants: visible Chromium on a virtual display (noVNC) per sandbox, Playwright MCP for Claude, started on the Browser card ([design/browser.md](design/browser.md), [testing/browser.md](testing/browser.md))
- [ ] Browser follow-ups: OpenCode MCP registration, embedded view in the app, packages in the base VM, KasmVNC for a better picture and clipboard, egress proxy for domain approval, clipboard and keyboard layouts
- [x] Requests page redesign (Open pinned on top, Active below, one card design, time left, Extend for git grants): [design/requests-redesign.md](design/requests-redesign.md)
- [ ] Workflow changes with a diff card (a Bergfried tool that shows the full file diff before the daemon commits it; alternative to the workflow tick, see [GITHUB.md](GITHUB.md#workflow-files))
- [ ] File browser/editor and "open in VS Code"
- [ ] Verify the GitHub App flow against real GitHub ([GITHUB.md](GITHUB.md) "Verified and open", [testing/github.md](testing/github.md))
- [ ] Per-push approval with the real diff (git remote helper), once the grant model proves too coarse
- [ ] Remove the legacy personal-token flow (`ghtoken`, `request_github_token`) when all sandboxes are migrated
- [ ] Several GitHub accounts and GitHub Enterprise ([GITHUB.md](GITHUB.md))
- [ ] Signed releases (or a separate releases repository) — see the trust notes in [UPDATES.md](UPDATES.md)
- [ ] Developer ID signing and notarisation (keeps macOS permissions across updates)
- [ ] Xcode project around the same sources once Xcode is available
- [ ] Egress proxy hook for sandboxes
- [ ] Phone approvals (postponed by design)
- [ ] `pr_feedback` (read review comments) — only if GitHub access via the API proves useful
