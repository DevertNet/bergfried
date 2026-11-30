package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Reads of text that others wrote (pull request comments, CI job logs). Everything is bounded and cleaned: the assistant gets it
// as data, and strangers can comment on public repositories.

const (
	commentPages    = 5     // of 100 each, per kind (GitHub lists oldest first)
	maxEntries      = 100   // newest are kept
	maxBodyRunes    = 4000  // one comment
	maxBodiesRunes  = 40000 // all comments
	maxLogJobs      = 3     // failed jobs whose log is returned
	maxLogRunes     = 30000 // all log excerpts together
	linesAfterError = 40
	logKeepBytes    = 4 << 20   // the end of a log that is looked at
	logReadBytes    = 100 << 20 // read limit of one log
)

// cleanText removes control characters (except newline and tab) and invisible format characters (for example bidi overrides).
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, s)
}

// Entry is one comment or review of a pull request.
type Entry struct {
	Kind    string `json:"kind"` // comment | review | line_comment
	Author  string `json:"author"`
	Role    string `json:"role,omitempty"` // GitHub's author_association (OWNER, MEMBER, COLLABORATOR, CONTRIBUTOR, NONE …)
	Created string `json:"created"`
	State   string `json:"state,omitempty"` // reviews: APPROVED, CHANGES_REQUESTED, COMMENTED …
	Path    string `json:"path,omitempty"`
	Line    int    `json:"line,omitempty"`
	Body    string `json:"body"`
}

// Discussion is what was said on a pull request, oldest first.
type Discussion struct {
	Entries []Entry `json:"entries"`
	Omitted int     `json:"omitted,omitempty"` // older entries left out because of the size limits
	More    bool    `json:"more,omitempty"`    // GitHub has more than was read
}

// Note says in the result message that something is missing.
func (d Discussion) Note() string {
	switch {
	case d.More:
		return ", incomplete: there are more than could be read, the newest may be missing"
	case d.Omitted > 0:
		return fmt.Sprintf(", %d older ones left out", d.Omitted)
	}
	return ""
}

type commentJSON struct {
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	Role         string `json:"author_association"`
	Created      string `json:"created_at"`
	Submitted    string `json:"submitted_at"`
	State        string `json:"state"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	OriginalLine int    `json:"original_line"`
	Body         string `json:"body"`
}

// PRDiscussion reads conversation comments, reviews and line comments of a pull request.
func (c *Client) PRDiscussion(ctx context.Context, r Repo, n int) (Discussion, error) {
	var d Discussion
	for _, src := range []struct{ kind, path string }{
		{"comment", fmt.Sprintf("/repos/%s/issues/%d/comments", r, n)},
		{"review", prPath(r, n) + "/reviews"},
		{"line_comment", prPath(r, n) + "/comments"},
	} {
		for page := 1; ; page++ {
			var items []commentJSON
			if _, err := c.do(ctx, "GET", fmt.Sprintf("%s?per_page=100&page=%d", src.path, page), nil, &items); err != nil {
				return Discussion{}, err
			}
			for _, x := range items {
				// a review without text that only wraps line comments says nothing; a pending one is not published
				if src.kind == "review" && (x.State == "PENDING" || (x.State == "COMMENTED" && strings.TrimSpace(x.Body) == "")) {
					continue
				}
				e := Entry{Kind: src.kind, Author: x.User.Login, Role: x.Role, Created: x.Created, State: x.State, Path: cleanText(x.Path), Line: x.Line,
					Body: truncate(cleanText(x.Body), maxBodyRunes)}
				if e.Created == "" {
					e.Created = x.Submitted
				}
				if e.Line == 0 {
					e.Line = x.OriginalLine
				}
				d.Entries = append(d.Entries, e)
			}
			if len(items) < 100 {
				break
			}
			if page == commentPages {
				d.More = true
				break
			}
		}
	}
	sort.SliceStable(d.Entries, func(i, j int) bool { return d.Entries[i].Created < d.Entries[j].Created }) // RFC 3339, UTC
	first, size := len(d.Entries), 0
	for first > 0 && len(d.Entries)-first < maxEntries {
		l := len([]rune(d.Entries[first-1].Body))
		if size+l > maxBodiesRunes {
			break
		}
		size += l
		first--
	}
	d.Omitted, d.Entries = first, d.Entries[first:]
	return d, nil
}

// Step is one step of a job.
type Step struct {
	Number     int    `json:"number"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
}

// Job is the reduced view of a workflow job. Steps are listed only for jobs that did not succeed.
type Job struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Steps      []Step `json:"steps,omitempty"`
}

