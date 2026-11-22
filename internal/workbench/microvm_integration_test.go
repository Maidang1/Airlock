package workbench

import (
	"encoding/json"
	"testing"
)

// The status endpoint is the shared route table every client reads first, so
// the MicroVM capability snapshot must mirror the Windows payload shape and
// stay honest about a stopped guest instead of hardcoding availability.
func TestMicroVMStatusCapabilitiesHonest(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}

	w := request(s, "GET", "/api/status", "", "", true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var view struct {
		GuestSystem       string         `json:"guest_system"`
		GuestCapabilities map[string]any `json:"guest_capabilities"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.GuestSystem != "microvm" {
		t.Fatalf("guest_system = %q", view.GuestSystem)
	}
	caps := view.GuestCapabilities
	if caps == nil {
		t.Fatal("missing guest_capabilities payload")
	}
	for _, key := range []string{"registered", "installed", "available", "network", "unavailable"} {
		if _, ok := caps[key]; !ok {
			t.Fatalf("capabilities payload missing %q: %v", key, caps)
		}
	}
	// A stopped guest must not advertise any entry as available.
	available, _ := caps["available"].(map[string]any)
	if len(available) == 0 {
		t.Fatalf("available map did not decode: %v", caps["available"])
	}
	for name, value := range available {
		if value == true {
			t.Fatalf("stopped guest must not report %q as available: %v", name, available)
		}
	}
	// Entries the MicroVM image does not carry stay listed, so clients never
	// guess between "unsupported" and "temporarily down".
	unavailable, _ := caps["unavailable"].([]any)
	missing := map[string]bool{"desktop": true, "editor": true, "audio": true, "clipboard": true, "network": true}
	for _, entry := range unavailable {
		delete(missing, entry.(string))
	}
	for name := range missing {
		t.Fatalf("unavailable list missing %q: %v", name, caps["unavailable"])
	}
}
