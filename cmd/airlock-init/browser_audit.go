package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

type chromiumEndpoint string

const guestChrome chromiumEndpoint = "127.0.0.1:9222"
const initialPage = "data:text/html,%3Ctitle%3ECage%3C/title%3E"

var chromeHTTP = &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (endpoint chromiumEndpoint) chromeRead(ctx context.Context, path string, result any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+string(endpoint)+path, nil)
	if err != nil {
		return err
	}
	resp, err := chromeHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Chromium 返回 HTTP %d", resp.StatusCode)
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result)
}

func (endpoint chromiumEndpoint) chromeCommand(ctx context.Context, path, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	dialer := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	conn, _, err := dialer.DialContext(ctx, "ws://"+string(endpoint)+path, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetReadDeadline(deadline)
	conn.SetWriteDeadline(deadline)
	conn.SetReadLimit(1 << 20)
	if err := conn.WriteJSON(map[string]any{"id": 1, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		var reply struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := conn.ReadJSON(&reply); err != nil {
			return err
		}
		if reply.ID != 1 {
			continue
		}
		if reply.Error != nil {
			return errors.New(reply.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(reply.Result, result)
	}
}

func (endpoint chromiumEndpoint) observePage(ctx context.Context, id, zone string) (*microvm.BrowserObservation, error) {
	zoneJSON, _ := json.Marshal(zone)
	expression := "({timezone:Intl.DateTimeFormat().resolvedOptions().timeZone, expected_timezone:new Intl.DateTimeFormat('en',{timeZone:" + string(zoneJSON) + "}).resolvedOptions().timeZone,language:navigator.language,languages:[...navigator.languages]})"
	var reply struct {
		Result           struct{ Value *microvm.BrowserObservation }
		ExceptionDetails json.RawMessage
	}
	if err := endpoint.chromeCommand(ctx, "/devtools/page/"+url.PathEscape(id), "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &reply); err != nil {
		return nil, err
	}
	if len(reply.ExceptionDetails) != 0 || reply.Result.Value == nil {
		return nil, errors.New("无法读取浏览器页面的时区与语言")
	}
	return reply.Result.Value, nil
}

func (endpoint chromiumEndpoint) auditRunningBrowser(ctx context.Context, zone string) (*microvm.BrowserObservation, error) {
	var version struct{ WebSocketDebuggerURL string }
	if err := endpoint.chromeRead(ctx, "/json/version", &version); err != nil {
		return nil, err
	}
	socket, err := url.Parse(version.WebSocketDebuggerURL)
	if err != nil || !strings.HasPrefix(socket.Path, "/devtools/browser/") {
		return nil, errors.New("浏览器诊断端点无效")
	}
	var target struct{ TargetID string }
	if err := endpoint.chromeCommand(ctx, socket.Path, "Target.createTarget", map[string]any{"url": "about:blank", "background": true}, &target); err != nil {
		return nil, err
	}
	if target.TargetID == "" {
		return nil, errors.New("无法创建诊断页面")
	}
	defer func() {
		_ = endpoint.chromeRead(context.Background(), "/json/close/"+url.PathEscape(target.TargetID), nil)
	}()
	return endpoint.observePage(ctx, target.TargetID, zone)
}

// Chromium first opens a local page. Use that very target for the requested
// navigation only after observing the renderer's effective preferences.
func (endpoint chromiumEndpoint) verifyBrowserStart(ctx context.Context, zone, language, address string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var tabs []struct{ ID, URL, Type string }
		if err := endpoint.chromeRead(ctx, "/json/list", &tabs); err == nil {
			for _, tab := range tabs {
				if tab.Type != "page" || tab.URL != initialPage {
					continue
				}
				observation, err := endpoint.observePage(ctx, tab.ID, zone)
				if err != nil {
					return err
				}
				if !observation.Matches(language) {
					return errors.New("浏览器页面的时区或首选语言与配置不一致，请检查客机配置")
				}
				if address == "" {
					address = "about:blank"
				}
				var result struct{ ErrorText string }
				if err := endpoint.chromeCommand(ctx, "/devtools/page/"+url.PathEscape(tab.ID), "Page.navigate", map[string]string{"url": address}, &result); err != nil {
					return err
				}
				if result.ErrorText != "" {
					return fmt.Errorf("浏览器无法打开请求的网址（%s）", result.ErrorText)
				}
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("浏览器本地页面未就绪")
		case <-ticker.C:
		}
	}
}
