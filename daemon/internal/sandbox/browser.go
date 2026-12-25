package sandbox

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"hash/fnv"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/store"
)

// The browser service: a visible Chromium on a virtual display (Xvfb) in the sandbox VM, shown on
// the Mac through noVNC (VNC over WebSocket) on the loopback. The assistant drives the same
// Chromium through the Chrome DevTools Protocol (CDP) with Playwright MCP inside the VM. See
// docs/design/browser.md and docs/SECURITY.md ("Browser"). An earlier version used Neko (WebRTC);
// "Start browser" removes its containers and image.
const (
	browserWebFirst = 43000 // noVNC web page on the Mac (127.0.0.1), one per sandbox
	browserWebLast  = 43499
	// CDP listens on 127.0.0.1 in the VM, and Lima forwards such ports to the Mac. The daemon therefore
	// occupies the same port on the Mac (holdPort) so the forward cannot be created and no local process can reach CDP.
	browserCDPFirst = 43500
	browserCDPLast  = 43999

	browserDisplay = ":99"
	browserVNCSock = "/tmp/bergfried-browser-vnc.sock" // x11vnc has no TCP port: noVNC reaches it through this socket

	// PlaywrightMCPVersion is the pinned @playwright/mcp release (needs Node 20, Debian 13 has it).
	PlaywrightMCPVersion = "0.0.86"

	browserDir = ".bergfried-browser"
)

// browserPasteJS is added to the noVNC page: ⌘V pastes the Mac's clipboard into the remote browser.
//
//go:embed browser_paste.js
var browserPasteJS string

// browserClipboardSh makes Chromium see what x11vnc put into the clipboard.
//
//go:embed browser_clipboard.sh
var browserClipboardSh string

// browserPolicy are the managed Chromium policies: no offer to save passwords (the assistant could read them).
const browserPolicy = `{"PasswordManagerEnabled": false}`

// BrowserInfo is what the API shows about a sandbox's browser.
type BrowserInfo struct {
	Enabled bool
	Running bool
	URL     string // login URL for the desktop app (loopback), empty unless enabled
}

const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// newBrowserPassword returns a random alphanumeric password. VNC authentication only uses the
// first 8 characters (vncPassword), so every character carries entropy.
func newBrowserPassword() (string, error) {
	out := make([]byte, 24)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(passwordAlphabet))))
		if err != nil {
			return "", err
		}
		out[i] = passwordAlphabet[n.Int64()]
	}
	return string(out), nil
}

// vncPassword is the part of the password that VNC authentication uses (the protocol truncates at 8).
func vncPassword(pw string) string {
	if len(pw) > 8 {
		return pw[:8]
	}
	return pw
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

// held are the Mac ports the daemon occupies so that Lima cannot forward a VM's CDP port to them.
var (
	heldMu sync.Mutex
	held   = map[int]net.Listener{}
)

// holdPort occupies 127.0.0.1:port on the Mac (accepts and closes at once). It retries for a few
// seconds because Lima may still be releasing a forward of the same number (for example from the Neko version).
func holdPort(port int) error {
	heldMu.Lock()
	defer heldMu.Unlock()
	if _, ok := held[port]; ok {
		return nil
	}
	var err error
	for i := 0; i < 20; i++ {
		var l net.Listener
		if l, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			held[port] = l
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					c.Close()
				}
			}()
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("the local port %d (browser DevTools guard) is in use: %w", port, err)
}

func releasePort(port int) {
	heldMu.Lock()
	defer heldMu.Unlock()
	if l, ok := held[port]; ok {
		l.Close()
		delete(held, port)
	}
}

// HoldBrowserPorts occupies the CDP guard ports of all enabled browsers (daemon start).
func (m *Manager) HoldBrowserPorts() {
	all, err := m.S.ListBrowsers()
	if err != nil {
		return
	}
	for _, b := range all {
		if b.Enabled && b.CDPPort != 0 {
			if err := holdPort(b.CDPPort); err != nil {
				m.audit("browser.guard_failed", b.Sandbox, "", err.Error())
			}
		}
	}
}

// ensureBrowser returns the sandbox's browser row with ports and password assigned.
func (m *Manager) ensureBrowser(sandbox string) (store.Browser, error) {
	b, err := m.S.GetBrowser(sandbox)
	if err != nil {
		return b, err
	}
	if b.WebPort != 0 && b.CDPPort != 0 && b.Password != "" && len(b.Password) != 32 {
		return b, nil
	}
	all, err := m.S.ListBrowsers()
	if err != nil {
		return b, err
	}
	taken := map[int]bool{}
	for _, o := range all {
		if o.Sandbox != sandbox {
			taken[o.WebPort], taken[o.CDPPort] = true, true
		}
	}
	if b.WebPort == 0 {
		if b.WebPort, err = browserPort(sandbox, browserWebFirst, browserWebLast, taken); err != nil {
			return b, err
		}
	}
	// Rows of the Neko version hold a port of the same range (WebRTC): it is reused as the CDP port.
	if b.CDPPort == 0 {
		if b.CDPPort, err = browserPort(sandbox, browserCDPFirst, browserCDPLast, taken); err != nil {
			return b, err
		}
	}
	// A 32-character password is from the Neko version (hex, first 8 characters only 32 bits): replace it.
	if b.Password == "" || len(b.Password) == 32 {
		if b.Password, err = newBrowserPassword(); err != nil {
			return b, err
		}
	}
	return b, m.S.SaveBrowser(b)
}

