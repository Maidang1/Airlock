package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
)

// ---------------------------------------------------------------------------
// IME: the composition contract web-surface/assets/remote-input.js drives.
// status/begin probe the focused field over CDP; update/commit/cancel push the
// composition with Input.imeSetComposition / Input.insertText.
// ---------------------------------------------------------------------------

// microVMIMEProbeJS fingerprints the focused field and its caret box in guest
// CSS pixels. The identity string is hashed host-side into the 32-hex token
// the input contract uses to pair begin/update/commit.
const microVMIMEProbeJS = `(function () {
  var el = document.activeElement;
  var info = { available: false, cursor: 'default', width: document.documentElement.clientWidth, height: document.documentElement.clientHeight };
  if (!el) return info;
  var tag = el.tagName || '';
  var editable = el.isContentEditable === true || tag === 'TEXTAREA' ||
    (tag === 'INPUT' && !/^(button|checkbox|file|hidden|image|radio|range|reset|submit|color|date|datetime-local|month|time|week)$/.test(el.type || 'text'));
  if (!editable) return info;
  info.cursor = 'text';
  var identity = [location.href, tag, el.id || '', el.name || '',
    el.isContentEditable ? 'content' : (el.type || ''),
    el.disabled ? 'disabled' : '', el.readOnly ? 'readonly' : ''].join('\u0001');
  var rect = null;
  try {
    if (el.isContentEditable) {
      var sel = window.getSelection();
      if (sel && sel.rangeCount > 0) {
        var rects = sel.getRangeAt(0).getClientRects();
        var box = rects.length ? rects[rects.length - 1] : el.getBoundingClientRect();
        rect = [box.left, box.top, Math.max(box.width, 2), Math.max(box.height, 16)];
      }
    }
  } catch (err) {}
  if (!rect) {
    var bounds = el.getBoundingClientRect();
    rect = [bounds.left, bounds.top, Math.max(bounds.width, 2), Math.max(bounds.height, 16)];
  }
  info.rect = rect;
  if (el.disabled || el.readOnly) return info;
  info.available = true;
  info.identity = identity;
  return info;
})()`

type microVMIMEField struct {
	Available bool      `json:"available"`
	Cursor    string    `json:"cursor,omitempty"`
	Rect      []float64 `json:"rect,omitempty"`
	Width     int       `json:"width,omitempty"`
	Height    int       `json:"height,omitempty"`
	Identity  string    `json:"identity,omitempty"`
}

// microVMInputContext hashes a field fingerprint into the 32-hex token the
// input contract (validInputToken) uses to match begin/update/commit pairs.
func microVMInputContext(identity string) string {
	if identity == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:])[:32]
}

