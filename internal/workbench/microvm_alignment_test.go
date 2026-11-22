package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sylvinus/agent-vm/internal/guestos"
	"github.com/sylvinus/agent-vm/internal/hostimage"
)

// The MicroVM must answer the maintenance, migration and status surfaces
// that only ever reached the removed Lima guest helpers with honest reports
// instead of misleading maintenance errors.

func microVMTestServer(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	return s
}

func decodeReply(t *testing.T, body string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatalf("invalid JSON reply: %v\n%s", err, body)
	}
	return result
}

func TestMicroVMEnvironmentVersionsReportsImageNotManifest(t *testing.T) {
	s := microVMTestServer(t)
	image := t.TempDir()
	s.microGuest.imageDir = image
	for _, name := range []string{"vmlinuz", "initrd.img", "rootfs.img", "data.img"} {
		if err := os.WriteFile(filepath.Join(image, name), make([]byte, 4096), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := request(s, "GET", "/api/environment/versions", "", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("versions under MicroVM: %d %s", w.Code, w.Body.String())
	}
	reply := decodeReply(t, w.Body.String())
	components, _ := reply["components"].(map[string]any)
	if components == nil || components["status"] != "image" || components["update_required"] != false {
		t.Fatalf("components must report an image-managed guest: %v", components)
	}
	if _, hasLimaManifest := components["required"]; hasLimaManifest {
		t.Fatalf("a Lima component manifest must not be reported as required: %v", components)
	}
	imageInfo, _ := reply["image"].(map[string]any)
	if imageInfo == nil || imageInfo["directory"] != image {
		t.Fatalf("image directory missing: %v", imageInfo)
	}
	artifacts, _ := imageInfo["artifacts"].(map[string]any)
	if artifacts == nil || len(artifacts) != 4 {
		t.Fatalf("expected all four artifacts with stamps: %v", artifacts)
	}
	if rootfs, _ := artifacts["rootfs.img"].(map[string]any); rootfs == nil || rootfs["bytes"] != float64(4096) {
		t.Fatalf("rootfs artifact stamp missing: %v", artifacts["rootfs.img"])
	}
	tools, _ := reply["tools"].(map[string]any)
	if tools == nil {
		t.Fatal("tools map missing")
	}
	if _, hasProxy := tools["proxy"]; !hasProxy {
		t.Fatal("host-managed proxy version must still be reported")
	}
	if reply["tools_update_allowed"] != false {
		t.Fatal("in-guest tool updates are impossible for the read-only image")
	}
	if reply["vm_running"] != false {
		t.Fatal("stopped guest must not probe tools")
	}
}

func TestMicroVMUpdateEndpointsRefuseImageUpdates(t *testing.T) {
	s := microVMTestServer(t)
	for _, path := range []string{"/api/environment/update", "/api/environment/tools"} {
		w := request(s, "POST", path, s.origin, "{}", true)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "make microvm-image") {
			t.Fatalf("%s under MicroVM: %d %s", path, w.Code, w.Body.String())
		}
	}
	if err := s.synchronizeEnvironment(); !strings.Contains(err.Error(), "make microvm-image") {
		t.Fatalf("synchronizeEnvironment must refuse for MicroVM: %v", err)
	}
	if err := s.upgradeEnvironmentTools(); !strings.Contains(err.Error(), "make microvm-image") {
		t.Fatalf("upgradeEnvironmentTools must refuse for MicroVM: %v", err)
	}
	if s.jobs.snapshot().Running {
		t.Fatal("refusals must not start a maintenance job")
	}
}

func TestMicroVMInitializationIgnoresLegacyLinuxRecords(t *testing.T) {
	s := microVMTestServer(t)
	if err := guestos.SaveInstallation(s.profile, guestos.Installation{
		Version: 1,
		ID:      uuid.New(),
		System:  guestos.Debian13,
		Source: hostimage.Plan{
			Host:    hostimage.Identity{System: guestos.Debian13, Arch: "arm64", Version: "13"},
			Version: "13",
			Format:  "qcow2",
			Path:    "/tmp/legacy-linux.qcow2",
			Bytes:   1 << 30,
		},
	}); err != nil {
		t.Fatal(err)
	}
	state, err := s.initializationState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Required || state.Started {
		t.Fatalf("a legacy Lima record must not demand initialization on a MicroVM profile: %+v", state)
	}
	// Without the MicroVM binding the same legacy record still requires the
	// initialization screen, as before.
	s.microGuest = nil
	state, err = s.initializationState()
	if err != nil {
		t.Fatal(err)
	}
	if !state.Required || !state.Started {
		t.Fatalf("legacy behavior regressed for unbound profiles: %+v", state)
	}
}

func TestMicroVMProjectFilesReadDirectly(t *testing.T) {
	s := microVMTestServer(t)
	w := request(s, "POST", "/api/projects/refresh", s.origin, "{}", true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "始终直接读取") {
		t.Fatalf("refresh under MicroVM: %d %s", w.Code, w.Body.String())
	}
}

func TestMicroVMCacheMaintenanceRefusesHonestly(t *testing.T) {
	s := microVMTestServer(t)
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	w := request(s, "POST", "/api/environment/cache/inventory", s.origin, "{}", true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "尚未接入缓存盘点") {
		t.Fatalf("cache inventory under MicroVM: %d %s", w.Code, w.Body.String())
	}
}

func TestMicroVMTailnetReportsImageState(t *testing.T) {
	s := microVMTestServer(t)
	w := request(s, "GET", "/api/tailscale", "", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("tailnet status under MicroVM: %d %s", w.Code, w.Body.String())
	}
	reply := decodeReply(t, w.Body.String())
	if reply["installed"] != false || reply["connected"] != false || reply["supported"] != false {
		t.Fatalf("status must be honest about the image: %v", reply)
	}
	if reply["backend"] != "microvm-image" {
		t.Fatalf("backend must name the image: %v", reply)
	}
	if notice, _ := reply["notice"].(string); notice == "" {
		t.Fatal("status must explain itself")
	}
	for _, action := range []string{"install", "login", "connect", "add-key", "open-service"} {
		w := request(s, "POST", "/api/tailscale/"+action, s.origin, `{"key":"ed25519 AAAA test","host":"peer","port":8080}`, true)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "尚未内置 Tailscale") {
			t.Fatalf("%s under MicroVM: %d %s", action, w.Code, w.Body.String())
		}
	}
	if err := s.installTailnet(); !strings.Contains(err.Error(), "尚未内置") {
		t.Fatalf("installTailnet must refuse for MicroVM: %v", err)
	}
	if err := s.refreshInstalledTailnet(); err != nil {
		t.Fatalf("refreshInstalledTailnet must be a no-op for MicroVM: %v", err)
	}
}