// BrowserStart installs (if needed) and starts the browser service of the sandbox and registers
// Playwright MCP for Claude.
func (m *Manager) BrowserStart(ctx context.Context, sandbox string) error {
	s, err := m.S.GetSandbox(sandbox)
	if err != nil {
		return err
	}
	b, err := m.ensureBrowser(sandbox)
	if err != nil {
		return err
	}
	// The hint text for the assistants (it names the browser and the download folder) is rewritten at every VM start; do it here too so
	// the browser does not have to wait for the next start.
	if err := m.InstallHelpers(ctx, s.VM, sandbox, s.OpenCode); err != nil {
		return err
	}
	if err := m.runBrowser(ctx, s.VM, b); err != nil {
		return err
	}
	b.Enabled = true
	if err := m.S.SaveBrowser(b); err != nil {
		return err
	}
	m.audit("browser.start", sandbox, "", fmt.Sprintf("web=%d cdp=%d", b.WebPort, b.CDPPort))
	return nil
}

func (m *Manager) runBrowser(ctx context.Context, vm string, b store.Browser) error {
	progress(ctx, "Starting the browser (first start installs packages)")
	ictx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	// Remove the Neko version first (it frees the old ports); then guard the CDP port, then start.
	if out, err := m.L.ShellStdin(ictx, vm, strings.NewReader(browserCleanupScript()), "bash", "-s"); err != nil {
		return fmt.Errorf("browser service: %w: %s", err, tail(string(out), 600))
	}
	if err := holdPort(b.CDPPort); err != nil {
		return err
	}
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
	releasePort(b.CDPPort)
	m.audit("browser.stop", sandbox, "", "")
	return nil
}

// BrowserReset stops the service and deletes the browser profile (cookies, logins) and downloads.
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
	releasePort(b.CDPPort)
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
	return BrowserInfo{Enabled: true, URL: fmt.Sprintf("http://127.0.0.1:%d/vnc.html?autoconnect=1&resize=scale&password=%s", b.WebPort, vncPassword(b.Password))}
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}

var browserUnits = []string{"bergfried-browser-xvfb", "bergfried-browser-openbox", "bergfried-browser-vnc", "bergfried-browser-clipboard", "bergfried-browser-novnc", "bergfried-browser-chromium"}

// browserUnitFiles renders the systemd units. They run as the VM user, order themselves behind the
// display and are enabled, so the browser also returns after a VM start even before the daemon asks.
func browserUnitFiles(b store.Browser) map[string]string {
	svc := func(desc, requires, env, exec string) string {
		req := ""
		if requires != "" {
			req = fmt.Sprintf("Requires=%[1]s.service\nAfter=%[1]s.service\n", requires)
		}
		return fmt.Sprintf("[Unit]\nDescription=Bergfried browser: %s\n%s[Service]\nUser=__USER__\nEnvironment=HOME=__HOME__ DISPLAY=%s%s\nExecStart=%s\nRestart=always\nRestartSec=2\n[Install]\nWantedBy=multi-user.target\n", desc, req, browserDisplay, env, exec)
	}
	return map[string]string{
		"bergfried-browser-xvfb":    svc("virtual display", "", "", "/usr/bin/Xvfb "+browserDisplay+" -screen 0 1280x800x24 -nolisten tcp"),
		"bergfried-browser-openbox": svc("window manager", "bergfried-browser-xvfb", "", "/usr/bin/openbox"),
		// No TCP port: noVNC reaches x11vnc through a socket in /tmp (an open VNC port would be forwarded to the Mac by Lima).
		"bergfried-browser-vnc": svc("VNC server (socket only)", "bergfried-browser-xvfb", "",
			fmt.Sprintf("/usr/bin/x11vnc -display %s -rfbport 0 -unixsock %s -rfbauth __HOME__/%s/vncpass -forever -shared -noxdamage", browserDisplay, browserVNCSock, browserDir)),
		"bergfried-browser-clipboard": svc("clipboard", "bergfried-browser-xvfb", "",
			fmt.Sprintf("/bin/sh __HOME__/%s/clipboard.sh", browserDir)),
		"bergfried-browser-novnc": svc("noVNC web page", "bergfried-browser-vnc", "",
			fmt.Sprintf("/usr/bin/websockify --web __HOME__/%s/web --unix-target=%s 127.0.0.1:%d", browserDir, browserVNCSock, b.WebPort)),
		"bergfried-browser-chromium": svc("Chromium", "bergfried-browser-openbox", "",
			fmt.Sprintf("/usr/bin/chromium --user-data-dir=__HOME__/%s/profile --no-first-run --no-default-browser-check --disable-dev-shm-usage --window-position=0,0 --window-size=1280,800 --start-maximized --remote-debugging-port=%d", browserDir, b.CDPPort)),
	}
}