func microVMEvaluate(ctx context.Context, tr microVMBrowserTransport, target, expression string) (json.RawMessage, error) {
	var reply struct {
		Result           json.RawMessage `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := tr.cdpPage(ctx, target, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &reply); err != nil {
		return nil, err
	}
	if reply.ExceptionDetails != nil {
		return nil, errors.New(reply.ExceptionDetails.Text)
	}
	return reply.Result, nil
}

func (s *Server) microVMIMEProbe(ctx context.Context, tr microVMBrowserTransport, target string) (microVMIMEField, error) {
	raw, err := microVMEvaluate(ctx, tr, target, microVMIMEProbeJS)
	if err != nil {
		return microVMIMEField{}, err
	}
	var value struct {
		Value microVMIMEField `json:"value"`
	}
	if err = json.Unmarshal(raw, &value); err != nil {
		return microVMIMEField{}, err
	}
	return value.Value, nil
}

func microVMIMEAck(err error) ([]byte, error) {
	if err != nil {
		return json.Marshal(map[string]any{"available": false})
	}
	return json.Marshal(map[string]any{"available": true})
}

func (s *Server) microVMInput(ctx context.Context, tr microVMBrowserTransport, input *browserInput) ([]byte, error) {
	if input.Target != "browser" {
		// The MicroVM surface has no separate desktop to type into; the
		// contract routes desktop IME only when a desktop app owns focus.
		return nil, errors.New("MicroVM 开发环境暂无桌面应用画面，输入法仅支持浏览器输入")
	}
	switch input.Mode {
	case "status":
		field, err := s.microVMIMEProbe(ctx, tr, input.ID)
		if err != nil {
			// The IME client polls continuously; an unreachable field simply
			// reports unavailable so the surface falls back to plain typing.
			return json.Marshal(map[string]any{"available": false})
		}
		// The raw identity stays inside the guest transport; the client only
		// ever sees the hashed context it echoes back on begin.
		response := map[string]any{"available": field.Available}
		if field.Cursor != "" {
			response["cursor"] = field.Cursor
		}
		if len(field.Rect) == 4 {
			response["rect"] = field.Rect
		}
		if field.Width > 0 && field.Height > 0 {
			response["width"], response["height"] = field.Width, field.Height
		}
		if field.Identity != "" {
			response["context"] = microVMInputContext(field.Identity)
		}
		return json.Marshal(response)
	case "begin":
		field, err := s.microVMIMEProbe(ctx, tr, input.ID)
		if err != nil || !field.Available || microVMInputContext(field.Identity) != input.Context {
			// A stale context must never start a composition on a different
			// field; report unavailable so the surface retries cleanly.
			return json.Marshal(map[string]any{"available": false})
		}
		return json.Marshal(map[string]any{"available": true})
	case "update":
		err := tr.cdpPage(ctx, input.ID, "Input.imeSetComposition", map[string]any{
			"text":           input.Text,
			"selectionStart": input.SelectionStart,
			"selectionEnd":   input.SelectionEnd,
		}, nil)
		return microVMIMEAck(err)
	case "commit":
		err := tr.cdpPage(ctx, input.ID, "Input.insertText", map[string]any{"text": input.Text}, nil)
		return microVMIMEAck(err)
	case "cancel":
		// Best effort: drop any in-flight composition.
		_ = tr.cdpPage(ctx, input.ID, "Input.imeSetComposition", map[string]any{"text": "", "selectionStart": 0, "selectionEnd": 0}, nil)
		return []byte(`{"available":true}`), nil
	}
	return nil, errors.New("输入法操作无效")
}

// ---------------------------------------------------------------------------
// Wheel: the noVNC pixel-wheel sink (third_party/novnc/core/rfb.js) calls
// /browser/wheel per gesture while creds.pixel_wheel is true. Failures answer
// handled:false so the sink survives with its own 1s retry; errors would
// permanently remove the sink, so this path never errors.
// ---------------------------------------------------------------------------

const (
	microVMWheelTabTTL   = 300 * time.Millisecond
	microVMWheelScaleTTL = 500 * time.Millisecond
	microVMWheelProbeTTL = 300 * time.Millisecond
)

type microVMWheelScale struct {
	position float64 // framebuffer px per CSS px
	distance float64 // framebuffer px per scroll delta px (includes zoom)
}

type microVMWheelState struct {
	tab          string
	tabAt        time.Time
	scale        microVMWheelScale
	scaleAt      time.Time
	overPage     bool
	probeAt      time.Time
	pending      *browserInput
	sending      bool
	declineUntil time.Time
}

func (s *Server) microVMWheelScale(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState, tab string, now time.Time) (microVMWheelScale, bool) {
	st.mu.Lock()
	cached, cachedAt := st.wheel.scale, st.wheel.scaleAt
	st.mu.Unlock()
	if !cachedAt.IsZero() && now.Sub(cachedAt) <= microVMWheelScaleTTL && cached.position > 0 {
		return cached, true
	}
	var metrics struct {
		LayoutViewport struct {
			ClientWidth int `json:"clientWidth"`
		} `json:"layoutViewport"`
		CSSLayoutViewport struct {
			ClientWidth int `json:"clientWidth"`
		} `json:"cssLayoutViewport"`
		CSSVisualViewport struct {
			Zoom float64 `json:"zoom"`
		} `json:"cssVisualViewport"`
	}
	if err := tr.cdpPage(ctx, tab, "Page.getLayoutMetrics", nil, &metrics); err != nil {
		return microVMWheelScale{}, false
	}
	density := 1.0
	if metrics.CSSLayoutViewport.ClientWidth > 0 {
		density = float64(metrics.LayoutViewport.ClientWidth) / float64(metrics.CSSLayoutViewport.ClientWidth)
	}
	zoom := metrics.CSSVisualViewport.Zoom
	if !(density > 0.1 && density < 32 && zoom > 0.1 && zoom < 16) {
		return microVMWheelScale{}, false
	}
	scale := microVMWheelScale{position: density, distance: density / zoom}
	st.mu.Lock()
	st.wheel.scale, st.wheel.scaleAt = scale, now
	st.mu.Unlock()
	return scale, true
}

func (s *Server) microVMWheelOverPage(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState, tab string, x, y float64, now time.Time) bool {
	st.mu.Lock()
	cached, cachedAt := st.wheel.overPage, st.wheel.probeAt
	st.mu.Unlock()
	if !cachedAt.IsZero() && now.Sub(cachedAt) <= microVMWheelProbeTTL {
		return cached
	}
	expression := fmt.Sprintf(`(function () {
  var el = document.elementFromPoint(%.1f, %.1f);
  if (!el) return false;
  if (el.tagName === 'SELECT' && document.activeElement === el) return false;
  return true;
})()`, x, y)
	over := false
	if raw, err := microVMEvaluate(ctx, tr, tab, expression); err == nil {
		var value struct {
			Value bool `json:"value"`
		}
		if json.Unmarshal(raw, &value) == nil {
			over = value.Value
		}
	}
	st.mu.Lock()
	st.wheel.overPage, st.wheel.probeAt = over, now
	st.mu.Unlock()
	return over
}

func (s *Server) microVMWheelFlush(tr microVMBrowserTransport, st *microVMBrowserState, tab string, scale microVMWheelScale) {
	for {
		st.mu.Lock()
		pending := st.wheel.pending
		st.wheel.pending = nil
		if pending == nil {
			st.wheel.sending = false
			st.mu.Unlock()
			return
		}
		st.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err := tr.cdpPage(ctx, tab, "Input.dispatchMouseEvent", map[string]any{
			"type":   "mouseWheel",
			"x":      math.Round(float64(pending.X) / scale.position),
			"y":      math.Round(float64(pending.Y) / scale.position),
			"deltaX": math.Round(float64(pending.DeltaX) / scale.distance),
			"deltaY": math.Round(float64(pending.DeltaY) / scale.distance),
		}, nil)
		cancel()
		if err != nil {
			// One failed dispatch backs off for a second; the client steps
			// in the meantime, mirroring the SSH guest's declineUntil.
			st.mu.Lock()
			st.wheel.pending = nil
			st.wheel.sending = false
			st.wheel.declineUntil = time.Now().Add(time.Second)
			st.mu.Unlock()
			return
		}
	}
}

func (s *Server) microVMWheel(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState, input *browserInput) ([]byte, error) {
	now := time.Now()
	st.mu.Lock()
	declined := now.Before(st.wheel.declineUntil)
	tab, tabAt := st.wheel.tab, st.wheel.tabAt
	st.mu.Unlock()
	if declined {
		return []byte(`{"handled":false}`), nil
	}
	if tab == "" || now.Sub(tabAt) > microVMWheelTabTTL {
		pages, err := s.microVMPageList(ctx, tr)
		if err != nil || len(pages) == 0 {
			// Never error: an error would permanently remove the wheel sink.
			return []byte(`{"handled":false}`), nil
		}
		tab = pages[0].ID
		st.mu.Lock()
		if st.wheel.tab != tab {
			st.wheel.scaleAt = time.Time{}
			st.wheel.probeAt = time.Time{}
		}
		st.wheel.tab, st.wheel.tabAt = tab, now
		st.mu.Unlock()
	}
	scale, ok := s.microVMWheelScale(ctx, tr, st, tab, now)
	if !ok {
		return []byte(`{"handled":false}`), nil
	}
	x := float64(input.X) / scale.position
	y := float64(input.Y) / scale.position
	if !s.microVMWheelOverPage(ctx, tr, st, tab, x, y, now) {
		return []byte(`{"handled":false}`), nil
	}
	st.mu.Lock()
	if st.wheel.tab != tab || now.Before(st.wheel.declineUntil) {
		st.mu.Unlock()
		return []byte(`{"handled":false}`), nil
	}
	if st.wheel.pending == nil {
		st.wheel.pending = &browserInput{}
	}
	st.wheel.pending.X, st.wheel.pending.Y = input.X, input.Y
	st.wheel.pending.DeltaX += input.DeltaX
	st.wheel.pending.DeltaY += input.DeltaY
	start := !st.wheel.sending
	st.wheel.sending = true
	st.mu.Unlock()
	if start {
		go s.microVMWheelFlush(tr, st, tab, scale)
	}
	return []byte(`{"handled":true}`), nil
}

// ---------------------------------------------------------------------------
// Resize: xrandr on the TigerVNC display, mirroring desktopResizeScript's
// modeline math. The VNC display runs with SecurityTypes None, so root
// control commands need no Xauthority.
// ---------------------------------------------------------------------------

const microVMResizeScript = `export DISPLAY=:77
name="cage-%dx%d"
if ! xrandr --query | grep -q " $name "; then
  xrandr --newmode "$name" %.3f %d %d %d %d %d %d %d %d +HSync -VSync
  xrandr --addmode VNC-0 "$name"
fi
xrandr --output VNC-0 --mode "$name"
for old in $(xrandr --query | awk '/^ +cage-/ {print $1}'); do
  if [ "$old" != "$name" ]; then xrandr --delmode VNC-0 "$old"; xrandr --rmmode "$old"; fi
done`

func (s *Server) microVMResize(ctx context.Context, tr microVMBrowserTransport, input *browserInput) ([]byte, error) {
	if input.Width < 160 || input.Width > 8192 || input.Height < 120 || input.Height > 8192 {
		return nil, browserInputError{errors.New("画面尺寸无效")}
	}
	script := fmt.Sprintf(microVMResizeScript, input.Width, input.Height,
		float64((input.Width+32)*(input.Height+8)*60)/1000000,
		input.Width, input.Width+8, input.Width+16, input.Width+32,
		input.Height, input.Height+1, input.Height+2, input.Height+8)
	if _, err := tr.guestCommand(ctx, script); err != nil {
		return nil, err
	}
	return []byte(`{"ok":true}`), nil
}

// ---------------------------------------------------------------------------
// Cookies: internal/cage/browser-cookies.mjs ported to the MicroVM's CDP
// channel. Keys, filters, opaque-partition guards and the response shape
// match the SSH guest exactly.
// ---------------------------------------------------------------------------

type microVMCDPCookie struct {
	Name               string  `json:"name"`
	Value              string  `json:"value,omitempty"`
	Domain             string  `json:"domain"`
	Path               string  `json:"path"`
	Expires            float64 `json:"expires"`
	Session            bool    `json:"session"`
	Secure             bool    `json:"secure"`
	HTTPOnly           bool    `json:"httpOnly"`
	SameSite           string  `json:"sameSite"`
	Size               int     `json:"size"`
	PartitionKey       string  `json:"partitionKey,omitempty"`
	PartitionKeyOpaque bool    `json:"partitionKeyOpaque,omitempty"`
}

type microVMCookieView struct {
	Key                string  `json:"key"`
	Name               string  `json:"name"`
	Domain             string  `json:"domain"`
	Path               string  `json:"path"`
	Expires            float64 `json:"expires"`
	Session            bool    `json:"session"`
	Secure             bool    `json:"secure"`
	HTTPOnly           bool    `json:"httpOnly"`
	SameSite           string  `json:"sameSite"`
	PartitionKey       string  `json:"partitionKey,omitempty"`
	PartitionKeyOpaque bool    `json:"partitionKeyOpaque"`
	Size               int     `json:"size"`
}

// microVMCookieKey mirrors browser-cookies.mjs key(): a sha256 over the
// identity fields, excluding the value.
func microVMCookieKey(c microVMCDPCookie) string {
	var partitionKey any
	if c.PartitionKey != "" {
		partitionKey = c.PartitionKey
	}
	encoded, err := json.Marshal([]any{c.Name, c.Domain, c.Path, partitionKey, c.PartitionKeyOpaque})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func microVMCookieForHost(c microVMCDPCookie, hostname string) bool {
	if strings.HasPrefix(c.Domain, ".") {
		return hostname == c.Domain[1:] || strings.HasSuffix(hostname, c.Domain)
	}
	return hostname == c.Domain
}

func (s *Server) microVMCookies(ctx context.Context, tr microVMBrowserTransport, st *microVMBrowserState, input *browserInput) ([]byte, error) {
	mode, scope, query, page := input.Mode, input.Scope, input.Query, input.Page
	if mode == "" {
		mode = "list"
	}
	if scope == "" {
		scope = "site"
	}
	if (mode != "list" && mode != "details" && mode != "delete" && mode != "clear") ||
		(scope != "site" && scope != "all") || len(query) > 200 || page < 0 {
		return nil, browserInputError{errors.New("Cookie 操作无效")}
	}
	pages, err := s.microVMPageList(ctx, tr)
	if err != nil {
		return nil, err
	}
	var tab *microVMTab
	for i := range pages {
		if pages[i].ID == input.ID {
			tab = &pages[i]
			break
		}
	}
	if tab == nil {
		return nil, errors.New("当前标签不可管理 Cookie")
	}
	if input.URL != "" && input.URL != tab.URL {
		return nil, errors.New("网页已切换，请重新打开 Cookie 管理")
	}
	// Resolve the browser context the tab runs in so private tabs manage
	// their own off-the-record cookies only.
	var targets struct {
		TargetInfos []struct {
			TargetID         string `json:"targetId"`
			BrowserContextID string `json:"browserContextId"`
		} `json:"targetInfos"`
	}
	if err := tr.cdpBrowser(ctx, "Target.getTargets", nil, &targets); err != nil {
		return nil, err
	}
	contextID := ""
	for _, t := range targets.TargetInfos {
		if t.TargetID == tab.ID {
			contextID = t.BrowserContextID
			break
		}
	}
	st.mu.Lock()
	private := st.privateContext
	st.mu.Unlock()
	incognito := contextID != "" && contextID == private
	cookieContext := map[string]any{}
	if contextID != "" {
		cookieContext = map[string]any{"browserContextId": contextID}
	}
	hostname := ""
	if scope == "site" {
		u, parseErr := url.Parse(tab.URL)
		if parseErr != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("当前页面没有网站 Cookie，请选择所有网站")
		}
		hostname = u.Hostname()
	}
	read := func() ([]microVMCDPCookie, error) {
		var reply struct {
			Cookies []microVMCDPCookie `json:"cookies"`
		}
		if err := tr.cdpBrowser(ctx, "Storage.getCookies", cookieContext, &reply); err != nil {
			return nil, err
		}
		filtered := []microVMCDPCookie{}
		for _, c := range reply.Cookies {
			if hostname == "" || microVMCookieForHost(c, hostname) {
				filtered = append(filtered, c)
			}
		}
		return filtered, nil
	}
	cookies, err := read()
	if err != nil {
		return nil, err
	}
	remove := func(c microVMCDPCookie) error {
		// Opaque partition keys cannot be addressed exactly by
		// Network.deleteCookies; the clear-all path is the honest answer.
		if c.PartitionKeyOpaque {
			return errors.New("此 Cookie 的分区不可单独定位，请使用清空所有网站 Cookie")
		}
		params := map[string]any{"name": c.Name, "domain": c.Domain, "path": c.Path}
		if c.PartitionKey != "" {
			params["partitionKey"] = c.PartitionKey
		}
		return tr.cdpPage(ctx, tab.ID, "Network.deleteCookies", params, nil)
	}
	switch mode {
	case "delete", "details":
		var found *microVMCDPCookie
		for i := range cookies {
			if microVMCookieKey(cookies[i]) == input.CookieKey {
				found = &cookies[i]
				break
			}
		}
		if found == nil {
			return nil, errors.New("Cookie 已变化，请刷新列表")
		}
		if mode == "details" {
			return json.Marshal(map[string]any{"value": found.Value})
		}
		if err := remove(*found); err != nil {
			return nil, err
		}
		if cookies, err = read(); err != nil {
			return nil, err
		}
	case "clear":
		if scope == "all" {
			if err := tr.cdpBrowser(ctx, "Storage.clearCookies", cookieContext, nil); err != nil {
				return nil, err
			}
		} else {
			for _, c := range cookies {
				if c.PartitionKeyOpaque {
					return nil, errors.New("此网站含不可单独定位的分区 Cookie，请使用清空所有网站 Cookie")
				}
			}
			for _, c := range cookies {
				if err := remove(c); err != nil {
					return nil, err
				}
			}
		}
		if cookies, err = read(); err != nil {
			return nil, err
		}
	case "list":
	default:
		return nil, errors.New("Cookie 操作无效")
	}
	search := strings.ToLower(query)
	matches := []microVMCDPCookie{}
	for _, c := range cookies {
		if strings.Contains(strings.ToLower(c.Domain+"\n"+c.Name), search) {
			matches = append(matches, c)
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Domain != matches[j].Domain {
			return matches[i].Domain < matches[j].Domain
		}
		if matches[i].Name != matches[j].Name {
			return matches[i].Name < matches[j].Name
		}
		return matches[i].Path < matches[j].Path
	})
	current := page
	if max := (len(matches)+49)/50 - 1; current > max {
		current = max
	}
	if current < 0 {
		current = 0
	}
	views := []microVMCookieView{}
	for i := current * 50; i < len(matches) && i < (current+1)*50; i++ {
		c := matches[i]
		views = append(views, microVMCookieView{
			Key: microVMCookieKey(c), Name: c.Name, Domain: c.Domain, Path: c.Path,
			Expires: c.Expires, Session: c.Session, Secure: c.Secure, HTTPOnly: c.HTTPOnly,
			SameSite: c.SameSite, PartitionKey: c.PartitionKey, PartitionKeyOpaque: c.PartitionKeyOpaque,
			Size: c.Size,
		})
	}
	return json.Marshal(map[string]any{
		"total": len(matches), "page": current, "hostname": hostname,
		"incognito": incognito, "cookies": views,
	})
}

// ---------------------------------------------------------------------------
// Settings and internal pages: the MicroVM image has no cage extension, so
// settings opens the genuine Chromium chrome://settings pages.
// ---------------------------------------------------------------------------

var microVMSettingsDestinations = map[string]string{
	"general":    "chrome://settings/",
	"appearance": "chrome://settings/appearance",
	"privacy":    "chrome://settings/privacy",
	"extensions": "chrome://extensions/",
	"about":      "chrome://settings/help",
}

var microVMInternalDestinations = map[string]string{
	"extensions":  "chrome://extensions/",
	"permissions": "chrome://settings/content",
	"clear":       "chrome://settings/clearBrowserData",
}

func microVMBrowserTabRequest(ctx context.Context, tr microVMBrowserTransport, dest string) (string, error) {
	// chrome:// destinations are rejected by the /json/new HTTP endpoint, so
	// new internal tabs go through the browser-level CDP target call.
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := tr.cdpBrowser(ctx, "Target.createTarget", map[string]any{"url": dest}, &created); err != nil {
		return "", err
	}
	if created.TargetID == "" {
		return "", errors.New("浏览器未返回新标签标识")
	}
	if _, err := tr.cdpHTTP(ctx, "GET", "/json/activate/"+url.PathEscape(created.TargetID)); err != nil {
		return "", err
	}
	return created.TargetID, nil
}

func (s *Server) microVMSettingsTab(ctx context.Context, tr microVMBrowserTransport, input *browserInput) ([]byte, error) {
	section := input.Mode
	if section == "" {
		section = "general"
	}
	dest, ok := microVMSettingsDestinations[section]
	if !ok {
		return nil, browserInputError{errors.New("设置分类无效")}
	}
	pages, err := s.microVMPageList(ctx, tr)
	if err != nil {
		return nil, err
	}
	for _, page := range pages {
		if strings.HasPrefix(page.URL, "chrome://settings/") || page.URL == "chrome://extensions/" {
			if err := tr.cdpPage(ctx, page.ID, "Page.navigate", map[string]any{"url": dest}, nil); err != nil {
				return nil, err
			}
			if _, err := tr.cdpHTTP(ctx, "GET", "/json/activate/"+url.PathEscape(page.ID)); err != nil {
				return nil, err
			}
			return json.Marshal(map[string]any{"id": page.ID, "kind": "browser-settings", "title": "设置", "url": "cage://settings#" + section})
		}
	}
	id, err := microVMBrowserTabRequest(ctx, tr, dest)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"id": id, "kind": "browser-settings", "title": "设置", "url": "cage://settings#" + section})
}

func (s *Server) microVMInternalPage(ctx context.Context, tr microVMBrowserTransport, input *browserInput) ([]byte, error) {
	dest, ok := microVMInternalDestinations[input.Mode]
	if !ok {
		return nil, browserInputError{errors.New("内部页面无效")}
	}
	if input.Mode == "extensions" && input.ID != "" {
		if !microVMExtensionID(input.ID) {
			return nil, browserInputError{errors.New("扩展标识无效")}
		}
		dest += "?id=" + input.ID
	}
	id, err := microVMBrowserTabRequest(ctx, tr, dest)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"id": id, "url": dest, "kind": "web", "title": "浏览器设置"})
}

func microVMExtensionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'p') {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Editor: the guest launcher cage-microvm-editor keeps a code-server running
// on the guest loopback and prints its login cookie; the host plants the
// cookie via CDP and opens the tab, mirroring browser-agent.mjs editor().
// Images without the launcher answer with the rebuild hint.
// ---------------------------------------------------------------------------

const (
	microVMEditorMissing     = "MicroVM 镜像未安装浏览器内编辑器，请运行 make microvm-image 重建镜像并重启环境后再试"
	microVMEditorUnreachable = "暂时无法确认 MicroVM 的编辑器组件，请确认环境已启动后重试"
)

const microVMEditorProbeScript = `if test -x /usr/local/bin/cage-microvm-editor; then printf cage-editor-ok; else printf cage-editor-missing; fi`

// microVMEditorWorkspace maps a connected project to the guest path the PTY
// and the editor launcher agree on; the environment root maps to the guest
// home, which is shared with the terminal.
func microVMEditorWorkspace(s *Server, workspace string) string {
	if workspace == s.environmentDir() {
		return "/home/work"
	}
	_, guest := microVMProjectPath(workspace)
	return guest
}

func (s *Server) microVMEditor(ctx context.Context, tr microVMBrowserTransport, restart bool, workspace string) ([]byte, error) {
	data, err := tr.guestCommand(ctx, microVMEditorProbeScript)
	if err != nil {
		return nil, errors.New(microVMEditorUnreachable)
	}
	switch strings.TrimSpace(string(data)) {
	case "cage-editor-ok":
	case "cage-editor-missing":
		return nil, errors.New(microVMEditorMissing)
	default:
		return nil, errors.New(microVMEditorUnreachable)
	}
	action := "ensure"
	if restart {
		action = "restart"
	}
	script := "DISPLAY=:77 /usr/local/bin/cage-microvm-editor " + shellescape.Quote(action) + " " + shellescape.Quote(workspace)
	data, err = tr.guestCommand(ctx, script)
	if err != nil {
		return nil, err
	}
	var launched struct {
		URL        string `json:"url"`
		Cookie     string `json:"cookie"`
		CookieName string `json:"cookie_name"`
	}
	if err = json.Unmarshal([]byte(strings.TrimSpace(string(data))), &launched); err != nil || launched.URL == "" || launched.Cookie == "" {
		return nil, errors.New("编辑器启动器输出无效")
	}
	cookieName := launched.CookieName
	if cookieName == "" {
		cookieName = "code-server"
	}
	if err = tr.cdpBrowser(ctx, "Storage.setCookies", map[string]any{"cookies": []any{map[string]any{
		"name": cookieName, "value": launched.Cookie, "domain": "127.0.0.1", "path": "/",
		"httpOnly": true, "secure": false,
	}}}, nil); err != nil {
		return nil, err
	}
	// Reuse an already-open editor tab for the same surface.
	pages, err := s.microVMPageList(ctx, tr)
	if err != nil {
		return nil, err
	}
	for _, page := range pages {
		if strings.HasPrefix(page.URL, "http://127.0.0.1:18080/") {
			if err := tr.cdpPage(ctx, page.ID, "Page.navigate", map[string]any{"url": launched.URL}, nil); err != nil {
				return nil, err
			}
			if _, err := tr.cdpHTTP(ctx, "GET", "/json/activate/"+url.PathEscape(page.ID)); err != nil {
				return nil, err
			}
			return json.Marshal(map[string]any{"id": page.ID, "kind": "editor", "title": "编辑器", "url": launched.URL})
		}
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := tr.cdpBrowser(ctx, "Target.createTarget", map[string]any{"url": launched.URL}, &created); err != nil {
		return nil, err
	}
	if _, err := tr.cdpHTTP(ctx, "GET", "/json/activate/"+url.PathEscape(created.TargetID)); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"id": created.TargetID, "kind": "editor", "title": "编辑器", "url": launched.URL})
}
