package views

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/managedproxy"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
	"github.com/sylvinus/agent-vm/internal/mygoclient/surfaces"
)

type testHostBridge struct{}

func (testHostBridge) OpenDialog(core.NativeDialogOptions) ([]string, error) { return nil, nil }
func (testHostBridge) SaveDialog(core.NativeDialogOptions) (string, error)   { return "", nil }
func (testHostBridge) OpenExternal(string) error                             { return nil }
func (testHostBridge) OpenPath(string) error                                 { return nil }
func (testHostBridge) ShowItemInFolder(string) error                         { return nil }
func (testHostBridge) ShowAndFocusWindow()                                   {}
func (testHostBridge) MarkWorkbenchReady()                                   {}
func (testHostBridge) HandleUpdate(op string) map[string]any {
	return map[string]any{"phase": "idle", "currentVersion": "1.0.0-test", "op": op}
}

type mockWorkbenchState struct {
	mu                    sync.Mutex
	accountExists         bool
	unlocked              bool
	initRequired          bool
	initialMacSetup       bool
	vmRunning             bool
	macSetupImage         []byte
	macSetupProjectsError string
	macCredsUnready       bool
	desktopGateway        bool
	trustedLogin          bool
	trustedLocal          bool
	trustedLoginActions   []string
	proxySelected         string
	proxyPort             int
	proxyErrorStatus      int
	proxyErrorBody        string
	proxyCoreMissing      bool
	safetyChecks          int
	calledPaths           []string
	terminals             []core.TerminalSummary
	nextTermSeq           int
	projectApproval       *mockProjectApproval
}

