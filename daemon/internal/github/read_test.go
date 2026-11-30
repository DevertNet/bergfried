package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPRDiscussion(t *testing.T) {
	c, mux, _ := fake(t)
	send := func(path, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
	}
	send("/repos/o/r/issues/5/comments", `[{"user":{"login":"eve"},"author_association":"NONE","created_at":"2026-01-03T00:00:00Z","body":"later\u001b\u202e!"}]`)
	send("/repos/o/r/pulls/5/reviews", `[{"user":{"login":"a"},"state":"COMMENTED","submitted_at":"2026-01-01T00:00:00Z","body":""},
		{"user":{"login":"b"},"state":"PENDING","body":"draft"},
		{"user":{"login":"c"},"author_association":"OWNER","state":"APPROVED","submitted_at":"2026-01-01T00:00:00Z","body":""}]`)
	send("/repos/o/r/pulls/5/comments", `[{"user":{"login":"d"},"created_at":"2026-01-02T00:00:00Z","path":"a.go","original_line":7,"body":"fix"}]`)
	d, err := c.PRDiscussion(context.Background(), Repo{"o", "r"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Entries) != 3 || d.Entries[0].State != "APPROVED" || d.Entries[0].Role != "OWNER" || d.Entries[1].Path != "a.go" || d.Entries[1].Line != 7 ||
		d.Entries[2].Body != "later!" || d.Entries[2].Role != "NONE" || d.More || d.Omitted != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestPRDiscussionIsBounded(t *testing.T) {
	c, mux, _ := fake(t)
	long := strings.Repeat("x", 10000)
	mux.HandleFunc("GET /repos/o/r/issues/5/comments", func(w http.ResponseWriter, r *http.Request) {
		var items []map[string]any
		for i := range 100 { // every page is full: there is always more
			items = append(items, map[string]any{"created_at": fmt.Sprintf("2026-01-01T%s:%02d:00Z", r.URL.Query().Get("page"), i%60), "body": long})
		}
		_ = json.NewEncoder(w).Encode(items)
	})
	for _, p := range []string{"reviews", "comments"} {
		mux.HandleFunc("GET /repos/o/r/pulls/5/"+p, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `[]`) })
	}
	d, err := c.PRDiscussion(context.Background(), Repo{"o", "r"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, e := range d.Entries {
		size += len([]rune(e.Body))
	}
	if !d.More || d.Omitted == 0 || len(d.Entries) == 0 || size > maxBodiesRunes {
		t.Fatalf("more=%v omitted=%d entries=%d size=%d", d.More, d.Omitted, len(d.Entries), size)
	}
}

func TestJobLogsNeverSendTheTokenToTheDownloadHost(t *testing.T) {
	var blobAuth []string
	blob := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blobAuth = append(blobAuth, r.Header.Get("Authorization"))
		io.WriteString(w, "2026-01-01T00:00:00.1234567Z \x1b[31mboom\x1b[0m\r\n2026-01-01T00:00:01Z ##[error]exit 1\r\n"+strings.Repeat("cleanup\n", 500))
	}))
	defer blob.Close()
	c, mux, _ := fake(t)
	mux.HandleFunc("GET /repos/o/r/actions/runs/9/jobs", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"jobs":[{"id":1,"name":"ok","conclusion":"success","steps":[{"number":1,"name":"a","conclusion":"success"}]},
			{"id":2,"name":"test","conclusion":"failure","steps":[{"number":1,"name":"run","conclusion":"failure"}]}]}`)
	})
	mux.HandleFunc("GET /repos/o/r/actions/jobs/2/logs", func(w http.ResponseWriter, r *http.Request) {
		// the same host as the API on purpose: Go's own redirect handling would keep the Authorization header here
		http.Redirect(w, r, blob.URL+"/log?sig=secret", http.StatusFound)
	})
	l, err := c.JobLogs(context.Background(), Repo{"o", "r"}, 9, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(blobAuth) != 1 || blobAuth[0] != "" {
		t.Fatalf("the token reached the download host: %q", blobAuth)
	}
	if len(l.Jobs) != 2 || l.Jobs[0].Steps != nil || len(l.Jobs[1].Steps) != 1 || len(l.Logs) != 1 || !l.Logs[0].Truncated {
		t.Fatalf("%+v", l)
	}
	text := l.Logs[0].Text
	if !strings.HasPrefix(text, "boom\n##[error]exit 1\n") || strings.Count(text, "cleanup") != linesAfterError {
		t.Fatalf("%q", text)
	}
	// a failing download must not leak the signed address
	blob.Close()
	l, err = c.JobLogs(context.Background(), Repo{"o", "r"}, 9, 0)
	if err != nil || l.Logs[0].Error == "" || strings.Contains(l.Logs[0].Error, "sig=") {
		t.Fatalf("%v %+v", err, l)
	}
}

func TestExcerptKeepsTheEnd(t *testing.T) {
	got, cut := excerpt([]byte(strings.Repeat("a\n", 100)+"end"), 10)
	if !cut || !strings.HasSuffix(got, "end") || len([]rune(got)) != 11 {
		t.Fatalf("%q %v", got, cut)
	}
	w := &tailWriter{max: 4}
	_, _ = w.Write([]byte("abc"))
	_, _ = w.Write([]byte("defgh"))
	if string(w.bytes()) != "efgh" || !w.cut {
		t.Fatalf("%q", w.bytes())
	}
}
