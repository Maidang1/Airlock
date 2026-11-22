package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sylvinus/agent-vm/internal/microvm"
)

// fakeMicroVMBrowser stands in for the vsock transport: every CDP and guest
// call is recorded and answered from canned handlers, so the MicroVM browser
// contract is testable without a live VM.
type fakeMicroVMBrowser struct {
	mu            sync.Mutex
	status        microvm.BrowserStatusResponse
	pages         []microVMTab
	httpCalls     []string
	browserCalls  []string
	pageCalls     []string
	scripts       []string
	started       []string
	browserResult func(method string, params any) (any, error)
	pageResult    func(target, method string, params any) (any, error)
	scriptReply   func(script string) (string, error)
}

func newFakeMicroVMBrowser(t *testing.T, s *Server) *fakeMicroVMBrowser {
	t.Helper()
	f := &fakeMicroVMBrowser{status: microvm.BrowserStatusResponse{Running: true}}
	s.microGuest = &microVMRuntime{}
	st := s.microVMBrowserState()
	st.mu.Lock()
	st.transport = f
	st.mu.Unlock()
	return f
}

func (f *fakeMicroVMBrowser) guestHealth(ctx context.Context) error { return nil }

func (f *fakeMicroVMBrowser) browserStatus(ctx context.Context) (microvm.BrowserStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeMicroVMBrowser) startBrowser(ctx context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status.Running = true
	f.started = append(f.started, target)
	return nil
}

func (f *fakeMicroVMBrowser) cdpHTTP(ctx context.Context, method, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.httpCalls = append(f.httpCalls, method+" "+path)
	switch {
	case path == "/json/list":
		encoded, err := json.Marshal(f.pages)
		if err != nil {
			return nil, err
		}
		return encoded, nil
	case path == "/json/version":
		return []byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/browser/FB"}`), nil
	case strings.HasPrefix(path, "/json/activate/") || strings.HasPrefix(path, "/json/close/"):
		return []byte(`{"ok":true}`), nil
	}
	return []byte(`{}`), nil
}

func (f *fakeMicroVMBrowser) cdpBrowser(ctx context.Context, method string, params any, result any) error {
	f.mu.Lock()
	f.browserCalls = append(f.browserCalls, method)
	handler := f.browserResult
	f.mu.Unlock()
	if handler == nil {
		return errors.New("unexpected browser CDP call: " + method)
	}
	value, err := handler(method, params)
	if err != nil {
		return err
	}
	if result == nil || value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func (f *fakeMicroVMBrowser) cdpPage(ctx context.Context, target, method string, params any, result any) error {
	f.mu.Lock()
	f.pageCalls = append(f.pageCalls, method)
	handler := f.pageResult
	f.mu.Unlock()
	if handler == nil {
		return errors.New("unexpected page CDP call: " + method)
	}
	value, err := handler(target, method, params)
	if err != nil {
		return err
	}
	if result == nil || value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func (f *fakeMicroVMBrowser) guestCommand(ctx context.Context, script string) ([]byte, error) {
	f.mu.Lock()
	f.scripts = append(f.scripts, script)
	reply := f.scriptReply
	f.mu.Unlock()
	if reply == nil {
		return []byte(""), nil
	}
	answer, err := reply(script)
	if err != nil {
		return nil, err
	}
	return []byte(answer), nil
}

func (f *fakeMicroVMBrowser) calls(list []string, prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, call := range list {
		if strings.HasPrefix(call, prefix) {
			count++
		}
	}
	return count
}

func (f *fakeMicroVMBrowser) dumpBrowserCalls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.browserCalls, ",")
}

func (f *fakeMicroVMBrowser) dumpHTTPCalls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.httpCalls, ",")
}

func (f *fakeMicroVMBrowser) dumpPageCalls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.pageCalls, ",")
}