func newMockWorkbench(t *testing.T, initial *mockWorkbenchState) (*httptest.Server, *RootView, *ui.Tester) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		initial.mu.Lock()
		initial.calledPaths = append(initial.calledPaths, r.Method+" "+r.URL.Path)
		acctExists := initial.accountExists
		unlocked := initial.unlocked
		initReq := initial.initRequired
		initialMacSetup := initial.initialMacSetup
		vmRunning := initial.vmRunning
		macSetupImage := initial.macSetupImage
		macSetupProjectsError := initial.macSetupProjectsError
		macCredsUnready := initial.macCredsUnready
		desktopGateway := initial.desktopGateway
		trustedLogin := initial.trustedLogin
		trustedLocal := initial.trustedLocal
		selNode := initial.proxySelected
		proxyPort := initial.proxyPort
		if proxyPort == 0 {
			proxyPort = 7890
		}
		initial.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session":
			http.SetCookie(w, &http.Cookie{Name: "cage_session_test", Value: "tok", Path: "/"})
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/launch":
			_ = json.NewEncoder(w).Encode(map[string]string{"url": srv.URL + "/#t2"})
		case "/api/agent/native/window":
			_, _ = w.Write([]byte(`{"window_proof":"wp1"}`))
		case "/api/client/context":
			_ = json.NewEncoder(w).Encode(core.ClientContext{
				DesktopGateway: desktopGateway, Mode: "local", ConnectionID: "local", ClientPlatform: "darwin", ServerPlatform: "darwin",
			})
		case "/api/client/trusted-login":
			var in struct {
				Action string `json:"action"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			initial.mu.Lock()
			initial.trustedLoginActions = append(initial.trustedLoginActions, in.Action)
			switch in.Action {
			case "enable":
				initial.trustedLogin = true
			case "disable":
				initial.trustedLogin = false
			case "resume":
				initial.unlocked = true
			}
			initial.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/client/local-status":
			_ = json.NewEncoder(w).Encode(core.DesktopLocalStatus{
				Available: true, Known: true, ServiceRunning: true, ControllerID: "ctrl-1",
			})
		case "/api/client/hosts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"hosts": []core.HostProfile{
					{ID: "h1", Name: "Cloud Linux", Host: "10.0.0.5", Port: 22, User: "ubuntu", Platform: "linux", Auth: core.HostAuthConfig{Kind: "agent"}},
				},
			})
		case "/api/account":
			_ = json.NewEncoder(w).Encode(core.AccountView{
				Exists:                acctExists,
				Unlocked:              unlocked,
				Username:              "alice",
				RecoveryReady:         true,
				MacOSAccountHost:      true,
				MacOSCredentialsReady: unlocked && !macCredsUnready,
				InitialMacSetup:       initialMacSetup,
				TrustedLogin:          trustedLogin,
				TrustedLocal:          trustedLocal,
				DeviceBinding:         "bind-1",
			})
		case "/api/macos/first-setup":
			var req struct {
				Action string `json:"action"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if !vmRunning {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte("请先启动客机，确认首次设置期间外网已关闭"))
				return
			}
			switch req.Action {
			case "permissions", "verify-projects":
				if req.Action == "verify-projects" && macSetupProjectsError != "" {
					http.Error(w, macSetupProjectsError, http.StatusConflict)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"screen":         true,
					"input":          true,
					"projects":       macSetupProjectsError == "",
					"projects_error": macSetupProjectsError,
					"sharing":        true,
				})
			case "open":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session":  "mac-setup-1",
					"geometry": "1024x640",
				})
			case "frame":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session":  "mac-setup-1",
					"mime":     "image/jpeg",
					"image":    macSetupImage,
					"geometry": "1024x640",
				})
			case "finish":
				initial.mu.Lock()
				initial.initialMacSetup = false
				initial.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "session": "mac-setup-1"})
			}
		case "/api/account/prepare-macos":
			initial.mu.Lock()
			isUnlocked := initial.unlocked
			if isUnlocked {
				initial.macCredsUnready = false
			}
			initial.mu.Unlock()
			if !isUnlocked {
				http.Error(w, "请先解锁 Cage", http.StatusLocked)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/account/create":
			initial.mu.Lock()
			initial.accountExists = true
			initial.unlocked = true
			initial.mu.Unlock()
			_ = json.NewEncoder(w).Encode(core.AccountView{
				Exists: true, Unlocked: true, Username: "alice", RecoveryKey: "RK-TEST-1234-ABCD",
			})
		case "/api/account/unlock":
			initial.mu.Lock()
			initial.unlocked = true
			initial.mu.Unlock()
			_ = json.NewEncoder(w).Encode(core.AccountView{
				Exists: true, Unlocked: true, Username: "alice",
			})
		case "/api/environment/initialization":
			if r.Method == http.MethodPost {
				var in struct {
					Action string `json:"action"`
				}
				_ = json.NewDecoder(r.Body).Decode(&in)
				if in.Action == "complete" {
					initial.mu.Lock()
					initial.initRequired = false
					initial.mu.Unlock()
				}
				_, _ = w.Write([]byte(`{"completed":true}`))
				return
			}
			_ = json.NewEncoder(w).Encode(core.InitializationView{
				Required: initReq, Prepared: true, Tracked: true,
			})
		case "/api/environment/guest-systems":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"system": "macos", "available": true, "linux_systems": []string{"debian-13"},
			})
		case "/api/status":
			workspace := "/Users/alice/projects/demo"
			projects := []string{workspace}
			initial.mu.Lock()
			if p := initial.projectApproval; p != nil {
				switch {
				case p.opened:
					workspace = p.workspace
					projects = []string{workspace}
				case p.existing:
					projects = append(projects, p.workspace)
				default:
					workspace = ""
					projects = nil
				}
			}
			initial.mu.Unlock()
			_ = json.NewEncoder(w).Encode(core.StatusView{
				Ready:          true,
				VMRunning:      vmRunning,
				Workspace:      workspace,
				Projects:       projects,
				LocalVMStorage: true,
				GuestSystem:    "macos",
				Safety: core.SafetyState{
					ExitIP: "203.0.113.10",
					Gate: &core.GateStatus{
						Mode: "open",
						Report: &core.SafetyReport{
							Policy: "managed-proxy",
							Checks: []core.SafetyCheck{{ID: "egress", Title: "受管代理出口", State: "pass", Evidence: "203.0.113.10"}},
						},
					},
					Report: &core.SafetyReport{
						Policy: "managed-proxy",
						Checks: []core.SafetyCheck{{ID: "egress", Title: "受管代理出口", State: "pass", Evidence: "203.0.113.10"}},
					},
				},
			})
		case "/api/settings":
			_ = json.NewEncoder(w).Encode(core.SettingsView{
				Keyboard: "mac", BrowserHomeURL: "https://www.bing.com/", ClaudeTerminalCommand: "claude",
			})
		case "/api/appearance":
			_ = json.NewEncoder(w).Encode(core.Appearance{Mode: "system", CodeFontSize: 13})
		case "/api/proxy":
			initial.mu.Lock()
			proxyErrStatus := initial.proxyErrorStatus
			proxyErrBody := initial.proxyErrorBody
			coreAvail := !initial.proxyCoreMissing
			initial.mu.Unlock()
			if proxyErrStatus != 0 {
				http.Error(w, proxyErrBody, proxyErrStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(core.ProxyStatusView{
				Selected:      selNode,
				Port:          proxyPort,
				State:         "prepared",
				StateLabel:    "待启动环境",
				Revision:      "rev-1",
				CoreAvailable: coreAvail,
				BootstrapDNS:  "https://1.1.1.1/dns-query",
				Route:         []string{selNode},
				Sources: []core.ProxySource{
					{
						ID:        "src-1",
						Name:      "主订阅",
						Remote:    true,
						Host:      "sub.example.com",
						UpdatedAt: time.Now(),
						Usage:     "upload=1024; download=2048; total=10485760",
						Nodes: []core.ProxyNode{
							{ID: "node-a", Name: "Tokyo 01", Type: "trojan"},
							{ID: "node-b", Name: "Singapore 02", Type: "vless"},
						},
						Skipped: []core.ProxyNodeIssue{
							{Index: 3, Name: "Unsupported", Type: "ss", Reason: "unsupported cipher"},
						},
					},
				},
			})
		case "/api/proxy/port", "/api/proxy/restart":
			var in struct {
				Port int `json:"port"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Port >= 1024 && in.Port <= 65535 {
				initial.mu.Lock()
				initial.proxyPort = in.Port
				initial.mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/proxy/select":
			var in struct {
				NodeID string `json:"node_id"`
				Port   int    `json:"port"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			initial.mu.Lock()
			initial.proxySelected = in.NodeID
			if in.Port >= 1024 && in.Port <= 65535 {
				initial.proxyPort = in.Port
			}
			initial.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/safety/check":
			initial.mu.Lock()
			initial.safetyChecks++
			initial.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/environment/resources":
			_ = json.NewEncoder(w).Encode(core.ResourceStatus{CPUs: 4, MemoryGiB: 8, MaxCPUs: 10, MaxMemoryGiB: 32})
		case "/api/client/about":
			_ = json.NewEncoder(w).Encode(core.BuildInfo{Version: "1.2.3", Commit: "abc123"})
		case "/api/diagnostics":
			_ = json.NewEncoder(w).Encode(core.DiagnosticsInfo{Files: 2, Bytes: 2048})
		case "/api/mobile-pair":
			_ = json.NewEncoder(w).Encode(core.MobilePairStatus{Paired: false, Status: "未配对"})
		case "/api/favorites":
			_ = json.NewEncoder(w).Encode(core.Favorites{
				Items: []core.Favorite{{ID: "f1", Title: "Anthropic", URL: "https://anthropic.com"}},
			})
		case "/api/projects/open", "/api/macos/project-approval":
			initial.mu.Lock()
			defer initial.mu.Unlock()
			if p := initial.projectApproval; p != nil {
				p.serve(t, w, r)
			} else {
				_, _ = w.Write([]byte(`{"ok":true}`))
			}
		case "/api/terminals":
			if r.Method == http.MethodPost {
				var in struct {
					Workspace string `json:"workspace"`
					Kind      string `json:"kind"`
				}
				_ = json.NewDecoder(r.Body).Decode(&in)
				initial.mu.Lock()
				initial.nextTermSeq++
				term := core.TerminalSummary{
					ID:        fmt.Sprintf("term-%d", initial.nextTermSeq),
					Title:     fmt.Sprintf("终端 %d", initial.nextTermSeq),
					Workspace: in.Workspace,
					Kind:      in.Kind,
				}
				initial.terminals = append(initial.terminals, term)
				initial.mu.Unlock()
				_ = json.NewEncoder(w).Encode(term)
				return
			}
			initial.mu.Lock()
			terms := append([]core.TerminalSummary(nil), initial.terminals...)
			initial.mu.Unlock()
			if terms == nil {
				terms = []core.TerminalSummary{}
			}
			_ = json.NewEncoder(w).Encode(terms)
		case "/api/cli/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"sessions": []core.CLISessionSummary{}})
		case "/api/claude-accounts":
			_ = json.NewEncoder(w).Encode(core.ClaudePanelView{
				Scheduling: core.ClaudeScheduling{Mode: "balanced", SwitchPolicy: "ask"},
				Accounts: []core.ClaudeAccount{
					{
						ID: "ca1", Label: "工作主号", Email: "alice@example.com", Enabled: true, Status: "ready",
						Quota: &core.ClaudeQuota{FiveHour: &core.ClaudeWindow{UsedPercentage: 25}},
					},
				},
			})
		case "/api/tailscale":
			_ = json.NewEncoder(w).Encode(core.TailnetStatus{Installed: true, Connected: false})
		case "/api/claude-desktop":
			_ = json.NewEncoder(w).Encode(core.ClaudeDesktopState{Installed: true, Running: false})
		case "/api/browser/tabs":
			_ = json.NewEncoder(w).Encode(core.BrowserTabsView{Ready: true, Available: true})
		case "/api/input/files/desktop/requests":
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": []core.DesktopFileRequest{}})
		case "/api/vault":
			_ = json.NewEncoder(w).Encode(core.VaultData{
				Entries: []core.VaultEntry{{ID: "v1", Origin: "https://github.com", Username: "alice"}},
			})
		default:
			if strings.HasPrefix(r.URL.Path, "/api/terminals/") && r.Method == http.MethodDelete {
				id := strings.TrimPrefix(r.URL.Path, "/api/terminals/")
				initial.mu.Lock()
				filtered := initial.terminals[:0]
				for _, t := range initial.terminals {
					if t.ID != id {
						filtered = append(filtered, t)
					}
				}
				initial.terminals = filtered
				initial.mu.Unlock()
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)

	client := core.NewControllerClient(core.ClientOptions{
		ConfigPath: filepath.Join(t.TempDir(), "config.json"),
		TestEntryFn: func(context.Context) (core.DesktopResult, error) {
			return core.DesktopResult{Status: "ready", URL: srv.URL + "/#t1"}, nil
		},
	})
	store := core.NewStore(client)
	audio := core.NewAudioStream(client)
	clip := core.NewClipboardSync(client)
	t.Cleanup(func() {
		audio.Stop()
		clip.Stop()
		store.Stop()
	})

	termMgr := surfaces.NewTerminalManager(client, func(string) {}, func() {})
	macB := surfaces.NewMacOSWindowSurface(client, true, func() {})
	macC := surfaces.NewMacOSWindowSurface(client, false, func() {})
	vncBridge := surfaces.NewVNCBridge(client, clip, func() {})
	vncMgr := surfaces.NewVNCSurfaceManager(client, func() {})

	rv := NewRootView(store, testHostBridge{}, audio, clip, termMgr, macB, macC, vncMgr, vncBridge, func() {})
	if err := store.BootstrapAndRefresh(context.Background()); err != nil {
		t.Fatalf("BootstrapAndRefresh: %v", err)
	}
	tester := ui.NewTester(rv.View, 1440, 900)
	return srv, rv, tester
}

func waitTester(t *testing.T, tester *ui.Tester, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; visible texts=%v", desc, tester.Texts())
}

func TestAccountUnlockAndCreateFlowUI(t *testing.T) {
	// 1. Account creation -> Recovery Key confirmation -> Workbench
	stCreate := &mockWorkbenchState{accountExists: false, unlocked: false, initRequired: false, proxySelected: "node-a"}
	_, rv1, tester1 := newMockWorkbench(t, stCreate)
	tester1.Frame()
	if !tester1.HasText("创建本机 Airlock 安全账户") {
		t.Fatalf("expected account create heading, got texts=%v", tester1.Texts())
	}
	if err := tester1.Click("用户名"); err != nil {
		t.Fatalf("focus username failed: %v", err)
	}
	tester1.Type("alice")
	if err := tester1.Click("密码"); err != nil {
		t.Fatalf("focus password failed: %v", err)
	}
	tester1.Type("pass1234")
	if err := tester1.Click("确认密码"); err != nil {
		t.Fatalf("focus confirm failed: %v", err)
	}
	tester1.Type("pass1234")
	if err := tester1.Click("创建账户"); err != nil {
		t.Fatalf("click create failed: %v", err)
	}
	waitTester(t, tester1, func() bool { return tester1.HasText("RK-TEST-1234-ABCD") }, "recovery key screen")

	if err := tester1.Click("我已安全保存该恢复密钥"); err != nil {
		t.Fatalf("check recovery confirmed failed: %v", err)
	}
	if err := tester1.Click("继续进入 Airlock"); err != nil {
		t.Fatalf("click continue failed: %v", err)
	}
	waitTester(t, tester1, func() bool { return tester1.HasText("新建 Claude 终端") && tester1.HasText("新建 CLI") }, "workbench after create")
	_ = rv1

	// 2. Password unlock flow -> Workbench
	stUnlock := &mockWorkbenchState{accountExists: true, unlocked: false, initRequired: false, proxySelected: "node-a"}
	_, _, tester2 := newMockWorkbench(t, stUnlock)
	tester2.Frame()
	if !tester2.HasText("解锁 Airlock · alice") {
		t.Fatalf("expected unlock screen, got texts=%v", tester2.Texts())
	}
	if err := tester2.Click("解锁密码"); err != nil {
		t.Fatalf("focus unlock pw: %v", err)
	}
	tester2.Type("pass1234")
	if err := tester2.Click("解锁"); err != nil {
		t.Fatalf("click unlock: %v", err)
	}
	waitTester(t, tester2, func() bool { return tester2.HasText("启动环境") }, "workbench sidebar after unlock")
}

func TestOnboardingCompletionFlowUI(t *testing.T) {
	st := &mockWorkbenchState{accountExists: true, unlocked: true, initRequired: true, proxySelected: "node-a"}
	_, _, tester := newMockWorkbench(t, st)
	tester.Frame()
	if !tester.HasText("初始化 Airlock 隔离工作环境") {
		t.Fatalf("expected onboarding screen, got %v", tester.Texts())
	}
	if !tester.HasText("Tokyo 01") || !tester.HasText("Singapore 02") || !tester.HasText("设为出口") {
		t.Fatalf("expected imported proxy nodes in onboarding view, got %v", tester.Texts())
	}
	if err := tester.Click("完成初始化并进入工作台"); err != nil {
		t.Fatalf("click complete onboarding: %v", err)
	}
	waitTester(t, tester, func() bool { return tester.HasText("新建 Claude 终端") && tester.HasText("新建 CLI") }, "workbench after onboarding")
}

func TestOnboardingMacSetupAutoReopensWhenVMStartsUI(t *testing.T) {
	const projectsError = "文件共享权限尚未通过"
	var jpegBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 160, 100))
	if err := jpeg.Encode(&jpegBuf, img, nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}

	state := &mockWorkbenchState{
		accountExists:         true,
		unlocked:              true,
		initRequired:          true,
		initialMacSetup:       true,
		vmRunning:             false,
		macSetupImage:         jpegBuf.Bytes(),
		macSetupProjectsError: projectsError,
	}
	_, rv, tester := newMockWorkbench(t, state)
	waitTester(t, tester, func() bool {
		return tester.HasText("3. 完成 macOS 客机系统权限确认") && tester.HasText("macOS 客机尚未启动")
	}, "macOS setup waiting placeholder while VM is stopped")

	if tester.HasText("正在加载 macOS 登录画面…") {
		t.Fatal("expected spinner hidden when VM is not running")
	}
	rv.onboarding.mu.Lock()
	surf := rv.onboarding.setupSurface
	rv.onboarding.mu.Unlock()
	if surf == nil || surf.IsActive() || surf.HasFrame() {
		t.Fatalf("expected inactive setup surface before VM start, got surf=%v active=%v hasFrame=%v", surf != nil, surf != nil && surf.IsActive(), surf != nil && surf.HasFrame())
	}

	state.mu.Lock()
	state.vmRunning = true
	state.mu.Unlock()
	rv.Store.TriggerRefresh()

	waitTester(t, tester, func() bool {
		rv.onboarding.mu.Lock()
		s := rv.onboarding.setupSurface
		rv.onboarding.mu.Unlock()
		return s != nil && s.IsActive() && s.HasFrame() && tester.HasText("窗口录制") && tester.HasText("辅助功能输入") && tester.HasText(projectsError)
	}, "macOS setup surface auto-reopened and permissions loaded after VM start")

	if tester.HasText("macOS 客机尚未启动") || tester.HasText("正在加载 macOS 登录画面…") {
		t.Fatalf("expected active decoded frame instead of placeholder/spinner, texts=%v", tester.Texts())
	}
	if !tester.HasText("打开文件系统扩展") || !tester.HasText("确认屏幕共享已开启") || !tester.HasText("cagesetup") {
		t.Fatalf("expected updated Step 3 buttons and cagesetup guidance, texts=%v", tester.Texts())
	}

	rv.macFirstSetupAction("verify-projects")
	tester.Frame()
	count := 0
	for _, label := range tester.Texts() {
		if label == projectsError {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one filesystem permission error after failed verification, got %d", count)
	}

	state.mu.Lock()
	state.macSetupProjectsError = ""
	state.mu.Unlock()
	rv.refreshMacSetupPermissions()
	tester.Frame()
	if !tester.HasText("✓ 文件系统扩展") || tester.HasText(projectsError) {
		t.Fatalf("expected a successful permission refresh to clear the filesystem error, texts=%v", tester.Texts())
	}

	state.mu.Lock()
	state.macSetupProjectsError = projectsError
	state.mu.Unlock()
	rv.refreshMacSetupPermissions()
	rv.macFirstSetupAction("verify-projects")
	state.mu.Lock()
	state.macSetupProjectsError = ""
	state.mu.Unlock()
	rv.macFirstSetupAction("verify-projects")
	tester.Frame()
	if !tester.HasText("✓ 文件系统扩展") || tester.HasText(projectsError) {
		t.Fatalf("expected successful verification to clear the filesystem error, texts=%v", tester.Texts())
	}
}

func TestProxyCoreBannerRespectsProxyLoadedUI(t *testing.T) {
	// 1. When /api/proxy fails, show only the fetch error, not the false mihomo-missing banner.
	stErr := &mockWorkbenchState{
		accountExists:    true,
		unlocked:         true,
		initRequired:     true,
		proxyErrorStatus: http.StatusConflict,
		proxyErrorBody:   "请先完成 macOS 客机首次系统权限设置",
	}
	_, rv1, tester1 := newMockWorkbench(t, stErr)
	tester1.Frame()
	if rv1.Store.Snapshot().ProxyLoaded {
		t.Fatal("expected ProxyLoaded=false when /api/proxy failed")
	}
	if !tester1.HasText("读取代理状态失败：请先完成 macOS 客机首次系统权限设置") {
		t.Fatalf("expected proxy load error banner, got %v", tester1.Texts())
	}
	if tester1.HasText("未检测到内置代理核心二进制（mihomo），请先准备构建资源。") {
		t.Fatalf("unexpected false-positive mihomo-missing banner when ProxyLoaded=false: %v", tester1.Texts())
	}

	// 2. When /api/proxy succeeds with CoreAvailable=false, show the mihomo-missing banner.
	stMissing := &mockWorkbenchState{
		accountExists:    true,
		unlocked:         true,
		initRequired:     true,
		proxyCoreMissing: true,
	}
	_, rv2, tester2 := newMockWorkbench(t, stMissing)
	tester2.Frame()
	if !rv2.Store.Snapshot().ProxyLoaded {
		t.Fatal("expected ProxyLoaded=true when /api/proxy succeeded")
	}
	if !tester2.HasText("未检测到内置代理核心二进制（mihomo），请先准备构建资源。") {
		t.Fatalf("expected mihomo-missing banner when ProxyLoaded=true and CoreAvailable=false, got %v", tester2.Texts())
	}
}

func TestWorkbenchNavigationAndMutationsUI(t *testing.T) {
	st := &mockWorkbenchState{accountExists: true, unlocked: true, initRequired: false, proxySelected: "node-a"}
	_, rv, tester := newMockWorkbench(t, st)
	tester.Frame()

	// Audio mute button mutation in sidebar
	if err := tester.Click("静音"); err != nil {
		t.Fatalf("click mute: %v", err)
	}
	tester.Frame()
	if !rv.Store.Snapshot().ClientPrefs.AudioMuted || !tester.HasText("已静音") {
		t.Fatal("expected AudioMuted toggled via UI button")
	}

	// Verify all major workbench sections render cleanly
	checks := []struct {
		nav  string
		text string
	}{
		{NavTerminal, "新建 Claude 终端"},
		{NavBrowser, "隔离浏览器尚未启动"},
		{NavProxy, "内置代理与节点路由（Mihomo）"},
		{NavSafety, "环境外出站约束"},
		{NavClaudeAccounts, "工作主号"},
		{NavTailscale, "Tailscale 私网组网"},
		{NavRemoteHosts, "Cloud Linux"},
		{NavBrowserMgmt, "https://github.com"},
		{NavSettings, "设置、安全与维护"},
	}
	for _, tc := range checks {
		rv.SelectNav(tc.nav)
		waitTester(t, tester, func() bool { return tester.HasText(tc.text) }, tc.nav+" text "+tc.text)
		if tc.nav == NavSafety && (!tester.HasText("全部安全检测项") || !tester.HasText("UDP 出站约束")) {
			t.Fatalf("expected full safety check list, got %v", tester.Texts())
		}
	}

	// Verify Settings sidebar -> 返回主页 returns to previous non-settings view (NavBrowser),
	// and clicking the project row in the sidebar returns to Project Home.
	if !tester.HasText("Airlock 设置") || !tester.HasText("返回主页") {
		t.Fatalf("expected Settings sidebar with 返回主页, got %v", tester.Texts())
	}
	if err := tester.Click("返回主页"); err != nil {
		t.Fatalf("click 返回主页: %v", err)
	}
	waitTester(t, tester, func() bool { return tester.HasText("隔离浏览器尚未启动") && tester.HasText("项目") }, "return from settings to browser")
	if err := tester.Click("demo"); err != nil {
		t.Fatalf("click project demo in sidebar: %v", err)
	}
	waitTester(t, tester, func() bool { return tester.HasText("新建 CLI") && tester.HasText("新建 Claude 终端") }, "open project home from sidebar")

	// Interactive Proxy mutation: select second node "Singapore 02"
	rv.SelectNav(NavProxy)
	tester.Frame()
	if err := tester.Click("设为出口"); err != nil {
		t.Fatalf("click 设为出口: %v", err)
	}
	waitTester(t, tester, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.proxySelected == "node-b"
	}, "proxy node selection POST")
}

