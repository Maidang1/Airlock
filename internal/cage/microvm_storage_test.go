package cage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A MicroVM profile's private data disk is environment data: storage status
// must see it, and a running MicroVM must block a migration exactly like a
// running Lima instance.
func TestStorageLocationDetectsMicroVMEnvironment(t *testing.T) {
	profile, _ := newStorageFixture(t)
	writeStorageFixture(t, filepath.Join(profile, "state", "microvm", "data.img"), []byte("disk"))
	loc, err := GetStorageLocation(profile)
	if err != nil {
		t.Fatal(err)
	}
	if !loc.HasEnvironment {
		t.Fatal("MicroVM data disk was not recognized as environment data")
	}
	if loc.Custom || loc.Backup != "" {
		t.Fatal(loc)
	}
	// A binding without a booted data disk holds no user data yet.
	if err := os.RemoveAll(filepath.Join(profile, "state", "microvm")); err != nil {
		t.Fatal(err)
	}
	loc, err = GetStorageLocation(profile)
	if err != nil {
		t.Fatal(err)
	}
	if loc.HasEnvironment {
		t.Fatal("empty microvm state must not count as environment data")
	}
}

func microVMRunningRecord(t *testing.T) runningProfile {
	t.Helper()
	pid := os.Getpid()
	return runningProfile{PID: pid, Started: processStartToken(pid), Fingerprint: "test"}
}

func TestStoppedStorageRefusesRunningMicroVM(t *testing.T) {
	profile, _ := newStorageFixture(t)
	anchor := filepath.Join(profile, "state")
	// No Lima instances at all: the guard must still examine the MicroVM.
	data, err := json.Marshal(microVMRunningRecord(t))
	if err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, filepath.Join(anchor, "microvm", "cage-running.json"), data)
	err = stoppedStorage(anchor)
	if err == nil || !strings.Contains(err.Error(), "请先停止 MicroVM") {
		t.Fatalf("running MicroVM admitted: %v", err)
	}
	// A stale record from a crashed guest must not block migrations. A high
	// PID that no longer exists reads as dead even without a start token.
	stale, err := json.Marshal(runningProfile{PID: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, filepath.Join(anchor, "microvm", "cage-running.json"), stale)
	if err = stoppedStorage(anchor); err != nil {
		t.Fatal(err)
	}
	// A corrupt record refuses rather than migrating under an unknown guest.
	writeStorageFixture(t, filepath.Join(anchor, "microvm", "cage-running.json"), []byte("{}"))
	err = stoppedStorage(anchor)
	if err == nil || !strings.Contains(err.Error(), "无法核验虚拟机进程记录") {
		t.Fatalf("corrupt running record admitted: %v", err)
	}
	// Lima guards keep working when only a .pid file exists.
	if err := os.Remove(filepath.Join(anchor, "microvm", "cage-running.json")); err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, filepath.Join(anchor, "lima", "vm", "qemu.pid"), []byte(strconv.Itoa(os.Getpid())))
	if err := stoppedStorage(anchor); err == nil {
		t.Fatal("running Lima instance admitted")
	}
}
