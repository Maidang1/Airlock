package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

type microVMTab struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Type      string `json:"type"`
	Socket    string `json:"webSocketDebuggerUrl"`
	Active    bool   `json:"active"`
	Incognito bool   `json:"incognito,omitempty"`
}

// microVMBrowserStates carries per-server browser session state outside the
// shared Server struct: the off-the-record CDP context id and the wheel
// pipeline. Each server owns exactly one entry for its lifetime.
var microVMBrowserStates sync.Map // *Server → *microVMBrowserState

type microVMBrowserState struct {
	mu             sync.Mutex
	transport      microVMBrowserTransport // test seam; nil = the vsock transport
	privateContext string                  // off-the-record CDP browser context
	wheel          microVMWheelState
}

func (s *Server) microVMBrowserState() *microVMBrowserState {
	if v, ok := microVMBrowserStates.Load(s); ok {
		return v.(*microVMBrowserState)
	}
	v, _ := microVMBrowserStates.LoadOrStore(s, new(microVMBrowserState))
	return v.(*microVMBrowserState)
}

// microVMBrowserTransport isolates the CDP and guest channels the browser
// dispatch needs, so tests can drive the full contract without a live VM.
type microVMBrowserTransport interface {
	guestHealth(ctx context.Context) error
	browserStatus(ctx context.Context) (microvm.BrowserStatusResponse, error)
	startBrowser(ctx context.Context, target string) error
	cdpHTTP(ctx context.Context, method, path string) ([]byte, error)
	cdpBrowser(ctx context.Context, method string, params any, result any) error
	cdpPage(ctx context.Context, targetID, method string, params any, result any) error
	guestCommand(ctx context.Context, script string) ([]byte, error)
}

type microVMVsockTransport struct{ server *Server }

func (t microVMVsockTransport) guestHealth(ctx context.Context) error {
	client, err := t.server.microGuest.client()
	if err != nil {
		return err
	}
	_, err = client.Health(ctx)
	return err
}
func (t microVMVsockTransport) browserStatus(ctx context.Context) (microvm.BrowserStatusResponse, error) {
	client, err := t.server.microGuest.client()
	if err != nil {
		return microvm.BrowserStatusResponse{}, err
	}
	return client.BrowserStatus(ctx)
}
func (t microVMVsockTransport) startBrowser(ctx context.Context, target string) error {
	return t.server.startMicroVMBrowser(ctx, target)
}
func (t microVMVsockTransport) cdpHTTP(ctx context.Context, method, path string) ([]byte, error) {
	return t.server.microVMCDP(ctx, method, path)
}
func (t microVMVsockTransport) cdpBrowser(ctx context.Context, method string, params any, result any) error {
	return t.server.microVMBrowserCommand(ctx, method, params, result)
}
func (t microVMVsockTransport) cdpPage(ctx context.Context, targetID, method string, params any, result any) error {
	return t.server.microVMTabCommandResult(ctx, targetID, method, params, result)
}
func (t microVMVsockTransport) guestCommand(ctx context.Context, script string) ([]byte, error) {
	return t.server.guestControl(ctx, script, "")
}

func (s *Server) microVMBrowserTransportFor() microVMBrowserTransport {
	st := s.microVMBrowserState()
	st.mu.Lock()
	tr := st.transport
	st.mu.Unlock()
	if tr != nil {
		return tr
	}
	return microVMVsockTransport{server: s}
}

func (s *Server) startMicroVMBrowser(ctx context.Context, target string) error {
	client, err := s.microGuest.client()
	if err != nil {
		return err
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	_, err = client.StartBrowser(ctx, microvm.BrowserStartRequest{URL: target, Language: cfg.BrowserLanguage, Timezone: cfg.Timezone})
	return err
}
func (s *Server) microVMCDP(ctx context.Context, method, path string) ([]byte, error) {
	client, err := s.microGuest.client()
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return client.DialBrowserChannel(ctx, "cdp") }}
	defer tr.CloseIdleConnections()
	httpClient := &http.Client{Transport: tr, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("CDP redirect refused") }}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:9222"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("browser returned HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// microVMCDPSession runs one CDP command over a fresh WebSocket and decodes
