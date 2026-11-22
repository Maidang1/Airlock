package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/sylvinus/agent-vm/internal/cliconversation"
	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

// Mobile CLI continuity on the MicroVM runs over the vsock exec channel the
// host process owns. There is no SSH here, so every SSH-shaped entry — the
// headless turn runner, the terminal conversation channel, and conversation
// promotion — maps onto a PTY round trip with the same helper payloads.

// microVMCLIProcess adapts one vsock PTY session to the process contract the
// mobile turn runner expects from SSH. The guest command puts the PTY into
// raw mode, so the JSON stream is byte-clean in both directions.
type microVMCLIProcess struct {
	pty    *microVMPTY
	stdout io.Writer
}

func newMicroVMCLIProcess(conn net.Conn) *microVMCLIProcess {
	return &microVMCLIProcess{pty: newMicroVMPTY(conn)}
}

type microVMCLIStdin struct{ p *microVMPTY }

func (s microVMCLIStdin) Write(b []byte) (int, error) { return s.p.Write(b) }

// Close ends the lease the way an SSH stdin close does: the guest supervisor
// sees the disconnect and disposes of the CLI process group. The PTY
// connection itself is that signal on this transport.
func (s microVMCLIStdin) Close() error { return s.p.Close() }

func (p *microVMCLIProcess) StdinPipe() (io.WriteCloser, error) {
	return microVMCLIStdin{p: p.pty}, nil
}
func (p *microVMCLIProcess) SetStdin(r io.Reader) {
	go func() { _, _ = io.Copy(p.pty, r) }()
}
func (p *microVMCLIProcess) Attach(stdout, stderr io.Writer) error {
	p.stdout = stdout
	return nil
}
func (p *microVMCLIProcess) Start() error {
	if p.stdout == nil {
		return errors.New("MicroVM 会话通道未连接输出流")
	}
	go func() { _, _ = io.Copy(p.stdout, p.pty) }()
	return nil
}
func (p *microVMCLIProcess) Wait() error { return p.pty.Wait() }

// microVMMobileRunner builds the headless mobile turn transport: the same
// supervisor argv as SSH, wrapped so the PTY runs raw (canonical mode would
// split long prompt lines at the line-discipline buffer).
func (s *Server) microVMMobileRunner(prefix []string) cliconversation.Runner {
	return cliconversation.Runner{SupervisedStdin: true, Process: func(ctx context.Context, workspace string, args []string) (cliconversation.Process, error) {
		directories, err := s.microVMAdditionalDirectories(workspace)
		if err != nil {
			return nil, err
		}
		args = slices.Clone(args)
		for _, directory := range directories {
			args = append(args, "--add-dir", directory)
		}
		_, guest := microVMProjectPath(workspace)
		// The login shell supplies the guest's PATH and Claude provider
		// configuration, exactly as on SSH. Login banners and the CLI's stderr
		// stay in /dev/null so the PTY carries only the JSON stream, matching
		// the SSH transport where stderr is discarded host-side.
		login := `exec 3>&1 1>/dev/null 2>/dev/null; exec /bin/bash -lc ` + shellescape.Quote(`exec 1>&3 3>&-; cd -- "$1" && shift && exec "$@"`) + ` "$0" "$@"`
		raw := `stty raw -echo 2>/dev/null; exec "$@"`
		argv := []string{"/bin/bash", "-c", raw, "cage-mobile-cli",
			"/usr/bin/python3", "-I", "-c", mobileSupervisor, guest, "/bin/bash", "-c", login, "cage-mobile-cli", guest}
		argv = append(argv, mobileIdentityCommand(prefix, args)...)
		client, err := s.microGuest.client()
		if err != nil {
			return nil, err
		}
		conn, err := client.OpenPTY(ctx, microvm.PTYOpenRequest{Cols: 200, Rows: 50, Workdir: guest, Command: argv})
		if err != nil {
			return nil, err
		}
		return newMicroVMCLIProcess(conn), nil
	}}
}

// microVMCLIChannel serves one terminal-conversation request. The helper reads
// its JSON payload from stdin ("-") on SSH; the PTY transport cannot deliver a
// clean EOF, so the payload rides as the mode argument, which the helper
// already supports, bounded by the same per-request limit as the SSH line.
func (s *Server) microVMCLIChannel(ctx context.Context, mode string, input any, output any) error {
	started := time.Now()
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if len(data) > 96<<10 {
		return errors.New("消息过大，MicroVM 会话通道暂不支持超过 96 KiB 的单次请求")
	}
	// Login-shell banners and helper stderr stay in /dev/null; the PTY returns
	// only the helper's JSON, like the SSH line that discards stderr.
	script := "exec /bin/bash -c " + shellescape.Quote("exec 3>&1 1>/dev/null 2>/dev/null; exec /bin/bash -lc "+shellescape.Quote("exec 1>&3 3>&-; exec "+s.cliHelperCommand(mode, string(data))))
	out, err := s.microVMGuestCommandLimit(ctx, script, 4<<20)
	if err != nil || json.Unmarshal(out, output) != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("电脑读取运行环境超时，暂时无法获取会话状态。")
		}
		// Transport and protocol evidence only: no terminal output, prompts or
		// account paths enter the diagnostics record.
		_ = diagnostics.New(s.profile).Record("warn", "cli-channel", fmt.Sprintf("operation=%s failure=microvm_guest elapsed_ms=%d context=%v output_bytes=%d", mode, time.Since(started).Milliseconds(), ctx.Err(), len(out)))
		return errors.New("电脑未能读取会话状态，聊天记录已保留。")
	}
	return nil
}

// microVMAdditionalDirectories maps a project group's other folders to their
// mounted MicroVM paths. cliWorkspace speaks the Lima mount convention, which
// does not exist on this end.
func (s *Server) microVMAdditionalDirectories(workspace string) ([]string, error) {
	folders, err := s.projectFolders(workspace)
	if err != nil {
		return nil, err
	}
	var directories []string
	for _, folder := range folders {
		if folder == workspace {
			continue
		}
		if _, err := s.projectWorkspace(folder); err != nil {
			return nil, err
		}
		_, guest := microVMProjectPath(folder)
		directories = append(directories, guest)
	}
	return directories, nil
}

// microVMConversationScript turns a conversation launch payload into the
// script the shared terminal PTY runs: the channel helper hosts the CLI
// conversation inside an interactive shell, as the SSH terminal does.
func microVMConversationScript(guest, helper string) string {
	body := helper + "; exec bash -i"
	return "cd " + shellescape.Quote(guest) + " && exec env TERM=xterm-256color COLORTERM=truecolor CAGE_WORKBENCH=1 bash -lic " + shellescape.Quote(body)
}
