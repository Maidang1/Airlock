package surfaces

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
)

func TestClaudeAuthURLExtractionAndValidation(t *testing.T) {
	if !IsClaudeAuthURL("https://claude.ai/oauth/authorize?client_id=abc&state=123") {
		t.Fatal("expected claude.ai oauth URL valid")
	}
	if !IsClaudeAuthURL("https://platform.claude.com/cai/oauth/authorize/?code_challenge=xyz") {
		t.Fatal("expected platform.claude.com oauth URL valid")
	}
	if IsClaudeAuthURL("https://evil.example/oauth/authorize?a=1") {
		t.Fatal("unexpected host accepted")
	}
	if IsClaudeAuthURL("http://claude.ai/oauth/authorize?a=1") {
		t.Fatal("non-https scheme accepted")
	}

	var buf strings.Builder
	chunk := []byte("\x1b[32mOpen browser:\x1b[0m\r\nhttps://claude.ai/oauth/authorize?client_id=test\r\n&response_type=code.\r\n")
	found := ExtractClaudeAuthURL(&buf, chunk)
	want := "https://claude.ai/oauth/authorize?client_id=test&response_type=code"
	if found != want {
		t.Fatalf("extracted URL mismatch: got %q want %q", found, want)
	}
}

func TestAspectFitAndCoordinateMapping(t *testing.T) {
	// Wide box (1000x500) with 4:3 content -> 666.67 x 500 centered horizontally at X=166.67.
	fit := ComputeAspectFitRect(1000, 500, 800, 600)
	if fit.H != 500 || fit.X < 166 || fit.X > 167 || fit.W < 666 || fit.W > 667 {
		t.Fatalf("unexpected aspect fit rect: %+v", fit)
	}

	// Point in left letterbox margin should be out of bounds.
	if _, _, ok := MapPointNormalized(fit, 50, 250); ok {
		t.Fatal("letterbox point should map out of bounds")
	}

	// Center of box maps to ~(0.5, 0.5).
	nx, ny, ok := MapPointNormalized(fit, 500, 250)
	if !ok || nx < 0.49 || nx > 0.51 || ny < 0.49 || ny > 0.51 {
		t.Fatalf("center normalized mismatch: nx=%v ny=%v ok=%v", nx, ny, ok)
	}

	// Bottom-right boundary clamps strictly below 1.0 (macOS server requires < 1).
	nx, ny, ok = MapPointNormalized(fit, fit.X+fit.W, fit.Y+fit.H)
	if !ok || nx >= 1 || ny >= 1 {
		t.Fatalf("expected <1 clamp at edge, got nx=%v ny=%v ok=%v", nx, ny, ok)
	}

	gx, gy, ok := MapPointPixels(fit, fit.X+fit.W/2, fit.Y+fit.H/2, 800, 600)
	if !ok || gx != 400 || gy != 300 {
		t.Fatalf("pixel map mismatch: gx=%d gy=%d ok=%v", gx, gy, ok)
	}
}