// its result. Page and browser level endpoints share the flow.
func (s *Server) microVMCDPSession(ctx context.Context, requestURI, method string, params any, result any) error {
	client, err := s.microGuest.client()
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: 5 * time.Second, NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return client.DialBrowserChannel(ctx, "cdp") }}
	conn, _, err := dialer.DialContext(ctx, "ws://127.0.0.1:9222"+requestURI, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	conn.SetReadLimit(4 << 20)
	if err = conn.WriteJSON(map[string]any{"id": 1, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		var reply struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err = conn.ReadJSON(&reply); err != nil {
			return err
		}
		if reply.ID != 1 {
			continue
		}
		if reply.Error != nil {
			return errors.New(reply.Error.Message)
		}
		if result != nil && len(reply.Result) > 0 {
			if err = json.Unmarshal(reply.Result, result); err != nil {
				return err
			}
		}
		return nil
	}
}

func (s *Server) microVMTabCommandResult(ctx context.Context, id, method string, params any, result any) error {
	raw, err := s.microVMCDP(ctx, "GET", "/json/list")
	if err != nil {
		return err
	}
	var tabs []microVMTab
	if err = json.Unmarshal(raw, &tabs); err != nil {
		return err
	}
	var target string
	for _, tab := range tabs {
		if tab.ID == id && tab.Type == "page" {
			target = tab.Socket
		}
	}
	if target == "" {
		return errors.New("browser tab no longer exists")
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "ws" || !strings.HasPrefix(u.Path, "/devtools/page/") {
		return errors.New("invalid CDP target")
	}
	return s.microVMCDPSession(ctx, u.RequestURI(), method, params, result)
}

func (s *Server) microVMTabCommand(ctx context.Context, id, method string, params any) error {
	return s.microVMTabCommandResult(ctx, id, method, params, nil)
}

func (s *Server) microVMBrowserCommand(ctx context.Context, method string, params any, result any) error {
	raw, err := s.microVMCDP(ctx, "GET", "/json/version")
	if err != nil {
		return err
	}
	var version struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err = json.Unmarshal(raw, &version); err != nil {
		return err
	}
	u, err := url.Parse(version.WebSocketDebuggerURL)
	if err != nil || u.Scheme != "ws" || !strings.HasPrefix(u.Path, "/devtools/browser/") {
		return errors.New("invalid CDP browser target")
	}
	return s.microVMCDPSession(ctx, u.RequestURI(), method, params, result)
}

// microVMPageList returns the raw page tabs, frontmost first.
func (s *Server) microVMPageList(ctx context.Context, tr microVMBrowserTransport) ([]microVMTab, error) {
	raw, err := tr.cdpHTTP(ctx, "GET", "/json/list")
	if err != nil {
		return nil, err
	}
	var tabs []microVMTab
	if err = json.Unmarshal(raw, &tabs); err != nil {
		return nil, err
	}
	pages := make([]microVMTab, 0, len(tabs))
	for _, tab := range tabs {
		if tab.Type == "page" {
			pages = append(pages, tab)
		}
	}
	return pages, nil
}

// microVMBrowserPages lists the tabs for /tabs. When an off-the-record
// context exists it also resolves which pages belong to it, so private tabs
// keep their honest label; a failed context lookup fails the listing rather
// than mislabeling private tabs as normal.
func (s *Server) microVMBrowserPages(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState) ([]microVMTab, string, error) {
	pages, err := s.microVMPageList(ctx, tr)
	if err != nil {
		return nil, "", err
	}
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	privatePages := map[string]bool{}
	if private != "" {
		var targets struct {
			TargetInfos []struct {
				TargetID         string `json:"targetId"`
				Type             string `json:"type"`
				BrowserContextID string `json:"browserContextId"`
			} `json:"targetInfos"`
		}
		if err := tr.cdpBrowser(ctx, "Target.getTargets", nil, &targets); err != nil {
			return nil, "", err
		}
		for _, t := range targets.TargetInfos {
			if t.Type == "page" && t.BrowserContextID == private {
				privatePages[t.TargetID] = true
			}
		}
	}
	for i := range pages {
		pages[i].Socket = ""
		pages[i].Active = i == 0
		pages[i].Incognito = privatePages[pages[i].ID]
	}
	active := ""
	if len(pages) > 0 {
		active = pages[0].ID
	}
	return pages, active, nil
}

// openMicroVMPrivateWindow opens one off-the-record window inside an existing
// context and activates it.
func (s *Server) openMicroVMPrivateWindow(ctx context.Context, tr microVMBrowserTransport, contextID, address string) ([]byte, error) {
	params := map[string]any{"browserContextId": contextID, "newWindow": true}
	if address != "" && address != "about:blank" {
		params["url"] = address
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := tr.cdpBrowser(ctx, "Target.createTarget", params, &created); err != nil {
		return nil, err
	}
	if created.TargetID == "" {
		return nil, errors.New("无痕窗口打开失败：浏览器未返回窗口标识")
	}
	if _, err := tr.cdpHTTP(ctx, "GET", "/json/activate/"+url.PathEscape(created.TargetID)); err != nil {
		return nil, fmt.Errorf("无痕窗口已打开，但无法前置：%w", err)
	}
	return json.Marshal(map[string]any{"id": created.TargetID, "incognito": true})
}

// microVMContextStale reports whether a CDP error looks like the cached
// off-the-record context no longer exists (the guest browser restarted).
// Chromium phrases it "No browser context with given id found".
func microVMContextStale(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "browser context") && (strings.Contains(msg, "not found") ||
		strings.Contains(msg, "given id") || strings.Contains(msg, "invalid") || strings.Contains(msg, "unknown"))
}

// microVMForgetPrivateContext drops the cached off-the-record context and
// disposes it best effort; a context that already vanished is not an error.
func (s *Server) microVMForgetPrivateContext(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState) {
	st.mu.Lock()
	private := st.privateContext
	st.privateContext = ""
	st.mu.Unlock()
	if private == "" {
		return
	}
	_ = tr.cdpBrowser(ctx, "Target.disposeBrowserContext", map[string]any{"browserContextId": private}, nil)
}

// pruneMicroVMPrivateContext disposes the off-the-record context once its
// last page is gone, mirroring internal/cage/browser-private.mjs prune().
func (s *Server) pruneMicroVMPrivateContext(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState) {
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	if private == "" {
		return
	}
	var targets struct {
		TargetInfos []struct {
			Type             string `json:"type"`
			BrowserContextID string `json:"browserContextId"`
		} `json:"targetInfos"`
	}
	if err := tr.cdpBrowser(ctx, "Target.getTargets", nil, &targets); err != nil {
		return
	}
	for _, t := range targets.TargetInfos {
		if t.Type == "page" && t.BrowserContextID == private {
			return
		}
	}
	_ = tr.cdpBrowser(ctx, "Target.disposeBrowserContext", map[string]any{"browserContextId": private}, nil)
	st.mu.Lock()
	if st.privateContext == private {
		st.privateContext = ""
	}
	st.mu.Unlock()
}

// openMicroVMPrivateTab serves an incognito /new. It mirrors
// internal/cage/browser-private.mjs: one off-the-record browser context per
// server, created with disposeOnDetach, hosts every private tab. Failures are
// reported to the caller; a private request never falls back to a normal tab.
func (s *Server) openMicroVMPrivateTab(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState, address string) ([]byte, error) {
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	if private != "" {
		result, err := s.openMicroVMPrivateWindow(ctx, tr, private, address)
		if err == nil {
			return result, nil
		}
		if !microVMContextStale(err) {
			return nil, fmt.Errorf("无痕窗口打开失败：%w", err)
		}
		// The guest browser may have restarted since the context was cached.
		// Drop it and retry exactly once with a fresh private context.
		s.microVMForgetPrivateContext(ctx, tr, st)
	}
	var created struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := tr.cdpBrowser(ctx, "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, &created); err != nil {
		return nil, fmt.Errorf("无痕会话创建失败：%w", err)
	}
	if created.BrowserContextID == "" {
		return nil, errors.New("无痕会话创建失败：浏览器未返回会话标识")
	}
	st.mu.Lock()
	st.privateContext = created.BrowserContextID
	st.mu.Unlock()
	result, err := s.openMicroVMPrivateWindow(ctx, tr, created.BrowserContextID, address)
	if err != nil {
		s.microVMForgetPrivateContext(ctx, tr, st)
		return nil, fmt.Errorf("无痕窗口打开失败：%w", err)
	}
	return result, nil
}

func (s *Server) microVMBrowserAPI(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	tr := s.microVMBrowserTransportFor()
	if path == "/health" {
		if err := tr.guestHealth(ctx); err != nil {
			return nil, err
		}
		return []byte(`{"ok":true}`), nil
	}
	if path == "/homepage" {
		return []byte(`{"ok":true}`), nil
	}
	status, err := tr.browserStatus(ctx)
	if err != nil {
		return nil, err
	}
	if path == "/tabs" && !status.Running {
		return []byte(`{"ready":true,"available":true,"tabs":[]}`), nil
	}
	var input browserInput
	if len(body) > 0 {
		if err = json.Unmarshal(body, &input); err != nil {
			return nil, err
		}
	}
	if !status.Running {
		// A private request must never land in a normal window: a cold start
		// opens blank and the incognito branch below opens the URL private.
		target := "about:blank"
		if path == "/new" && input.URL != "" && !input.Incognito {
			target = input.URL
		}
		if err = tr.startBrowser(ctx, target); err != nil {
			return nil, err
		}
		if path == "/new" && !input.Incognito {
			return s.microVMBrowserAPI(ctx, "GET", "/tabs", nil)
		}
	}
	st := s.microVMBrowserState()
	switch path {
	case "/tabs":
		pages, active, err := s.microVMBrowserPages(ctx, tr, st)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"ready": true, "available": true, "tabs": pages, "active_id": active})
	case "/new":
		if input.Incognito {
			return s.openMicroVMPrivateTab(ctx, tr, st, input.URL)
		}
		if input.URL == "" {
			input.URL = "about:blank"
		}
		_, err = tr.cdpHTTP(ctx, "PUT", "/json/new?"+url.QueryEscape(input.URL))
	case "/activate":
		_, err = tr.cdpHTTP(ctx, "GET", "/json/activate/"+url.PathEscape(input.ID))
	case "/close":
		_, err = tr.cdpHTTP(ctx, "GET", "/json/close/"+url.PathEscape(input.ID))
		if err == nil {
			s.pruneMicroVMPrivateContext(ctx, tr, st)
		}
	case "/navigate":
		err = tr.cdpPage(ctx, input.ID, "Page.navigate", map[string]any{"url": input.URL}, nil)
	case "/reload":
		err = tr.cdpPage(ctx, input.ID, "Page.reload", map[string]any{}, nil)
	case "/back", "/forward":
		expression := "history.back()"
		if path == "/forward" {
			expression = "history.forward()"
		}
		err = tr.cdpPage(ctx, input.ID, "Runtime.evaluate", map[string]any{"expression": expression}, nil)
	case "/insert-text":
		err = tr.cdpPage(ctx, input.ID, "Input.insertText", map[string]any{"text": input.Text}, nil)
	case "/ime":
		return s.microVMInput(ctx, tr, &input)
	case "/wheel":
		return s.microVMWheel(ctx, tr, st, &input)
	case "/resize":
		return s.microVMResize(ctx, tr, &input)
	case "/cookies":
		return s.microVMCookies(ctx, tr, st, &input)
	case "/settings":
		return s.microVMSettingsTab(ctx, tr, &input)
	case "/internal-page":
		return s.microVMInternalPage(ctx, tr, &input)
	case "/info":
		var version struct {
			Product         string `json:"product"`
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err = tr.cdpBrowser(ctx, "Browser.getVersion", nil, &version); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"product": version.Product, "protocolVersion": version.ProtocolVersion})
	case "/editor", "/editor-restart":
		return s.microVMEditor(ctx, tr, path == "/editor-restart", input.Workspace)
	default:
		return nil, errors.New("此浏览器操作尚未接入 MicroVM 开发环境")
	}
	if err != nil {
		return nil, err
	}
	return []byte(`{"ok":true}`), nil
}
func (s *Server) microVMVNC(w http.ResponseWriter, r *http.Request) {
	if err := s.startMicroVMBrowser(r.Context(), "about:blank"); err != nil {
		requestError(w, err)
		return
	}
	client, err := s.microGuest.client()
	if err != nil {
		requestError(w, err)
		return
	}
	conn, err := client.DialBrowserChannel(r.Context(), "vnc")
	if err != nil {
		requestError(w, err)
		return
	}
	defer conn.Close()
	s.streamVNC(w, r, conn, conn, func() { _ = conn.Close() })
}
func (s *Server) subscribeMicroVMBrowser(parent context.Context) io.ReadCloser {
	ctx, cancel := context.WithCancel(parent)
	reader, writer := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
	go func() {
		defer writer.Close()
		defer cancel()
		defer stop()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		previous := ""
		for {
			data, err := s.microVMBrowserAPI(ctx, "GET", "/tabs", nil)
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			if string(data) != previous {
				if _, err = fmt.Fprintf(writer, "data: %s\n\n", data); err != nil {
					return
				}
				previous = string(data)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return &windowsBrowserEventStream{ReadCloser: reader, cancel: cancel}
}
