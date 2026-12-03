# Browser spike: Neko (Chromium over WebRTC) in a sandbox VM (history)

Spike of option B in [design/browser.md](../design/browser.md), run on 2026-12-03 on the Mac (Lima `vz`, Debian 13 aarch64, Docker 29.9.3 in the VM). The product feature was built afterwards (see [browser.md](browser.md)); this page records what was seen so it need not be repeated. Test VM and test credentials were created for the spike and deleted afterwards (no real accounts, no real logins).

Image: `ghcr.io/m1k1o/neko/chromium:latest` (linux/arm64, created 2026-10-15, Chromium 155.0.8059.79). Neko's own docs were not consulted for this run; options were read from the Neko source (`server/internal/config/webrtc.go`) and checked by behaviour.

## Result in one paragraph

Works end to end: the Mac's built-in browser showed the VM's Chromium over WebRTC, clicks and typing worked, a login (cookie) survived a container re-create, and Playwright/Puppeteer attached to the same Chromium over CDP while it was visible. But the image is **not usable as shipped**: it opens Chromium in guest mode without a debug port, blocks CDP by policy and stores cookies for the session only. Each of these needs an override (below), and Lima exposes the debug port to the whole Mac unless it is bound with care.

## Configuration that worked

`compose.yaml` in the VM (passwords were generated test values in `.env`, not shown):

```yaml
services:
  neko:
    image: ghcr.io/m1k1o/neko/chromium:latest
    restart: unless-stopped
    shm_size: 2gb
    ports:
      - "127.0.0.1:18080:8080"          # web UI
      - "127.0.0.1:45821:45821/udp"     # WebRTC mux (same number inside and outside)
      - "127.0.0.1:45821:45821/tcp"
      - "172.18.0.1:9222:9223"          # CDP, on the compose bridge gateway, NOT on 127.0.0.1 (see below)
    volumes:
      - ./supervisord.conf:/etc/neko/supervisord/chromium.conf:ro
      - ./policies.json:/etc/chromium/policies/managed/policies.json:ro
      - chromium-profile:/home/neko/.config/chromium
    environment:
      NEKO_DESKTOP_SCREEN: 1280x720@30
      NEKO_WEBRTC_UDPMUX: 45821
      NEKO_WEBRTC_TCPMUX: 45821
      NEKO_WEBRTC_NAT1TO1: 127.0.0.1
      NEKO_MEMBER_PROVIDER: multiuser
      NEKO_MEMBER_MULTIUSER_USER_PASSWORD: ${NEKO_USER_PW}
      NEKO_MEMBER_MULTIUSER_ADMIN_PASSWORD: ${NEKO_ADMIN_PW}
  cdp-proxy:                              # Chromium only listens on the container's 127.0.0.1
    image: alpine/socat:latest
    restart: unless-stopped
    network_mode: "service:neko"
    command: tcp-listen:9223,fork,reuseaddr tcp:127.0.0.1:9222
    depends_on: [neko]
volumes:
  chromium-profile:
```

Overrides, each **derived from the files inside the image** (extract with `docker run --rm --entrypoint cat <image> <path>`):

| File | Change | Why |
|---|---|---|
| `/etc/neko/supervisord/chromium.conf` | remove `--bwsi`, add `--remote-debugging-port=9222` | image starts guest mode, no debug port |
| `/etc/chromium/policies/managed/policies.json` | `DeveloperToolsAvailability` 2 → 1 | with 2, CDP answers `Not allowed` to `Target.attachToTarget`; Playwright and Puppeteer then see 0 pages |
| `Default/Preferences` in the profile volume | `"cookies":4` → `"cookies":1` (done once with `sed` while the container was stopped) | 4 means session-only; cookies were lost on restart |

Do **not** copy `apps/chromium/supervisord.conf` from Neko's `master`: it differs from the image (it calls `/usr/bin/chromium-unlock`, which the image does not contain; Chromium never started).

## What was seen