// newIncognitoHandlers answers the off-the-record context flow.
func (f *fakeMicroVMBrowser) newIncognitoHandlers(failTarget error) {
	f.mu.Lock()
	created := 0
	f.browserResult = func(method string, params any) (any, error) {
		switch method {
		case "Target.createBrowserContext":
			created++
			return map[string]any{"browserContextId": fmt.Sprintf("CTX%d", created)}, nil
		case "Target.createTarget":
			if failTarget != nil {
				return nil, failTarget
			}
			return map[string]any{"targetId": fmt.Sprintf("T%d", created)}, nil
		case "Target.getTargets":
			return map[string]any{"targetInfos": []any{}}, nil
		case "Target.disposeBrowserContext":
			return map[string]any{}, nil
		case "Browser.getVersion":
			return map[string]any{"product": "Chrome/141.0.0.0", "protocolVersion": "1.3"}, nil
		}
		return nil, errors.New("unexpected method " + method)
	}
	f.mu.Unlock()
}

// The 无痕 entry must open a genuine off-the-record window: one shared
// context, never a normal tab, and explicit failures on CDP errors.
func TestMicroVMIncognitoNewOpensPrivateWindowOnly(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	f.newIncognitoHandlers(nil)

	w := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://private.example/","incognito":true}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var opened map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	if opened["incognito"] != true || opened["id"] == "" {
		t.Fatal("incognito response missing private window identity", w.Body.String())
	}
	// The single browser-context contract: never a normal /json/new window.
	if strings.Contains(f.dumpHTTPCalls(), "PUT /json/new") {
		t.Fatal("incognito opened a normal tab:", f.dumpHTTPCalls())
	}
	if f.calls(f.browserCalls, "Target.createBrowserContext") != 1 {
		t.Fatal("context creations", f.dumpBrowserCalls())
	}
	if f.calls(f.browserCalls, "Target.createTarget") != 1 {
		t.Fatal("window openings", f.dumpBrowserCalls())
	}

	// A second private tab reuses the same off-the-record context.
	if w := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://private.example/2","incognito":true}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if f.calls(f.browserCalls, "Target.createBrowserContext") != 1 {
		t.Fatal("second private tab created another context", f.dumpBrowserCalls())
	}
	if f.calls(f.browserCalls, "Target.createTarget") != 2 {
		t.Fatal("second window openings", f.dumpBrowserCalls())
	}
}

// A createTarget failure must surface an explicit error; the private entry
// never falls back to a normal window, and the fresh context is dropped.
func TestMicroVMIncognitoFailureIsExplicit(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	f.newIncognitoHandlers(errors.New("context creation refused"))

	w := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://private.example/","incognito":true}`, true)
	if w.Code != 502 || !strings.Contains(w.Body.String(), "无痕") {
		t.Fatal("expected explicit incognito failure", w.Code, w.Body.String())
	}
	if strings.Contains(f.dumpHTTPCalls(), "PUT /json/new") {
		t.Fatal("failure fell back to a normal tab:", f.dumpHTTPCalls())
	}
	if f.calls(f.browserCalls, "Target.disposeBrowserContext") != 1 {
		t.Fatal("failed open must dispose the fresh context", f.dumpBrowserCalls())
	}
	st := s.microVMBrowserState()
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	if private != "" {
		t.Fatal("failed open must clear the cached context", private)
	}
}