func TestMacOSCredentialsGateAndTrustedLoginUI(t *testing.T) {
	// 1. Locked existing account on a macOS host must show Unlock (not prepare-macos) and enable trusted login.
	stLocked := &mockWorkbenchState{
		accountExists:  true,
		unlocked:       false,
		initRequired:   false,
		desktopGateway: true,
		proxySelected:  "node-a",
	}
	_, _, tester1 := newMockWorkbench(t, stLocked)
	tester1.Frame()
	if !tester1.HasText("解锁 Airlock · alice") {
		t.Fatalf("expected unlock heading on locked macOS host, got texts=%v", tester1.Texts())
	}
	if tester1.HasText("设置 macOS 客机共用账密") {
		t.Fatalf("locked account must not show prepare-macos gate before unlock, got texts=%v", tester1.Texts())
	}
	if err := tester1.Click("在此设备记住登录状态"); err != nil {
		t.Fatalf("check rememberLogin failed: %v", err)
	}
	if err := tester1.Click("解锁密码"); err != nil {
		t.Fatalf("focus unlock pw: %v", err)
	}
	tester1.Type("pass1234")
	if err := tester1.Click("解锁"); err != nil {
		t.Fatalf("click unlock: %v", err)
	}
	waitTester(t, tester1, func() bool { return tester1.HasText("启动环境") }, "workbench after unlock with desktop gateway")
	stLocked.mu.Lock()
	actions := append([]string(nil), stLocked.trustedLoginActions...)
	stLocked.mu.Unlock()
	if len(actions) != 1 || actions[0] != "enable" {
		t.Fatalf("expected trusted-login enable after unlock, got actions=%v", actions)
	}

	// 2. Unlocked account with initialization required + unready macOS creds shows prepare-macos first, then onboarding.
	stPrep := &mockWorkbenchState{
		accountExists:   true,
		unlocked:        true,
		initRequired:    true,
		macCredsUnready: true,
		proxySelected:   "node-a",
	}
	_, _, tester2 := newMockWorkbench(t, stPrep)
	tester2.Frame()
	if !tester2.HasText("设置 macOS 客机共用账密") {
		t.Fatalf("expected macOS credentials gate when unlocked + init required, got texts=%v", tester2.Texts())
	}
	if err := tester2.Click("设置密码"); err != nil {
		t.Fatalf("focus mac pw: %v", err)
	}
	tester2.Type("pass1234")
	if err := tester2.Click("确认密码"); err != nil {
		t.Fatalf("focus mac confirm: %v", err)
	}
	tester2.Type("pass1234")
	if err := tester2.Click("保存并准备环境"); err != nil {
		t.Fatalf("click prepare-macos: %v", err)
	}
	waitTester(t, tester2, func() bool { return tester2.HasText("初始化 Airlock 隔离工作环境") }, "onboarding after prepare-macos")

	// 3. Locked account with remembered trusted_login auto-resumes on local desktop gateway.
	stResume := &mockWorkbenchState{
		accountExists:  true,
		unlocked:       false,
		initRequired:   false,
		desktopGateway: true,
		trustedLogin:   true,
		proxySelected:  "node-a",
	}
	_, _, tester3 := newMockWorkbench(t, stResume)
	waitTester(t, tester3, func() bool { return tester3.HasText("新建 Claude 终端") && tester3.HasText("新建 CLI") }, "auto-resume trusted login to workbench")
	stResume.mu.Lock()
	resumeActions := append([]string(nil), stResume.trustedLoginActions...)
	stResume.mu.Unlock()
	if len(resumeActions) != 1 || resumeActions[0] != "resume" {
		t.Fatalf("expected trusted-login resume call, got %v", resumeActions)
	}
}

