# Test guide: browser

Spike results and image findings: [browser-spike.md](browser-spike.md). **Not yet run end to end with the product code** (only the pieces in the spike and unit tests); do this on a Mac with a test sandbox and delete it afterwards.

1. Create a sandbox `bftest-browser` (`bergfriedd create`). The first browser start pulls a 2.2 GB image; give it time (the job runs in the background).
2. App: sandbox card → **Browser** → *Start browser*. Expect the card to say "browser on". CLI alternative: `bergfriedd browser start bftest-browser`.
3. *Show browser* opens `http://127.0.0.1:43xxx/?usr=admin&pwd=…` in your default browser. Check that it logs in without a prompt (**unverified**: the `usr`/`pwd` query parameters are from memory of Neko's docs; if it shows a login form instead, the password is in `~/.bergfried-browser/.env` in the VM as `NEKO_ADMIN_PW`). Click "Request control", type an address.
4. In the VM (`bergfriedd shell bftest-browser`): `claude mcp list` shows `browser`; `curl http://172.29.200.1:9222/json/version` answers; on the Mac `curl http://127.0.0.1:9222/json/version` must **not** answer (CDP is not forwarded).
5. Ask Claude in a folder to open a page with the browser tool; the page appears in the watched window. Log in to a test site by hand, then ask Claude to read a page that needs the login.
6. Stop the VM and start it again: the browser comes back (if it was on) and the login is still there. *Delete logins …* stops it and removes the profile.
6b. Download a file in the watched browser: it appears in `~/.bergfried-browser/downloads` in the VM (existing sandboxes: press *Restart browser* to apply).
7. Two sandboxes with the browser on at once get different ports (`ss -ltn` on the Mac).
8. Delete the test sandbox (`bergfriedd delete bftest-browser --force`).

**Firefox:** the view stays on the Neko loading screen because Firefox ignores loopback WebRTC candidates (`media.peerconnection.ice.loopback`, about:config, set to `true` to allow). Found 2026-12-03: Chromium-based in-app browser connected, Firefox did not. The app therefore opens the view in Chrome, Edge, Brave, Arc, Chromium or Vivaldi if installed, else in the default browser. Safari not tested.

**Confirmed by the maintainer (2026-12-03/07):** mouse and keyboard in the Neko view work very well in Chromium-based browsers. Clipboard and non-US layouts were not reported separately.

Open points to check and record here: WebRTC through Lima over UDP or the TCP mux, clipboard and keyboard layouts, Chromium "restore pages" bubble after a restart (`exit_type: Crashed` in the spike), whether the `DefaultCookiesSetting` policy replaces the Preferences fix.