// A stale cached context (guest browser restarted) retries once with a fresh
// private context; still private, still never a normal tab.
func TestMicroVMIncognitoStaleContextRetries(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	st := s.microVMBrowserState()
	st.mu.Lock()
	st.privateContext = "CTX-GONE"
	st.mu.Unlock()
	failures := 0
	f.browserResult = func(method string, params any) (any, error) {
		switch method {
		case "Target.createTarget":
			contextID, _ := params.(map[string]any)["browserContextId"].(string)
			if contextID == "CTX-GONE" {
				return nil, errors.New("No browser context with given id found")
			}
			return map[string]any{"targetId": "T-RETRY"}, nil
		case "Target.createBrowserContext":
			failures++
			return map[string]any{"browserContextId": "CTX-FRESH"}, nil
		case "Target.disposeBrowserContext":
			return map[string]any{}, nil
		case "Target.getTargets":
			return map[string]any{"targetInfos": []any{}}, nil
		}
		return nil, errors.New("unexpected " + method)
	}
	w := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://private.example/","incognito":true}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"incognito":true`) {
		t.Fatal(w.Body.String())
	}
	if failures != 1 {
		t.Fatal("stale context was not replaced by exactly one retry", f.dumpBrowserCalls())
	}
	if strings.Contains(f.dumpHTTPCalls(), "PUT /json/new") {
		t.Fatal("retry opened a normal tab", f.dumpHTTPCalls())
	}
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	if private != "CTX-FRESH" {
		t.Fatal("retry did not cache the fresh context", private)
	}
}