func TestMicroVMResourceStatusParityFields(t *testing.T) {
	s := microVMTestServer(t)
	w := request(s, "GET", "/api/environment/resources", "", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("resource status under MicroVM: %d %s", w.Code, w.Body.String())
	}
	reply := decodeReply(t, w.Body.String())
	if reply["runtime"] != "microvm" || reply["memory_policy"] != "fixed" || reply["automatic_reclaim"] != false {
		t.Fatalf("runtime identity missing: %v", reply)
	}
	if reply["restart_required"] != false {
		t.Fatalf("a stopped guest must not demand a restart: %v", reply)
	}
	if reply["resource_error"] != "" {
		t.Fatalf("healthy allocation must not report an error: %v", reply)
	}
	memory, _ := reply["memory_gib"].(float64)
	if configured, _ := reply["configured_memory_bytes"].(float64); configured != memory*(1<<30) {
		t.Fatalf("stopped guest reports the desired allocation: %v", reply)
	}
	unavailable, _ := reply["unavailable_observations"].([]any)
	if len(unavailable) == 0 {
		t.Fatal("unavailable observations must be listed honestly")
	}
	if _, hasRecommendation := reply["recommended_memory_bytes"]; !hasRecommendation {
		t.Fatal("recommended allocation missing")
	}
}

