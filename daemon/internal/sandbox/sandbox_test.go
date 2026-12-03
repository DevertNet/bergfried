package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/lima"
	"github.com/DevertNet/bergfried/daemon/internal/skills"
	"github.com/DevertNet/bergfried/daemon/internal/store"
)

func TestValidName(t *testing.T) {
	for _, ok := range []string{"shop", "a", "my-app-2"} {
		if ValidName(ok) != nil {
			t.Fatal(ok)
		}
	}
	for _, bad := range []string{"", "Shop", "1a", "a b", "a;rm -rf", "a'b", "../x", strings.Repeat("a", 40)} {
		if ValidName(bad) == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}

func TestClaudeCmd(t *testing.T) {
	c := claudeCmd("shop", "api", "work/api")
	if !strings.Contains(c, "COMPOSE_PROJECT_NAME=shop-api") || !strings.Contains(c, "BERGFRIED_FOLDER=shop/work/api") || !strings.Contains(c, "--remote-control 'shop/api'") || !strings.Contains(c, `cd "$HOME/work/api"`) {
		t.Fatal(c)
	}
	if strings.Contains(c, ".opencode/bin/opencode") {
		t.Fatalf("OpenCode is a sandbox-level service and must not run per worktree: %s", c)
	}
}

func TestLoginCommand(t *testing.T) {
	for in, want := range map[string]string{"": "claude", "claude": "claude", "opencode": ".opencode/bin/opencode"} {
		got, err := LoginCommand(in)
		if err != nil || !strings.Contains(got, want) {
			t.Fatalf("%q: %v %v", in, got, err)
		}
	}
	if _, err := LoginCommand("codex"); err == nil {
		t.Fatal("unknown runtime must be rejected")
	}
}

func TestOpenCodeInstallScript(t *testing.T) {
	s := openCodeInstallScript()
	for _, want := range []string{
		"set -Eeuo pipefail",
		`FAILED at line $LINENO`,
		"/tmp/opencode-install.log",
		"sudo chown -R",
		"https://opencode.ai/v2/install",
		`bash "$SCRIPT"`,
		"opencode in PATH",
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		`"$OC" --version`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("%q missing in\n%s", want, s)
		}
	}
	if strings.Contains(s, "--version 2.2.6") {
		t.Fatal("the installer must use the latest version")
	}
	c := openCodeCheckScript()
	if !strings.Contains(c, `[ "$major" -ge 2 ]`) || !strings.Contains(c, "echo yes") {
		t.Fatalf("bad check script:\n%s", c)
	}
}

func TestErrUnpushed(t *testing.T) {
	var err error = ErrUnpushed{Report: "x"}
	if !strings.Contains(err.Error(), "--force") {
		t.Fatal("hint about --force is missing")
	}
	_ = context.Background()
}

func TestSandboxNamesAndBaseProtection(t *testing.T) {
	if VMName("shop") != "bergfried-shop" {
		t.Fatal(VMName("shop"))
	}
	for _, ok := range []string{"shop", "a", "my-app-2", "x23456789012345678901234"} {
		if ValidSandboxName(ok) != nil {
			t.Fatalf("%q must be valid", ok)
		}
	}
	for _, bad := range []string{"base", "base-aa94f061", "x234567890123456789012345", "Shop", "a b", ""} {
		if ValidSandboxName(bad) == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	for _, yes := range []string{"bergfried-base-aa94f061", "bergfried-base-v3"} {
		if !baseVMRe.MatchString(yes) {
			t.Fatalf("%s is a base VM", yes)
		}
	}
	for _, no := range []string{"bergfried-base-foo", "bergfried-shop", "bf-base-aa94f061", "bergfried-base-aa94f06", "bergfried-base-aa94f061x"} {
		if baseVMRe.MatchString(no) {
			t.Fatalf("%s must never be deleted as a base", no)
		}
	}
}

type shellFake struct {
	out   string
	calls []string
	stdin []string
	fail  string // commands containing this text fail
}

func (f *shellFake) Run(_ context.Context, a ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(a, " "))
	if f.fail != "" && strings.Contains(strings.Join(a, " "), f.fail) {
		return nil, errors.New("fake failure: " + f.fail)
	}
	return []byte(f.out), nil
}