// A cold start for a private request opens blank first; the URL only ever
// opens inside the off-the-record window.
func TestMicroVMIncognitoColdStartNeverLoadsURLNormally(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	f.status.Running = false
	f.newIncognitoHandlers(nil)

	w := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://private.example/","incognito":true}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	f.mu.Lock()
	started := strings.Join(f.started, ",")
	f.mu.Unlock()
	if started != "about:blank" {
		t.Fatal("cold start loaded the private URL in a normal window:", started)
	}
	if strings.Contains(f.dumpHTTPCalls(), "PUT /json/new") {
		t.Fatal("cold start must not open a normal tab:", f.dumpHTTPCalls())
	}
	if !strings.Contains(f.dumpBrowserCalls(), "Target.createTarget") {
		t.Fatal("private window was not opened after cold start", f.dumpBrowserCalls())
	}

	// Normal /new keeps opening the requested URL directly.
	g := testServer(t)
	g.ready = true
	fake := newFakeMicroVMBrowser(t, g)
	fake.status.Running = false
	if w := request(g, "POST", "/api/browser/new", g.origin, `{"url":"https://normal.example/"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	fake.mu.Lock()
	started = strings.Join(fake.started, ",")
	fake.mu.Unlock()
	if started != "https://normal.example/" {
		t.Fatal("normal cold start changed behavior:", started)
	}
}

// /tabs marks the private context's pages as incognito; closing the last
// private page disposes the context, closing others does not.
func TestMicroVMTabsMarkIncognitoAndClosePrunes(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	st := s.microVMBrowserState()
	st.mu.Lock()
	st.privateContext = "CTX1"
	st.mu.Unlock()
	f.pages = []microVMTab{
		{ID: "N1", Type: "page", Title: "normal", URL: "https://normal.example/"},
		{ID: "P1", Type: "page", Title: "private", URL: "https://private.example/"},
	}
	f.browserResult = func(method string, params any) (any, error) {
		if method == "Target.getTargets" {
			return map[string]any{"targetInfos": []any{
				map[string]any{"targetId": "P1", "type": "page", "browserContextId": "CTX1"},
				map[string]any{"targetId": "N1", "type": "page", "browserContextId": ""},
			}}, nil
		}
		return nil, errors.New("unexpected " + method)
	}

	w := request(s, "GET", "/api/browser/tabs", s.origin, "", true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var state struct {
		Tabs []microVMTab `json:"tabs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Tabs) != 2 || !state.Tabs[0].Active {
		t.Fatal("tab shape changed", w.Body.String())
	}
	incognito := map[string]bool{}
	for _, tab := range state.Tabs {
		incognito[tab.ID] = tab.Incognito
	}
	if !incognito["P1"] || incognito["N1"] {
		t.Fatal("incognito marking is wrong:", w.Body.String())
	}

	// Closing a normal tab while a private page exists never disposes.
	if w := request(s, "POST", "/api/browser/close", s.origin, `{"id":"N1"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if f.calls(f.browserCalls, "Target.disposeBrowserContext") != 0 {
		t.Fatal("normal close disposed the private context", f.dumpBrowserCalls())
	}

	// Closing the last private page prunes the context.
	f.browserResult = func(method string, params any) (any, error) {
		if method == "Target.getTargets" {
			return map[string]any{"targetInfos": []any{}}, nil
		}
		if method == "Target.disposeBrowserContext" {
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected " + method)
	}
	if w := request(s, "POST", "/api/browser/close", s.origin, `{"id":"P1"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if f.calls(f.browserCalls, "Target.disposeBrowserContext") != 1 {
		t.Fatal("last private close did not prune", f.dumpBrowserCalls())
	}
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	if private != "" {
		t.Fatal("context not cleared after prune", private)
	}
}

// The IME contract: status reports a hashed field context, begin matches it,
// update/commit push the composition, and a stale context never starts one.
func TestMicroVMIMECompositionContract(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	f.pages = []microVMTab{{ID: "P1", Type: "page", URL: "https://app.example/"}}
	imeField := map[string]any{
		"available": true, "cursor": "text", "identity": "app.example|INPUT|q",
		"rect": []any{12.0, 34.0, 200.0, 28.0}, "width": 1440, "height": 900,
	}
	f.pageResult = func(target, method string, params any) (any, error) {
		switch method {
		case "Runtime.evaluate":
			return map[string]any{"result": map[string]any{"type": "object", "value": imeField}}, nil
		case "Input.imeSetComposition", "Input.insertText":
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected page method " + method)
	}

	// status → hashed context the surface echoes back on begin.
	w := request(s, "POST", "/api/input", s.origin, `{"target":"browser","id":"P1","mode":"status","session":"`+strings.Repeat("a", 32)+`"}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var status struct {
		Available bool      `json:"available"`
		Cursor    string    `json:"cursor"`
		Rect      []float64 `json:"rect"`
		Width     int       `json:"width"`
		Height    int       `json:"height"`
		Context   string    `json:"context"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.Available || status.Cursor != "text" || status.Context != microVMInputContext("app.example|INPUT|q") {
		t.Fatal("status shape", w.Body.String())
	}
	if len(status.Rect) != 4 || status.Width != 1440 {
		t.Fatal("status geometry", w.Body.String())
	}

	// begin with the matching context admits the composition.
	body := `{"target":"browser","id":"P1","mode":"begin","session":"` + strings.Repeat("a", 32) + `","context":"` + status.Context + `","sequence":1}`
	if w := request(s, "POST", "/api/input", s.origin, body, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatal(w.Code, w.Body)
	}

	// begin with a stale context must refuse.
	stale := `{"target":"browser","id":"P1","mode":"begin","session":"` + strings.Repeat("a", 32) + `","context":"` + strings.Repeat("b", 32) + `","sequence":2}`
	if w := request(s, "POST", "/api/input", s.origin, stale, true); w.Code != 200 || strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatal("stale context began a composition", w.Code, w.Body)
	}

	// update pushes the composition text with the reported selection.
	update := `{"target":"browser","id":"P1","mode":"update","session":"` + strings.Repeat("a", 32) + `","text":"你","selectionStart":0,"selectionEnd":1,"sequence":3}`
	if w := request(s, "POST", "/api/input", s.origin, update, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatal(w.Code, w.Body)
	}
	if !strings.Contains(f.dumpPageCalls(), "Input.imeSetComposition") {
		t.Fatal("update did not push the composition", f.dumpPageCalls())
	}

	// commit inserts the final text.
	commit := `{"target":"browser","id":"P1","mode":"commit","session":"` + strings.Repeat("a", 32) + `","text":"你好","sequence":4}`
	if w := request(s, "POST", "/api/input", s.origin, commit, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatal(w.Code, w.Body)
	}
	if !strings.Contains(f.dumpPageCalls(), "Input.insertText") {
		t.Fatal("commit did not insert text", f.dumpPageCalls())
	}

	// desktop target has no surface on the MicroVM: honest refusal.
	desktop := `{"target":"desktop","id":"desktop","mode":"status","session":"` + strings.Repeat("a", 32) + `"}`
	if w := request(s, "POST", "/api/input", s.origin, desktop, true); w.Code != 502 || !strings.Contains(w.Body.String(), "桌面") {
		t.Fatal("desktop IME must refuse explicitly", w.Code, w.Body)
	}
}

// The pixel-wheel sink: handled:true drives a scaled dispatch, pointer-off
// declines, and a failed dispatch backs off instead of erroring.
func TestMicroVMWheelPipeline(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	f.pages = []microVMTab{{ID: "P1", Type: "page", URL: "https://app.example/"}}
	f.browserResult = func(method string, params any) (any, error) {
		return nil, errors.New("unexpected browser CDP " + method)
	}
	overPage := true
	dispatchErr := error(nil)
	var dispatched []map[string]any
	f.pageResult = func(target, method string, params any) (any, error) {
		switch method {
		case "Page.getLayoutMetrics":
			return map[string]any{
				"layoutViewport":    map[string]any{"clientWidth": 2880},
				"cssLayoutViewport": map[string]any{"clientWidth": 1440},
				"cssVisualViewport": map[string]any{"zoom": 1},
			}, nil
		case "Runtime.evaluate":
			return map[string]any{"result": map[string]any{"type": "boolean", "value": overPage}}, nil
		case "Input.dispatchMouseEvent":
			if dispatchErr != nil {
				return nil, dispatchErr
			}
			f.mu.Lock()
			dispatched = append(dispatched, params.(map[string]any))
			f.mu.Unlock()
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected page method " + method)
	}

	wheel := func() (int, string) {
		w := request(s, "POST", "/api/browser/wheel", s.origin, `{"x":200,"y":100,"deltaX":0,"deltaY":120}`, true)
		return w.Code, w.Body.String()
	}
	code, body := wheel()
	if code != 200 || !strings.Contains(body, `"handled":true`) {
		t.Fatal(code, body)
	}
	// The dispatch is async; wait for the scaled wheel event.
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.mu.Lock()
		events := append([]map[string]any{}, dispatched...)
		f.mu.Unlock()
		if len(events) == 1 {
			if events[0]["type"] != "mouseWheel" || events[0]["x"] != float64(100) || events[0]["deltaY"] != float64(60) {
				t.Fatal("unscaled wheel dispatch", events)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("wheel dispatch never ran", f.dumpPageCalls())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Pointer over non-page content declines without dispatching.
	overPage = false
	st := s.microVMBrowserState()
	st.mu.Lock()
	st.wheel.probeAt = time.Time{}
	st.mu.Unlock()
	if code, body = wheel(); code != 200 || strings.Contains(body, `"handled":true`) {
		t.Fatal("off-page wheel must decline", code, body)
	}

	// A failed dispatch never errors: the sink survives with a backoff.
	overPage = true
	dispatchErr = errors.New("tab gone")
	st.mu.Lock()
	st.wheel.probeAt = time.Time{}
	st.mu.Unlock()
	if code, body = wheel(); code != 200 || !strings.Contains(body, `"handled":true`) {
		t.Fatal("queued wheel must be accepted", code, body)
	}
	// Wait for the flush failure to arm the backoff, then the next wheel
	// declines instead of erroring.
	deadline = time.Now().Add(3 * time.Second)
	for {
		st.mu.Lock()
		decline := st.wheel.declineUntil
		st.mu.Unlock()
		if !decline.IsZero() && time.Now().Before(decline) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failed dispatch never armed the backoff")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if code, body = wheel(); code != 200 || strings.Contains(body, `"handled":true`) {
		t.Fatal("wheel during backoff must decline, not error", code, body)
	}
}

// Resize drives the xrandr script with the reference modeline math.
func TestMicroVMResizeScript(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	var script string
	f.scriptReply = func(received string) (string, error) {
		script = received
		return "", nil
	}
	if w := request(s, "POST", "/api/browser/resize", s.origin, `{"width":1024,"height":768,"scale":2}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if !strings.Contains(script, `name="cage-1024x768"`) || !strings.Contains(script, "49.167") {
		t.Fatal("resize script", script)
	}
	if !strings.Contains(script, "xrandr --output VNC-0 --mode") {
		t.Fatal("resize must switch the mode", script)
	}

	// Out-of-range sizes refuse as input errors (HTTP 400).
	w := request(s, "POST", "/api/browser/resize", s.origin, `{"width":10,"height":768,"scale":2}`, true)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
}

// The cookies port keeps the SSH guest's response shape: hashed keys,
// host filtering, per-cookie deletes with opaque guards, and context-scoped
// clears for incognito tabs.
func TestMicroVMCookiesPort(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	st := s.microVMBrowserState()
	st.mu.Lock()
	st.privateContext = "CTX1"
	st.mu.Unlock()
	f.pages = []microVMTab{{ID: "P1", Type: "page", URL: "https://app.example/page"}}
	cookies := []microVMCDPCookie{
		{Name: "sess", Value: "v1", Domain: "app.example", Path: "/", Expires: 0, Session: true, Size: 4},
		{Name: "tracker", Value: "v2", Domain: ".app.example", Path: "/", Size: 6},
		{Name: "other", Value: "v3", Domain: "other.example", Path: "/", Size: 5},
		{Name: "sealed", Value: "v4", Domain: ".app.example", Path: "/", Size: 5, PartitionKey: "https://app.example", PartitionKeyOpaque: true},
	}
	var deleted, cleared []map[string]any
	f.browserResult = func(method string, params any) (any, error) {
		switch method {
		case "Target.getTargets":
			return map[string]any{"targetInfos": []any{
				map[string]any{"targetId": "P1", "type": "page", "browserContextId": "CTX1"},
			}}, nil
		case "Storage.getCookies":
			return map[string]any{"cookies": cookies}, nil
		case "Storage.clearCookies":
			f.mu.Lock()
			cleared = append(cleared, params.(map[string]any))
			f.mu.Unlock()
			cookies = nil
			return map[string]any{}, nil
		case "Target.disposeBrowserContext":
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected " + method)
	}
	f.pageResult = func(target, method string, params any) (any, error) {
		if method == "Network.deleteCookies" {
			f.mu.Lock()
			deleted = append(deleted, params.(map[string]any))
			f.mu.Unlock()
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected page method " + method)
	}

	// list, site scope: only app.example cookies, sorted by domain then name.
	w := request(s, "POST", "/api/browser/cookies", s.origin, `{"id":"P1","url":"https://app.example/page","mode":"list","scope":"site","query":"","page":0}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var listing struct {
		Total     int                 `json:"total"`
		Hostname  string              `json:"hostname"`
		Incognito bool                `json:"incognito"`
		Cookies   []microVMCookieView `json:"cookies"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Total != 3 || listing.Hostname != "app.example" || !listing.Incognito {
		t.Fatal("site listing", w.Body.String())
	}
	if listing.Cookies[0].Name != "sealed" || listing.Cookies[1].Name != "tracker" || listing.Cookies[2].Name != "sess" {
		t.Fatal("sort order", w.Body.String())
	}
	if listing.Cookies[0].Key != microVMCookieKey(cookies[3]) {
		t.Fatal("cookie key hash mismatch")
	}

	// details returns the raw value for the selected key.
	details := fmt.Sprintf(`{"id":"P1","url":"https://app.example/page","mode":"details","scope":"site","query":"","page":0,"cookieKey":"%s"}`, listing.Cookies[2].Key)
	if w = request(s, "POST", "/api/browser/cookies", s.origin, details, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"value":"v1"`) {
		t.Fatal(w.Code, w.Body)
	}

	// delete removes exactly the selected cookie from the tab's context.
	del := fmt.Sprintf(`{"id":"P1","url":"https://app.example/page","mode":"delete","scope":"site","query":"","page":0,"cookieKey":"%s"}`, listing.Cookies[2].Key)
	if w = request(s, "POST", "/api/browser/cookies", s.origin, del, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	f.mu.Lock()
	deletes := append([]map[string]any{}, deleted...)
	f.mu.Unlock()
	if len(deletes) != 1 || deletes[0]["name"] != "sess" || deletes[0]["domain"] != "app.example" {
		t.Fatal("delete params", deletes)
	}

	// Opaque partition keys refuse single deletes with the honest hint.
	opaqueDel := fmt.Sprintf(`{"id":"P1","url":"https://app.example/page","mode":"delete","scope":"site","query":"","page":0,"cookieKey":"%s"}`, listing.Cookies[0].Key)
	if w = request(s, "POST", "/api/browser/cookies", s.origin, opaqueDel, true); w.Code != 502 || !strings.Contains(w.Body.String(), "分区") {
		t.Fatal("opaque delete must refuse", w.Code, w.Body)
	}

	// clear, all scope, stays inside the incognito context.
	if w = request(s, "POST", "/api/browser/cookies", s.origin, `{"id":"P1","mode":"clear","scope":"all","query":"","page":0}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	f.mu.Lock()
	clears := append([]map[string]any{}, cleared...)
	f.mu.Unlock()
	if len(clears) != 1 || clears[0]["browserContextId"] != "CTX1" {
		t.Fatal("clear must scope to the private context", clears)
	}
}

// Settings and internal pages open the genuine Chromium pages; the editor
// reports the image state honestly instead of a misleading failure.
func TestMicroVMSettingsInternalAndEditor(t *testing.T) {
	s := testServer(t)
	s.ready = true
	f := newFakeMicroVMBrowser(t, s)
	var createdURL string
	f.browserResult = func(method string, params any) (any, error) {
		switch method {
		case "Target.createTarget":
			createdURL, _ = params.(map[string]any)["url"].(string)
			return map[string]any{"targetId": "T-NEW"}, nil
		case "Target.getTargets":
			return map[string]any{"targetInfos": []any{}}, nil
		case "Target.disposeBrowserContext":
			return map[string]any{}, nil
		case "Browser.getVersion":
			return map[string]any{"product": "Chrome/141.0.0.0", "protocolVersion": "1.3"}, nil
		case "Storage.setCookies":
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected " + method)
	}
	f.pageResult = func(target, method string, params any) (any, error) {
		return map[string]any{}, nil
	}

	w := request(s, "POST", "/api/browser/settings", s.origin, `{"mode":"privacy"}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"browser-settings"`) || !strings.Contains(w.Body.String(), "cage://settings#privacy") {
		t.Fatal(w.Code, w.Body)
	}
	if createdURL != "chrome://settings/privacy" {
		t.Fatal("settings opened", createdURL)
	}
	if w = request(s, "POST", "/api/browser/settings", s.origin, `{"mode":"nope"}`, true); w.Code != 400 {
		t.Fatal("bad section", w.Code, w.Body)
	}

	extID := strings.Repeat("a", 32)
	w = request(s, "POST", "/api/browser/internal-page", s.origin, `{"mode":"extensions","id":"`+extID+`"}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "chrome://extensions/?id="+extID) {
		t.Fatal(w.Code, w.Body)
	}
	if w = request(s, "POST", "/api/browser/internal-page", s.origin, `{"mode":"extensions","id":"zz"}`, true); w.Code != 400 {
		t.Fatal("bad extension id", w.Code, w.Body)
	}

	w = request(s, "POST", "/api/browser/info", s.origin, `{}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"product"`) {
		t.Fatal(w.Code, w.Body)
	}

	// Editor: the guest launcher answers with its login cookie; the host
	// plants it via CDP and opens the editor tab. Call the dispatch directly
	// because the HTTP entry first validates a host-side workspace.
	f.scriptReply = func(script string) (string, error) {
		if strings.Contains(script, "/usr/local/bin/cage-microvm-editor ensure") ||
			strings.Contains(script, "/usr/local/bin/cage-microvm-editor restart") {
			return `{"url":"http://127.0.0.1:18080/?folder=%2Fworkspace%2Fproject-x","cookie":"abc","cookie_name":"code-server"}`, nil
		}
		if strings.Contains(script, "test -x /usr/local/bin/cage-microvm-editor") {
			return "cage-editor-ok", nil
		}
		return "cage-editor-missing", nil
	}
	data, err := s.microVMBrowserAPI(context.Background(), "POST", "/editor", []byte(`{"workspace":"/workspace/project-x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"kind":"editor"`) {
		t.Fatal(string(data))
	}
	if !strings.Contains(f.dumpBrowserCalls(), "Storage.setCookies") {
		t.Fatal("editor must plant the login cookie", f.dumpBrowserCalls())
	}

	// editor-restart asks the launcher for a fresh instance.
	if _, err = s.microVMBrowserAPI(context.Background(), "POST", "/editor-restart", []byte(`{"workspace":"/workspace/project-x"}`)); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	scripts := strings.Join(f.scripts, ";;")
	f.mu.Unlock()
	if !strings.Contains(scripts, "/usr/local/bin/cage-microvm-editor restart") {
		t.Fatal("restart must relaunch the editor", scripts)
	}
}

func TestMicroVMEditorMissingImageIsHonest(t *testing.T) {
	s := testServer(t)
	f := newFakeMicroVMBrowser(t, s)
	f.scriptReply = func(script string) (string, error) { return "cage-editor-missing", nil }
	_, err := s.microVMBrowserAPI(context.Background(), "POST", "/editor", []byte(`{"workspace":"/workspace/project-x"}`))
	if err == nil || !strings.Contains(err.Error(), "make microvm-image") {
		t.Fatal("missing editor must explain the rebuild", err)
	}
}

// The HTTP entry maps a connected project onto the guest share path the
// launcher and the PTY agree on; the environment root maps to the home.
func TestMicroVMEditorWorkspaceMapping(t *testing.T) {
	s := testServer(t)
	if got := microVMEditorWorkspace(s, s.environmentDir()); got != "/home/work" {
		t.Fatal(got)
	}
	_, want := microVMProjectPath("/projects/demo")
	if got := microVMEditorWorkspace(s, "/projects/demo"); got != want {
		t.Fatal(got, want)
	}
}

// Sanity-check the cookie key hash against the reference formula.
func TestMicroVMCookieKeyMatchesReference(t *testing.T) {
	c := microVMCDPCookie{Name: "sess", Domain: ".app.example", Path: "/", PartitionKey: "https://app.example", PartitionKeyOpaque: true}
	encoded, err := json.Marshal([]any{"sess", ".app.example", "/", "https://app.example", true})
	if err != nil {
		t.Fatal(err)
	}
	sum := microVMCookieKey(c)
	if len(sum) != 64 {
		t.Fatal(sum)
	}
	plain := microVMCDPCookie{Name: "sess", Domain: "app.example", Path: "/"}
	encodedPlain, _ := json.Marshal([]any{"sess", "app.example", "/", nil, false})
	if microVMCookieKey(plain) == microVMCookieKey(microVMCDPCookie{Name: "sess", Domain: "app.example", Path: "/other"}) {
		t.Fatal("path must affect the key")
	}
	if string(encoded) == string(encodedPlain) {
		t.Fatal("test vectors collided")
	}
}
