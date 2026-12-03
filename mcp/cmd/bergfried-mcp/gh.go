package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
)

// ---- gh wrapper ----

const ghUsage = `usage: bergfried-mcp gh [-R owner/repo] <run|workflow|cache|api> [gh arguments]
Runs gh with the short-lived token of your active git grant (call request_git_access first); the token can read GitHub Actions
(runs, logs, artifacts) but cannot re-run, start or delete anything. Without -R the repository comes from an api path
(repos/owner/repo/...), GH_REPO or the origin remote of the current folder.`

// ghCommands are the gh subcommands the wrapper passes on. It is a guard against printing the token by accident (`gh auth
// token`, aliases, extensions), not a security boundary: during a grant git hands the same token to the assistant anyway.
var ghCommands = []string{"run", "workflow", "cache", "api"}

var (
	ghRepoRe = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	ghAPIRe  = regexp.MustCompile(`^(?:https://api\.github\.com/|/)?repos/([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)(?:[/?]|$)`)
	originRe = regexp.MustCompile(`^(?:https://(?:[^/@]+@)?github\.com/|ssh://git@github\.com/|git@github\.com:)([^?#]+?)(?:\.git)?/?$`)
)

// ghSystem is what the wrapper needs from the VM (tests replace it).
type ghSystem struct {
	environ []string
	origin  func() string                                      // URL of the origin remote of the current folder, "" if none
	run     func(args, environ []string) (code int, err error) // the real gh, with this process's stdin/stdout/stderr
}

// splitRepoFlag takes -R/--repo out of the arguments (the last one wins; nothing after "--" is touched).
func splitRepoFlag(args []string) (rest []string, repo string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return append(rest, args[i:]...), repo, nil
		case a == "-R" || a == "--repo":
			if i+1 >= len(args) {
				return nil, "", fmt.Errorf("%s needs owner/repo", a)
			}
			i++
			repo = args[i]
		case strings.HasPrefix(a, "--repo="):
			repo = strings.TrimPrefix(a, "--repo=")
		case strings.HasPrefix(a, "-R"):
			repo = strings.TrimPrefix(strings.TrimPrefix(a, "-R"), "=")
		default:
			rest = append(rest, a)
		}
	}
	return rest, repo, nil
}

func envValue(environ []string, key string) string {
	for _, e := range environ {
		if v, ok := strings.CutPrefix(e, key+"="); ok {
			return v
		}
	}
	return ""
}

// ghRepo decides which repository's grant is used.
func ghRepo(flag string, args []string, sys ghSystem) (string, error) {
	repo := flag
	if repo == "" && args[0] == "api" {
		for _, a := range args[1:] {
			if m := ghAPIRe.FindStringSubmatch(a); m != nil {
				repo = m[1]
				break
			}
		}
	}
	if repo == "" {
		repo = envValue(sys.environ, "GH_REPO")
	}
	if repo == "" {
		if m := originRe.FindStringSubmatch(strings.TrimSpace(sys.origin())); m != nil {
			repo = m[1]
		}
	}
	if repo == "" {
		return "", errors.New("which repository? pass -R owner/repo")
	}
	repo = strings.TrimPrefix(repo, "github.com/")
	if !ghRepoRe.MatchString(repo) {
		return "", fmt.Errorf("not a GitHub repository (owner/name): %q", repo)
	}
	return repo, nil
}

// ghWrapper runs `bergfried-mcp gh …` and returns the exit code. The token only goes into the environment of that one gh
// process: it is never printed or written anywhere.
func ghWrapper(args []string, errw io.Writer, c credClient, sys ghSystem) int {
	args, flag, err := splitRepoFlag(args)
	if err != nil {
		fmt.Fprintln(errw, "Bergfried:", err)
		return 2
	}
	if len(args) == 0 || !slices.Contains(ghCommands, args[0]) {
		fmt.Fprintln(errw, ghUsage)
		return 2
	}
	// gh api --verbose dumps the requests including their headers
	if args[0] == "api" && slices.ContainsFunc(args, func(a string) bool { return a == "--verbose" || strings.HasPrefix(a, "--verbose=") }) {
		fmt.Fprintln(errw, "Bergfried: --verbose is not available here (it prints the request headers)")
		return 2
	}
	repo, err := ghRepo(flag, args, sys)
	if err != nil {
		fmt.Fprintln(errw, "Bergfried:", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r, err := c.GitCredential(ctx, &pb.GitCredentialRequest{Host: "github.com", Path: repo})
	if err != nil {
		fmt.Fprintln(errw, "Bergfried: git credentials are not available:", err)
		return 1
	}
	if r.Password == "" {
		msg := r.Message
		if msg == "" {
			msg = "Bergfried: no active git access for " + repo + " – call request_git_access first."
		}
		fmt.Fprintln(errw, msg)
		return 1
	}
	var env []string
	for _, e := range sys.environ {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_REPO", "GH_HOST", "GH_DEBUG", "DEBUG": // DEBUG=api logs requests in older gh versions
		default:
			env = append(env, e)
		}
	}
	env = append(env, "GH_TOKEN="+r.Password, "GH_REPO="+repo, "GH_HOST=github.com")
	code, err := sys.run(args, env)
	if err != nil {
		fmt.Fprintln(errw, "Bergfried: gh could not be run:", err)
		return 1
	}
	return code
}

func realGhSystem() ghSystem {
	return ghSystem{
		environ: os.Environ(),
		origin: func() string {
			out, err := exec.Command("git", "config", "--get", "remote.origin.url").Output()
			if err != nil {
				return ""
			}
			return string(out)
		},
		run: func(args, environ []string) (int, error) {
			cmd := exec.Command("gh", args...)
			cmd.Env = environ
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			err := cmd.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return max(ee.ExitCode(), 1), nil // -1: killed by a signal
			}
			return 0, err
		},
	}
}
