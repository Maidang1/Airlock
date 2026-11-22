package workbench

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

// microVMClipboardHelper is the guest-side bridge for the MicroVM image. The
// image has no GTK stack and no persistent helper install (no sudo, no shared
// /usr/local contract), so the script ships inside every stream connection,
// like the compressed SSH helper. It shares only X11 CLIPBOARD text through
// xclip; when xclip is missing it says so once and stops instead of pretending
// the sync worked.
const microVMClipboardHelper = `import json, os, selectors, shutil, subprocess, sys, time, uuid

TEXT_LIMIT = 2 * 1024 * 1024
WIRE_LIMIT = 30 * 1024 * 1024
POLL_SECONDS = 0.5
DISPLAY = ':77'


def send(message):
    print(json.dumps(message), flush=True)


def read_selection(xclip):
    try:
        result = subprocess.run([xclip, '-selection', 'clipboard', '-o'], capture_output=True, timeout=2)
    except (OSError, subprocess.SubprocessError):
        return None
    if result.returncode != 0:
        return None
    try:
        return result.stdout.decode('utf-8')
    except UnicodeDecodeError:
        return None


def set_selection(xclip, value):
    try:
        subprocess.run([xclip, '-selection', 'clipboard', '-in'], input=value, timeout=5)
        return True
    except (OSError, subprocess.SubprocessError):
        return False


def main():
    xclip = shutil.which('xclip')
    if not xclip:
        # The image is missing the component. Announce it once and stop; never
        # fall back to a private channel that only looks like clipboard sync.
        send({'hello': {'version': 1, 'os': 'linux', 'session': str(uuid.uuid4()), 'formats': [],
                        'available': False, 'unavailable': True,
                        'reason': 'MicroVM 镜像未安装 xclip 剪贴板组件，请运行 make microvm-image 重建镜像并重启环境后再试'}})
        return
    socket_dir = os.environ.get('CAGE_X11_SOCKET_DIR', '/tmp/.X11-unix')
    session = str(uuid.uuid4())
    announced = None
    last = None
    incoming = b''
    selector = selectors.DefaultSelector()
    try:
        selector.register(sys.stdin.fileno(), selectors.EVENT_READ)
        while True:
            if selector.select(timeout=POLL_SECONDS):
                chunk = os.read(sys.stdin.fileno(), 65536)
                if not chunk:
                    return
                incoming += chunk
                if len(incoming) > WIRE_LIMIT:
                    return
                while b'\n' in incoming:
                    line, incoming = incoming.split(b'\n', 1)
                    try:
                        message = json.loads(line)
                    except ValueError:
                        return
                    if not isinstance(message, dict):
                        return
                    if 'release' in message:
                        continue
                    serial = message.get('serial', 0)
                    if 'text' in message:
                        value = message['text']
                        if isinstance(value, str) and len(value.encode()) <= TEXT_LIMIT:
                            if set_selection(xclip, value.encode()):
                                last = value
                                send({'ack': serial})
                            else:
                                send({'error': '剪贴板写入失败，请检查浏览器窗口是否仍打开。'})
                        else:
                            send({'error': '剪贴板内容超出文本大小限制。'})
                        continue
                    if 'png' in message or 'files' in message:
                        send({'error': 'MicroVM 开发环境的剪贴板当前仅支持文本内容。'})
                        continue
                    return
            available = os.path.exists(os.path.join(socket_dir, 'X' + DISPLAY[1:]))
            if available != announced:
                send({'hello': {'version': 1, 'os': 'linux', 'session': session, 'formats': ['text'],
                                'available': available}})
                announced = available
            if not available:
                continue
            text = read_selection(xclip)
            if text is None or text == '' or text == last:
                continue
            last = text
            send({'text': text})
    finally:
        selector.close()


main()
`

// microVMClipboardCommand packs the helper the same way the SSH guests do,
// minus the sudo layer: the MicroVM PTY already runs as the work user.
var microVMClipboardCommand = sync.OnceValues(func() (string, error) {
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := io.WriteString(writer, microVMClipboardHelper); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	const bootstrap = `import base64,sys,zlib; exec(compile(zlib.decompress(base64.b64decode(sys.argv.pop(1))), '<cage-microvm-clipboard>', 'exec'))`
	return "exec /usr/bin/python3 -c " + shellescape.Quote(bootstrap) + " " + base64.StdEncoding.EncodeToString(compressed.Bytes()), nil
})