func (f *shellFake) RunStdin(_ context.Context, in io.Reader, a ...string) ([]byte, error) {
	b, _ := io.ReadAll(in)
	f.calls = append(f.calls, strings.Join(a, " "))
	f.stdin = append(f.stdin, string(b))
	return []byte(f.out), nil
}

func mgr(t *testing.T, out string) (*Manager, *shellFake) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddSandbox(store.Sandbox{Name: "shop", VM: "bergfried-shop", TemplateVersion: 3, Created: time.Now()})
	_ = st.AddWorktree(store.Worktree{Sandbox: "shop", Name: "api", Path: "~/work/api", ComposeProject: "shop-api", Created: time.Now()})
	_ = st.AddWorktree(store.Worktree{Sandbox: "shop", Name: "main", Path: "~/work/main", ComposeProject: "shop-main", Claude: true, Created: time.Now()})
	f := &shellFake{out: out}
	return &Manager{L: lima.Client{R: f}, S: st, Actor: "t"}, f
}

func TestClaudeRemoveKeepsFolder(t *testing.T) {
	m, f := mgr(t, "")
	if err := m.ClaudeRemove(context.Background(), "shop", "work/api"); err != nil {
		t.Fatal(err)
	}
	if wts, _ := m.S.ListWorktrees("shop"); len(wts) != 1 {
		t.Fatalf("%+v", wts)
	}
	joined := strings.Join(f.calls, "\n")
	if !strings.Contains(joined, "kill-window") {
		t.Fatal("Claude window must be stopped")
	}
	if strings.Contains(joined, "worktree remove") || strings.Contains(joined, "rm -rf") {
		t.Fatalf("the folder must not be deleted: %s", joined)
	}
	if err := m.ClaudeRemove(context.Background(), "shop", "work/nope"); err == nil {
		t.Fatal("unknown folder must fail")
	}
}

func TestGuidanceMentionsToolsAndOutDir(t *testing.T) {
	g := guidance("/Users/x/.bergfried/sandboxes/shop/shared/out")
	for _, want := range []string{"list_files", "search_files", "request_file", "request_folder", "request_ssh", "release_ssh", "task_id", "once per task", "Prefer `request_folder`", "mein Computer", "/shared/out", "chromium --headless", "github_create_pr", "git lfs", "sudo apt-get install", "--dump-dom", "--screenshot", "propose_skill_change", "~/.claude/skills", "without restarting the assistant", "within a few seconds", "Never say \"I have no access"} {
		if !strings.Contains(strings.ToLower(g), strings.ToLower(want)) {
			t.Fatalf("guidance text does not contain %q:\n%s", want, g)
		}
	}
}

type stdinRec struct {
	args  [][]string
	stdin []string
}

func (r *stdinRec) Run(_ context.Context, args ...string) ([]byte, error) {
	r.args = append(r.args, args)
	return nil, nil
}
func (r *stdinRec) RunStdin(_ context.Context, in io.Reader, args ...string) ([]byte, error) {
	b, _ := io.ReadAll(in)
	r.args = append(r.args, args)
	r.stdin = append(r.stdin, string(b))
	return nil, nil
}

func TestInstallGitTokenUsesStdinNotArgs(t *testing.T) {
	const tok = "github_pat_11ABCDEFG0abcdefghijklmnop"
	rec := &stdinRec{}
	m := &Manager{L: lima.Client{R: rec}}
	if err := m.InstallGitToken(context.Background(), "bergfried-shop", " "+tok+"\n"); err != nil {
		t.Fatal(err)
	}
	if len(rec.stdin) != 1 || rec.stdin[0] != "https://x-access-token:"+tok+"@github.com\n" {
		t.Fatalf("stdin: %q", rec.stdin)
	}
	all := strings.Join(rec.args[0], " ")
	if strings.Contains(all, tok) {
		t.Fatalf("token on the command line: %s", all)
	}
	for _, want := range []string{"umask 077", "chmod 600 ~/.git-credentials", "credential.helper store"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q fehlt: %s", want, all)
		}
	}
}

