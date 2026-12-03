package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
	"google.golang.org/grpc"
)

// The prompts are the ones OpenSSH 10.0 (Debian trixie, as in the VM) passes to SSH_ASKPASS, recorded against a test sshd in Docker.
func TestParseAskpassPrompt(t *testing.T) {
	for _, c := range []struct {
		prompt, user, host string
		ok                 bool
	}{
		{"probe@127.0.0.1's password: ", "probe", "127.0.0.1", true},
		{"claude@srv.example.com's password: ", "claude", "srv.example.com", true},
		{"(probe@localhost) Password: ", "probe", "localhost", true},
		{"(deploy@srv.example.com) Password: \n", "deploy", "srv.example.com", true},
		// everything else is not answered
		{"The authenticity of host '127.0.0.1 (127.0.0.1)' can't be established.\nED25519 key fingerprint is SHA256:x.\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ", "", "", false},
		{"Enter passphrase for key '/home/u/.ssh/id_ed25519': ", "", "", false},
		{"Enter passphrase for key 'x@y's password: ", "", "", false},
		{"claude@host's password: \nsecond line", "", "", false},
		{"x@y's password: ; id", "", "", false},
		{"Root@host's password: ", "", "", false},
		{"", "", "", false},
	} {
		u, h, ok := parseAskpassPrompt(c.prompt)
		if ok != c.ok || u != c.user || h != c.host {
			t.Errorf("%q: got %q %q %v", c.prompt, u, h, ok)
		}
	}
}

func TestAskpassAnswerOnlyForPlainPasswordPrompts(t *testing.T) {
	calls := 0
	fetch := func(host, user string) ([]byte, bool) {
		calls++
		if host == "example.com" && user == "claude" {
			return []byte("pw"), true
		}
		return nil, false
	}
	if pw, ok := askpassAnswer("claude@example.com's password: ", "", fetch); !ok || string(pw) != "pw" {
		t.Fatalf("%q %v", pw, ok)
	}
	if _, ok := askpassAnswer("claude@other.example.com's password: ", "", fetch); ok {
		t.Fatal("another host must not get the password")
	}
	before := calls
	for _, kind := range []string{"confirm", "none"} {
		if _, ok := askpassAnswer("claude@example.com's password: ", kind, fetch); ok {
			t.Fatalf("kind %q must not be answered", kind)
		}
	}
	if _, ok := askpassAnswer("Are you sure you want to continue connecting (yes/no)? ", "", fetch); ok {
		t.Fatal("a host key question must never be answered")
	}
	if calls != before {
		t.Fatal("the daemon must not even be asked for prompts that are not password prompts")
	}
}

type pwServer struct {
	pb.UnimplementedSandboxAPIServer
	got []string
}

func (s *pwServer) SSHPassword(_ context.Context, r *pb.SSHPasswordRequest) (*pb.SSHPasswordResult, error) {
	s.got = append(s.got, r.User+"@"+r.Host)
	if r.User == "claude" && r.Host == "example.com" {
		return &pb.SSHPasswordResult{Found: true, Password: []byte("hunter2")}, nil
	}
	return &pb.SSHPasswordResult{}, nil
}

// askpassCmd end to end against a gRPC server on a unix socket: the password goes to stdout, nothing else does.
func TestAskpassCmdPrintsThePasswordOfAGrant(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("no unix sockets here:", err)
	}
	srv := grpc.NewServer()
	ps := &pwServer{}
	pb.RegisterSandboxAPIServer(srv, ps)
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(srv.Stop)
	t.Setenv("BERGFRIED_SOCKET", sock)
	t.Setenv("SSH_ASKPASS_PROMPT", "")

	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	code := askpassCmd([]string{"claude@example.com's password: "})
	w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	if code != 0 || string(out) != "hunter2\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if len(ps.got) != 1 || ps.got[0] != "claude@example.com" {
		t.Fatalf("daemon was asked: %v", ps.got)
	}
	if strings.Contains(strings.Join(ps.got, ""), "hunter2") {
		t.Fatal("password in the request")
	}
}