func TestPortConflictDetectionAndCustomPortFlowUI(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen occupied port: %v", err)
	}
	defer ln.Close()
	occupiedPort := ln.Addr().(*net.TCPAddr).Port

	stConflict := &mockWorkbenchState{
		accountExists: true,
		unlocked:      true,
		initRequired:  true,
		proxyPort:     occupiedPort,
		proxySelected: "",
	}
	_, rv, tester := newMockWorkbench(t, stConflict)
	waitTester(t, tester, func() bool {
		return tester.HasText(fmt.Sprintf("端口 %d 冲突", occupiedPort))
	}, "port conflict badge on onboarding")

	if err := tester.Click("自动分配空闲端口"); err != nil {
		t.Fatalf("click auto-assign port: %v", err)
	}
	waitTester(t, tester, func() bool {
		stConflict.mu.Lock()
		p := stConflict.proxyPort
		stConflict.mu.Unlock()
		return p != occupiedPort && p >= 1024 && tester.HasText(fmt.Sprintf("端口 %d 空闲可用", p))
	}, "free proxy port assigned and applied")

	if err := tester.Click("设为出口"); err != nil {
		t.Fatalf("click 设为出口: %v", err)
	}
	waitTester(t, tester, func() bool {
		stConflict.mu.Lock()
		defer stConflict.mu.Unlock()
		return stConflict.proxySelected == "node-a" && stConflict.proxyPort != occupiedPort
	}, "select node using conflict-free port")

	// Also verify the dedicated Settings -> 端口与冲突检测 tab.
	stConflict.mu.Lock()
	stConflict.initRequired = false
	stConflict.mu.Unlock()
	rv.Store.RefreshAll(context.Background())
	rv.SelectNav(NavSettings)
	waitTester(t, tester, func() bool { return tester.HasText("端口与冲突检测") }, "settings tabs")
	if err := tester.Click("端口与冲突检测"); err != nil {
		t.Fatalf("click port settings tab: %v", err)
	}
	waitTester(t, tester, func() bool {
		return tester.HasText("端口配置与宿主机冲突检测") && tester.HasText("Airlock 本机回环服务端口")
	}, "settings port conflict tab content")
}

