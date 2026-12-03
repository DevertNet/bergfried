package broker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/store"
	pb "github.com/DevertNet/bergfried/proto/gen/bergfried/v1"
	"golang.org/x/crypto/ssh"
)

const testPassword = "s3cret pw!"

// pwGrant makes a password grant through the real request/decision path.
func pwGrant(t *testing.T, s *Service, host string) *pb.SSHAccessResult {
	t.Helper()
	s.Asker = &autoAsker{s, Decision{Allow: true, Minutes: 30, User: "claude", Auth: store.AuthPassword, Password: []byte(testPassword)}}
	res, err := s.RequestSSH(context.Background(), "shop", "main", host, "", 15, "deploy")
	if err != nil || res.Verdict != pb.Verdict_VERDICT_ALLOWED {
		t.Fatalf("%v %v", res, err)
	}
	return res
}

func TestPasswordGrantIsIssuedOnlyForItsSandboxHostAndUser(t *testing.T) {
	s, f, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	res := pwGrant(t, s, "Example.com")
	if !strings.Contains(res.Message, "password login") || strings.Contains(res.Message, testPassword) {
		t.Fatalf("message for the assistant: %q", res.Message)
	}
	gs, _ := f.b.St.ListGrants(true, f.now)
	if len(gs) != 1 || gs[0].Auth != store.AuthPassword || gs[0].KeyFP != "" || gs[0].Host != "example.com" {
		t.Fatalf("%+v", gs)
	}
	if pw, ok := s.PasswordFor("shop", "example.com", "claude"); !ok || string(pw) != testPassword {
		t.Fatalf("pw=%q ok=%v", pw, ok)
	}
	// ssh names the host without a port; case does not matter
	if _, ok := s.PasswordFor("shop", "EXAMPLE.com", "claude"); !ok {
		t.Fatal("host name compare must ignore case")
	}
	for name, c := range map[string][3]string{
		"other sandbox": {"other", "example.com", "claude"},
		"other host":    {"shop", "evil.example.org", "claude"},
		"other user":    {"shop", "example.com", "root"},
		"bad host":      {"shop", "example.com\nx", "claude"},
		"bad user":      {"shop", "example.com", "claude;id"},
		"empty":         {"shop", "", ""},
	} {
		if pw, ok := s.PasswordFor(c[0], c[1], c[2]); ok || pw != nil {
			t.Fatalf("%s: password must not be issued", name)
		}
	}
}

func TestPasswordIsNeverStoredOrAudited(t *testing.T) {
	s, f, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	pwGrant(t, s, "example.com")
	_, _ = s.PasswordFor("shop", "example.com", "claude")
	_, _ = s.PasswordFor("shop", "nope.example.com", "claude")
	var issued, refused bool
	es, _ := f.b.St.AuditList(100)
	for _, e := range es {
		if strings.Contains(e.Detail, testPassword) || strings.Contains(e.Event, testPassword) {
			t.Fatalf("password in the audit log: %+v", e)
		}
		issued = issued || e.Event == "ssh.password_issued"
		refused = refused || e.Event == "ssh.password_refused"
	}
	if !issued || !refused {
		t.Fatalf("hand-outs and refusals must be audited (issued=%v refused=%v)", issued, refused)
	}
	g, _ := f.b.St.GetGrant(1)
	if strings.Contains(strings.Join(g.HostKeys, ",")+g.KeyFP+g.Reason+g.User+g.Host, testPassword) {
		t.Fatal("password in the grant row")
	}
}

func TestPasswordIsWipedWhenTheGrantEnds(t *testing.T) {
	// expiry
	s, f, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	pwGrant(t, s, "example.com")
	f.now = f.now.Add(31 * time.Minute)
	if _, ok := s.PasswordFor("shop", "example.com", "claude"); ok {
		t.Fatal("an expired grant must not hand out the password")
	}
	s.Sweep(context.Background())
	if f.b.hasPassword(1) {
		t.Fatal("the password of an expired grant must be wiped from memory")
	}
	// revocation
	s2, f2, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	pwGrant(t, s2, "example.com")
	if err := s2.Revoke(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.PasswordFor("shop", "example.com", "claude"); ok || f2.b.hasPassword(1) {
		t.Fatal("a revoked grant must not hand out the password and must wipe it")
	}
}

func TestPasswordGrantNeedsAPasswordAndIsExtendableOnlyWithIt(t *testing.T) {
	s, f, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	for name, pw := range map[string][]byte{"empty": nil, "too long": []byte(strings.Repeat("x", MaxPasswordLen+1))} {
		id, _ := f.b.St.AddRequest(store.Request{Sandbox: "shop", Kind: "ssh", Path: "example.com", Status: "pending"})
		s.mu.Lock()
		s.waiters[id] = &pending{ch: make(chan pendingResult, 1), info: SSHInfo{Source: "known_hosts", HostKeyFPs: []string{"SHA256:abc"}}}
		s.mu.Unlock()
		if _, err := s.DecideSSH(Decision{ID: id, Allow: true, Minutes: 10, User: "claude", Auth: store.AuthPassword, Password: pw}); err == nil {
			t.Fatalf("%s password must be refused", name)
		}
	}
	pwGrant(t, s, "example.com")
	if _, err := s.Extend(context.Background(), 1, 30); err != nil {
		t.Fatalf("extend with the password in memory: %v", err)
	}
	f.b.dropPassword(1) // what a daemon restart does
	if _, err := s.Extend(context.Background(), 1, 30); err == nil {
		t.Fatal("a grant whose password is gone must not be extended")
	}
}

func TestPasswordIsNotIssuedForKeyGrantsAndKeyGrantsLeakNoPassword(t *testing.T) {
	s, f, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	f.grant(t, "shop", 5, false) // key grant for host "srv"
	if _, ok := s.PasswordFor("shop", "srv", "claude"); ok {
		t.Fatal("a key grant has no password")
	}
}

func TestPasswordGrantOffersNoKeysToTheAgent(t *testing.T) {
	_, f, _ := svcFx(t, "known_hosts", []string{"SHA256:abc"})
	// a password grant that (wrongly) carries a key fingerprint must still never make that key usable
	_, err := f.b.St.AddGrant(store.SSHGrant{Sandbox: "shop", Host: "srv", KeyFP: ssh.FingerprintSHA256(f.userKey.PublicKey()), User: "claude",
		HostKeys: []string{"SHA256:abc"}, Expires: f.now.Add(10 * time.Minute), Auth: store.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	ks, err := f.b.NewConn("shop").List()
	if err != nil || len(ks) != 0 {
		t.Fatalf("agent keys for a password grant: %v %v", ks, err)
	}
}

func TestRenderSSHConfigForPasswordGrant(t *testing.T) {
	out := RenderSSHConfig([]store.SSHGrant{
		{Host: "pw.example.com", User: "claude", Auth: store.AuthPassword},
		{Host: "key.example.com", User: "claude"},
	})
	pw, key, _ := strings.Cut(out, "Host key.example.com")
	if !strings.Contains(pw, "PubkeyAuthentication no") || !strings.Contains(pw, "PreferredAuthentications password,keyboard-interactive") {
		t.Fatalf("password block:\n%s", out)
	}
	if strings.Contains(key, "PubkeyAuthentication") || strings.Contains(key, "PreferredAuthentications") {
		t.Fatalf("a key grant must stay unchanged:\n%s", out)
	}
}
