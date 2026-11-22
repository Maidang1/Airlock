package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The kit probe is a small contract: marker answers classify into
// supported/missing, and transport failures stay distinguishable from an old
// image. Admission and caching wrap that contract.
func TestMicroVMClaudeKitProbeAndCache(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	var probes atomic.Int32
	s.microClaudeKit.probe = func(context.Context) (bool, bool) {
		probes.Add(1)
		return true, true
	}
	if supported, reachable := s.microVMClaudeKitSupported(context.Background()); !supported || !reachable {
		t.Fatal(supported, reachable)
	}
	if probes.Load() != 1 {
		t.Fatal("first read did not probe", probes.Load())
	}
	// A fresh cache answers without another guest round trip.
	if supported, reachable := s.microVMClaudeKitSupported(context.Background()); !supported || !reachable || probes.Load() != 1 {
		t.Fatal("cache was not used", probes.Load())
	}
	if !s.microVMClaudeKitCachedOK() {
		t.Fatal("cached kit state should be positive")
	}
	// A stale cache refreshes on the next read.
	s.microClaudeKit.mu.Lock()
	s.microClaudeKit.checked = time.Now().Add(-2 * microVMKitCacheTTL)
	s.microClaudeKit.mu.Unlock()
	if _, _ = s.microVMClaudeKitSupported(context.Background()); probes.Load() != 2 {
		t.Fatal("stale cache did not refresh", probes.Load())
	}

	// A missing kit is cached as a negative answer, so panel polls keep
	// working without re-probing, while the rebuild hint stays available.
	s.microClaudeKit.probe = func(context.Context) (bool, bool) { return false, true }
	s.microClaudeKit.mu.Lock()
	s.microClaudeKit.checked = time.Time{}
	s.microClaudeKit.mu.Unlock()
	if supported, reachable := s.microVMClaudeKitSupported(context.Background()); supported || !reachable {
		t.Fatal(supported, reachable)
	}
	if s.microVMClaudeKitCachedOK() {
		t.Fatal("missing kit must not count as cached-ok")
	}

	// An unreachable guest never poisons the cache.
	s.microClaudeKit.probe = func(context.Context) (bool, bool) { return false, false }
	s.microClaudeKit.mu.Lock()
	s.microClaudeKit.checked = time.Time{}
	s.microClaudeKit.mu.Unlock()
	if _, reachable := s.microVMClaudeKitSupported(context.Background()); reachable {
		t.Fatal("transport failure reported as reachable")
	}
	if s.microVMClaudeKitCachedOK() {
		t.Fatal("unreachable guest must not count as cached-ok")
	}

	// Non-MicroVM servers bypass the probe entirely.
	plain := testServer(t)
	plain.microClaudeKit.probe = func(context.Context) (bool, bool) {
		t.Error("non-MicroVM server must not probe the kit")
		return false, false
	}
	if supported, reachable := plain.probeMicroVMClaudeKit(context.Background()); !supported || !reachable {
		t.Fatal(supported, reachable)
	}
}

func TestMicroVMClaudeTerminalAdmission(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	s.microClaudeKit.probe = func(context.Context) (bool, bool) { return true, true }
	if err := s.requireMicroVMClaudeKit(); err != nil {
		t.Fatal(err)
	}
	reset := func() {
		t.Helper()
		s.microClaudeKit.mu.Lock()
		s.microClaudeKit.checked, s.microClaudeKit.ok = time.Time{}, false
		s.microClaudeKit.mu.Unlock()
	}
	reset()
	s.microClaudeKit.probe = func(context.Context) (bool, bool) { return false, true }
	if err := s.requireMicroVMClaudeKit(); err == nil || !strings.Contains(err.Error(), "make microvm-image") {
		t.Fatal(err)
	}
	reset()
	s.microClaudeKit.probe = func(context.Context) (bool, bool) { return false, false }
	if err := s.requireMicroVMClaudeKit(); err == nil || !strings.Contains(err.Error(), "暂时无法确认") {
		t.Fatal(err)
	}
	// Admission refreshes a stale cache, so a freshly rebuilt image is picked
	// up without a server restart.
	s.microClaudeKit.probe = func(context.Context) (bool, bool) { return true, true }
	s.microClaudeKit.mu.Lock()
	s.microClaudeKit.checked = time.Now().Add(-2 * microVMKitCacheTTL)
	s.microClaudeKit.ok = false
	s.microClaudeKit.mu.Unlock()
	if err := s.requireMicroVMClaudeKit(); err != nil {
		t.Fatal(err)
	}
	if !s.microVMClaudeKitCachedOK() {
		t.Fatal("admission did not refresh the cached kit state")
	}
}

