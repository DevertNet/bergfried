package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	gib = int64(1) << 30
	// MinMemoryGiB: less is not enough for the assistants and their tools.
	MinMemoryGiB = 2
	// MaxMemoryGiB: upper bound when the memory of the Mac cannot be read.
	MaxMemoryGiB = 512
	// hostReserveGiB stays free for macOS itself.
	hostReserveGiB = 2
)

// hostMemory returns the physical memory of the Mac in bytes, 0 when unknown.
func (m *Manager) hostMemory() int64 {
	if m.HostMemory != nil {
		return m.HostMemory()
	}
	if runtime.GOOS != "darwin" {
		return 0
	}
	b, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// SetMemory changes the memory of a sandbox VM. Lima changes only stopped instances: a running VM is stopped, edited and started
// again (everything running in it ends; the Claude entries and OpenCode that were on come back, see Start). A stopped VM stays
// stopped. When the VM does not start with the new value, the old one is restored and the VM started again.
func (m *Manager) SetMemory(ctx context.Context, name string, memGiB int) error {
	s, err := m.S.GetSandbox(name)
	if err != nil {
		return err
	}
	max := int64(MaxMemoryGiB)
	if h := m.hostMemory(); h > 0 {
		max = h/gib - hostReserveGiB
	}
	if memGiB < MinMemoryGiB || int64(memGiB) > max {
		return fmt.Errorf("memory must be between %d and %d GiB", MinMemoryGiB, max)
	}
	list, err := m.L.List(ctx)
	if err != nil {
		return err
	}
	status, old, found := "", int64(0), false
	for _, i := range list {
		if i.Name == s.VM {
			status, old, found = i.Status, i.Memory, true
		}
	}
	if !found {
		return fmt.Errorf("the VM %s does not exist", s.VM)
	}
	if status != "Running" && status != "Stopped" {
		return fmt.Errorf("the VM is in the state %q: stop or start it first", status)
	}
	want := int64(memGiB) * gib
	if old == want {
		return nil
	}
	running := status == "Running"
	if running {
		progress(ctx, "Stopping VM")
		if err := m.Stop(ctx, name); err != nil {
			return err
		}
	}
	progress(ctx, "Changing memory")
	if err := m.L.EditMemory(ctx, s.VM, float64(memGiB)); err != nil {
		if running { // nothing changed: bring the VM back
			if serr := m.Start(ctx, name); serr != nil {
				return fmt.Errorf("memory not changed: %w; the VM could not be started again: %v", err, serr)
			}
		}
		return fmt.Errorf("memory not changed: %w", err)
	}
	m.audit("sandbox.memory", name, "", fmt.Sprintf("%.2g -> %d GiB", float64(old)/float64(gib), memGiB))
	if !running {
		return nil
	}
	serr := m.Start(ctx, name)
	if serr == nil {
		return nil
	}
	if old <= 0 {
		return fmt.Errorf("memory changed, but the VM did not start: %w", serr)
	}
	progress(ctx, "Start failed, restoring the old memory")
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	_ = m.L.Stop(rctx, s.VM) // the failed start may have left it half running
	if err := m.L.EditMemory(rctx, s.VM, float64(old)/float64(gib)); err != nil {
		return fmt.Errorf("the VM did not start with %d GiB (%v) and the old value could not be restored: %w", memGiB, serr, err)
	}
	m.audit("sandbox.memory_restored", name, "", serr.Error())
	if err := m.Start(rctx, name); err != nil {
		return fmt.Errorf("the VM did not start with %d GiB (%v); the old memory is restored, but the start failed again: %w", memGiB, serr, err)
	}
	return fmt.Errorf("the VM did not start with %d GiB, the old memory is restored: %w", memGiB, serr)
}