func TestMacOSIMETextClientUTF16Lifecycle(t *testing.T) {
	var committed []string
	var imeEvents []string
	client := NewMacOSIMETextClient(
		func(text string) { committed = append(committed, text) },
		func(mode, session, ctxToken, text string, seq, s, e int) {
			imeEvents = append(imeEvents, mode+":"+text)
		},
	)

	// Compose multi-byte CJK / emoji text ("ni😀"), test UTF-16 lengths ("ni"=2, "😀"=2 => 4).
	client.SetMarkedText(nil, "ni😀", ui.TextInputRange{Start: 4, End: 4})
	mr, ok := client.MarkedRange()
	if !ok || mr.Start != 0 || mr.End != 4 {
		t.Fatalf("marked range mismatch: %+v ok=%v", mr, ok)
	}
	sel := client.Selection()
	if sel.Range.Start != 4 || sel.Range.End != 4 {
		t.Fatalf("selection mismatch: %+v", sel)
	}
	txt, actual := client.TextForRange(ui.TextInputRange{Start: 0, End: 10})
	if txt != "ni😀" || actual.End != 4 {
		t.Fatalf("TextForRange mismatch: %q %+v", txt, actual)
	}

	// Commit composition replacement.
	client.ReplaceText(nil, "你好")
	if _, ok := client.MarkedRange(); ok {
		t.Fatal("expected marked range cleared after ReplaceText")
	}
	if len(imeEvents) != 3 || imeEvents[0] != "begin:" || imeEvents[1] != "update:ni😀" || imeEvents[2] != "commit:你好" {
		t.Fatalf("unexpected IME event sequence: %v", imeEvents)
	}
	if len(committed) != 0 {
		t.Fatalf("expected marked commit to use onIME, not direct onCommit: %v", committed)
	}

	// Direct non-marked text commits through onCommit.
	client.ReplaceText(nil, "!")
	if len(committed) != 1 || committed[0] != "!" {
		t.Fatalf("expected direct commit '!', got %v", committed)
	}
}

func TestTranslateUIKey(t *testing.T) {
	code, key := TranslateUIKey(ui.CodeKeyC, ui.KeyC)
	if code != "KeyC" || key != "c" {
		t.Fatalf("expected KeyC/c, got %q/%q", code, key)
	}
	code, key = TranslateUIKey(ui.CodeEnter, ui.KeyEnter)
	if code != "Enter" || key != "Enter" {
		t.Fatalf("expected Enter/Enter, got %q/%q", code, key)
	}
	code, key = TranslateUIKey(ui.CodeUnknown, ui.KeyUp)
	if code != "ArrowUp" || key != "ArrowUp" {
		t.Fatalf("expected fallback ArrowUp, got %q/%q", code, key)
	}
}

func TestTerminalBrowserURLAndOpenInBrowser(t *testing.T) {
	codexURL := "https://auth.openai.com/oauth/authorize?response_type=code&redirect_uri=http%3A%2F%2F127.0.0.1%3A1455%2Fauth%2Fcallback"
	claudeURL := "https://claude.ai/oauth/authorize?client_id=abc&state=123"
	for _, valid := range []string{codexURL, claudeURL, "http://127.0.0.1:3000/login"} {
		if !IsTerminalBrowserURL(valid) {
			t.Fatalf("expected valid terminal URL %q", valid)
		}
	}
	for _, invalid := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "https://", "https://example.com/\n"} {
		if IsTerminalBrowserURL(invalid) {
			t.Fatalf("expected invalid terminal URL %q", invalid)
		}
	}

	var calls []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/browser/new", "/api/terminals/term-1/login-link":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			calls = append(calls, r.URL.Path+":"+body["url"])
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"tab-1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := core.NewControllerClient(core.ClientOptions{
		TestEntryFn: func(context.Context) (core.DesktopResult, error) {
			return core.DesktopResult{URL: srv.URL + "/?launch=1#tok"}, nil
		},
	})
	if err := client.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	sess := &TerminalSession{id: "term-1", client: client}
	if err := sess.OpenInBrowser(context.Background(), codexURL); err != nil {
		t.Fatalf("OpenInBrowser(codex): %v", err)
	}
	if err := sess.OpenInBrowser(context.Background(), claudeURL); err != nil {
		t.Fatalf("OpenInBrowser(claude): %v", err)
	}
	if len(calls) != 2 || calls[0] != "/api/browser/new:"+codexURL || calls[1] != "/api/terminals/term-1/login-link:"+claudeURL {
		t.Fatalf("unexpected browser routing calls: %v", calls)
	}
}

