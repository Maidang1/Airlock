package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// guestFixtureServer stands in for the workbench: the minimal bootstrap
// endpoints plus one scriptable guest stream endpoint (/api/clipboard,
// /api/audio).
func guestFixtureServer(t *testing.T, streamPath string, stream func(conn *websocket.Conn)) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, EnableCompression: true}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			http.SetCookie(w, &http.Cookie{Name: "cage_session_test", Value: "s1", Path: "/"})
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/launch":
			_ = json.NewEncoder(w).Encode(map[string]string{"url": srv.URL + "/#t2"})
		case "/api/agent/native/window":
			_, _ = w.Write([]byte(`{"window_proof":"win-proof-99"}`))
		case streamPath:
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			stream(conn)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClipboardSyncStopsAfterUnavailableHello(t *testing.T) {
	var dials atomic.Int32
	var srv *httptest.Server
	srv = guestFixtureServer(t, "/api/clipboard", func(conn *websocket.Conn) {
		dials.Add(1)
		defer conn.Close()
		// A MicroVM image without xclip answers once and closes; the client
		// must treat that as terminal instead of dialing on its interval.
		_ = conn.WriteJSON(map[string]any{"hello": map[string]any{
			"version": 1, "os": "linux", "session": "micro-clip", "formats": []string{},
			"available": false, "unavailable": true, "reason": "MicroVM 镜像未安装 xclip 剪贴板组件",
		}})
	})

	cfgPath := newClipboardTestConfig(t)
	client := NewControllerClient(ClientOptions{
		ConfigPath: cfgPath,
		TestEntryFn: func(ctx context.Context) (DesktopResult, error) {
			return DesktopResult{Status: "ready", URL: srv.URL + "/#t1"}, nil
		},
	})
	if err := client.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	sync := NewClipboardSync(client)
	defer sync.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { sync.loop(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("client kept retrying after the guest reported no clipboard support")
	}
	if count := dials.Load(); count != 1 {
		t.Fatalf("expected exactly one clipboard dial, got %d", count)
	}
}

// A guest that offers the clipboard keeps the loop alive; cancelling the
// context ends it. Guards the loop-exit change against breaking normal guests.
func TestClipboardSyncKeepsRunningForAvailableGuest(t *testing.T) {
	var srv *httptest.Server
	srv = guestFixtureServer(t, "/api/clipboard", func(conn *websocket.Conn) {
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{"hello": map[string]any{
			"version": 1, "os": "linux", "session": "micro-clip", "formats": []string{"text"},
			"available": true,
		}})
		for { // hold the socket open until the client goes away
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})

	cfgPath := newClipboardTestConfig(t)
	client := NewControllerClient(ClientOptions{
		ConfigPath: cfgPath,
		TestEntryFn: func(ctx context.Context) (DesktopResult, error) {
			return DesktopResult{Status: "ready", URL: srv.URL + "/#t1"}, nil
		},
	})
	if err := client.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	sync := NewClipboardSync(client)
	defer sync.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sync.loop(ctx); close(done) }()
	select {
	case <-done:
		t.Fatal("loop exited without cancellation on an available guest")
	case <-time.After(600 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop ignored cancellation")
	}
}

func newClipboardTestConfig(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "config.json")
}
