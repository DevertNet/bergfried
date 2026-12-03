package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
)

type ghCall struct {
	args, env []string
}

func runGh(args []string, c credClient, origin string, environ []string, exit int) (int, string, []ghCall) {
	var errw bytes.Buffer
	var calls []ghCall
	code := ghWrapper(args, &errw, c, ghSystem{
		environ: environ,
		origin:  func() string { return origin },
		run: func(a, e []string) (int, error) {
			calls = append(calls, ghCall{a, e})
			return exit, nil
		},
	})
	return code, errw.String(), calls
}

func granted() *fakeCred {
	return &fakeCred{res: &pb.GitCredentialResult{Username: "x-access-token", Password: "ghs_secret"}}
}

func TestGhRunsWithTheGrantTokenInItsEnvironmentOnly(t *testing.T) {
	f := granted()
	environ := []string{"PATH=/usr/bin", "GH_TOKEN=old", "GITHUB_TOKEN=old2", "GH_DEBUG=api", "DEBUG=api", "GH_HOST=evil.example", "GH_REPO=x/y"}
	code, errw, calls := runGh([]string{"-R", "o/r", "run", "download", "5"}, f, "", environ, 3)
	if code != 3 || errw != "" || len(calls) != 1 {
		t.Fatal(code, errw, calls)
	}
	if !slices.Equal(calls[0].args, []string{"run", "download", "5"}) {
		t.Fatalf("%v", calls[0].args)
	}
	if !slices.Equal(calls[0].env, []string{"PATH=/usr/bin", "GH_TOKEN=ghs_secret", "GH_REPO=o/r", "GH_HOST=github.com"}) {
		t.Fatalf("%v", calls[0].env)
	}
	if len(f.seen) != 1 || f.seen[0].Host != "github.com" || f.seen[0].Path != "o/r" {
		t.Fatalf("%+v", f.seen)
	}
}

func TestGhFindsTheRepository(t *testing.T) {
	for _, c := range []struct {
		args   []string
		origin string
		env    []string
		want   string
	}{
		{args: []string{"run", "list", "--repo=o/flag"}, origin: "https://github.com/o/origin.git", want: "o/flag"},
		{args: []string{"run", "list", "-Ro/short"}, want: "o/short"},
		{args: []string{"run", "list", "--repo", "github.com/o/host"}, want: "o/host"},
		{args: []string{"api", "repos/o/path/actions/runs"}, origin: "https://github.com/o/origin", want: "o/path"},
		{args: []string{"api", "-X", "GET", "/repos/o/path?per_page=1"}, want: "o/path"},
		{args: []string{"api", "repos/{owner}/{repo}/actions/runs"}, origin: "git@github.com:o/origin.git\n", want: "o/origin"},
		{args: []string{"run", "list"}, env: []string{"GH_REPO=o/env"}, origin: "https://github.com/o/origin", want: "o/env"},
		{args: []string{"run", "list"}, origin: "https://github.com/o/my.repo.git", want: "o/my.repo"},
		{args: []string{"run", "list"}, origin: "ssh://git@github.com/o/ssh.git", want: "o/ssh"},
	} {
		f := granted()
		code, errw, calls := runGh(c.args, f, c.origin, c.env, 0)
		if code != 0 || len(calls) != 1 || f.seen[0].Path != c.want {
			t.Fatalf("%v: %d %q %+v", c.args, code, errw, f.seen)
		}
	}
	// arguments after "--" belong to gh
	rest, repo, err := splitRepoFlag([]string{"run", "--", "-R", "x"})
	if err != nil || repo != "" || !slices.Equal(rest, []string{"run", "--", "-R", "x"}) {
		t.Fatal(rest, repo, err)
	}
}

func TestGhRefusesWithoutAskingForAToken(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"auth", "token"},
		{"-R", "o/r", "auth", "status", "--show-token"},
		{"alias", "set", "x", "!env"},
		{"extension", "install", "o/x"},
		{"--help"},
		{"-R", "o/r", "api", "--verbose", "rate_limit"},
		{"run", "list"}, // no repository
		{"run", "list", "-R"},
		{"run", "list", "-R", "gitlab.com/o/r"},
	} {
		f := granted()
		code, errw, calls := runGh(args, f, "https://gitlab.com/o/r.git", nil, 0)
		if code != 2 || errw == "" || len(calls) != 0 || len(f.seen) != 0 {
			t.Fatalf("%v: %d %q %v %v", args, code, errw, calls, f.seen)
		}
	}
}

func TestGhWithoutGrantDoesNotRun(t *testing.T) {
	f := &fakeCred{res: &pb.GitCredentialResult{Message: "Bergfried: no active git access – call request_git_access first."}}
	code, errw, calls := runGh([]string{"-R", "o/r", "run", "list"}, f, "", nil, 0)
	if code != 1 || len(calls) != 0 || !strings.Contains(errw, "request_git_access") {
		t.Fatal(code, errw, calls)
	}
	f = &fakeCred{err: errors.New("socket gone")}
	code, errw, calls = runGh([]string{"-R", "o/r", "run", "list"}, f, "", nil, 0)
	if code != 1 || len(calls) != 0 || !strings.Contains(errw, "not available") {
		t.Fatal(code, errw, calls)
	}
}
