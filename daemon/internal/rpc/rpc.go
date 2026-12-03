// Package rpc: gRPC server. One unix socket per running sandbox (identity = socket),
// plus an admin socket for CLI/app. All sockets 0600 in 0700 directories.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/access"
	"github.com/DevertNet/bergfried/daemon/internal/broker"
	"github.com/DevertNet/bergfried/daemon/internal/ghtoken"
	"github.com/DevertNet/bergfried/daemon/internal/gitaccess"
	"github.com/DevertNet/bergfried/daemon/internal/hostaddr"
	"github.com/DevertNet/bergfried/daemon/internal/index"
	"github.com/DevertNet/bergfried/daemon/internal/lima"
	"github.com/DevertNet/bergfried/daemon/internal/skills"
	"github.com/DevertNet/bergfried/daemon/internal/store"
	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const FolderHeader = "x-bergfried-folder"

var folderRe = regexp.MustCompile(`^[a-z][a-z0-9/-]{0,200}$`)

func folderFrom(ctx context.Context) string {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(FolderHeader); len(v) > 0 && folderRe.MatchString(v[0]) {
			return v[0]
		}
	}
	return "unknown"
}

// ListenUnix: directory 0700, socket 0600, an old socket is replaced.
func ListenUnix(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

type sandboxServer struct {
	pb.UnimplementedSandboxAPIServer
	sandbox string
	svc     *access.Service
	ssh     *broker.Service
	gh      *ghtoken.Service
	git     *gitaccess.Service
	skills  *skills.Service
	st      *store.Store
	// hostAddr is hostaddr.Default unless a test replaces it.
	hostAddr func() (hostaddr.Result, error)
}

var errNoGitApp = status.Error(codes.FailedPrecondition, "GitHub App access is not configured")

func (s *sandboxServer) RequestGitAccess(ctx context.Context, r *pb.GitAccessRequest) (*pb.GitAccessResult, error) {
	if s.git == nil {
		return nil, errNoGitApp
	}
	g, err := s.git.RequestGrant(ctx, s.sandbox, s.folder(ctx), append([]string{r.Repo}, r.Repos...), r.Write, r.Workflows, int(r.Minutes), r.Reason)
	if err != nil {
		return nil, err
	}
	v := pb.Verdict_VERDICT_DENIED
	switch {
	case g.Allowed:
		v = pb.Verdict_VERDICT_ALLOWED
	case g.Expired:
		v = pb.Verdict_VERDICT_EXPIRED
	}
	res := &pb.GitAccessResult{Verdict: v, Message: g.Message, TaskId: g.TaskID, TaskIds: g.TaskIDs}
	if !g.Expires.IsZero() { // time.Time{}.Unix() would be a large negative number
		res.ExpiresUnix = g.Expires.Unix()
	}
	return res, nil
}

func (s *sandboxServer) ReleaseGitAccess(ctx context.Context, r *pb.GitReleaseRequest) (*pb.GitReleaseResult, error) {
	if s.git == nil {
		return nil, errNoGitApp
	}
	ids := append([]int64(nil), r.TaskIds...)
	if r.TaskId != 0 || len(ids) == 0 {
		ids = append([]int64{r.TaskId}, ids...)
	}
	res, err := s.git.ReleaseMany(ctx, s.sandbox, ids)
	if err != nil {
		return nil, err
	}
	return &pb.GitReleaseResult{Released: res.Released, Message: res.Message}, nil
}

// GitCredential: no credentials is a normal answer (empty username), not an error, so git falls back to its usual message.
func (s *sandboxServer) GitCredential(ctx context.Context, r *pb.GitCredentialRequest) (*pb.GitCredentialResult, error) {
	if s.git == nil {
		return &pb.GitCredentialResult{Message: errNoGitApp.Error()}, nil
	}
	u, p, err := s.git.Credential(ctx, s.sandbox, r.Host, r.Path)
	if errors.Is(err, gitaccess.ErrNoGrant) {
		return &pb.GitCredentialResult{Message: "Bergfried: no active git access for this repository – call request_git_access first."}, nil
	}
	if err != nil {
		return &pb.GitCredentialResult{Message: "Bergfried: " + err.Error()}, nil
	}
	return &pb.GitCredentialResult{Username: u, Password: p}, nil
}

func (s *sandboxServer) GitHubAction(ctx context.Context, r *pb.GitHubActionRequest) (*pb.GitHubActionResult, error) {
	if s.git == nil {
		return nil, errNoGitApp
	}
	res, err := s.git.Action(ctx, s.sandbox, s.folder(ctx), gitaccess.ActionReq{Action: r.Action, Repo: r.Repo, Number: int(r.Number), Title: r.Title,
		Head: r.Head, Base: r.Base, Body: r.Body, Draft: r.Draft, Method: r.Method, Branch: r.Branch, RunID: r.RunId, JobID: r.JobId, Reason: r.Reason})
	if err != nil {
		return nil, err
	}
	v := pb.Verdict_VERDICT_DENIED
	switch {
	case res.OK:
		v = pb.Verdict_VERDICT_ALLOWED
	case res.Expired:
		v = pb.Verdict_VERDICT_EXPIRED
	}
	return &pb.GitHubActionResult{Verdict: v, Message: res.Message, DataJson: res.DataJSON}, nil
}

func (s *sandboxServer) SSHAttempt(ctx context.Context, r *pb.SSHAttemptRequest) (*pb.SSHAttemptResult, error) {
	state, msg := s.ssh.Attempt(ctx, s.sandbox, r.Host, r.Port, r.User, r.Wait)
	return &pb.SSHAttemptResult{Message: msg, State: state}, nil
}

// SSHPassword serves the askpass helper of the VM's ssh. The identity is the socket (sandbox); only the password of an active password
// grant for exactly this user@host is returned.
func (s *sandboxServer) SSHPassword(_ context.Context, r *pb.SSHPasswordRequest) (*pb.SSHPasswordResult, error) {
	pw, ok := s.ssh.PasswordFor(s.sandbox, r.Host, r.User)
	if !ok {
		return &pb.SSHPasswordResult{}, nil
	}
	return &pb.SSHPasswordResult{Found: true, Password: pw}, nil
}

func (s *sandboxServer) RequestGitHubToken(ctx context.Context, r *pb.GitHubTokenRequest) (*pb.GitHubTokenResult, error) {
	ok, msg, err := s.gh.Request(ctx, s.sandbox, s.folder(ctx), r.Repo, r.Reason)
	if err != nil {
		return nil, err
	}
	v := pb.Verdict_VERDICT_DENIED
	if ok {
		v = pb.Verdict_VERDICT_ALLOWED
	} else if strings.Contains(msg, "expired") {
		v = pb.Verdict_VERDICT_EXPIRED
	}
	return &pb.GitHubTokenResult{Verdict: v, Message: msg}, nil
}

func (s *sandboxServer) ProposeSkillChange(ctx context.Context, r *pb.SkillProposalRequest) (*pb.SkillProposalResult, error) {
	if s.skills == nil {
		return nil, status.Error(codes.FailedPrecondition, "skills proposals are not configured")
	}
	changes := make([]skills.Change, len(r.Changes))
	for i, c := range r.Changes {
		changes[i] = skills.Change{Path: c.Path, Delete: c.Delete, Content: []byte(c.Content)}
	}
	res, err := s.skills.Request(ctx, s.sandbox, s.folder(ctx), r.Reason, changes)
	if err != nil {
		return nil, err
	}
	v := pb.Verdict_VERDICT_DENIED
	if res.Allowed {
		v = pb.Verdict_VERDICT_ALLOWED
	} else if strings.Contains(res.Message, "expired") {
		v = pb.Verdict_VERDICT_EXPIRED
	}
	return &pb.SkillProposalResult{Verdict: v, Message: res.Message}, nil
}

// GetHostAddress needs no approval: it reveals only the Mac's LAN address, which every device on that network
// already sees. It is audited with the number of addresses, not the addresses themselves.
func (s *sandboxServer) GetHostAddress(ctx context.Context, _ *pb.HostAddressRequest) (*pb.HostAddressResult, error) {
	lookup := s.hostAddr
	if lookup == nil {
		lookup = hostaddr.Default
	}
	r, err := lookup()
	if err != nil {
		s.audit(ctx, "host.address", "error")
		return nil, status.Error(codes.Unavailable, "cannot read the host's network interfaces")
	}
	s.audit(ctx, "host.address", fmt.Sprintf("%d address(es)", len(r.Addresses)))
	out := &pb.HostAddressResult{Hostname: r.Hostname}
	for _, a := range r.Addresses {
		out.Addresses = append(out.Addresses, &pb.HostAddress{Interface: a.Interface, Ip: a.IP})
	}
	return out, nil
}

func (s *sandboxServer) RequestSSH(ctx context.Context, r *pb.SSHAccessRequest) (*pb.SSHAccessResult, error) {
	return s.ssh.RequestSSH(ctx, s.sandbox, s.folder(ctx), r.Host, r.User, int(r.Minutes), r.Reason)
}

func (s *sandboxServer) ReleaseSSH(ctx context.Context, r *pb.SSHReleaseRequest) (*pb.SSHReleaseResult, error) {
	return s.ssh.Release(ctx, s.sandbox, r.TaskId)
}

// folder: name without the "<sandbox>/" prefix that the VM sends along.
func (s *sandboxServer) folder(ctx context.Context) string {
	return strings.TrimPrefix(folderFrom(ctx), s.sandbox+"/")
}

func (s *sandboxServer) audit(ctx context.Context, event, detail string) {
	if err := s.st.Audit("worktree", event, s.sandbox, s.folder(ctx), detail); err != nil {
		fmt.Fprintln(os.Stderr, "WARNING: audit log not written:", err)
	}
}

func toPB(es []index.Entry) []*pb.FileEntry {
	out := make([]*pb.FileEntry, 0, len(es))
	for _, e := range es {
		out = append(out, &pb.FileEntry{Path: e.Path, IsDir: e.IsDir, Size: e.Size, MtimeUnix: e.MTime})
	}
	return out
}

func (s *sandboxServer) ListFiles(ctx context.Context, r *pb.ListFilesRequest) (*pb.ListFilesResponse, error) {
	s.audit(ctx, "files.list", r.Path)
	es, trunc, err := s.svc.Ix.List(r.Path, r.Pattern)
	if errors.Is(err, index.ErrNotReady) {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if err != nil {
		// do not reveal the existence of blocked paths
		return nil, status.Error(codes.NotFound, "path not found")
	}
	return &pb.ListFilesResponse{Entries: toPB(es), Truncated: trunc}, nil
}

func (s *sandboxServer) SearchFiles(ctx context.Context, r *pb.SearchFilesRequest) (*pb.SearchFilesResponse, error) {
	s.audit(ctx, "files.search", r.Query)
	if !s.svc.Ix.Ready() {
		return nil, status.Error(codes.Unavailable, index.ErrNotReady.Error())
	}
	es, trunc := s.svc.Ix.Search(r.Query)
	return &pb.SearchFilesResponse{Entries: toPB(es), Truncated: trunc}, nil
}

func (s *sandboxServer) RequestFile(ctx context.Context, r *pb.AccessRequest) (*pb.AccessResult, error) {
	return s.svc.Request(ctx, s.sandbox, s.folder(ctx), false, r.Path, r.Reason)
}

func (s *sandboxServer) RequestFolder(ctx context.Context, r *pb.AccessRequest) (*pb.AccessResult, error) {
	return s.svc.Request(ctx, s.sandbox, s.folder(ctx), true, r.Path, r.Reason)
}

type adminServer struct {
	pb.UnimplementedAdminServer
	svc *access.Service
	ssh *broker.Service
	st  *store.Store
}

func fail(err error) error { return status.Error(codes.FailedPrecondition, err.Error()) }

func (a *adminServer) DecideSSH(_ context.Context, r *pb.DecideSSHRequest) (*pb.DecideResponse, error) {
	msg, err := a.ssh.DecideSSH(broker.Decision{ID: r.Id, Allow: r.Allow, Minutes: int(r.Minutes), KeyFP: r.KeyFingerprint,
		User: r.User, TrustUnknownHost: r.TrustUnknownHost, Auth: r.Auth, Password: r.Password})
	if err != nil {
		return nil, fail(err)
	}
	return &pb.DecideResponse{Message: msg}, nil
}

func (a *adminServer) ListGrants(_ context.Context, r *pb.ListGrantsRequest) (*pb.ListGrantsResponse, error) {
	gs, err := a.st.ListGrants(r.OnlyActive, time.Now())
	if err != nil {
		return nil, err
	}
	out := &pb.ListGrantsResponse{}
	for _, g := range gs {
		out.Grants = append(out.Grants, &pb.Grant{Id: g.ID, Sandbox: g.Sandbox, Folder: g.Worktree, Host: g.Host, KeyFingerprint: g.KeyFP,
			User: g.User, ExpiresUnix: g.Expires.Unix(), PerConnection: g.PerConn, Revoked: g.Revoked, HostKeyFingerprints: g.HostKeys, Auth: g.Auth})
	}
	return out, nil
}

func (a *adminServer) RevokeGrant(ctx context.Context, r *pb.GrantRef) (*pb.DecideResponse, error) {
	if err := a.ssh.Revoke(ctx, r.Id); err != nil {
		return nil, fail(err)
	}
	return &pb.DecideResponse{Message: "entzogen"}, nil
}

func (a *adminServer) ExtendGrant(ctx context.Context, r *pb.ExtendGrantRequest) (*pb.DecideResponse, error) {
	exp, err := a.ssh.Extend(ctx, r.Id, int(r.Minutes))
	if err != nil {
		return nil, fail(err)
	}
	return &pb.DecideResponse{Message: "valid until " + exp.Format("2006-01-02 15:04")}, nil
}

func (a *adminServer) ListKeys(context.Context, *pb.ListKeysRequest) (*pb.ListKeysResponse, error) {
	ks, err := a.ssh.Keys()
	if err != nil {
		return &pb.ListKeysResponse{Error: err.Error()}, nil
	}
	return &pb.ListKeysResponse{Keys: ks}, nil
}

func (a *adminServer) ListRequests(_ context.Context, r *pb.ListRequestsRequest) (*pb.ListRequestsResponse, error) {
	rs, err := a.st.ListRequests(r.OnlyPending, 200)
	if err != nil {
		return nil, err
	}
	out := &pb.ListRequestsResponse{}
	for _, x := range rs {
		out.Requests = append(out.Requests, &pb.Request{Id: x.ID, Sandbox: x.Sandbox, Folder: x.Worktree, Kind: x.Kind, Path: x.Path,
			Reason: x.Reason, Status: x.Status, CreatedUnix: x.Created.Unix(), TotalBytes: x.Bytes, TotalFiles: x.Files})
	}
	return out, nil
}

func (a *adminServer) Decide(_ context.Context, r *pb.DecideRequest) (*pb.DecideResponse, error) {
	msg, err := a.svc.Decide(r.Id, r.Allow, r.ConfirmLarge, "")
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return &pb.DecideResponse{Message: msg}, nil
}

// Daemon manages the admin socket and the sandbox sockets.
type Daemon struct {
	St        *store.Store
	Svc       *access.Service
	SSH       *broker.Service
	GH        *ghtoken.Service
	Git       *gitaccess.Service
	Skills    *skills.Service
	AdminSock string
	L         lima.Client
	// VMs lists the VMs for Reconcile (the monitor's short-lived cache, so the 5 s loop does not start a
	// limactl process every time); nil: ask L directly.
	VMs func(ctx context.Context) ([]lima.Instance, error)

	mu      sync.Mutex
	servers map[string]*runtime // Sandbox -> Server + ssh-agent socket
}

type runtime struct {
	g  *grpc.Server
	al net.Listener
}

func (r *runtime) stop() {
	r.g.Stop()
	r.al.Close()
}

func SSHAgentSocket(vm string) (string, error) {
	d, err := lima.InstanceDir(vm)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sock", "ssh-agent.sock"), nil
}

func SandboxSocket(vm string) (string, error) {
	d, err := lima.InstanceDir(vm)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sock", "bergfried.sock"), nil
}

func (d *Daemon) startAdmin() error {
	l, err := ListenUnix(d.AdminSock)
	if err != nil {
		return err
	}
	g := grpc.NewServer()
	pb.RegisterAdminServer(g, &adminServer{svc: d.Svc, ssh: d.SSH, st: d.St})
	go g.Serve(l)
	return nil
}

func (d *Daemon) startSandbox(name, vm string) error {
	sock, err := SandboxSocket(vm)
	if err != nil {
		return err
	}
	l, err := ListenUnix(sock)
	if err != nil {
		return err
	}
	g := grpc.NewServer()
	pb.RegisterSandboxAPIServer(g, &sandboxServer{sandbox: name, svc: d.Svc, ssh: d.SSH, gh: d.GH, git: d.Git, skills: d.Skills, st: d.St})
	go g.Serve(l)
	asock, err := SSHAgentSocket(vm)
	if err != nil {
		g.Stop()
		return err
	}
	al, err := ListenUnix(asock)
	if err != nil {
		g.Stop()
		return err
	}
	go func() {
		for {
			c, err := al.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = d.SSH.B.NewConn(name).Serve(c)
			}()
		}
	}()
	d.servers[name] = &runtime{g: g, al: al}
	return nil
}

// Reconcile: one socket per running sandbox, tear down for stopped/deleted ones.
func (d *Daemon) Reconcile(ctx context.Context) error {
	ss, err := d.St.ListSandboxes()
	if err != nil {
		return err
	}
	list := d.L.List
	if d.VMs != nil {
		list = d.VMs
	}
	vms, err := list(ctx)
	if err != nil {
		return err
	}
	running := map[string]bool{}
	for _, v := range vms {
		running[v.Name] = v.Status == "Running"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	want := map[string]bool{}
	for _, s := range ss {
		if running[s.VM] {
			want[s.Name] = true
			if _, ok := d.servers[s.Name]; !ok {
				if err := d.startSandbox(s.Name, s.VM); err != nil {
					fmt.Fprintln(os.Stderr, "socket for", s.Name, "failed:", err)
					continue
				}
				_ = d.St.Audit("daemon", "socket.open", s.Name, "", "")
			}
		}
	}
	for name, g := range d.servers {
		if !want[name] {
			g.stop()
			delete(d.servers, name)
			_ = d.St.Audit("daemon", "socket.close", name, "", "")
			if d.Git != nil { // a stopped or deleted sandbox keeps no git access
				d.Git.EndSandbox(ctx, name)
			}
		}
	}
	return nil
}

func (d *Daemon) Run(ctx context.Context) error {
	d.servers = map[string]*runtime{}
	if err := d.St.ExpirePending(); err != nil {
		return err
	}
	if err := d.startAdmin(); err != nil {
		return err
	}
	t := time.NewTicker(5 * time.Second) // also the tick for the expiry check of SSH grants
	defer t.Stop()
	for {
		if err := d.Reconcile(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "Reconcile:", err)
		}
		d.SSH.Sweep(ctx)
		if d.Git != nil {
			d.Git.Sweep(ctx)
		}
		select {
		case <-ctx.Done():
			d.mu.Lock()
			for _, g := range d.servers {
				g.stop()
			}
			d.mu.Unlock()
			return errors.Join(ctx.Err())
		case <-t.C:
		}
	}
}
