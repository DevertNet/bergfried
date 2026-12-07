package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/store"
)

// The browser service: a visible Chromium (Neko, WebRTC) in the sandbox VM. The user watches and
// logs in through the Mac's loopback; the assistant drives the same Chromium through the Chrome
// DevTools Protocol (CDP) with Playwright MCP inside the VM. See docs/design/browser.md and
// docs/SECURITY.md ("Browser").
const (
	// BrowserImage is pinned on purpose: the overrides below are derived from files inside this image.
	BrowserImage = "ghcr.io/m1k1o/neko/chromium:3.2.0"

	browserWebFirst = 43000 // web UI on the Mac (127.0.0.1), one per sandbox
	browserWebLast  = 43499
	browserRTCFirst = 43500 // WebRTC mux (UDP and TCP); the number is advertised to the client, so it is the same inside and outside
	browserRTCLast  = 43999

	// browserSubnet is fixed so that CDP can be published on the compose bridge gateway: Lima forwards
	// ports bound on the VM's 127.0.0.1 to the Mac, but not ports bound on a bridge address (checked in the spike).
	browserSubnet  = "172.29.200.0/24"
	browserGateway = "172.29.200.1"
	browserCDPPort = 9222

	// PlaywrightMCPVersion is the pinned @playwright/mcp release (needs Node 20, Debian 13 has it).
	PlaywrightMCPVersion = "0.0.86"

	browserDir = ".bergfried-browser"
)

// BrowserInfo is what the API shows about a sandbox's browser.
type BrowserInfo struct {
	Enabled bool
	Running bool
	URL     string // login URL for the desktop app (loopback), empty unless enabled
}

func newBrowserPassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// browserPort picks a deterministic free port in [first,last] that no other sandbox's browser uses.
func browserPort(name string, first, last int, taken map[int]bool) (int, error) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	n := last - first + 1
	start := int(h.Sum32() % uint32(n))
	for i := 0; i < n; i++ {
		p := first + (start+i)%n
		if !taken[p] && portFree(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free local port for the browser connection")
}

// ensureBrowser returns the sandbox's browser row with ports and password assigned.
func (m *Manager) ensureBrowser(sandbox string) (store.Browser, error) {
	b, err := m.S.GetBrowser(sandbox)
	if err != nil {
		return b, err
	}
	if b.WebPort != 0 && b.RTCPort != 0 && b.Password != "" {
		return b, nil
	}
	all, err := m.S.ListBrowsers()
	if err != nil {
		return b, err
	}
	taken := map[int]bool{}
	for _, o := range all {
		if o.Sandbox != sandbox {
			taken[o.WebPort], taken[o.RTCPort] = true, true
		}
	}
	if b.WebPort == 0 {
		if b.WebPort, err = browserPort(sandbox, browserWebFirst, browserWebLast, taken); err != nil {
			return b, err
		}
	}
	if b.RTCPort == 0 {
		if b.RTCPort, err = browserPort(sandbox, browserRTCFirst, browserRTCLast, taken); err != nil {
			return b, err
		}
	}
	if b.Password == "" {
		if b.Password, err = newBrowserPassword(); err != nil {
			return b, err
		}
	}
	return b, m.S.SaveBrowser(b)
}

// BrowserStart installs (if needed) and starts the browser service of the sandbox and registers
// Playwright MCP for Claude. The first start pulls a 2 GB image: it can take many minutes.
func (m *Manager) BrowserStart(ctx context.Context, sandbox string) error {
	s, err := m.S.GetSandbox(sandbox)
	if err != nil {
		return err
	}
	b, err := m.ensureBrowser(sandbox)
	if err != nil {
		return err
	}
	if err := m.runBrowser(ctx, s.VM, b); err != nil {
		return err
	}
	b.Enabled = true
	if err := m.S.SaveBrowser(b); err != nil {
		return err
	}
	m.audit("browser.start", sandbox, "", fmt.Sprintf("web=%d rtc=%d", b.WebPort, b.RTCPort))
	return nil
}

func (m *Manager) runBrowser(ctx context.Context, vm string, b store.Browser) error {
	progress(ctx, "Starting the browser (first start downloads about 2 GB)")
	ictx, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	out, err := m.L.ShellStdin(ictx, vm, strings.NewReader(browserSetupScript(b)), "bash", "-s")
	if err != nil {
		return fmt.Errorf("browser service: %w: %s", err, tail(string(out), 600))
	}
	return nil
}

// resumeBrowser starts the service after a sandbox start if the user had enabled it.
func (m *Manager) resumeBrowser(ctx context.Context, vm, sandbox string) error {
	b, err := m.S.GetBrowser(sandbox)
	if err != nil || !b.Enabled {
		return err
	}
	b, err = m.ensureBrowser(sandbox)
	if err != nil {
		return err
	}
	return m.runBrowser(ctx, vm, b)
}

// BrowserStop stops the service and removes the MCP registration. The profile (logins) stays.
func (m *Manager) BrowserStop(ctx context.Context, sandbox string) error {
	s, err := m.S.GetSandbox(sandbox)
	if err != nil {
		return err
	}
	if _, err := m.L.ShellStdin(ctx, s.VM, strings.NewReader(browserStopScript()), "bash", "-s"); err != nil {
		return err
	}
	b, err := m.S.GetBrowser(sandbox)
	if err != nil {
		return err
	}
	b.Enabled = false
	if err := m.S.SaveBrowser(b); err != nil {
		return err
	}
	m.audit("browser.stop", sandbox, "", "")
	return nil
}

// BrowserReset stops the service and deletes the browser profile (cookies, logins).
func (m *Manager) BrowserReset(ctx context.Context, sandbox string) error {
	s, err := m.S.GetSandbox(sandbox)
	if err != nil {
		return err
	}
	if _, err := m.L.ShellStdin(ctx, s.VM, strings.NewReader(browserStopScript()+"\n"+browserResetScript()), "bash", "-s"); err != nil {
		return err
	}
	b, err := m.S.GetBrowser(sandbox)
	if err != nil {
		return err
	}
	b.Enabled = false
	if err := m.S.SaveBrowser(b); err != nil {
		return err
	}
	m.audit("browser.reset", sandbox, "", "")
	return nil
}

// BrowserURL returns the login URL of the sandbox's browser for the desktop app. It only exists
// while the service is enabled; the password is generated per sandbox and stays on the Mac and in the VM.
func (m *Manager) BrowserURL(sandbox string) (BrowserInfo, error) {
	b, err := m.S.GetBrowser(sandbox)
	if err != nil {
		return BrowserInfo{}, err
	}
	return browserInfo(b), nil
}

func browserInfo(b store.Browser) BrowserInfo {
	if !b.Enabled || b.WebPort == 0 {
		return BrowserInfo{}
	}
	return BrowserInfo{Enabled: true, URL: fmt.Sprintf("http://127.0.0.1:%d/?usr=admin&pwd=%s", b.WebPort, b.Password)}
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}

// browserCompose renders the compose file. Nothing is published on the VM's LAN address; the web
// UI and the WebRTC mux are on 127.0.0.1 (Lima forwards them with the same numbers), CDP only on
// the bridge gateway (not forwarded to the Mac).
func browserCompose(b store.Browser) string {
	return fmt.Sprintf(`name: bergfried-browser
services:
  neko:
    image: %[1]s
    restart: unless-stopped
    shm_size: 2gb
    ports:
      - "127.0.0.1:%[2]d:8080"
      - "127.0.0.1:%[3]d:%[3]d/udp"
      - "127.0.0.1:%[3]d:%[3]d/tcp"
      - "%[4]s:%[5]d:9223"
    volumes:
      - ./supervisord.conf:/etc/neko/supervisord/chromium.conf:ro
      - ./policies.json:/etc/chromium/policies/managed/policies.json:ro
      - chromium-profile:/home/neko/.config/chromium
      - ./downloads:/home/neko/Downloads
    environment:
      NEKO_DESKTOP_SCREEN: 1280x720@30
      NEKO_WEBRTC_UDPMUX: "%[3]d"
      NEKO_WEBRTC_TCPMUX: "%[3]d"
      NEKO_WEBRTC_NAT1TO1: 127.0.0.1
      NEKO_WEBRTC_ICESERVERS_FRONTEND: "[]"
      NEKO_WEBRTC_ICESERVERS_BACKEND: "[]"
      NEKO_MEMBER_PROVIDER: multiuser
      NEKO_MEMBER_MULTIUSER_ADMIN_PASSWORD: "${NEKO_ADMIN_PW}"
      NEKO_MEMBER_MULTIUSER_USER_PASSWORD: "${NEKO_USER_PW}"
  cdp-proxy:
    image: alpine/socat:1.8.0.3
    restart: unless-stopped
    network_mode: "service:neko"
    command: tcp-listen:9223,fork,reuseaddr tcp:127.0.0.1:%[6]d
    depends_on: [neko]
volumes:
  chromium-profile:
networks:
  default:
    ipam:
      config:
        - subnet: %[7]s
`, BrowserImage, b.WebPort, b.RTCPort, browserGateway, browserCDPPort, browserCDPPort, browserSubnet)
}

// browserSetupScript is the bash script (stdin of `bash -s` in the VM) that prepares and starts the
// service: Node and Playwright MCP, the Neko files with the three overrides, compose up, and the
// MCP registration. It is idempotent.
func browserSetupScript(b store.Browser) string {
	// The user password is not used by the app; it only has to differ from the admin password.
	userPW := "u" + b.Password
	return fmt.Sprintf(`set -e
D="$HOME/%[1]s"; mkdir -p "$D" "$D/downloads"; chmod 777 "$D/downloads"; cd "$D"
IMG=%[2]s
# Node for Playwright MCP (the base VM has none)
if ! command -v node >/dev/null 2>&1 || [ "$(node -p 'process.versions.node.split(".")[0]')" -lt 20 ]; then
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y nodejs npm >/dev/null
fi
playwright-mcp --version 2>/dev/null | grep -q '%[3]s' || sudo npm install -g @playwright/mcp@%[3]s >/dev/null 2>&1
# The image: pull once, then derive the overrides from the files inside it
docker image inspect "$IMG" >/dev/null 2>&1 || docker pull -q "$IMG" >/dev/null
docker run --rm --entrypoint cat "$IMG" /etc/neko/supervisord/chromium.conf | sed 's/--bwsi/--remote-debugging-port=9222/' > supervisord.conf
grep -q -- '--remote-debugging-port=9222' supervisord.conf || { echo "unexpected chromium.conf in the Neko image (no --bwsi)"; exit 1; }
docker run --rm --entrypoint cat "$IMG" /etc/chromium/policies/managed/policies.json | sed -E 's/("DeveloperToolsAvailability"[[:space:]]*:[[:space:]]*)2/\1 1/; s/("DefaultCookiesSetting"[[:space:]]*:[[:space:]]*)4/\1 1/; s/("DownloadRestrictions"[[:space:]]*:[[:space:]]*)3/\1 0/' > policies.json
grep -Eq '"DeveloperToolsAvailability"[[:space:]]*:[[:space:]]*1' policies.json || { echo "unexpected policies.json in the Neko image (DeveloperToolsAvailability)"; exit 1; }
umask 077
printf 'NEKO_ADMIN_PW=%%s\nNEKO_USER_PW=%%s\n' '%[4]s' '%[5]s' > .env
cat > compose.yaml <<'YAML'
%[6]sYAML
docker compose up -d --remove-orphans
# Cookies must survive a restart: the image's profile stores them for the session only ("cookies":4).
docker compose stop neko >/dev/null
docker run --rm -u 0 -v bergfried-browser_chromium-profile:/p --entrypoint sh "$IMG" -c 'f=/p/Default/Preferences; [ -f "$f" ] && sed -i "s/\"cookies\":4/\"cookies\":1/" "$f"; true'
docker compose start neko >/dev/null
# The proxy shares neko's network namespace, which is recreated when neko restarts: restart the proxy too, or it keeps listening in the old one.
docker compose restart cdp-proxy >/dev/null
for i in $(seq 1 90); do
  curl -fsS -o /dev/null "http://127.0.0.1:%[7]d/" && curl -fsS -o /dev/null "http://%[8]s:%[9]d/json/version" && break
  sleep 1
done
curl -fsS -o /dev/null "http://%[8]s:%[9]d/json/version" || { echo "the browser did not come up (docker compose logs in $D)"; exit 1; }
# MCP for Claude: Playwright attaches to the visible Chromium (CDP only on the compose bridge)
export PATH="$HOME/.local/bin:$PATH"
if command -v claude >/dev/null 2>&1; then
  claude mcp remove browser --scope user >/dev/null 2>&1 || true
  claude mcp add --transport stdio --scope user browser -- playwright-mcp --cdp-endpoint "http://%[8]s:%[9]d"
fi
echo browser-ok`, browserDir, BrowserImage, PlaywrightMCPVersion, b.Password, userPW, browserCompose(b), b.WebPort, browserGateway, browserCDPPort)
}

// browserStopScript stops the containers (the profile volume stays) and unregisters the MCP server.
func browserStopScript() string {
	return fmt.Sprintf(`export PATH="$HOME/.local/bin:$PATH"
command -v claude >/dev/null 2>&1 && claude mcp remove browser --scope user >/dev/null 2>&1 || true
[ -f "$HOME/%s/compose.yaml" ] && (cd "$HOME/%s" && docker compose down >/dev/null 2>&1) || true`, browserDir, browserDir)
}

// browserResetScript deletes the browser profile volume (cookies, logins).
func browserResetScript() string {
	return `docker volume rm bergfried-browser_chromium-profile >/dev/null 2>&1 || true`
}