func TestSingleNodeYAMLBuilderCompatibleWithCore(t *testing.T) {
	forms := []proxyNodeForm{
		{
			proto:       "vless",
			name:        "JP-VLESS",
			server:      "jp.example.com",
			port:        "443",
			uuid:        "11111111-1111-1111-1111-111111111111",
			network:     "ws",
			wsPath:      "/ws",
			wsHost:      "cdn.example.com",
			sni:         "jp.example.com",
			fingerprint: "chrome",
			tls:         true,
		},
		{
			proto:       "hysteria2",
			name:        "US-Hy2",
			server:      "us.example.com",
			port:        "443",
			ports:       "20000-30000",
			password:    "secret-hy2",
			upMbps:      "100",
			downMbps:    "200",
			sni:         "us.example.com",
			fingerprint: "sha256",
		},
		{
			proto:      "ssh",
			name:       "Bastion-SSH",
			server:     "10.0.0.10",
			port:       "22",
			username:   "ubuntu",
			privateKey: "-----BEGIN OPENSSH PRIVATE KEY-----\ntest\n-----END OPENSSH PRIVATE KEY-----",
		},
	}
	for _, f := range forms {
		yamlText, srcName, err := buildSingleNodeYAML(f)
		if err != nil {
			t.Fatalf("buildSingleNodeYAML(%s): %v", f.proto, err)
		}
		if srcName == "" {
			t.Fatalf("expected non-empty sourceName for %s", f.proto)
		}
		nodes, err := managedproxy.Parse([]byte(yamlText), "test-src")
		if err != nil {
			t.Fatalf("managedproxy.Parse(%s) failed: %v\nYAML:\n%s", f.proto, err, yamlText)
		}
		if len(nodes) != 1 || nodes[0].Type != f.proto || nodes[0].Name != f.name {
			t.Fatalf("unexpected parsed node for %s: %+v", f.proto, nodes)
		}
	}
}