func TestGuidanceGitHubUsesGrantsAndNoStandingToken(t *testing.T) {
	g := guidance("/out")
	for _, want := range []string{"request_git_access", "release_git_access", "github_merge_pr", "github_create_pr", "no standing token", "never print or store one"} {
		if !strings.Contains(g, want) {
			t.Errorf("guidance misses %q", want)
		}
	}
	// the old token recipes must be gone: the assistant must not look for a token or call gh with one
	for _, bad := range []string{"request_git_push", "gh auth login", "sed -E 's#https://x-access-token", "Authorization: Bearer $("} {
		if strings.Contains(g, bad) {
			t.Errorf("guidance still contains %q", bad)
		}
	}
}

func TestHelperScriptConfiguresTheCredentialHelper(t *testing.T) {
	for _, want := range []string{"credential.https://github.com.helper", "bergfried-mcp git-credential", "useHttpPath"} {
		if !strings.Contains(helperScript("x", "Claude", "shop"), want) {
			t.Errorf("setup script misses %q", want)
		}
	}
}

// The ssh wrapper must use SSH_ASKPASS_REQUIRE=force ("prefer" needs DISPLAY, checked with OpenSSH 10.0), and scp/sftp must be pointed at it
// with -S because they start /usr/bin/ssh by absolute path.
func TestHelperScriptInstallsTheSSHPasswordWrappers(t *testing.T) {
	sc := helperScript("x", "Claude", "shop")
	for _, want := range []string{
		"/usr/local/bin/bergfried-ssh-askpass", "bergfried-mcp ssh-askpass", "SSH_ASKPASS_REQUIRE=force", "exec /usr/bin/ssh",
		"/usr/local/bin/scp", "exec /usr/bin/scp -S /usr/local/bin/ssh", "/usr/local/bin/sftp", "exec /usr/bin/sftp -S /usr/local/bin/ssh",
	} {
		if !strings.Contains(sc, want) {
			t.Errorf("setup script misses %q", want)
		}
	}
	if strings.Contains(sc, "SSH_ASKPASS_REQUIRE=prefer") {
		t.Error("prefer does not work without DISPLAY")
	}
}

func TestMigrateHomeRenamesAndLeavesSymlink(t *testing.T) {
	home := t.TempDir()
	if err := MigrateHome(home); err != nil { // nothing there: no error, nothing created
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, "sandboxes")); err == nil {
		t.Fatal("without the old folder nothing may be created")
	}
	if err := os.MkdirAll(filepath.Join(home, "sessions", "shop", "shared", "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, "sessions", "shop", "shared", "out", "x.txt"), []byte("hi"), 0o600)
	if err := MigrateHome(home); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(home, "sandboxes", "shop", "shared", "out", "x.txt")); err != nil || string(b) != "hi" {
		t.Fatal(string(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(home, "sessions", "shop", "shared", "out", "x.txt")); err != nil || string(b) != "hi" {
		t.Fatalf("old path (Lima mounts) must keep working: %v", err)
	}
	if fi, _ := os.Lstat(filepath.Join(home, "sessions")); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("old name must be a symlink")
	}
	if err := MigrateHome(home); err != nil { // idempotent
		t.Fatal(err)
	}
	// both real folders: do not guess
	h2 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(h2, "sessions"), 0o700)
	_ = os.MkdirAll(filepath.Join(h2, "sandboxes"), 0o700)
	if err := MigrateHome(h2); err == nil {
		t.Fatal("both present: error expected")
	}
}

func TestOpenCodePortIsStableAndInRange(t *testing.T) {
	a, err := openCodePort("shop")
	if err != nil {
		t.Fatal(err)
	}
	if a < openCodePortFirst || a > openCodePortLast {
		t.Fatalf("port %d outside range", a)
	}
	if !portFree(a) {
		t.Fatalf("port %d is not free", a)
	}
}

func TestPairLinkPrefersLoopback(t *testing.T) {
	out := "\x1b[0m\n  http://192.168.5.15:42123/auth/connect/abc\n  http://127.0.0.1:42123/auth/connect/abc\n"
	if got := pairLink(out); got != "http://127.0.0.1:42123/auth/connect/abc" {
		t.Fatalf("pairLink() = %q", got)
	}
	if pairLink("no link here") != "" {
		t.Fatal("no link expected")
	}
}

