// bergfriedd: CLI and daemon for managing Bergfried sandboxes.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/access"
	"github.com/DevertNet/bergfried/daemon/internal/api"
	"github.com/DevertNet/bergfried/daemon/internal/broker"
	"github.com/DevertNet/bergfried/daemon/internal/ghapp"
	"github.com/DevertNet/bergfried/daemon/internal/ghtoken"
	"github.com/DevertNet/bergfried/daemon/internal/gitaccess"
	"github.com/DevertNet/bergfried/daemon/internal/github"
	"github.com/DevertNet/bergfried/daemon/internal/importer"
	"github.com/DevertNet/bergfried/daemon/internal/index"
	"github.com/DevertNet/bergfried/daemon/internal/lima"
	"github.com/DevertNet/bergfried/daemon/internal/notify"
	"github.com/DevertNet/bergfried/daemon/internal/rpc"
	"github.com/DevertNet/bergfried/daemon/internal/sandbox"
	"github.com/DevertNet/bergfried/daemon/internal/skills"
	"github.com/DevertNet/bergfried/daemon/internal/store"
	"github.com/DevertNet/bergfried/daemon/internal/update"
	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const usage = `bergfriedd – Bergfried CLI

    base build [--rebuild]        build the base VM from the template
    create <name> [--repo URL | --import FOLDER]   clone a sandbox from the base VM
  start|stop <name>
    delete <name> [--force]       warns about unpushed commits
    list                          sandboxes with VM status and Claude folders
    claude list <sandbox>         folders with Claude sessions
    claude start|stop|restart|remove <sandbox> <folder>   Claude in a folder
    opencode start|stop <sandbox>              the sandbox-wide OpenCode service
    browser start|stop|reset <sandbox>         the visible browser (Neko) of a sandbox; reset deletes its logins
    login <sandbox> [claude|opencode]   sign in the assistant CLI in the VM (once per runtime)
    pair <sandbox>                 one-time link for the OpenCode desktop app
    attach <sandbox>              open the sandbox's tmux
    shell <sandbox>               shell in the VM
    audit [-n 50]                 audit log
    serve [--no-dialog]           daemon: index, sockets per sandbox, approval dialog (runs in the foreground)
    ssh keys|grants|allow|deny|revoke|extend   SSH grants
    requests [list|allow|deny] [id] [--confirm-large] [--all]   show/decide requests
  update rollback [--app PATH] [--keep-database]   restore the previous app version (and database backup) after a bad update

Environment: BERGFRIED_HOME (default ~/.bergfried), BERGFRIED_TEMPLATE (default vm/bergfried.yaml)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func run(cmd string, args []string) error {
	ctx := context.Background()
	h, _ := os.UserHomeDir()
	home := getenv("BERGFRIED_HOME", filepath.Join(h, ".bergfried"))
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	if err := sandbox.MigrateHome(home); err != nil {
		return err
	}
	st, err := store.Open(home)
	if err != nil {
		return err
	}
	m := &sandbox.Manager{L: lima.Client{R: lima.ExecRunner{}}, S: st, Home: home,
		Template: getenv("BERGFRIED_TEMPLATE", "vm/bergfried.yaml"), Actor: "cli"}
	// Template in the data directory (editable in the app); CLI and daemon use the same revision.
	ts := sandbox.TemplateStore{Dir: filepath.Join(home, "template"), Seed: m.Template, L: m.L}
	if err := ts.Ensure(); err == nil {
		m.Tpl = &ts
		if adopted, aerr := ts.AdoptSeed(); aerr != nil {
			fmt.Fprintln(os.Stderr, "WARNING: bundled VM template not adopted:", aerr)
		} else if adopted {
			_ = st.Audit("daemon", "template.adopt", "", "", fmt.Sprintf("revision=%d", ts.Rev()))
		}
	} else if cmd == "base" || cmd == "create" || cmd == "serve" {
		return fmt.Errorf("Vorlage: %w", err)
	}
	need := func(n int) error {
		if len(args) < n {
			return errors.New("too few arguments\n\n" + usage)
		}
		return nil
	}
	switch cmd {
	case "base":
		if err := need(1); err != nil || args[0] != "build" {
			return errors.New("nutze: base build [--rebuild]")
		}
		fs := flag.NewFlagSet("base", flag.ExitOnError)
		re := fs.Bool("rebuild", false, "")
		_ = fs.Parse(args[1:])
		return m.BuildBase(ctx, *re)
	case "create":
		if err := need(1); err != nil {
			return err
		}
		fs := flag.NewFlagSet("create", flag.ExitOnError)
		repo := fs.String("repo", "", "git URL, cloned to ~/work/main")
		imp := fs.String("import", "", "existing folder in home, COPIED to ~/work/main (blocklist, without .env/keys)")
		_ = fs.Parse(args[1:])
		if *imp != "" {
			bl, err := index.LoadBlocklist(filepath.Join(home, "blocklist.json"))
			if err != nil {
				return err
			}
			m.Imp = importer.Importer{Home: h, BL: func() index.Blocklist { return bl }}
		}
		return m.Create(ctx, args[0], *repo, *imp, "")
	case "update":
		return updateCmd(home, args)
	case "start":
		if err := need(1); err != nil {
			return err
		}
		return m.Start(ctx, args[0])
	case "stop":
		if err := need(1); err != nil {
			return err
		}
		return m.Stop(ctx, args[0])
	case "delete":
		if err := need(1); err != nil {
			return err
		}
		fs := flag.NewFlagSet("delete", flag.ExitOnError)
		f := fs.Bool("force", false, "")
		_ = fs.Parse(args[1:])
		return m.Delete(ctx, args[0], *f)
	case "list":
		return list(ctx, m)
	case "claude":
		if err := need(2); err != nil {
			return errors.New("nutze: claude list <sandbox> | claude start|stop|restart|remove <sandbox> <folder>")
		}
		if args[0] == "list" {
			return listClaude(ctx, m, args[1])
		}
		if err := need(3); err != nil {
			return errors.New("nutze: claude start|stop|restart|remove <sandbox> <folder>")
		}
		switch args[0] {
		case "start":
			return m.ClaudeStart(ctx, args[1], args[2])
		case "stop":
			return m.ClaudeStop(ctx, args[1], args[2])
		case "restart":
			return m.ClaudeRestart(ctx, args[1], args[2])
		case "remove":
			return m.ClaudeRemove(ctx, args[1], args[2])
		}
		return errors.New("nutze: claude start|stop|restart|remove <sandbox> <folder>")
	case "opencode":
		if err := need(2); err != nil {
			return errors.New("nutze: opencode start|stop <sandbox>")
		}
		switch args[0] {
		case "start":
			return m.OpenCodeStart(ctx, args[1])
		case "stop":
			return m.OpenCodeStop(ctx, args[1])
		}
		return errors.New("nutze: opencode start|stop <sandbox>")
	case "browser":
		if err := need(2); err != nil {
			return errors.New("nutze: browser start|stop|reset <sandbox>")
		}
		switch args[0] {
		case "start":
			return m.BrowserStart(ctx, args[1])
		case "stop":
			return m.BrowserStop(ctx, args[1])
		case "reset":
			return m.BrowserReset(ctx, args[1])
		}
		return errors.New("nutze: browser start|stop|reset <sandbox>")
	case "pair":
		if err := need(1); err != nil {
			return err
		}
		link, err := m.PairOpenCode(ctx, args[0])
		if err != nil {
			return err
		}
		fmt.Println(link)
		return nil
	case "login", "attach", "shell":
		if err := need(1); err != nil {
			return err
		}
		s, err := st.GetSandbox(args[0])
		if err != nil {
			return err
		}
		inner := map[string][]string{
			"attach": {"bash", "-lc", "tmux attach -t bf || tmux new -s bf"},
			"shell":  {"bash", "-l"},
		}[cmd]
		if cmd == "login" {
			rtName := "claude"
			if len(args) > 1 {
				rtName = args[1]
			}
			login, err := sandbox.LoginCommand(rtName)
			if err != nil {
				return err
			}
			inner = []string{"bash", "-lc", login}
		}
		lc, err := exec.LookPath("limactl")
		if err != nil {
			return err
		}
		_ = st.Audit("cli", "sandbox."+cmd, args[0], "", "")
		return syscall.Exec(lc, append([]string{"limactl", "shell", s.VM, "--"}, inner...), os.Environ())
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		noDialog := fs.Bool("no-dialog", false, "do not show a macOS dialog (CLI decisions only)")
		knownHosts := fs.String("known-hosts", filepath.Join(h, ".ssh", "known_hosts"), "known_hosts for host key checks of the targets")
		upstream := fs.String("upstream-agent", os.Getenv("SSH_AUTH_SOCK"), "ssh-agent socket with your real keys")
		_ = fs.Parse(args)
		return serve(ctx, m, home, h, *noDialog, *upstream, *knownHosts)
	case "requests":
		return requests(ctx, home, args)
	case "ssh":
		return sshCmd(ctx, home, args)
	case "audit":
		fs := flag.NewFlagSet("audit", flag.ExitOnError)
		n := fs.Int("n", 50, "")
		_ = fs.Parse(args)
		es, err := st.AuditList(*n)
		if err != nil {
			return err
		}
		for _, e := range es {
			fmt.Printf("%s  %-8s %-16s %s/%s %s\n", e.TS.Format("2006-01-02 15:04:05"), e.Actor, e.Event, e.Sandbox, e.Worktree, e.Detail)
		}
		return nil
	default:
		fmt.Print(usage)
		return fmt.Errorf("unbekannter Befehl %q", cmd)
	}
}

func list(ctx context.Context, m *sandbox.Manager) error {
	ss, err := m.S.ListSandboxes()
	if err != nil {
		return err
	}
	vms, err := m.L.List(ctx)
	if err != nil {
		return err
	}
	status := map[string]string{}
	for _, v := range vms {
		status[v.Name] = v.Status
	}
	fmt.Printf("%-16s %-10s %-4s %s\n", "SANDBOX", "STATUS", "TPL", "CLAUDE")
	for _, s := range ss {
		st := status[s.VM]
		if st == "" {
			st = "fehlt"
		}
		wts, _ := m.S.ListWorktrees(s.Name)
		names := ""
		for _, w := range wts {
			names += w.Name
			if w.Claude {
				names += "(läuft) "
			} else {
				names += " "
			}
		}
		fmt.Printf("%-16s %-10s v%-3d %s\n", s.Name, st, s.TemplateVersion, names)
	}
	return nil
}

func listClaude(ctx context.Context, m *sandbox.Manager, sandboxName string) error {
	ws, err := m.S.ListWorktrees(sandboxName)
	if err != nil {
		return err
	}
	if len(ws) == 0 {
		fmt.Println("no Claude folders")
		return nil
	}
	for _, w := range ws {
		state := "stopped"
		if w.Claude {
			state = "started"
		}
		fmt.Printf("%-8s %-10s ~/%s\n", state, w.Name, sandbox.FolderOf(w.Path))
	}
	return nil
}

func serve(ctx context.Context, m *sandbox.Manager, home, userHome string, noDialog bool, upstream, knownHosts string) error {
	lock, err := os.OpenFile(filepath.Join(home, "serve.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("bergfriedd serve is already running")
	}
	bl, err := index.LoadBlocklist(filepath.Join(home, "blocklist.json"))
	if err != nil {
		return err
	}
	ix, err := index.New(userHome, bl)
	if err != nil {
		return err
	}
	skillsDir, err := skills.Ensure(home)
	if err != nil {
		return err
	}
	skillSvc := skills.NewService(m.S, skillsDir)
	// The first index build makes macOS ask for folder access: the app explains that first (see index.Gate).
	_, bundleErr := update.RunningBundle()
	gate := index.NewGate(filepath.Join(home, "index-ack"), api.Version, bundleErr == nil)
	go func() {
		<-gate.Wait()
		t0 := time.Now()
		if err := ix.Refresh(); err != nil {
			fmt.Fprintln(os.Stderr, "Index-Aufbau:", err)
			return
		}
		fmt.Printf("Index ready (%s)\n", time.Since(t0).Round(time.Second))
		for range time.Tick(15 * time.Minute) {
			if err := ix.Refresh(); err != nil {
				fmt.Fprintln(os.Stderr, "Index-Refresh:", err)
			}
		}
	}()
	svc := access.New(m.S, ix, home, nil)
	if !noDialog {
		svc.Asker = &notify.Dialog{Decide: svc.Decide, Log: func(s string) { fmt.Fprintln(os.Stderr, s) }}
	}
	if upstream == "" {
		fmt.Fprintln(os.Stderr, "WARNING: no upstream ssh-agent (SSH_AUTH_SOCK / --upstream-agent): SSH grants will not work.")
	}
	hc, err := broker.LoadHostConfig(filepath.Join(home, "hosts.json"))
	if err != nil {
		return err
	}
	br := &broker.Broker{St: m.S, Up: broker.SocketUpstream{Path: upstream}}
	sshSvc := broker.NewService(br, broker.ResolveHostKeys(knownHosts),
		sandbox.Hooks{M: m, Render: broker.RenderSSHConfig}, nil, hc)
	sshSvc.SSHDir = filepath.Join(userHome, ".ssh") // key files for passphrase keys that are not loaded in the agent
	if !noDialog {
		sshSvc.Asker = &notify.SSHDialog{Decide: sshSvc.DecideSSH, Keys: sshSvc.Keys, Log: func(s string) { fmt.Fprintln(os.Stderr, s) }}
		br.ConfirmEach = notify.ConfirmEach
	}
	// GitHub: one fine-grained token per sandbox (lives in the VM, copy on the Mac for repo checks; see docs/GITHUB.md).
	tokStore := ghtoken.Store{Home: home}
	mkClient := func(tok string) *github.Client {
		c := github.New(github.StaticToken(tok))
		if v := os.Getenv("BERGFRIED_GITHUB_API"); v != "" { // development/tests only: local GitHub stand-in
			c.Base = v
		}
		return c
	}
	ghSvc := ghtoken.NewService(m.S, tokStore, func(ctx context.Context, sandbox, tok string) error {
		s, err := m.S.GetSandbox(sandbox)
		if err != nil {
			return err
		}
		return m.InstallGitToken(ctx, s.VM, tok)
	})
	ghSvc.Client = mkClient
	m.PreCheck = func(ctx context.Context, token, repoURL string) error {
		if err := ghSvc.Validate(ctx, token); err != nil {
			return err
		}
		if r, err := github.ParseRemote(repoURL); err == nil {
			return ghSvc.CheckRepo(ctx, token, r)
		}
		return nil
	}
	m.SaveToken = tokStore.Set
	m.DropToken = tokStore.Delete
	// GitHub App: the user's own app; key and tokens stay on the Mac (see docs/GITHUB.md).
	appStore := ghapp.Store{Dir: filepath.Join(home, "github-app")}
	appClient := ghapp.NewClient(appStore)
	setup := ghapp.NewSetup(appStore)
	if v := os.Getenv("BERGFRIED_GITHUB_API"); v != "" { // development/tests only: local GitHub stand-in
		appClient.Base, setup.API = v, v
	}
	if v := os.Getenv("BERGFRIED_GITHUB_WEB"); v != "" {
		setup.Web = v
	}
	setup.Log = func(event, detail string) { _ = m.S.Audit("app", event, "", "", detail) }
	gitSvc := gitaccess.NewService(m.S, appClient)
	gitSvc.Client = mkClient
	gitSvc.InstallHint = func() string {
		if cfg, _, err := appStore.Load(); err == nil {
			return "Installation page: https://github.com/apps/" + cfg.Slug + "/installations/new"
		}
		return ""
	}
	d := &rpc.Daemon{St: m.S, Svc: svc, SSH: sshSvc, GH: ghSvc, Git: gitSvc, Skills: skillSvc, AdminSock: filepath.Join(home, "admin.sock"), L: m.L}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	m.Imp = importer.Importer{Home: userHome, BL: ix.Blocklist}
	am := *m
	am.Actor = "app"
	mon := api.NewMonitor(&am)
	m.HoldBrowserPorts() // keeps Lima from forwarding the browsers' DevTools ports to the Mac
	d.VMs = mon.VMs      // Reconcile (every 5 s) shares the monitor's cached `limactl list`
	go mon.Run(ctx)
	upd := update.New(getenv("BERGFRIED_UPDATE_REPO", "DevertNet/bergfried"), api.Version, home)
	if v := os.Getenv("BERGFRIED_UPDATE_API"); v != "" { // development/tests only
		upd.API = v
	}
	upd.Backup = m.S.Backup
	go upd.Run(ctx)
	apiSrv := &api.Server{Upd: upd, GH: ghSvc, Git: gitSvc, GitApp: appClient, GitSetup: setup, Skills: skillSvc, Mon: mon, M: &am, Access: svc, SSH: sshSvc, Ix: ix, Gate: gate, Home: home, BlocklistFile: filepath.Join(home, "blocklist.json"), Upstream: upstream}
	go func() {
		if err := apiSrv.Serve(ctx, filepath.Join(home, "app.sock")); err != nil {
			fmt.Fprintln(os.Stderr, "App-Schnittstelle:", err)
		}
	}()
	_ = m.S.Audit("daemon", "serve.start", "", "", fmt.Sprintf("dialog=%v", !noDialog))
	fmt.Println("bergfriedd serve is running (Ctrl-C stops it). Admin socket:", d.AdminSock)
	err = d.Run(ctx)
	_ = m.S.Audit("daemon", "serve.stop", "", "", "")
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// updateCmd: `bergfriedd update rollback`. Run it from the installed bundle
// (/Applications/Bergfried.app/Contents/Resources/bergfriedd) or pass --app.
func updateCmd(home string, args []string) error {
	if len(args) == 0 || args[0] != "rollback" {
		return errors.New("usage: update rollback [--app PATH] [--keep-database]")
	}
	fs := flag.NewFlagSet("update rollback", flag.ExitOnError)
	app := fs.String("app", "", "path of the installed Bergfried.app (default: the bundle this binary runs from)")
	keep := fs.Bool("keep-database", false, "do not restore the database backup")
	_ = fs.Parse(args[1:])
	u := update.New(getenv("BERGFRIED_UPDATE_REPO", "DevertNet/bergfried"), api.Version, home)
	if *app != "" {
		u.BundlePath = func() (string, error) { return *app, nil }
	}
	if err := u.Rollback(update.RollbackOptions{KeepDatabase: *keep}); err != nil {
		return err
	}
	fmt.Println("Rollback started: the daemon and the app restart in a few seconds (log: " + filepath.Join(home, "update", "update.log") + ").")
	return nil
}

func requests(ctx context.Context, home string, args []string) error {
	conn, err := grpc.NewClient("unix://"+filepath.Join(home, "admin.sock"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	c := pb.NewAdminClient(conn)
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list":
		fs := flag.NewFlagSet("requests list", flag.ExitOnError)
		all := fs.Bool("all", false, "include finished")
		if len(args) > 1 {
			_ = fs.Parse(args[1:])
		}
		r, err := c.ListRequests(ctx, &pb.ListRequestsRequest{OnlyPending: !*all})
		if err != nil {
			return fmt.Errorf("daemon not reachable (is `bergfriedd serve` running?): %w", err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATUS\tSANDBOX/FOLDER\tKIND\tPATH\tSIZE\tREASON")
		for _, q := range r.Requests {
			fmt.Fprintf(tw, "%d\t%s\t%s/%s\t%s\t~/%s\t%d files, %.1f MB\t%s\n", q.Id, q.Status, q.Sandbox, q.Folder, q.Kind, q.Path, q.TotalFiles, float64(q.TotalBytes)/1048576, q.Reason)
		}
		return tw.Flush()
	case "allow", "deny":
		fs := flag.NewFlagSet("requests "+sub, flag.ExitOnError)
		big := fs.Bool("confirm-large", false, "second confirmation for large folders")
		if len(args) < 2 {
			return errors.New("usage: requests " + sub + " <id> [--confirm-large]")
		}
		var id int64
		if _, err := fmt.Sscan(args[1], &id); err != nil {
			return errors.New("invalid ID")
		}
		_ = fs.Parse(args[2:])
		r, err := c.Decide(ctx, &pb.DecideRequest{Id: id, Allow: sub == "allow", ConfirmLarge: *big})
		if err != nil {
			return err
		}
		fmt.Println(r.Message)
		return nil
	}
	return errors.New("nutze: requests [list|allow|deny]")
}

func sshCmd(ctx context.Context, home string, args []string) error {
	conn, err := grpc.NewClient("unix://"+filepath.Join(home, "admin.sock"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	c := pb.NewAdminClient(conn)
	if len(args) == 0 {
		return errors.New("nutze: ssh keys | grants [--all] | allow <id> [--minutes N] [--key SHA256:…] [--user U] [--trust-host-key] | deny <id> | revoke <grant> | extend <grant> --minutes N")
	}
	num := func(i int) (int64, error) {
		var n int64
		if len(args) <= i {
			return 0, errors.New("ID fehlt")
		}
		_, err := fmt.Sscan(args[i], &n)
		return n, err
	}
	unreachable := func(err error) error { return fmt.Errorf("daemon not reachable or refused: %w", err) }
	switch args[0] {
	case "keys":
		r, err := c.ListKeys(ctx, &pb.ListKeysRequest{})
		if err != nil {
			return unreachable(err)
		}
		if r.Error != "" {
			return errors.New(r.Error)
		}
		for _, k := range r.Keys {
			fmt.Printf("%s  %s  (%s)\n", k.Fingerprint, k.Comment, k.Type)
		}
	case "grants":
		fs := flag.NewFlagSet("ssh grants", flag.ExitOnError)
		all := fs.Bool("all", false, "include expired/revoked")
		_ = fs.Parse(args[1:])
		r, err := c.ListGrants(ctx, &pb.ListGrantsRequest{OnlyActive: !*all})
		if err != nil {
			return unreachable(err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSANDBOX\tFOLDER\tHOST\tUSER\tUNTIL\tMODE\tSTATUS")
		for _, g := range r.Grants {
			st := "active"
			if g.Revoked {
				st = "revoked"
			} else if time.Unix(g.ExpiresUnix, 0).Before(time.Now()) {
				st = "expired"
			}
			wt := g.Folder
			if wt == "" {
				wt = "(all)"
			}
			mode := "silent"
			if g.PerConnection {
				mode = "each"
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", g.Id, g.Sandbox, wt, g.Host, g.User, time.Unix(g.ExpiresUnix, 0).Format("01-02 15:04"), mode, st)
		}
		return tw.Flush()
	case "allow", "deny":
		id, err := num(1)
		if err != nil {
			return err
		}
		fs := flag.NewFlagSet("ssh allow", flag.ExitOnError)
		minutes := fs.Int("minutes", 15, "Dauer")
		key := fs.String("key", "", "key fingerprint (SHA256:…); otherwise the host default")
		user := fs.String("user", "", "user on the target (default: claude)")
		trust := fs.Bool("trust-host-key", false, "confirm a new host key")
		pwStdin := fs.Bool("password-stdin", false, "password login instead of a key: read the password (one line) from stdin")
		_ = fs.Parse(args[2:])
		req := &pb.DecideSSHRequest{Id: id, Allow: args[0] == "allow", Minutes: int32(*minutes), KeyFingerprint: *key,
			User: *user, TrustUnknownHost: *trust}
		if *pwStdin {
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && line == "" {
				return fmt.Errorf("no password on stdin")
			}
			req.Auth, req.Password = "password", []byte(strings.TrimRight(line, "\r\n"))
			defer clear(req.Password)
		}
		r, err := c.DecideSSH(ctx, req)
		if err != nil {
			return err
		}
		fmt.Println(r.Message)
	case "revoke":
		id, err := num(1)
		if err != nil {
			return err
		}
		r, err := c.RevokeGrant(ctx, &pb.GrantRef{Id: id})
		if err != nil {
			return err
		}
		fmt.Println(r.Message)
	case "extend":
		id, err := num(1)
		if err != nil {
			return err
		}
		fs := flag.NewFlagSet("ssh extend", flag.ExitOnError)
		minutes := fs.Int("minutes", 15, "additional minutes")
		_ = fs.Parse(args[2:])
		r, err := c.ExtendGrant(ctx, &pb.ExtendGrantRequest{Id: id, Minutes: int32(*minutes)})
		if err != nil {
			return err
		}
		fmt.Println(r.Message)
	default:
		return errors.New("unbekannter Unterbefehl")
	}
	return nil
}
