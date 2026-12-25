package sandbox

import (
	"net"
	"os/exec"
	"strings"
	"testing"

	"github.com/DevertNet/bergfried/daemon/internal/store"
)

func testBrowser() store.Browser {
	return store.Browser{Sandbox: "t", Enabled: true, WebPort: 43010, CDPPort: 43510, Password: "Abcdefgh23456789ABCDEFGH"}
}

func TestBrowserUnitsExposure(t *testing.T) {
	u := browserUnitFiles(testBrowser())
	// noVNC is the only listener the Mac gets (loopback, per-sandbox port); x11vnc has no TCP port.
	if v := u["bergfried-browser-novnc"]; !strings.Contains(v, "127.0.0.1:43010") || strings.Contains(v, "0.0.0.0") {
		t.Errorf("noVNC must listen on loopback only:\n%s", v)
	}
	vnc := u["bergfried-browser-vnc"]
	if !strings.Contains(vnc, "-rfbport 0") || !strings.Contains(vnc, "-unixsock") || !strings.Contains(vnc, "-rfbauth") {
		t.Errorf("x11vnc must use a socket and a password file:\n%s", vnc)
	}
	if strings.Contains(vnc, "-nopw") {
		t.Error("x11vnc must not run without a password")
	}
	if !strings.Contains(u["bergfried-browser-xvfb"], "-nolisten tcp") {
		t.Error("Xvfb must not listen on TCP")
	}
	if !strings.Contains(u["bergfried-browser-novnc"], "--web __HOME__/.bergfried-browser/web ") {
		t.Error("noVNC must serve the page with the paste script")
	}
	if c := u["bergfried-browser-chromium"]; !strings.Contains(c, "--remote-debugging-port=43510") || !strings.Contains(c, "--user-data-dir=") {
		t.Errorf("chromium needs the guarded CDP port and a profile:\n%s", c)
	}
	for name := range u {
		found := false
		for _, n := range browserUnits {
			found = found || n == name
		}
		if !found {
			t.Errorf("unit %s missing in browserUnits", name)
		}
	}
}

func TestBrowserSetupScript(t *testing.T) {
	b := testBrowser()
	s := browserSetupScript(b)
	for _, want := range []string{
		"@playwright/mcp@" + PlaywrightMCPVersion,
		`--cdp-endpoint "http://127.0.0.1:43510"`,
		"x11vnc -storepasswd 'Abcdefgh'", // VNC uses the first 8 characters
		"systemctl enable",
		"umask 077", // the password file is private
		"bergfried-browser-chromium.service",
		`{"PasswordManagerEnabled": false}`,
		"/etc/chromium/policies/managed/bergfried.json",
		`<script type="module" src="bergfried-paste.js">`,
		browserPasteJS + "PASTEJS\n", // the heredoc ends right after the script
		browserClipboardSh + "CLIPSH\n",
		"chromium xclip; do",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("setup script lacks %q", want)
		}
	}
	if strings.Contains(s, b.Password) {
		t.Error("the full password must not be written into the VM (only the 8 characters VNC uses)")
	}
	if strings.Contains(s, "%!") {
		t.Errorf("format error in the script:\n%s", s)
	}
}

func TestBrowserInfo(t *testing.T) {
	if bi := browserInfo(store.Browser{}); bi.Enabled || bi.URL != "" {
		t.Errorf("disabled browser must not show a URL: %+v", bi)
	}
	b := testBrowser()
	if bi := browserInfo(b); !bi.Enabled || bi.URL != "http://127.0.0.1:43010/vnc.html?autoconnect=1&resize=scale&password=Abcdefgh" {
		t.Errorf("unexpected info: %+v", bi)
	}
	b.Enabled = false
	if bi := browserInfo(b); bi.URL != "" {
		t.Error("a stopped browser must not show a URL")
	}
}

func TestBrowserPort(t *testing.T) {
	p1, err := browserPort("alpha", browserWebFirst, browserWebLast, nil)
	if err != nil || p1 < browserWebFirst || p1 > browserWebLast {
		t.Fatalf("port %d err %v", p1, err)
	}
	p2, err := browserPort("alpha", browserWebFirst, browserWebLast, map[int]bool{p1: true})
	if err != nil || p2 == p1 {
		t.Fatalf("taken port reused: %d %d %v", p1, p2, err)
	}
}

func TestNewBrowserPassword(t *testing.T) {
	a, _ := newBrowserPassword()
	b, _ := newBrowserPassword()
	if len(a) != 24 || a == b {
		t.Errorf("weak or repeated password: %q %q", a, b)
	}
	if vncPassword(a) != a[:8] || vncPassword("abc") != "abc" {
		t.Error("vncPassword truncation")
	}
}

// The CDP guard: while the daemon holds the port, nothing else can listen on it (so Lima cannot forward it).
func TestHoldPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback")
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err := holdPort(port); err != nil {
		t.Fatal(err)
	}
	if portFree(port) {
		t.Error("a held port must not be free")
	}
	if c, err := net.Dial("tcp", l.Addr().String()); err != nil {
		t.Errorf("the guard must accept connections: %v", err)
	} else {
		c.Close()
	}
	releasePort(port)
	if !portFree(port) {
		t.Error("a released port must be free again")
	}
}

func TestBrowserScriptsParse(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	for name, s := range map[string]string{"setup": browserSetupScript(testBrowser()), "cleanup": browserCleanupScript(), "stop": browserStopScript(), "reset": browserResetScript()} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s script does not parse: %v: %s", name, err, out)
		}
	}
}
