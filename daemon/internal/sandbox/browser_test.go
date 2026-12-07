package sandbox

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/DevertNet/bergfried/daemon/internal/store"
)

func testBrowser() store.Browser {
	return store.Browser{Sandbox: "t", Enabled: true, WebPort: 43010, RTCPort: 43510, Password: "pw0123456789abcdef"}
}

func TestBrowserComposeExposure(t *testing.T) {
	c := browserCompose(testBrowser())
	// Web UI and WebRTC only on loopback, CDP only on the bridge gateway: never on 0.0.0.0 or the LAN.
	for _, want := range []string{
		`"127.0.0.1:43010:8080"`,
		`"127.0.0.1:43510:43510/udp"`,
		`"127.0.0.1:43510:43510/tcp"`,
		`"172.29.200.1:9222:9223"`,
		"subnet: 172.29.200.0/24",
		BrowserImage,
		"./downloads:/home/neko/Downloads",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("compose lacks %s:\n%s", want, c)
		}
	}
	for _, line := range strings.Split(c, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, `- "`) && strings.Contains(l, ":") && !strings.HasPrefix(l, `- "127.0.0.1:`) && !strings.HasPrefix(l, `- "172.29.200.1:`) && strings.Count(l, ":") >= 2 {
			t.Errorf("published port without a bind address: %s", l)
		}
	}
	if strings.Contains(c, "pw0123456789abcdef") {
		t.Error("the password must not be in the compose file (it is in .env)")
	}
}

func TestBrowserSetupScript(t *testing.T) {
	s := browserSetupScript(testBrowser())
	for _, want := range []string{
		"--bwsi",                       // removed from the image's chromium.conf
		"--remote-debugging-port=9222", // CDP port
		"DeveloperToolsAvailability",   // policy override
		"@playwright/mcp@" + PlaywrightMCPVersion,
		`--cdp-endpoint "http://172.29.200.1:9222"`,
		"DownloadRestrictions", // the image blocks every download by policy
		"docker compose up -d",
		"docker compose restart cdp-proxy", // new network namespace after neko restarts
		"umask 077",                        // .env with the passwords is private
	} {
		if !strings.Contains(s, want) {
			t.Errorf("setup script lacks %q", want)
		}
	}
	if strings.Contains(s, "0.0.0.0") {
		t.Error("nothing may listen on 0.0.0.0")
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
	if bi := browserInfo(b); !bi.Enabled || bi.URL != "http://127.0.0.1:43010/?usr=admin&pwd=pw0123456789abcdef" {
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
	if len(a) != 32 || a == b {
		t.Errorf("weak or repeated password: %q %q", a, b)
	}
}

func TestBrowserScriptsParse(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	for name, s := range map[string]string{"setup": browserSetupScript(testBrowser()), "stop": browserStopScript(), "reset": browserResetScript()} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s script does not parse: %v: %s", name, err, out)
		}
	}
}