func TestMicroVMConfiguredResourcesRestartLogic(t *testing.T) {
	// Running with the desired allocation: no restart needed.
	if memory, cpus, restart := microVMConfiguredResources(true, 4<<30, 2, 4, 2); memory != 4<<30 || cpus != 2 || restart {
		t.Fatal(memory, cpus, restart)
	}
	// Running with an older allocation: the boot record wins and a restart is
	// required before the new one takes effect.
	if memory, cpus, restart := microVMConfiguredResources(true, 4<<30, 2, 8, 4); memory != 4<<30 || cpus != 2 || !restart {
		t.Fatal(memory, cpus, restart)
	}
	// Stopped: the desired allocation is the honest answer.
	if memory, cpus, restart := microVMConfiguredResources(false, 4<<30, 2, 8, 4); memory != 8<<30 || cpus != 4 || restart {
		t.Fatal(memory, cpus, restart)
	}
	// A running runtime without a boot record keeps the desired answer.
	if memory, _, restart := microVMConfiguredResources(true, 0, 0, 8, 4); memory != 8<<30 || restart {
		t.Fatal(memory, restart)
	}
}

func TestMicroVMDesktopRequestsAreAnEmptyPoll(t *testing.T) {
	s := microVMTestServer(t)
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	w := request(s, "GET", "/api/input/files/desktop/requests", "", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("desktop requests under MicroVM: %d %s", w.Code, w.Body.String())
	}
	reply := decodeReply(t, w.Body.String())
	if reply["available"] != false {
		t.Fatalf("an unopened desktop is an ordinary empty poll: %v", reply)
	}
	for _, key := range []string{"uploads", "downloads", "opens"} {
		if _, ok := reply[key]; !ok {
			t.Fatalf("empty %s list missing", key)
		}
	}
}

func TestMicroVMGuestFilesRefusesUnsupportedTransfers(t *testing.T) {
	s := microVMTestServer(t)
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, target := range []string{"desktop", "terminal"} {
		if _, err := s.guestFiles(ctx, target, "GET", "/requests", nil, ""); err == nil || !strings.Contains(err.Error(), "尚未接入") {
			t.Fatalf("%s transfer must refuse honestly: %v", target, err)
		}
	}
	if _, err := s.guestFiles(ctx, "terminal", "POST", "/upload?id=0123456789abcdef&name=f.txt", strings.NewReader("data"), "f.txt"); err == nil || !strings.Contains(err.Error(), "尚未接入") {
		t.Fatalf("terminal upload must refuse honestly: %v", err)
	}
	// The refusal must not pretend SSH is the problem.
	if _, err := s.guestFiles(ctx, "desktop", "GET", "/requests", nil, ""); err == nil || strings.Contains(err.Error(), "SSH") {
		t.Fatalf("refusal names the real limitation: %v", err)
	}
}

func TestMicroVMConsoleGuestLogBounds(t *testing.T) {
	s := microVMTestServer(t)
	log := filepath.Join(s.profile, "microvm-console.log")
	line := strings.Repeat("x", 300) + "\n"
	var content strings.Builder
	for i := 0; i < 200; i++ {
		content.WriteString(line)
	}
	if err := os.WriteFile(log, []byte(content.String()), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := microVMConsoleGuestLog(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 48<<10 {
		t.Fatalf("console tail exceeds the journal bound: %d", len(data))
	}
	if lines := strings.Count(string(data), "\n"); lines > 150 {
		t.Fatalf("console tail exceeds the line bound: %d", lines)
	}
	if rest := string(data); strings.TrimRight(rest, "x\n") != "" {
		t.Fatal("console tail must start at a line boundary")
	}
	if _, err := microVMConsoleGuestLog(t.TempDir()); err == nil {
		t.Fatal("a missing console log must fail closed, not export garbage")
	}
}