// microVMClipboardDialers lets tests replace the vsock PTY transport per
// server, mirroring the browser transport seam. The production path dials a
// dedicated long-lived PTY running the embedded bridge.
var microVMClipboardDialers sync.Map // *Server → microVMClipboardDialer

type microVMClipboardDialer interface {
	openStream(ctx context.Context, req microvm.PTYOpenRequest) (io.ReadWriteCloser, error)
}

func (s *Server) dialMicroVMClipboard(ctx context.Context) (io.ReadWriteCloser, error) {
	script, err := microVMClipboardCommand()
	if err != nil {
		return nil, err
	}
	req := microvm.PTYOpenRequest{
		Cols:    120,
		Rows:    30,
		Workdir: "/home/work",
		Env:     map[string]string{"DISPLAY": ":77"},
		Command: []string{"/bin/sh", "-c", "stty -echo -onlcr; " + script},
	}
	if v, ok := microVMClipboardDialers.Load(s); ok {
		return v.(microVMClipboardDialer).openStream(ctx, req)
	}
	client, err := s.microGuest.client()
	if err != nil {
		return nil, err
	}
	conn, err := client.OpenPTY(ctx, req)
	if err != nil {
		return nil, err
	}
	return newMicroVMPTY(conn), nil
}

// sharedMicroVMClipboard mirrors sharedClipboard's WebSocket relay: the same
// single-connection guard, the same hello/session bookkeeping, and the same
// text/ack wire protocol. Only the guest transport differs — a PTY running the
// embedded xclip bridge instead of an SSH process — plus the MicroVM reality
// that images may honestly lack clipboard support (hello.unavailable), which
// the client treats as a terminal state rather than a reconnect loop.
func (s *Server) sharedMicroVMClipboard(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	available := s.ready && !s.closing && s.clipboardCancel == nil
	ctx, cancel := context.WithCancel(r.Context())
	if available {
		s.clipboardCancel = cancel
	}
	s.mu.Unlock()
	if !available {
		cancel()
		http.Error(w, "剪贴板连接暂不可用", http.StatusConflict)
		return
	}
	defer func() { cancel(); s.mu.Lock(); s.clipboardCancel = nil; s.clipboardRelease = nil; s.mu.Unlock() }()
	stream, err := s.dialMicroVMClipboard(ctx)
	if err != nil {
		http.Error(w, "剪贴板连接失败", 502)
		return
	}
	defer func() { cancel(); stream.Close() }()
	ws, err := s.upgrade(w, r)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(clipboardWireLimit)
	var writeMu sync.Mutex
	writeGuest := func(payload clipboardPayload) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		timeout := time.AfterFunc(8*time.Second, func() { cancel(); stream.Close() })
		defer timeout.Stop()
		return json.NewEncoder(stream).Encode(payload)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer ws.Close()
		scanner := bufio.NewScanner(stream)
		scanner.Buffer(make([]byte, 64<<10), clipboardWireLimit)
		for scanner.Scan() {
			var payload clipboardPayload
			if json.Unmarshal(scanner.Bytes(), &payload) != nil {
				return
			}
			if payload.Hello != nil {
				hello := payload.Hello
				if hello.Version != 1 || hello.OS != "linux" || len(hello.Session) == 0 || len(hello.Session) > 256 {
					return
				}
				s.mu.Lock()
				changed := s.clipboardGuestSession != "" && s.clipboardGuestSession != hello.Session
				s.mu.Unlock()
				if changed {
					s.clearClipboardFiles()
				}
				s.mu.Lock()
				s.clipboardGuestSession = hello.Session
				// The xclip bridge owns no clipboard files, so no release hook.
				s.clipboardRelease = nil
				s.mu.Unlock()
			}
			_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if ws.WriteJSON(payload) != nil {
				return
			}
		}
	}()
	defer func() {
		cancel()
		stream.Close()
		ws.Close()
		<-done
		s.clearClipboardFiles()
	}()
	for {
		var payload clipboardPayload
		if ws.ReadJSON(&payload) != nil {
			return
		}
		if payload.Release != nil {
			return
		}
		if payload.Files != nil {
			// The bridge never registers guest files; an id that resolves to
			// nothing means the payload is not for this transport.
			var id string
			if json.Unmarshal(payload.Files, &id) != nil {
				return
			}
			paths := s.clipboardFileSelection(id).Paths
			if len(paths) == 0 {
				return
			}
			payload.Files, _ = json.Marshal(paths)
		}
		if writeGuest(payload) != nil {
			return
		}
	}
}