func TestMapLoginPointFullScreenAndRegion(t *testing.T) {
	fit := ui.Rect{X: 100, Y: 50, W: 800, H: 500}

	if _, _, ok := MapLoginPoint(fit, 50, 50, nil); ok {
		t.Fatal("expected outside point to return ok=false")
	}
	if gx, gy, ok := MapLoginPoint(fit, 100, 50, nil); !ok || gx != 0 || gy != 0 {
		t.Fatalf("top-left full screen = (%d, %d, %v), want (0, 0, true)", gx, gy, ok)
	}
	if gx, gy, ok := MapLoginPoint(fit, 500, 300, nil); !ok || gx != 512 || gy != 320 {
		t.Fatalf("center full screen = (%d, %d, %v), want (512, 320, true)", gx, gy, ok)
	}
	if gx, gy, ok := MapLoginPoint(fit, 899.9, 549.9, nil); !ok || gx != 1023 || gy != 639 {
		t.Fatalf("bottom-right full screen = (%d, %d, %v), want (1023, 639, true)", gx, gy, ok)
	}

	region := []int{200, 120, 400, 200}
	if gx, gy, ok := MapLoginPoint(fit, 100, 50, region); !ok || gx != 200 || gy != 120 {
		t.Fatalf("top-left region = (%d, %d, %v), want (200, 120, true)", gx, gy, ok)
	}
	if gx, gy, ok := MapLoginPoint(fit, 500, 300, region); !ok || gx != 400 || gy != 220 {
		t.Fatalf("center region = (%d, %d, %v), want (400, 220, true)", gx, gy, ok)
	}
	if gx, gy, ok := MapLoginPoint(fit, 899.9, 549.9, region); !ok || gx != 599 || gy != 319 {
		t.Fatalf("bottom-right region = (%d, %d, %v), want (599, 319, true)", gx, gy, ok)
	}
}

