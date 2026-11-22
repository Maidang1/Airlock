//go:build darwin && arm64 && cgo && !no_vz

package microvm

import "testing"

// SetHerdrForward records the bridge target while the VM is alive and refuses
// after Stop, so a stale relay target can never outlive a stopped machine.
func TestSetHerdrForwardLifecycle(t *testing.T) {
	v := &VM{}
	if err := v.SetHerdrForward("127.0.0.1:18520"); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	target := v.herdrTarget
	v.mu.Unlock()
	if target != "127.0.0.1:18520" {
		t.Fatalf("relay target not recorded: %q", target)
	}
	v.mu.Lock()
	v.stopped = true
	v.mu.Unlock()
	if err := v.SetHerdrForward("127.0.0.1:2"); err == nil {
		t.Fatal("expected a stopped VM to refuse a new relay target")
	}
}
