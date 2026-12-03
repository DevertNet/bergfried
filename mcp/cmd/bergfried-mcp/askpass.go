package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// SSH asks for a password through the SSH_ASKPASS program. The prompt names user and host:
//
//	password authentication:     "user@host's password: "
//	keyboard-interactive:        "(user@host) Password: "  (the server's own prompt behind a "(user@host) " prefix)
//
// Only these two forms are answered. Everything else (key passphrases, host key confirmation, other questions) is not handled here.
var (
	askpassPasswordRe = regexp.MustCompile(`^([a-z_][a-z0-9_-]{0,31})@([A-Za-z0-9][A-Za-z0-9.-]{0,251}[A-Za-z0-9]|[A-Za-z0-9])'s password: ?$`)
	askpassKbdRe      = regexp.MustCompile(`^\(([a-z_][a-z0-9_-]{0,31})@([A-Za-z0-9][A-Za-z0-9.-]{0,251}[A-Za-z0-9]|[A-Za-z0-9])\) .*[Pp]assword.*: ?$`)
)

// parseAskpassPrompt returns user and host of a password prompt of ssh (ok=false for any other prompt).
func parseAskpassPrompt(prompt string) (user, host string, ok bool) {
	prompt = strings.TrimRight(prompt, "\r\n")
	for _, re := range []*regexp.Regexp{askpassPasswordRe, askpassKbdRe} {
		if m := re.FindStringSubmatch(prompt); m != nil {
			return m[1], m[2], true
		}
	}
	return "", "", false
}

// askpassAnswer decides what the askpass program prints. fetch asks the daemon for the password of an active password grant of this
// sandbox. The password is returned only for a plain password prompt (SSH_ASKPASS_PROMPT empty) whose user@host has such a grant.
func askpassAnswer(prompt, promptKind string, fetch func(host, user string) ([]byte, bool)) (pw []byte, ok bool) {
	if promptKind != "" { // "confirm" (host key question) and "none" (message) are no password prompts
		return nil, false
	}
	user, host, parsed := parseAskpassPrompt(prompt)
	if !parsed {
		return nil, false
	}
	return fetch(host, user)
}

// askpassCmd is `bergfried-mcp ssh-askpass <prompt>`, called by ssh (SSH_ASKPASS) from the ssh wrapper of the VM. It prints the
// password of an active password grant, or falls back to the terminal (if there is one), or fails (ssh then reports "Permission denied").
func askpassCmd(args []string) int {
	prompt := strings.Join(args, " ")
	kind := os.Getenv("SSH_ASKPASS_PROMPT")
	fetch := func(host, user string) ([]byte, bool) {
		sock := os.Getenv("BERGFRIED_SOCKET")
		if sock == "" {
			sock = fmt.Sprintf("/run/user/%d/bergfried.sock", os.Getuid())
		}
		conn, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return nil, false
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r, err := pb.NewSandboxAPIClient(conn).SSHPassword(ctx, &pb.SSHPasswordRequest{Host: host, User: user})
		if err != nil || !r.Found {
			return nil, false
		}
		return r.Password, true
	}
	if pw, ok := askpassAnswer(prompt, kind, fetch); ok {
		defer clear(pw)
		fmt.Fprintf(os.Stdout, "%s\n", pw)
		return 0
	}
	return askpassTTY(prompt, kind)
}

// askpassTTY is the fallback for everything that is not an answered password prompt: a person at a terminal of the VM can still type a
// passphrase or confirm a host key. Without a terminal (an assistant's command) it fails, which ssh reports as a refused login.
func askpassTTY(prompt, kind string) int {
	if kind == "none" {
		fmt.Fprintln(os.Stderr, prompt)
		return 0
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return 1
	}
	defer tty.Close()
	fmt.Fprint(tty, prompt)
	if kind == "confirm" {
		line, _ := bufio.NewReader(tty).ReadString('\n')
		if strings.EqualFold(strings.TrimSpace(line), "yes") || strings.EqualFold(strings.TrimSpace(line), "y") {
			return 0
		}
		return 1
	}
	stty := func(arg string) {
		c := exec.Command("stty", arg)
		c.Stdin = tty
		_ = c.Run()
	}
	if !strings.Contains(prompt, "(yes/no") { // a host key question is answered in the open, a passphrase or password is not echoed
		stty("-echo")
		defer func() { stty("echo"); fmt.Fprintln(tty) }()
	}
	line, err := bufio.NewReader(tty).ReadString('\n')
	if err != nil && line == "" {
		return 1
	}
	fmt.Fprintln(os.Stdout, strings.TrimRight(line, "\r\n"))
	return 0
}
