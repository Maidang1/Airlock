package workbench

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

const microVMClipboardBootstrap = `import base64,sys,zlib; exec(compile(zlib.decompress(base64.b64decode(sys.argv.pop(1))), '<cage-microvm-clipboard>', 'exec'))`

// microVMClipboardPayload compresses the helper exactly like the production
// command so tests can execute the real script through the real bootstrap.
func microVMClipboardPayload(t *testing.T) string {
	t.Helper()
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := io.WriteString(writer, microVMClipboardHelper); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(compressed.Bytes())
}

func TestMicroVMClipboardCommandIsNotSudoAndCarriesTheHelper(t *testing.T) {
	script, err := microVMClipboardCommand()
	if err != nil {
		t.Fatal(err)
	}
	// The exact single-quote escaping belongs to shellescape; the contract is
	// the interpreter, the payload, and no privilege layer.
	if !strings.HasPrefix(script, "exec /usr/bin/python3 -c ") {
		t.Fatalf("command lost its python bootstrap: %q", script)
	}
	if strings.Contains(script, "sudo") {
		t.Fatal("MicroVM helper must not go through sudo")
	}
	payload := microVMClipboardPayload(t)
	if !strings.HasSuffix(script, payload) {
		t.Fatal("command payload does not match the helper source")
	}
}