// The panel explains kit-less images with the rebuild hint and never touches
// the account helper; a kit-bearing MicroVM runs the normal discovery flow.
func TestClaudePanelMicroVMKitStates(t *testing.T) {
	for _, tc := range []struct {
		name            string
		supported       bool
		reachable       bool
		wantStatus      string
		wantError       string
		accountProbes   int32
		skipGuestProbes bool
	}{
		{name: "kit missing", supported: false, reachable: true, wantStatus: "unsupported", wantError: "make microvm-image", accountProbes: 0, skipGuestProbes: true},
		{name: "kit present", supported: true, reachable: true, wantStatus: "signed_out", wantError: "", accountProbes: 1, skipGuestProbes: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			s.ready = true
			s.microGuest = &microVMRuntime{}
			s.microClaudeKit.probe = func(context.Context) (bool, bool) { return tc.supported, tc.reachable }
			var probes atomic.Int32
			s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
				probes.Add(1)
				return claudeGuestSnapshot{}, nil
			}
			if tc.skipGuestProbes {
				s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
					t.Error("account probe must not reach a kit-less MicroVM")
					return claudeGuestSnapshot{}, errors.New("probe must not run")
				}
			}
			w := request(s, "GET", "/api/claude-accounts", "", "", true)
			if w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
			var panel claudePanel
			if err := json.Unmarshal(w.Body.Bytes(), &panel); err != nil {
				t.Fatal(err)
			}
			if panel.DetectionStatus != tc.wantStatus {
				t.Fatalf("status %q, want %q (%q)", panel.DetectionStatus, tc.wantStatus, panel.DetectionError)
			}
			if tc.wantError != "" && !strings.Contains(panel.DetectionError, tc.wantError) {
				t.Fatalf("error %q must mention %q", panel.DetectionError, tc.wantError)
			}
			if !tc.skipGuestProbes && probes.Load() != tc.accountProbes {
				t.Fatal("account probe calls", probes.Load())
			}
		})
	}
}

// Background polling must not touch a MicroVM whose kit state is unknown or
// missing; once the panel has confirmed the kit, the regular refresh flow runs.
func TestMicroVMAccountPollRespectsKitState(t *testing.T) {
	newList := func() claudeAccountList {
		return claudeAccountList{Accounts: []claudeAccount{{ID: strings.Repeat("a", 24), Email: "poll@example.org", Enabled: true}}}
	}

	s := testServer(t)
	s.ready = true
	s.microGuest = &microVMRuntime{}
	var probes atomic.Int32
	s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
		probes.Add(1)
		return claudeGuestSnapshot{}, nil
	}
	if err := s.saveClaudeAccounts(newList()); err != nil {
		t.Fatal(err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	s.pollClaudeAccounts(list)
	if probes.Load() != 0 || len(s.claudeAccounts.refreshing) != 0 {
		t.Fatal("poll probed a MicroVM with unknown kit state", probes.Load())
	}

	// Once the panel confirms the kit, the same poll refreshes accounts.
	s.microClaudeKit.mu.Lock()
	s.microClaudeKit.checked, s.microClaudeKit.ok = time.Now(), true
	s.microClaudeKit.mu.Unlock()
	s.pollClaudeAccounts(list)
	deadline := time.Now().Add(5 * time.Second)
	for probes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if probes.Load() == 0 {
		t.Fatal("poll skipped a kit-bearing MicroVM")
	}
	for len(s.claudeAccounts.refreshing) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(s.claudeAccounts.refreshing) != 0 {
		t.Fatal("refresh did not finish")
	}
}