func TestClaudeBrowseAndMkdir(t *testing.T) {
	m, f := mgr(t, "src\ntests\n.hidden\n")
	r, err := m.ClaudeBrowse(context.Background(), "shop", "work", false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Path != "work" || len(r.Folders) != 2 || r.Folders[0].Path != "work/src" {
		t.Fatalf("%+v", r)
	}
	f.out = ".hidden\nsrc\n"
	r, err = m.ClaudeBrowse(context.Background(), "shop", "work", true)
	if err != nil || len(r.Folders) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	path, err := m.ClaudeMkdir(context.Background(), "shop", "work", "neuer-ordner")
	if err != nil || path != "work/neuer-ordner" {
		t.Fatalf("%q %v", path, err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), `mkdir "$d/neuer-ordner"`) {
		t.Fatal("mkdir not called")
	}
	if _, err := m.ClaudeMkdir(context.Background(), "shop", "work", "a b"); err == nil {
		t.Fatal("invalid name must fail")
	}
}

func TestWindowScriptStartsClaude(t *testing.T) {
	s := windowScript("shop", "api", "work/api")
	for _, want := range []string{
		"tmux new-session -d -s bf -n api",
		"tmux new-window -t bf -n api",
		"tmux send-keys -t bf:api ",
		"COMPOSE_PROJECT_NAME=shop-api",
		"BERGFRIED_FOLDER=shop/work/api",
		`$HOME/work/api`,
		"ps -t \"${tty#/dev/}\" -o comm=",
		"grep -qx claude",
		"hasTrustDialogAccepted",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("%q missing in\n%s", want, s)
		}
	}
	if strings.Contains(s, ".opencode/bin/opencode") {
		t.Fatalf("no per-worktree OpenCode TUI:\n%s", s)
	}
	if strings.Contains(s, "-n \n") {
		t.Fatalf("empty window name:\n%s", s)
	}
}