// browserCleanupScript removes the Neko version (containers, volume, images) if it is there.
func browserCleanupScript() string {
	return fmt.Sprintf(`D="$HOME/%s"
if [ -f "$D/compose.yaml" ]; then
  (cd "$D" && docker compose down >/dev/null 2>&1) || true
  docker volume rm bergfried-browser_chromium-profile >/dev/null 2>&1 || true
  docker rmi ghcr.io/m1k1o/neko/chromium:3.2.0 alpine/socat:1.8.0.3 >/dev/null 2>&1 || true
  rm -rf "$D/compose.yaml" "$D/supervisord.conf" "$D/policies.json" "$D/.env" "$D/downloads"
fi
true`, browserDir)
}

// browserSetupScript is the bash script (stdin of `bash -s` in the VM) that installs the packages,
// writes and starts the units and registers Playwright MCP for Claude. It is idempotent.
func browserSetupScript(b store.Browser) string {
	var units strings.Builder
	for _, name := range browserUnits {
		u := browserUnitFiles(b)[name]
		fmt.Fprintf(&units, "sudo tee /etc/systemd/system/%[1]s.service >/dev/null <<'UNIT'\n%[2]sUNIT\nsudo sed -i \"s#__USER__#$(id -un)#; s#__HOME__#$HOME#g\" /etc/systemd/system/%[1]s.service\n", name, u)
	}
	return fmt.Sprintf(`set -e
D="$HOME/%[1]s"; mkdir -p "$D" "$HOME/Downloads"
need=""
for p in xvfb x11vnc novnc websockify openbox chromium xclip; do dpkg -s "$p" >/dev/null 2>&1 || need="$need $p"; done
if ! command -v node >/dev/null 2>&1 || [ "$(node -p 'process.versions.node.split(".")[0]')" -lt 20 ]; then need="$need nodejs npm"; fi
if [ -n "$need" ]; then sudo apt-get update -qq >/dev/null; sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq $need >/dev/null; fi
playwright-mcp --version 2>/dev/null | grep -q '%[2]s' || sudo npm install -g @playwright/mcp@%[2]s >/dev/null 2>&1
umask 077
x11vnc -storepasswd '%[3]s' "$D/vncpass" >/dev/null 2>&1
# noVNC page: the Debian files (links) plus the paste script
rm -rf "$D/web"; mkdir "$D/web"
ln -s /usr/share/novnc/* "$D/web/"
rm "$D/web/vnc.html"
sed 's#</body>#<script type="module" src="bergfried-paste.js"></script></body>#' /usr/share/novnc/vnc.html > "$D/web/vnc.html"
cat > "$D/web/bergfried-paste.js" <<'PASTEJS'
%[8]sPASTEJS
cat > "$D/clipboard.sh" <<'CLIPSH'
%[10]sCLIPSH
sudo mkdir -p /etc/chromium/policies/managed
echo '%[9]s' | sudo tee /etc/chromium/policies/managed/bergfried.json >/dev/null
sudo chmod 755 /etc/chromium /etc/chromium/policies /etc/chromium/policies/managed
sudo chmod 644 /etc/chromium/policies/managed/bergfried.json
%[4]ssudo systemctl daemon-reload
sudo systemctl enable %[5]s >/dev/null 2>&1
sudo systemctl restart %[5]s
for i in $(seq 1 60); do
  curl -fsS -o /dev/null "http://127.0.0.1:%[6]d/vnc.html" && curl -fsS -o /dev/null "http://127.0.0.1:%[7]d/json/version" && break
  sleep 1
done
curl -fsS -o /dev/null "http://127.0.0.1:%[7]d/json/version" || { echo "the browser did not come up (journalctl -u bergfried-browser-chromium)"; exit 1; }
# MCP for Claude: Playwright attaches to the visible Chromium over CDP (guarded on the Mac, see docs/SECURITY.md)
export PATH="$HOME/.local/bin:$PATH"
if command -v claude >/dev/null 2>&1; then
  claude mcp remove browser --scope user >/dev/null 2>&1 || true
  claude mcp add --transport stdio --scope user browser -- playwright-mcp --cdp-endpoint "http://127.0.0.1:%[7]d"
fi
echo browser-ok`, browserDir, PlaywrightMCPVersion, vncPassword(b.Password), units.String(), strings.Join(browserUnits, " "), b.WebPort, b.CDPPort, browserPasteJS, browserPolicy, browserClipboardSh)
}

// browserStopScript stops and disables the units and unregisters the MCP server (the profile stays).
func browserStopScript() string {
	return fmt.Sprintf(`export PATH="$HOME/.local/bin:$PATH"
command -v claude >/dev/null 2>&1 && claude mcp remove browser --scope user >/dev/null 2>&1 || true
sudo systemctl disable --now %s >/dev/null 2>&1 || true`, strings.Join(browserUnits, " "))
}

// browserResetScript deletes the browser profile (cookies, logins).
func browserResetScript() string {
	return fmt.Sprintf(`rm -rf "$HOME/%s/profile"`, browserDir)
}