// The helper must announce a missing xclip honestly and exit, instead of
// pretending clipboard sync works over a private channel. Running the exact
// production command through /bin/sh also validates its quoting.
func TestMicroVMClipboardHelperMissingXclipIsHonest(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	script, err := microVMClipboardCommand()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper run failed: %v (%s)", err, output)
	}
	var envelope struct {
		Hello struct {
			Version     int      `json:"version"`
			OS          string   `json:"os"`
			Session     string   `json:"session"`
			Formats     []string `json:"formats"`
			Available   bool     `json:"available"`
			Unavailable bool     `json:"unavailable"`
			Reason      string   `json:"reason"`
		} `json:"hello"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(output), &envelope); err != nil {
		t.Fatalf("helper output was not one JSON hello: %v (%q)", err, output)
	}
	hello := envelope.Hello
	if hello.Version != 1 || hello.OS != "linux" || hello.Session == "" || len(hello.Formats) != 0 ||
		hello.Available || !hello.Unavailable || !strings.Contains(hello.Reason, "make microvm-image") {
		t.Fatalf("unavailable hello changed shape: %+v", hello)
	}
}

// Drive the real helper script end to end with a fake xclip binary and a fake
// X11 socket: hello with text support, guest-side publish, host-side set with
// ack, and an explicit refusal for unsupported payload kinds.
func TestMicroVMClipboardHelperTextLoop(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	bin := t.TempDir()
	xclipState := filepath.Join(bin, "state.txt")
	// xclip spells its modes -o/-out and -in; match both spellings.
	fake := "#!/bin/sh\ncase \"$3\" in\n" +
		"  -o|-out) cat \"$FAKE_XCLIP_STATE\" 2>/dev/null || printf 'guest-copied' ;;\n" +
		"  -i|-in) cat > \"$FAKE_XCLIP_STATE\" ;;\n" +
		"  *) exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "xclip"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	sockets := t.TempDir()
	if err := os.WriteFile(filepath.Join(sockets, "X77"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", microVMClipboardBootstrap, microVMClipboardPayload(t))
	cmd.Env = []string{
		"PATH=" + bin + ":/usr/bin:/bin",
		"CAGE_X11_SOCKET_DIR=" + sockets,
		"FAKE_XCLIP_STATE=" + xclipState,
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 8)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	nextMessage := func() map[string]any {
		select {
		case line := <-lines:
			var message map[string]any
			if err := json.Unmarshal([]byte(line), &message); err != nil {
				t.Fatalf("helper message was not JSON: %v (%q)", err, line)
			}
			return message
		case <-time.After(6 * time.Second):
			t.Fatal("helper did not produce the next message in time")
			return nil
		}
	}
	defer func() {
		stdin.Close()
		_ = cmd.Wait()
	}()

	hello, _ := nextMessage()["hello"].(map[string]any)
	if hello == nil || hello["available"] != true || hello["os"] != "linux" || hello["session"] == "" {
		t.Fatalf("hello changed shape: %v", hello)
	}
	formats, _ := hello["formats"].([]any)
	if len(formats) != 1 || formats[0] != "text" {
		t.Fatalf("hello must offer exactly text: %v", hello)
	}

	// The bridge polls the X11 selection and publishes a guest-side copy.
	// Internal publishes carry no serial, so the client owes no ack.
	if published := nextMessage(); published["text"] != "guest-copied" || published["serial"] != nil {
		t.Fatalf("guest copy was not published as plain text: %v", published)
	}

	// A host-side copy is applied through xclip and acknowledged.
	if _, err := stdin.Write([]byte(`{"text":"host copy","serial":9}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if ack := nextMessage(); ack["ack"] != float64(9) {
		t.Fatalf("host copy was not acknowledged: %v", ack)
	}
	written, err := os.ReadFile(xclipState)
	if err != nil || string(written) != "host copy" {
		t.Fatalf("xclip did not receive the host copy: %q %v", written, err)
	}

	// Unsupported payload kinds stay explicit instead of silently dropping.
	if _, err := stdin.Write([]byte(`{"png":"AAAA","serial":11}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if refusal := nextMessage(); refusal["error"] == nil {
		t.Fatalf("image payload was refused without a message: %v", refusal)
	} else if !strings.Contains(refusal["error"].(string), "仅支持文本") {
		t.Fatalf("image refusal lost its message: %v", refusal)
	}

	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper exited badly after stdin closed: %v", err)
	}
}

// fakeMicroVMClipboardDialer records the PTY request and hands the relay a
// plain pipe whose far side the test drives as the guest bridge.
type fakeMicroVMClipboardDialer struct {
	req  microvm.PTYOpenRequest
	pipe net.Conn
}

func (f *fakeMicroVMClipboardDialer) openStream(_ context.Context, req microvm.PTYOpenRequest) (io.ReadWriteCloser, error) {
	f.req = req
	return f.pipe, nil
}

func newMicroVMClipboardRelayServer(t *testing.T) (*Server, *httptest.Server, *fakeMicroVMClipboardDialer, net.Conn, http.Header) {
	t.Helper()
	guest, host := net.Pipe()
	fake := &fakeMicroVMClipboardDialer{pipe: host}
	s := testServer(t)
	s.ready = true
	s.microGuest = &microVMRuntime{}
	microVMClipboardDialers.Store(s, fake)
	t.Cleanup(func() { microVMClipboardDialers.Delete(s) })
	server := httptest.NewServer(s.handler())
	t.Cleanup(server.Close)
	s.origin = server.URL
	headers := http.Header{"Origin": {s.origin}, "Cookie": {s.cookieName() + "=" + s.session}}
	return s, server, fake, guest, headers
}

func dialClipboardWS(t *testing.T, server *httptest.Server, headers http.Header) *websocket.Conn {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	ws, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/clipboard", headers)
	if err != nil {
		t.Fatalf("clipboard websocket dial failed: %v", err)
	}
	return ws
}

func readWSJSON(t *testing.T, ws *websocket.Conn) map[string]any {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(8 * time.Second))
	var event map[string]any
	if err := ws.ReadJSON(&event); err != nil {
		t.Fatalf("clipboard websocket read failed: %v", err)
	}
	return event
}

func TestSharedMicroVMClipboardRelayTextRoundTrip(t *testing.T) {
	_, server, fake, guest, headers := newMicroVMClipboardRelayServer(t)
	ws := dialClipboardWS(t, server, headers)
	defer ws.Close()

	if len(fake.req.Command) != 3 || fake.req.Command[0] != "/bin/sh" || fake.req.Command[1] != "-c" ||
		!strings.Contains(fake.req.Command[2], "stty -echo -onlcr") ||
		!strings.Contains(fake.req.Command[2], "exec /usr/bin/python3 -c") {
		t.Fatalf("PTY command lost its echo guard or bootstrap: %q", fake.req.Command)
	}
	if fake.req.Env["DISPLAY"] != ":77" {
		t.Fatalf("PTY environment missing DISPLAY :77: %v", fake.req.Env)
	}

	if _, err := guest.Write([]byte(`{"hello":{"version":1,"os":"linux","session":"micro-clip-1","formats":["text"],"available":true}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	hello := readWSJSON(t, ws)
	if nested, ok := hello["hello"].(map[string]any); !ok || nested["available"] != true || nested["session"] != "micro-clip-1" {
		t.Fatalf("hello was not relayed verbatim: %v", hello)
	}

	if err := ws.WriteJSON(map[string]any{"text": "主机文本", "serial": 5}); err != nil {
		t.Fatal(err)
	}
	guest.SetReadDeadline(time.Now().Add(8 * time.Second))
	var applied map[string]any
	if err := json.NewDecoder(guest).Decode(&applied); err != nil {
		t.Fatalf("guest stream did not receive the host copy: %v", err)
	}
	if applied["text"] != "主机文本" || applied["serial"] != float64(5) {
		t.Fatalf("host copy changed on the wire: %v", applied)
	}
	if _, err := guest.Write([]byte(`{"ack":5}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if event := readWSJSON(t, ws); event["ack"] != float64(5) {
		t.Fatalf("ack was not relayed: %v", event)
	}

	if _, err := guest.Write([]byte(`{"text":"guest 复制"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if event := readWSJSON(t, ws); event["text"] != "guest 复制" {
		t.Fatalf("guest copy was not relayed: %v", event)
	}
}

// An unavailable image must reach the client as a first-class hello instead of
// the connection just failing, so the client can stop its reconnect loop.
func TestSharedMicroVMClipboardUnavailableHelloReachesClient(t *testing.T) {
	_, server, _, guest, headers := newMicroVMClipboardRelayServer(t)
	ws := dialClipboardWS(t, server, headers)
	defer ws.Close()

	if _, err := guest.Write([]byte(`{"hello":{"version":1,"os":"linux","session":"micro-clip-2","formats":[],"available":false,"unavailable":true,"reason":"MicroVM 镜像未安装 xclip 剪贴板组件，请运行 make microvm-image 重建镜像并重启环境后再试"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	hello := readWSJSON(t, ws)
	nested, ok := hello["hello"].(map[string]any)
	if !ok || nested["unavailable"] != true {
		t.Fatalf("unavailable hello was not forwarded with its reason: %v", hello)
	}
	if reason, _ := nested["reason"].(string); !strings.Contains(reason, "make microvm-image") {
		t.Fatalf("unavailable hello lost its actionable reason: %v", hello)
	}
	guest.Close()
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := ws.ReadJSON(&hello); err == nil || strings.Contains(err.Error(), "i/o timeout") {
		t.Fatalf("relay stayed open after the helper exited: %v", err)
	}
}

// File archives have no MicroVM surface yet; the endpoint must refuse clearly
// instead of failing through the SSH helper path.
func TestSharedMicroVMClipboardArchiveRefused(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.microGuest = &microVMRuntime{}
	w := request(s, "POST", "/api/clipboard/files", s.origin, "", true)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("archive POST returned %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "暂不支持剪贴板文件传递") {
		t.Fatalf("archive refusal lost its message: %s", w.Body.String())
	}
}