func TestCreateAndCloseTerminalFlowUI(t *testing.T) {
	st := &mockWorkbenchState{
		accountExists: true,
		unlocked:      true,
		initRequired:  false,
		proxySelected: "node-a",
		terminals: []core.TerminalSummary{
			{ID: "term-ended", Title: "终端 0", Workspace: "/Users/alice/projects/demo", Kind: "shell", Closed: true},
		},
	}
	_, rv, tester := newMockWorkbench(t, st)
	waitTester(t, tester, func() bool {
		return tester.HasText("新建 CLI") && tester.HasText("终端 0（已结束）") && tester.HasText("已结束")
	}, "initial workbench with ended terminal visible in sidebar and home")

	if err := tester.Click("新建 CLI"); err != nil {
		t.Fatalf("click 新建 CLI: %v", err)
	}
	waitTester(t, tester, func() bool {
		rv.mu.Lock()
		activeID := rv.activeTermID
		nav := rv.activeNav
		rv.mu.Unlock()
		return nav == NavTerminal && activeID == "term-1" && tester.HasText("终端 1")
	}, "newly created CLI terminal becomes active and appears in sidebar")

	// Return to project home and close the ended terminal via the sidebar close button.
	if err := tester.Click("demo"); err != nil {
		t.Fatalf("click project home: %v", err)
	}
	waitTester(t, tester, func() bool { return tester.HasText("欢迎回来，当前工作区 demo") && tester.HasText("终端 0（已结束）") }, "project home and sidebar show ended terminal")
	if err := tester.Click("关闭终端"); err != nil {
		t.Fatalf("click 关闭终端 on ended terminal: %v", err)
	}
	waitTester(t, tester, func() bool {
		return !tester.HasText("终端 0（已结束）") && tester.HasText("终端 1")
	}, "ended terminal removed after closing while active terminal remains")
}

func writeTesterPNG(t *testing.T, dir, name string, img image.Image) {
	t.Helper()
	if dir == "" || img == nil {
		return
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create snapshot %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode snapshot %s: %v", path, err)
	}
}

