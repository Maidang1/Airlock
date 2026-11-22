package core

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A MicroVM answers the audio WebSocket with an explicit unavailable status.
// The stream loop must treat that as terminal instead of redialing every
// interval.
func TestAudioStreamStopsAfterUnavailableAnswer(t *testing.T) {
	var dials atomic.Int32
	var srv *httptest.Server
	srv = guestFixtureServer(t, "/api/audio", func(conn *websocket.Conn) {
		dials.Add(1)
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"format":"s16le","sample_rate":48000,"channels":2}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"available":false,"reason":"MicroVM 开发环境暂不支持声音输出"}`))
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { NewAudioStream(client).readLoop(ctx, NewPCMDecoder()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("audio loop kept retrying after the guest reported no sound")
	}
	if count := dials.Load(); count != 1 {
		t.Fatalf("expected exactly one audio dial, got %d", count)
	}
}

// An ordinary guest streams PCM after the format line; the loop must stay
// alive and still honor cancellation.
func TestAudioStreamKeepsRunningForAvailableGuest(t *testing.T) {
	var srv *httptest.Server
	srv = guestFixtureServer(t, "/api/audio", func(conn *websocket.Conn) {
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"format":"s16le","sample_rate":48000,"channels":2}`))
		_ = conn.WriteMessage(websocket.BinaryMessage, make([]byte, 3840))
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { NewAudioStream(client).readLoop(ctx, NewPCMDecoder()); close(done) }()
	select {
	case <-done:
		t.Fatal("audio loop exited without cancellation on an available guest")
	case <-time.After(600 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("audio loop ignored cancellation")
	}
}
