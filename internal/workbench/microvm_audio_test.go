package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The MicroVM has no audio stack, so both surfaces answer with the capability
// truth: plain GET refuses with 501, and the WebSocket still speaks the shared
// wire — format line first, explicit unavailable answer, then close.
func TestMicroVMAudioAnswersUnavailableOnBothSurfaces(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}

	status := request(s, "GET", "/api/audio", "", "", true)
	if status.Code != http.StatusNotImplemented {
		t.Fatalf("audio status returned %d", status.Code)
	}
	if !strings.Contains(status.Body.String(), "暂不支持声音输出") {
		t.Fatalf("audio refusal lost its message: %s", status.Body.String())
	}

	handlerDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handler().ServeHTTP(w, r)
		close(handlerDone)
	}))
	defer server.Close()
	s.origin = server.URL
	headers := http.Header{"Origin": {s.origin}, "Cookie": {s.cookieName() + "=" + s.session}}
	dialer := websocket.Dialer{EnableCompression: true, HandshakeTimeout: 5 * time.Second}
	ws, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/audio", headers)
	if err != nil {
		t.Fatalf("audio websocket dial failed: %v", err)
	}

	_, data, err := ws.ReadMessage()
	if err != nil {
		t.Fatalf("first audio message failed: %v", err)
	}
	var format map[string]any
	if json.Unmarshal(data, &format) != nil || format["sample_rate"] != float64(48000) || format["format"] != "s16le" {
		t.Fatalf("MicroVM audio lost the shared format line: %s", data)
	}
	_, data, err = ws.ReadMessage()
	if err != nil {
		t.Fatalf("unavailable answer failed: %v", err)
	}
	var answer struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
	}
	if json.Unmarshal(data, &answer) != nil || answer.Available || !strings.Contains(answer.Reason, "暂不支持声音输出") {
		t.Fatalf("unavailable answer changed shape: %s", data)
	}
	// A current client closes the socket upon the unavailable answer; the
	// handler must finish instead of leaking the connection.
	_ = ws.Close()
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("audio handler stayed open after the client closed")
	}
}