func TestMacOSNativeWorkbenchDockAndThemeUI(t *testing.T) {
	st := &mockWorkbenchState{
		accountExists: true,
		unlocked:      true,
		vmRunning:     true,
		proxySelected: "node-a",
		terminals: []core.TerminalSummary{
			{ID: "term-1", Title: "终端 1", Workspace: "/Users/alice/projects/demo", Kind: "claude"},
		},
		nextTermSeq: 1,
	}
	_, rv, tester := newMockWorkbench(t, st)
	tester.SetSize(1380, 880)
	tester.SetScale(2)
	tester.SetTitleBar(ui.TitleBar{Height: 44, Left: 76, Bottom: 44})
	tester.SetDark(false)

	waitTester(t, tester, func() bool {
		return tester.HasText("欢迎回来，当前工作区 demo") &&
			tester.HasText("Claude Code") &&
			tester.HasText("自动调度账号") &&
			tester.HasText("默认隔离") &&
			tester.HasText("启动会话")
	}, "macOS native workbench overview and bottom dock")

	snapDir := os.Getenv("AIRLOCK_RENDER_SNAPSHOT_DIR")
	if snapDir != "" {
		tester.Frame()
		writeTesterPNG(t, snapDir, "go-light-home.png", tester.Image())

		tester.SetDark(true)
		tester.Frame()
		writeTesterPNG(t, snapDir, "go-dark-home.png", tester.Image())

		tester.SetDark(false)
		rv.SelectNav(NavSettings)
		waitTester(t, tester, func() bool { return tester.HasText("外观主题：") && tester.HasText("深色") }, "settings view before snapshot")
		tester.Frame()
		writeTesterPNG(t, snapDir, "go-light-settings.png", tester.Image())

		rv.CloseSettings()
		waitTester(t, tester, func() bool { return tester.HasText("欢迎回来，当前工作区 demo") }, "return to project home")
	}

	// Verify Settings -> Segmented theme toggle updates ClientPrefs.ThemeMode
	rv.SelectNav(NavSettings)
	waitTester(t, tester, func() bool { return tester.HasText("深色") }, "settings theme segmented control")
	if err := tester.Click("深色"); err != nil {
		t.Fatalf("click 深色 segmented option: %v", err)
	}
	tester.Frame()
	if got := rv.Store.Snapshot().ClientPrefs.ThemeMode; got != "dark" {
		t.Fatalf("expected ThemeMode=dark after clicking 深色, got %q", got)
	}
	rv.CloseSettings()
	waitTester(t, tester, func() bool { return tester.HasText("输入任务提示词") }, "back to home dock")

	// Verify typing a prompt into the bottom dock composer and clicking 启动会话 launches a Claude terminal
	if err := tester.Click("输入任务提示词"); err != nil {
		t.Fatalf("focus dock prompt: %v", err)
	}
	tester.Type("检查沙盒网络策略")
	if err := tester.Click("启动会话"); err != nil {
		t.Fatalf("click 启动会话: %v", err)
	}
	waitTester(t, tester, func() bool {
		rv.mu.Lock()
		activeID := rv.activeTermID
		nav := rv.activeNav
		rv.mu.Unlock()
		return nav == NavTerminal && activeID == "term-2" && tester.HasText("终端 2")
	}, "dock launch creates and activates term-2")
}

type testProjectPicker struct {
	testHostBridge
	paths []string
	err   error
}

func (b testProjectPicker) OpenDialog(core.NativeDialogOptions) ([]string, error) {
	return b.paths, b.err
}

// mockProjectApproval is guarded by mockWorkbenchState.mu.
type mockProjectApproval struct {
	workspace   string
	image       []byte
	existing    bool
	clicked     bool
	opened      bool
	busyVerify  bool
	rotateGrant bool
	lastFrame   string
	cancels     int
	opens       []projectOpenRequest
}

func (p *mockProjectApproval) grant() string {
	if p.rotateGrant && len(p.opens) > 1 {
		return "replacement-grant"
	}
	return "pending-grant"
}

func (p *mockProjectApproval) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == projectOpenPath {
		var req projectOpenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode project open: %v", err)
			return
		}
		p.opens = append(p.opens, req)
		switch {
		case !p.clicked:
			_ = json.NewEncoder(w).Encode(core.ProjectOpenResponse{Workspace: p.workspace, Approval: p.grant()})
		case p.busyVerify:
			p.busyVerify = false
			w.Header().Set("X-Cage-Recovery", "project-operation-busy")
			http.Error(w, "busy", http.StatusConflict)
		default:
			p.opened = true
			_ = json.NewEncoder(w).Encode(core.ProjectOpenResponse{Workspace: p.workspace})
		}
		return
	}
	var req struct {
		Workspace string `json:"workspace"`
		Grant     string `json:"grant"`
		Action    string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Errorf("decode project approval: %v", err)
		return
	}
	if req.Workspace != p.workspace || req.Grant != p.grant() {
		t.Errorf("unexpected project approval target: %+v", req)
	}
	switch req.Action {
	case "frame":
		p.lastFrame = req.Grant
		_ = json.NewEncoder(w).Encode(map[string]any{"image": p.image, "window": 27, "pid": 99, "nonce": "popup-1"})
	case "click":
		p.clicked = true
		_, _ = w.Write([]byte(`{"ok":true}`))
	case "cancel":
		p.cancels++
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		t.Errorf("unknown approval action %q", req.Action)
	}
}

func newProjectApprovalWorkbench(t *testing.T, existing, busyVerify bool) (*mockWorkbenchState, *RootView, *ui.Tester) {
	t.Helper()
	var imageBuf bytes.Buffer
	if err := png.Encode(&imageBuf, image.NewRGBA(image.Rect(0, 0, 320, 180))); err != nil {
		t.Fatal(err)
	}
	st := &mockWorkbenchState{
		accountExists: true,
		unlocked:      true,
		vmRunning:     true,
		proxySelected: "node-a",
		projectApproval: &mockProjectApproval{
			workspace:  "/Users/alice/projects/shared",
			image:      imageBuf.Bytes(),
			existing:   existing,
			busyVerify: busyVerify,
		},
	}
	_, rv, tester := newMockWorkbench(t, st)
	rv.Bridge = testProjectPicker{paths: []string{st.projectApproval.workspace}}
	t.Cleanup(func() {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		if m := rv.projectApproval; m != nil {
			m.surface.Stop()
		}
	})
	return st, rv, tester
}

