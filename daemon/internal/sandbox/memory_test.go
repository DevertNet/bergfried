package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevertNet/bergfried/daemon/internal/lima"
	"github.com/DevertNet/bergfried/daemon/internal/store"
)

// memFake is a limactl with one VM: edit needs it stopped, as Lima does.
type memFake struct {
	status   string
	mem      int64 // GiB
	calls    []string
	failEdit bool
	maxStart int64 // starting with more memory fails
}

func (f *memFake) Run(_ context.Context, a ...string) ([]byte, error) {
	line := strings.Join(a, " ")
	switch a[0] {
	case "list":
		return fmt.Appendf(nil, `{"name":"bergfried-shop","status":%q,"memory":%d}`+"\n", f.status, f.mem*gib), nil
	case "stop":
		f.status = "Stopped"
	case "start":
		if f.maxStart > 0 && f.mem > f.maxStart {
			f.calls = append(f.calls, "start-failed")
			return nil, errors.New("not enough memory")
		}
		f.status = "Running"
	case "edit":
		if strings.Contains(line, "--memory") {
			if f.status != "Stopped" || f.failEdit {
				return nil, errors.New("edit refused")
			}
			if _, err := fmt.Sscan(a[len(a)-1], &f.mem); err != nil {
				return nil, err
			}
		} else {
			return nil, nil
		}
	default:
		return nil, nil
	}
	f.calls = append(f.calls, line)
	return nil, nil
}

func (f *memFake) RunStdin(context.Context, io.Reader, ...string) ([]byte, error) { return nil, nil }

func memMgr(t *testing.T, f *memFake) *Manager {
	st, err := store.Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddSandbox(store.Sandbox{Name: "shop", VM: "bergfried-shop", TemplateVersion: 3, Created: time.Now()})
	bin := filepath.Join(t.TempDir(), "bergfried-mcp")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BERGFRIED_MCP_BIN", bin)
	t.Setenv("LIMA_HOME", t.TempDir())
	return &Manager{L: lima.Client{R: f}, S: st, Actor: "t", Home: t.TempDir(), HostMemory: func() int64 { return 32 * gib }}
}

func TestSetMemoryRestartsARunningVM(t *testing.T) {
	f := &memFake{status: "Running", mem: 6}
	m := memMgr(t, f)
	if err := m.SetMemory(context.Background(), "shop", 10); err != nil {
		t.Fatal(err)
	}
	want := []string{"stop bergfried-shop", "edit --tty=false bergfried-shop --memory 10", "start"}
	if f.mem != 10 || f.status != "Running" || len(f.calls) != 3 || !strings.HasPrefix(f.calls[0], "stop") || f.calls[1] != want[1] || !strings.HasPrefix(f.calls[2], want[2]) {
		t.Fatalf("%d %s %q", f.mem, f.status, f.calls)
	}
}

func TestSetMemoryLeavesAStoppedVMStopped(t *testing.T) {
	f := &memFake{status: "Stopped", mem: 6}
	m := memMgr(t, f)
	if err := m.SetMemory(context.Background(), "shop", 4); err != nil {
		t.Fatal(err)
	}
	if f.mem != 4 || f.status != "Stopped" || len(f.calls) != 1 {
		t.Fatalf("%d %s %q", f.mem, f.status, f.calls)
	}
}

func TestSetMemoryRefusesBadValuesWithoutTouchingTheVM(t *testing.T) {
	f := &memFake{status: "Running", mem: 6}
	m := memMgr(t, f)
	for _, n := range []int{-1, 0, 1, 31, 1000} { // 32 GiB host: 2 stay for macOS
		if err := m.SetMemory(context.Background(), "shop", n); err == nil {
			t.Fatal("accepted", n)
		}
	}
	if err := m.SetMemory(context.Background(), "shop", 6); err != nil { // unchanged: no restart
		t.Fatal(err)
	}
	if err := m.SetMemory(context.Background(), "nope", 8); err == nil {
		t.Fatal("unknown sandbox")
	}
	if len(f.calls) != 0 {
		t.Fatalf("%q", f.calls)
	}
	f.status = "Broken"
	if err := m.SetMemory(context.Background(), "shop", 8); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v %q", err, f.calls)
	}
}

func TestSetMemoryBringsTheVMBack(t *testing.T) {
	// the edit fails: the VM runs again with the old value
	f := &memFake{status: "Running", mem: 6, failEdit: true}
	if err := memMgr(t, f).SetMemory(context.Background(), "shop", 8); err == nil || f.mem != 6 || f.status != "Running" {
		t.Fatalf("%v %d %s", err, f.mem, f.status)
	}
	// the VM does not start with the new value: the old one is restored
	f = &memFake{status: "Running", mem: 6, maxStart: 6}
	err := memMgr(t, f).SetMemory(context.Background(), "shop", 20)
	if err == nil || !strings.Contains(err.Error(), "restored") || f.mem != 6 || f.status != "Running" {
		t.Fatalf("%v %d %s %q", err, f.mem, f.status, f.calls)
	}
}