func TestNormalizeFolder(t *testing.T) {
	for in, want := range map[string]string{
		"work/api":              "work/api",
		"~/work/api":            "work/api",
		"work/shopware-plugins": "work/shopware-plugins",
		"work/api/sub":          "work/api/sub",
	} {
		got, err := normalizeFolder(in)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "work", "~/Documents", "work/../x", "work/a b", "/etc"} {
		if _, err := normalizeFolder(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}

func TestWindowName(t *testing.T) {
	existing := []store.Worktree{{Name: "api"}}
	if got := windowName("work/api", existing); got != "api-2" {
		t.Fatalf("got %q", got)
	}
	if got := windowName("work/shopware-plugins", nil); got != "shopware-plugins" {
		t.Fatalf("got %q", got)
	}
}

func TestOpenCodePairSetupAndLinkValidation(t *testing.T) {
	s := openCodePairSetupScript(42123)
	for _, want := range []string{"service set port 42123", "service set hostname 0.0.0.0", "service restart", "service start"} {
		if !strings.Contains(s, want) {
			t.Fatalf("%q missing in\n%s", want, s)
		}
	}
	good := "http://127.0.0.1:42123/auth/connect/abc"
	if !linkUsesPort(good, 42123) {
		t.Fatal("own port must be accepted")
	}
	if linkUsesPort("http://127.0.0.1:49374/auth/connect/abc", 42123) {
		t.Fatal("default port must be rejected")
	}
}

// startManager builds a Manager for sandbox "shop" with one entry whose Claude is stopped, so Start
// goes through the helpers without opening tmux windows.
func startManager(t *testing.T) (*Manager, *shellFake) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddSandbox(store.Sandbox{Name: "shop", VM: "bergfried-shop", TemplateVersion: 3, Created: time.Now()})
	_ = st.AddWorktree(store.Worktree{Sandbox: "shop", Name: "api", Path: "~/work/api", ComposeProject: "shop-api", Created: time.Now()})
	bin := filepath.Join(t.TempDir(), "bergfried-mcp")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BERGFRIED_MCP_BIN", bin)
	f := &shellFake{}
	return &Manager{L: lima.Client{R: f}, S: st, Actor: "t", Home: t.TempDir()}, f
}

func findCall(calls []string, prefix string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func findAudit(t *testing.T, m *Manager, event string) (store.AuditEntry, bool) {
	t.Helper()
	entries, err := m.S.AuditList(50)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Event == event {
			return e, true
		}
	}
	return store.AuditEntry{}, false
}

func TestStartAddsSkillsMountWhenMissing(t *testing.T) {
	limaHome := t.TempDir()
	t.Setenv("LIMA_HOME", limaHome)
	m, f := startManager(t)
	dir := filepath.Join(m.Home, "sandboxes", "shop")
	if err := os.MkdirAll(filepath.Join(limaHome, "bergfried-shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "mounts:\n" +
		"- location: " + filepath.Join(dir, "shared", "in") + "\n  mountPoint: " + filepath.Join(dir, "shared", "in") + "\n" +
		"- location: " + filepath.Join(dir, "shared", "out") + "\n  mountPoint: " + filepath.Join(dir, "shared", "out") + "\n  writable: true\n"
	if err := os.WriteFile(filepath.Join(limaHome, "bergfried-shop", "lima.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), "shop"); err != nil {
		t.Fatal(err)
	}
	edit := findCall(f.calls, "edit ")
	start := findCall(f.calls, "start ")
	if edit < 0 || start < 0 || edit > start {
		t.Fatalf("limactl edit must run before start: %v", f.calls)
	}
	if !strings.Contains(f.calls[edit], "edit --tty=false bergfried-shop") {
		t.Fatalf("unexpected edit call: %s", f.calls[edit])
	}
	skillsDir := m.SkillsDir()
	for _, want := range []string{
		"--mount-only " + filepath.Join(dir, "shared", "in"),
		"--mount-only " + filepath.Join(dir, "shared", "out") + ":w",
		"--mount-only " + skillsDir,
	} {
		if !strings.Contains(f.calls[edit], want) {
			t.Fatalf("%q missing in %s", want, f.calls[edit])
		}
	}
	if strings.Contains(f.calls[edit], skillsDir+":w") {
		t.Fatalf("skills must be read-only: %s", f.calls[edit])
	}
	e, ok := findAudit(t, m, "sandbox.skills_mount")
	if !ok || e.Detail != "bergfried-shop" {
		t.Fatalf("audit entry missing or wrong: %+v", e)
	}
	if _, err := os.Stat(skillsDir); err != nil {
		t.Fatalf("skills folder was not created: %v", err)
	}
}

func TestStartKeepsSkillsMountWhenPresent(t *testing.T) {
	limaHome := t.TempDir()
	t.Setenv("LIMA_HOME", limaHome)
	m, f := startManager(t)
	skillsDir := m.SkillsDir()
	if _, err := skills.Ensure(m.Home); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(limaHome, "bergfried-shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "mounts:\n- location: " + skillsDir + "\n  mountPoint: " + skillsDir + "\n"
	if err := os.WriteFile(filepath.Join(limaHome, "bergfried-shop", "lima.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), "shop"); err != nil {
		t.Fatal(err)
	}
	if findCall(f.calls, "edit ") >= 0 {
		t.Fatalf("no limactl edit expected: %v", f.calls)
	}
	if _, ok := findAudit(t, m, "sandbox.skills_mount"); ok {
		t.Fatal("an existing mount must not be audited as added")
	}
}

func TestStartContinuesWhenSkillsMountEditFails(t *testing.T) {
	t.Setenv("LIMA_HOME", t.TempDir())
	m, f := startManager(t)
	f.fail = "edit"
	if err := m.Start(context.Background(), "shop"); err != nil {
		t.Fatalf("a failing edit must not fail the start: %v", err)
	}
	if findCall(f.calls, "edit ") < 0 || findCall(f.calls, "start ") < 0 {
		t.Fatalf("edit and start expected: %v", f.calls)
	}
	e, ok := findAudit(t, m, "sandbox.skills_mount_failed")
	if !ok || !strings.Contains(e.Detail, "fake failure: edit") {
		t.Fatalf("audit entry missing or wrong: %+v", e)
	}
}