// JobLog is an excerpt of the log of one job.
type JobLog struct {
	JobID     int64  `json:"job_id"`
	Name      string `json:"name"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// CILogs are the jobs of a run (or one job) with log excerpts.
type CILogs struct {
	Jobs []Job    `json:"jobs"`
	Logs []JobLog `json:"logs"`
	// Skipped: failed jobs without a log here because of the limit; ask for them with job_id.
	Skipped []int64 `json:"skipped_failed_jobs,omitempty"`
}

// Summary is the result message.
func (l CILogs) Summary() string {
	s := fmt.Sprintf("%d jobs, %d log excerpts", len(l.Jobs), len(l.Logs))
	if len(l.Logs) == 0 {
		s += " (no failed job; pass job_id for the log of a particular one)"
	}
	if len(l.Skipped) > 0 {
		s += fmt.Sprintf(", %d more failed jobs: pass their job_id", len(l.Skipped))
	}
	return s
}

// JobLogs reads the jobs of a run and the logs of the failed ones, or with jobID > 0 that one job and its log.
func (c *Client) JobLogs(ctx context.Context, r Repo, runID, jobID int64) (CILogs, error) {
	var out CILogs
	var want []Job
	if jobID > 0 {
		var j Job
		if _, err := c.do(ctx, "GET", fmt.Sprintf("/repos/%s/actions/jobs/%d", r, jobID), nil, &j); err != nil {
			return out, err
		}
		out.Jobs, want = []Job{j}, []Job{j}
	} else {
		var d struct {
			Jobs []Job `json:"jobs"`
		}
		if _, err := c.do(ctx, "GET", fmt.Sprintf("/repos/%s/actions/runs/%d/jobs?per_page=100", r, runID), nil, &d); err != nil {
			return out, err
		}
		out.Jobs = d.Jobs
		for _, j := range d.Jobs {
			if j.Conclusion == "failure" || j.Conclusion == "timed_out" {
				if len(want) == maxLogJobs {
					out.Skipped = append(out.Skipped, j.ID)
					continue
				}
				want = append(want, j)
			}
		}
	}
	for i := range out.Jobs {
		j := &out.Jobs[i]
		j.Name = truncate(cleanText(j.Name), 200)
		if j.Conclusion == "success" && jobID <= 0 {
			j.Steps = nil
		}
		for k := range j.Steps {
			j.Steps[k].Name = truncate(cleanText(j.Steps[k].Name), 200)
		}
	}
	for _, j := range want {
		l := JobLog{JobID: j.ID, Name: truncate(cleanText(j.Name), 200)}
		raw, cut, err := c.jobLog(ctx, r, j.ID)
		if err != nil { // for example not finished yet or expired: the jobs and steps are still useful
			l.Error = truncate(err.Error(), 300)
		} else {
			var shortened bool
			l.Text, shortened = excerpt(raw, maxLogRunes/len(want))
			l.Truncated = cut || shortened
		}
		out.Logs = append(out.Logs, l)
	}
	return out, nil
}

// jobLog downloads the end of a job's log. GitHub answers with a redirect to a signed URL on another host: it is followed
// by hand with a fresh request, so the token is never sent there. Errors must not contain that URL (it grants access).
func (c *Client) jobLog(ctx context.Context, r Repo, jobID int64) ([]byte, bool, error) {
	tok, err := c.Tokens.Token()
	if err != nil {
		return nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/repos/%s/actions/jobs/%d/logs", c.Base, r, jobID), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", "bergfried")
	noFollow := *c.HTTP
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noFollow.Do(req)
	if err != nil {
		return nil, false, err
	}
	loc := resp.Header.Get("Location")
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		return nil, false, &APIError{resp.StatusCode, "no log available (job not finished yet, or the log has expired)"}
	}
	base, err := url.Parse(c.Base)
	if err != nil {
		return nil, false, err
	}
	u, err := base.Parse(loc)
	if err != nil || loc == "" || (u.Scheme != "https" && u.Scheme != base.Scheme) {
		return nil, false, errors.New("GitHub sent no usable log address")
	}
	dl, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, false, errors.New("GitHub sent no usable log address")
	}
	dl.Header.Set("User-Agent", "bergfried")
	res, err := c.HTTP.Do(dl)
	if err != nil {
		return nil, false, errors.New("the log download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("the log download failed (status %d)", res.StatusCode)
	}
	t := &tailWriter{max: logKeepBytes}
	if _, err := io.Copy(t, io.LimitReader(res.Body, logReadBytes)); err != nil {
		return nil, false, errors.New("the log download failed")
	}
	return t.bytes(), t.cut, nil
}

// tailWriter keeps the last max bytes written to it.
type tailWriter struct {
	buf bytes.Buffer
	max int
	cut bool
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if over := t.buf.Len() - t.max; over > 0 {
		t.buf.Next(over)
		t.cut = true
	}
	return len(p), nil
}

func (t *tailWriter) bytes() []byte { return t.buf.Bytes() }

var (
	ansiRe  = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")
	stampRe = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z `)
)

// excerpt cleans a log and returns at most max characters: they end shortly after the last "##[error]" line (the steps that
// run after a failure would otherwise push the error out), or at the end of the log when there is none.
func excerpt(raw []byte, max int) (string, bool) {
	s := strings.ToValidUTF8(string(raw), "?")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = cleanText(stampRe.ReplaceAllString(ansiRe.ReplaceAllString(s, ""), ""))
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	cut := false
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "##[error]") {
			if end := i + 1 + linesAfterError; end < len(lines) {
				lines, cut = lines[:end], true
			}
			break
		}
	}
	r := []rune(strings.Join(lines, "\n"))
	if len(r) > max {
		return "…" + string(r[len(r)-max:]), true
	}
	return string(r), cut
}
