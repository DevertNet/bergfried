# Test guide: browser

Neko spike (history, why it was replaced): [browser-spike.md](browser-spike.md). **The VNC version was checked as far as unit tests and a Debian container go; do the steps below on a Mac with a test sandbox and delete it afterwards.**

1. Create a sandbox `bftest-browser` (`bergfriedd create`).
2. App: sandbox card → **Browser** → *Start browser* (first start installs packages and Node, a few minutes). CLI: `bergfriedd browser start bftest-browser`. A sandbox that ran the Neko version is converted: containers, volume and images are removed.
3. *Show browser* opens `http://127.0.0.1:43xxx/vnc.html?autoconnect=1&resize=scale&password=…` in your default browser (try Firefox and a Chromium browser). It must connect without a prompt; type an address, test keyboard (umlauts, `@`, `€`), mouse, and paste: copy on the Mac, click into a field in the watched browser and press ⌘V (a password, then directly after connecting also two lines and `€ „x“ 🙂`, which may take some seconds the first time; paste several different texts in a row; test Safari, Firefox and a Chromium browser). Copying *from* the watched browser still goes through noVNC's clipboard side panel. After a sign-in Chromium must not offer to save the password.
4. In the VM (`bergfriedd shell bftest-browser`): `claude mcp list` shows `browser`; `curl http://127.0.0.1:<cdp>/json/version` answers (cdp = `select rtc_port from browsers` in `~/.bergfried/bergfried.db`). On the Mac `curl http://127.0.0.1:<cdp>/json/version` must **not** return Chrome's answer (the daemon holds that port: the connection is accepted and closed).
5. Ask Claude in a folder to open a page with the browser tool; it appears in the watched window. Log in to a test site by hand, then ask Claude to read a page that needs the login.
6. Download a file in the watched browser: it appears in `~/Downloads` in the VM.
7. Stop the VM and start it again: the browser comes back and the login is still there. *Delete logins …* stops it and removes the profile.
8. Two sandboxes with the browser on at once get different ports.
9. Delete the test sandbox (`bergfriedd delete bftest-browser --force`).

Open points to check and record here: picture quality and latency, whether openbox gives Chromium keyboard focus reliably, the Chromium "restore pages" bubble after a restart, clipboard in Firefox, whether Chromium starts with its own sandbox in the VM (no `--no-sandbox` is used).