- **Image:** 2.22 GB unpacked. The pull took about 33 minutes in this VM, whose link was slow (the VM's `apt-get install` was slow in the same way). Plan for a pre-pulled image in the base VM.
- **Lima forwarding:** Lima forwarded each port published on the VM's `127.0.0.1` to the Mac's `127.0.0.1` on its own. Web UI (HTTP 200) and the WebRTC mux port (TCP and UDP) reached the Mac that way, no `portForwards` entry needed.
- **WebRTC through Lima:** ICE state `connected` in the Neko log; video 1280x720, 25 fps, 12 of 731 frames dropped over 5 s on a static page. **Not checked:** whether UDP or the TCP mux carried the media, behaviour with fast-changing content.
- **Login and control:** the UI answered 401 and showed a login form; the generated user password worked. After "Request control", a click into the address bar, typing `example.com` and Enter loaded the page in the remote Chromium.
- **CDP:** from a Node 22 container with `--network host` (the VM has no Node), raw CDP, `playwright-core` (`connectOverCDP`, `newPage`, `goto`, cookies) and `puppeteer-core` (`connect`, `newPage`, `goto`) all worked once the policy was changed. A page opened by Playwright showed up in the Neko window on the Mac. **Not tested:** `@playwright/mcp` and `chrome-devtools-mcp` themselves (they use the same libraries).
- **Persistence:** with the cookie setting fixed, a cookie set over CDP was still there after `docker compose down` and `up` (the named volume stayed). Preferences showed `"exit_type":"Crashed"` after a `down`; not investigated (it may show a "restore pages" bubble).
- **Resources:** idle Neko container about 315 MB RAM and 0.4 to 1.5 % CPU; cold start until healthy and CDP up about 10 s.
- **Network exposure:** all ports were bound to loopback in the VM and refused on the VM's LAN address. See the CDP warning below.

## Security findings

- **CDP and Lima:** publishing `127.0.0.1:9222` in the VM made Lima forward it to the Mac's `127.0.0.1:9222` (HTTP 200 from the Mac). CDP has no authentication and gives full control of the browser including all cookies, so any local process on the Mac could have used it. Publishing on the compose bridge gateway (`172.18.0.1`) instead was **not** forwarded (no listener on the Mac) and still reachable from the VM. The subnet must be fixed in the compose file for this to be stable (not tested). Alternatives: a Lima `portForwards` ignore rule for 9222 in the template, or running the automation client inside the compose network.
- **Playwright/MCP in the VM:** anything in the VM with access to the CDP port can read the logged-in cookies. This is the intended trade-off ("the assistant can use what I logged in"), but it must be documented in [SECURITY.md](../SECURITY.md) before shipping.
- **Chromium runs with `--no-sandbox`** inside the container (Neko default); the VM is the isolation boundary.
- **Outbound by default:** Neko asked `stun.l.google.com` for a server-reflexive address (warning in the log; configure empty ICE servers for loopback use), and the image's policy force-installs two Chrome Web Store extensions (one is SponsorBlock). Both can be switched off in config and policy.
- **Auth:** the UI is not usable without a password; the spike used the `multiuser` provider with two different generated passwords (user and admin). A password or token per sandbox is needed in the product.

## Open design points found

- **One port set per sandbox.** The WebRTC mux port is advertised to the client, so the in-container port must equal the Mac-side port; several sandboxes on one Mac need distinct ports allocated by the daemon (the web port too).
- **Node in the VM.** The VM image has no Node. Playwright MCP needs Node, or must run in a container.
- **Image weight and pull time** (2.22 GB) call for baking it into the base VM image.

## Not verified

`@playwright/mcp` itself; KasmVNC (not tried); clipboard, non-US keyboard layouts and IME; several sandboxes at once; reconnect after a Neko restart; embedding the WebRTC view inside the Bergfried app (a `WKWebView` was not tried; only the built-in browser of the desktop app was used); a Debian VPS host.

## Test notes

`bergfriedd create` for the spike sandbox did not finish: the daemon job gave up after 10 minutes with "did not receive an event with the `running` status" because the first boot was slow (apt provisioning). The Lima VM kept running unregistered and was removed with `limactl stop` and `limactl delete --force` (only that instance).