func clickProjectApprovalFrame(t *testing.T, tester *ui.Tester) {
	t.Helper()
	waitTester(t, tester, func() bool {
		return tester.HasText("允许虚拟 Mac 访问项目目录") && tester.HasText("项目授权窗口")
	}, "project approval modal with frame")
	box, ok := tester.Find("项目授权窗口")
	if !ok || box.W <= 0 || box.H <= 0 {
		t.Fatalf("invalid project approval frame bounds %+v", box)
	}
	tester.ClickAt(box.X+box.W/2, box.Y+box.H/2)
}

func TestAddProjectWaitsForMacOSApproval(t *testing.T) {
	st, rv, tester := newProjectApprovalWorkbench(t, false, true)
	waitTester(t, tester, func() bool { return tester.HasText("尚未授权项目目录") }, "empty project sidebar")
	if err := tester.Click("添加项目"); err != nil {
		t.Fatal(err)
	}
	clickProjectApprovalFrame(t, tester)
	waitTester(t, tester, func() bool {
		status := rv.Store.Snapshot().Status
		return !tester.HasText("允许虚拟 Mac 访问项目目录") &&
			status.Workspace == st.projectApproval.workspace &&
			len(status.Projects) == 1 && status.Projects[0] == st.projectApproval.workspace
	}, "closed modal and refreshed shared project")
	st.mu.Lock()
	defer st.mu.Unlock()
	want := projectOpenRequest{Workspace: st.projectApproval.workspace, Add: true, Activate: true}
	if opens := st.projectApproval.opens; len(opens) != 3 || opens[0] != want || opens[1] != want || opens[2] != want {
		t.Fatalf("project open and verification requests = %+v, want three %+v", opens, want)
	}
}

func TestProjectApprovalModalCancelsPendingGrant(t *testing.T) {
	for _, method := range []string{"button", "escape"} {
		t.Run(method, func(t *testing.T) {
			st, rv, tester := newProjectApprovalWorkbench(t, false, false)
			if err := tester.Click("添加项目"); err != nil {
				t.Fatal(err)
			}
			waitTester(t, tester, func() bool { return tester.HasText("允许虚拟 Mac 访问项目目录") }, "project approval modal")
			if method == "button" {
				if err := tester.Click("取消"); err != nil {
					t.Fatal(err)
				}
			} else {
				tester.Key(0, ui.KeyEscape)
			}
			waitTester(t, tester, func() bool {
				st.mu.Lock()
				defer st.mu.Unlock()
				return st.projectApproval.cancels == 1 && !tester.HasText("允许虚拟 Mac 访问项目目录")
			}, "modal dismissal and cancel RPC")
			if ws := rv.Store.Snapshot().Status.Workspace; ws != "" {
				t.Fatalf("canceled project unexpectedly activated: %q", ws)
			}
		})
	}
}

func TestCreateTerminalForWorkspaceWaitsForMacOSApproval(t *testing.T) {
	st, rv, tester := newProjectApprovalWorkbench(t, true, false)
	ws := st.projectApproval.workspace
	rv.CreateTerminalForWorkspace("shell", ws)
	waitTester(t, tester, func() bool { return tester.HasText("项目授权窗口") }, "project approval frame before terminal creation")
	st.mu.Lock()
	earlyOpens, earlyTerminals := len(st.projectApproval.opens), len(st.terminals)
	st.mu.Unlock()
	if earlyOpens != 1 || earlyTerminals != 0 {
		t.Fatalf("before approval: project opens=%d, terminals=%d", earlyOpens, earlyTerminals)
	}
	clickProjectApprovalFrame(t, tester)
	waitTester(t, tester, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.projectApproval.opened && len(st.terminals) == 1 && !tester.HasText("允许虚拟 Mac 访问项目目录")
	}, "activated project and terminal created after verification")
	st.mu.Lock()
	defer st.mu.Unlock()
	req := projectOpenRequest{Workspace: ws, Activate: true}
	if opens := st.projectApproval.opens; len(opens) != 2 || opens[0] != req || opens[1] != req {
		t.Fatalf("terminal project open requests = %+v, want two %+v", opens, req)
	}
	if term := st.terminals[0]; term.Kind != "shell" || term.Workspace != ws {
		t.Fatalf("terminal used wrong kind or workspace: %+v", term)
	}
}

func TestVerifyProjectApprovalUsesReplacementGrant(t *testing.T) {
	st, rv, tester := newProjectApprovalWorkbench(t, false, false)
	st.mu.Lock()
	st.projectApproval.rotateGrant = true
	st.mu.Unlock()
	waitTester(t, tester, func() bool { return tester.HasText("切换或添加目录") }, "workbench project picker")
	if err := tester.Click("切换或添加目录 ›"); err != nil {
		t.Fatal(err)
	}
	waitTester(t, tester, func() bool { return tester.HasText("项目授权窗口") }, "project approval frame")
	if err := tester.Click("验证授权"); err != nil {
		t.Fatal(err)
	}
	waitTester(t, tester, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.projectApproval.lastFrame == "replacement-grant"
	}, "frame using replacement grant")

	st.mu.Lock()
	st.projectApproval.clicked = true // Approval directly in the macOS guest.
	st.mu.Unlock()
	if err := tester.Click("验证授权"); err != nil {
		t.Fatal(err)
	}
	waitTester(t, tester, func() bool {
		return !tester.HasText("允许虚拟 Mac 访问项目目录") &&
			rv.Store.Snapshot().Status.Workspace == st.projectApproval.workspace
	}, "manual verification completed")
}

func TestProjectPickerCancellationAndError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "canceled"},
		{name: "picker failed", err: errors.New("picker unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rv RootView
			rv.Bridge = testProjectPicker{err: tc.err}
			rv.pickAndOpenProject()
			if tc.err == nil {
				if len(rv.pendingToasts) != 0 {
					t.Fatalf("picker cancellation showed a toast: %v", rv.pendingToasts)
				}
			} else if len(rv.pendingToasts) != 1 || !strings.Contains(rv.pendingToasts[0], tc.err.Error()) {
				t.Fatalf("picker error did not surface: %v", rv.pendingToasts)
			}
		})
	}
}