func TestMacOSLoginSurfaceErrorRetryAndFrame(t *testing.T) {
	var jpegBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 160, 100))
	if err := jpeg.Encode(&jpegBuf, img, nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	jpegBytes := jpegBuf.Bytes()

	var mu sync.Mutex
	openCalls := 0
	clickPoints := [][2]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/macos/first-setup":
			var req struct {
				Action string `json:"action"`
				X      int    `json:"x"`
				Y      int    `json:"y"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			defer mu.Unlock()
			switch req.Action {
			case "open":
				openCalls++
				if openCalls == 1 {
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte("请先启动客机，确认首次设置期间外网已关闭"))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session":  "sess-1",
					"geometry": "1024x640",
				})
			case "frame":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session":  "sess-1",
					"mime":     "image/jpeg",
					"image":    jpegBytes,
					"geometry": "1024x640",
				})
			case "click":
				clickPoints = append(clickPoints, [2]int{req.X, req.Y})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session":  "sess-1",
					"geometry": "1024x640",
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"session": "sess-1"})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := core.NewControllerClient(core.ClientOptions{
		ConfigPath: filepath.Join(t.TempDir(), "config.json"),
		TestEntryFn: func(context.Context) (core.DesktopResult, error) {
			return core.DesktopResult{Status: "ready", URL: srv.URL}, nil
		},
	})
	if err := client.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	surf := NewMacOSLoginSurface(client, "/api/macos/first-setup", "", nil)
	defer surf.Stop()

	if err := surf.Open(context.Background()); err == nil {
		t.Fatal("expected initial Open to return 409 error")
	}

	tester := ui.NewTester(func(c *ui.Context) { surf.View(c) }, 800, 500)
	tester.Frame()
	if surf.IsActive() {
		t.Fatal("expected surface inactive after initial 409 error")
	}
	if tester.HasText("正在加载 macOS 登录画面…") {
		t.Fatal("expected spinner text hidden when surface is inactive")
	}
	if !tester.HasText("请先启动客机") || !tester.HasText("重新连接画面") {
		t.Fatalf("expected error and reconnect button, got texts: %v", tester.Texts())
	}

	if err := tester.Click("重新连接画面"); err != nil {
		t.Fatalf("click reconnect: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if surf.IsActive() && surf.HasFrame() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !surf.IsActive() || !surf.HasFrame() {
		t.Fatalf("expected surface active with frame after reconnect (active=%v hasFrame=%v)", surf.IsActive(), surf.HasFrame())
	}
	tester.Frame()
	if tester.HasText("正在加载 macOS 登录画面…") || tester.HasText("重新连接画面") {
		t.Fatalf("expected decoded frame without loading/error overlay, got texts: %v", tester.Texts())
	}

	tester.ClickAt(400, 250)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(clickPoints)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(clickPoints) == 0 {
		t.Fatal("expected click event forwarded to backend")
	}
	if clickPoints[0] != [2]int{512, 320} {
		t.Fatalf("click mapped to %v, want [512 320]", clickPoints[0])
	}
}

func newProjectApprovalTestClient(t *testing.T, handler http.HandlerFunc) *core.ControllerClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != macOSProjectApprovalPath {
			http.NotFound(w, r)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	client := core.NewControllerClient(core.ClientOptions{
		ConfigPath: filepath.Join(t.TempDir(), "config.json"),
		TestEntryFn: func(context.Context) (core.DesktopResult, error) {
			return core.DesktopResult{Status: "ready", URL: srv.URL}, nil
		},
	})
	if err := client.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	return client
}

func waitForApprovalView(t *testing.T, tester *ui.Tester, label string) ui.Rect {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if box, ok := tester.Find(label); ok && box.W > 0 && box.H > 0 {
			return box
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("missing %q, visible text %v", label, tester.Texts())
	return ui.Rect{}
}

func TestMacOSProjectApprovalFrameAndClick(t *testing.T) {
	const hint = "请点击授权窗口右下角的「Use Project」按钮"
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 320, 320))); err != nil {
		t.Fatal(err)
	}
	target := projectApprovalTarget{Window: 77, PID: 216, Nonce: "panel-nonce"}
	var frameCount, clickCount atomic.Int32
	clicks := make(chan projectApprovalRequest, 3)
	client := newProjectApprovalTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req projectApprovalRequest
		if r.URL.Path != macOSProjectApprovalPath || json.NewDecoder(r.Body).Decode(&req) != nil ||
			req.Workspace != "/projects/demo" || req.Grant != "grant-1" {
			t.Errorf("unexpected approval request: %s %+v", r.URL.Path, req)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		switch req.Action {
		case "frame":
			reply := projectApprovalReply{projectApprovalTarget: target, Image: pngBuf.Bytes()}
			switch frameCount.Add(1) {
			case 1:
				reply = projectApprovalReply{Error: "project_screen_permission"}
			case 2:
				reply = projectApprovalReply{Error: "no_project_panel"}
			}
			_ = json.NewEncoder(w).Encode(reply)
		case "click":
			n := clickCount.Add(1)
			if n > 3 {
				t.Error("extra project click")
				return
			}
			if n == 1 {
				http.Error(w, "busy", http.StatusConflict)
				return
			}
			clicks <- req
			if n == 2 {
				_ = json.NewEncoder(w).Encode(projectApprovalReply{Error: "project_button_not_hit"})
			} else {
				_ = json.NewEncoder(w).Encode(projectApprovalReply{OK: true})
			}
		}
	})

	approved := make(chan struct{}, 1)
	s := NewMacOSProjectApprovalSurface(client, "/projects/demo", "grant-1", nil, func() { approved <- struct{}{} }, func(reason string) {
		t.Errorf("approval unexpectedly ended: %s", reason)
	})
	t.Cleanup(s.Stop)
	tester := ui.NewTester(func(c *ui.Context) { s.View(c) }, 800, 400)
	tester.Frame()
	if !tester.HasText("正在等待虚拟 Mac 的项目授权窗口") {
		t.Fatalf("expected waiting message, got %v", tester.Texts())
	}
	s.Start()
	waitForApprovalView(t, tester, "请在虚拟 Mac 的「系统设置 → 隐私与安全性 → 屏幕录制」中为 Cage Guest Window 授权。")
	box := waitForApprovalView(t, tester, "项目授权窗口")
	fit := ComputeAspectFitRect(box.W, box.H, 320, 320)
	if fit.X <= 0 {
		t.Fatalf("expected an aspect-fit image with side margins: box=%+v, fit=%+v", box, fit)
	}
	tester.ClickAt(box.X+fit.X/2, box.Y+box.H/2)
	tester.ClickAt(box.X+fit.X+fit.W*0.75, box.Y+fit.Y+fit.H*0.25)
	waitForApprovalView(t, tester, hint)
	select {
	case req := <-clicks:
		if req.projectApprovalTarget != target || req.X == nil || req.Y == nil ||
			math.Abs(*req.X-0.75) > 0.01 || math.Abs(*req.Y-0.25) > 0.01 {
			t.Fatalf("wrong click target or normalized coordinates: %+v", req)
		}
	default:
		t.Fatal("no click request captured")
	}
	box = waitForApprovalView(t, tester, "项目授权窗口")
	tester.ClickAt(box.X+box.W/2, box.Y+box.H/2)
	select {
	case <-approved:
	case <-time.After(3 * time.Second):
		t.Fatal("approval callback did not fire")
	}
	count := frameCount.Load()
	time.Sleep(2 * projectApprovalPollDelay)
	if frameCount.Load() != count {
		t.Fatal("frame polling continued after click approval")
	}
}

func TestMacOSProjectApprovalRetriesBusyAndStopsWhenEnded(t *testing.T) {
	var frameCount atomic.Int32
	client := newProjectApprovalTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if frameCount.Add(1) == 1 {
			http.Error(w, "busy", http.StatusConflict)
			return
		}
		w.Header().Set("X-Cage-Recovery", "project-approval-ended")
		http.Error(w, "expired", http.StatusConflict)
	})
	ended := make(chan string, 1)
	s := NewMacOSProjectApprovalSurface(client, "/projects/demo", "grant-1", nil, nil, func(reason string) { ended <- reason })
	t.Cleanup(s.Stop)
	s.Start()

	select {
	case reason := <-ended:
		if reason != "expired" || frameCount.Load() != 2 {
			t.Fatalf("ended with %q after %d frames, want expired after retry", reason, frameCount.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("approval end callback did not fire")
	}
	select {
	case <-s.done:
	default:
		t.Fatal("frame polling still running after approval ended")
	}
}

func TestMacOSProjectApprovalCancelWaitsForFrame(t *testing.T) {
	frameStarted := make(chan struct{}, 1)
	releaseFrame := make(chan struct{})
	var release sync.Once
	defer release.Do(func() { close(releaseFrame) })
	var frames, cancels atomic.Int32
	var frameInFlight atomic.Bool
	client := newProjectApprovalTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req projectApprovalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		switch req.Action {
		case "frame":
			frames.Add(1)
			frameInFlight.Store(true)
			frameStarted <- struct{}{}
			<-releaseFrame
			frameInFlight.Store(false)
			_ = json.NewEncoder(w).Encode(projectApprovalReply{Error: "no_project_panel"})
		case "cancel":
			cancels.Add(1)
			if frameInFlight.Load() || req.Workspace != "/projects/demo" || req.Grant != "grant-1" {
				t.Errorf("cancel overlapped frame or used wrong grant: %+v", req)
			}
			_ = json.NewEncoder(w).Encode(projectApprovalReply{OK: true})
		}
	})
	s := NewMacOSProjectApprovalSurface(client, "/projects/demo", "grant-1", nil, nil, nil)
	t.Cleanup(s.Stop)
	s.Start()
	select {
	case <-frameStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("frame request did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.Cancel(ctx) }()
	select {
	case <-s.done:
	case <-ctx.Done():
		t.Fatal("cancel did not stop polling")
	}
	release.Do(func() { close(releaseFrame) })
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("cancel request did not finish")
	}
	if err := s.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	if frames.Load() != 1 || cancels.Load() != 1 {
		t.Fatalf("got %d frame and %d cancel requests, want one each", frames.Load(), cancels.Load())
	}
}
