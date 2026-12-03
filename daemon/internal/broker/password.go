package broker

import (
	"strings"
	"sync"

	"github.com/DevertNet/bergfried/daemon/internal/store"
)

// MaxPasswordLen limits the password typed for a grant (ssh itself accepts far less than this).
const MaxPasswordLen = 1024

// passwordStore holds the passwords of password grants by grant id. Memory only: never written to disk, never logged or audited,
// removed when the grant ends (revoked, expired) and lost when the daemon stops (an extension then needs a new request).
type passwordStore struct {
	mu sync.Mutex
	m  map[int64][]byte
}

func (b *Broker) setPassword(id int64, pw []byte) {
	b.pw.mu.Lock()
	defer b.pw.mu.Unlock()
	if b.pw.m == nil {
		b.pw.m = map[int64][]byte{}
	}
	if old := b.pw.m[id]; old != nil {
		clear(old)
	}
	b.pw.m[id] = append([]byte(nil), pw...)
}

func (b *Broker) hasPassword(id int64) bool {
	b.pw.mu.Lock()
	defer b.pw.mu.Unlock()
	return b.pw.m[id] != nil
}

func (b *Broker) dropPassword(id int64) {
	b.pw.mu.Lock()
	defer b.pw.mu.Unlock()
	if pw := b.pw.m[id]; pw != nil {
		clear(pw)
	}
	delete(b.pw.m, id)
}

// sweepPasswords wipes the passwords of grants that are no longer active.
func (b *Broker) sweepPasswords(active map[int64]bool) {
	b.pw.mu.Lock()
	defer b.pw.mu.Unlock()
	for id, pw := range b.pw.m {
		if !active[id] {
			clear(pw)
			delete(b.pw.m, id)
		}
	}
}

// sameHost compares two host names without their ":port" part (the prompt of ssh names only the host).
func sameHost(a, b string) bool {
	ha, _, _ := strings.Cut(a, ":")
	hb, _, _ := strings.Cut(b, ":")
	return ha != "" && strings.EqualFold(ha, hb)
}

// Password returns a copy of the password of an active password grant of this sandbox for user@host. ok=false: there is none (no grant,
// other host or user, key grant, or the password was lost with a daemon restart). The grant id is returned for the audit log.
func (b *Broker) Password(sandbox, host, user string) (pw []byte, grant int64, ok bool) {
	for _, g := range b.active(sandbox) {
		if g.Auth != store.AuthPassword || g.User != user || !sameHost(g.Host, host) {
			continue
		}
		b.pw.mu.Lock()
		p := b.pw.m[g.ID]
		out := append([]byte(nil), p...)
		b.pw.mu.Unlock()
		if p != nil {
			return out, g.ID, true
		}
	}
	return nil, 0, false
}
