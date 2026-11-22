package workbench

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

func microVMProjectPath(path string) (id, guest string) {
	id = fmt.Sprintf("project-%x", sha256.Sum256([]byte(path)))[:32]
	return id, "/workspace/" + id
}

func (s *Server) ensureMicroVMShare(path string) error {
	if path == s.environmentDir() {
		return nil
	}
	s.mu.Lock()
	existing := s.projectShares[path]
	s.mu.Unlock()
	if existing != nil {
		return nil
	}
	m := s.microGuest
	client, err := m.client()
	if err != nil {
		return err
	}
	m.mu.Lock()
	shares := m.shares
	m.mu.Unlock()
	id, guest := microVMProjectPath(path)
	if err := shares.Register(microvm.MountSpec{ID: id, LocalPath: path, GuestPath: guest}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), 15*time.Second)
	defer cancel()
	if err := client.Mount(ctx, microvm.MountRequest{ID: id, MountPoint: guest}); err != nil {
		shares.Unregister(id)
		return err
	}
	done := make(chan struct{})
	close(done)
	share := &projectShare{done: done, detach: func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Unmount(ctx, microvm.UnmountRequest{ID: id, MountPoint: guest})
		shares.Unregister(id)
	}}
	s.mu.Lock()
	if s.projectShares == nil {
		s.projectShares = map[string]*projectShare{}
	}
	s.projectShares[path] = share
	s.mu.Unlock()
	return nil
}

func (s *Server) createMicroVMTerminal(input terminalRequest) (*terminalSession, error) {
	// Reattach dedup runs before readiness checks: a live terminal that owns
	// this conversation answers even while the guest restarts underneath.
	var sharedRecord *mobileRecord
	if input.sharedID != "" {
		s.mobileCLI.mu.Lock()
		record, err := s.mobileCLI.record(s.profile, input.sharedID)
		s.mobileCLI.mu.Unlock()
		if err != nil {
			return nil, err
		}
		sharedRecord = record
		if record.Switch != nil && record.Switch.Phase == "preparing" {
			return nil, errors.New("账号交接尚未完成，请先重试或取消交接")
		}
		if record.Archived || record.Deleted {
			return nil, errors.New("此会话已归档或删除，请先从已归档会话恢复")
		}
		if existing := s.terminals.get(record.TerminalID); existing != nil && existing.ownsConversation() {
			return existing, nil
		}
		if existing := s.terminals.get(record.TerminalID); existing != nil && existing.summary()["closed"] == true {
			s.terminals.remove(record.TerminalID)
		}
	}
	s.mu.Lock()
	update := s.guestUpdateRequired
	command := claudeTerminalCommand(s.preferences)
	s.mu.Unlock()
	if sharedRecord != nil {
		// Shared-CLI conversations ride the plain claude launcher; ccs profiles
		// and other saved commands do not exist in this image.
		if command != "claude" {
			if sharedCLILauncher(command) {
				return nil, errors.New(microVMSharedCLIUnavailable)
			}
			return nil, errors.New("主机启动命令与原会话不一致，请恢复原配置后重试")
		}
		if sharedRecord.Launcher != "" && sharedRecord.Launcher != command {
			return nil, errors.New("主机启动命令与原会话不一致，请恢复原配置后重试")
		}
	}
	if !s.vmRunning() || s.busy() {
		return nil, errTerminalNotReady
	}
	if input.Kind != "" && input.Kind != "shell" && input.Kind != "claude" && input.Kind != "claude-login" {
		return nil, errors.New("MicroVM 支持普通终端和 Claude 终端")
	}
	managed := input.Kind == "claude" || input.Kind == "claude-login"
	if !managed && input.ClaudeAccountID != "" {
		return nil, errors.New("普通终端不能指定 Claude 账号")
	}
	// A login must be able to replace a stale login even when the terminal
	// manager is full, matching the SSH-backed guests.
	if input.Kind != "claude-login" {
		if err := s.terminals.canStart(); err != nil {
			return nil, err
		}
	}
	// Login always runs from the guest home, without loading project shares.
	workspace := s.workspace()
	if input.Kind != "claude-login" {
		var err error
		if workspace, err = s.connectProject(input.Workspace, false); err != nil {
			return nil, err
		}
	}
	workdir := "/home/work"
	if input.Kind != "claude-login" && workspace != s.environmentDir() {
		_, workdir = microVMProjectPath(workspace)
	}
	client, err := s.microGuest.client()
	if err != nil {
		return nil, err
	}
	launchCommand := command
	if input.Kind == "claude" && command != "claude" {
		directories, err := s.microVMAdditionalDirectories(workspace)
		if err != nil {
			return nil, err
		}
		for _, directory := range directories {
			launchCommand += " --add-dir " + shellescape.Quote(directory)
		}
		if fields := strings.Fields(launchCommand); len(fields) > 0 && filepath.Base(fields[0]) == "claude" && !strings.Contains(launchCommand, "--mcp-config") {
			if cfg := s.herdrMCPConfigArg(); cfg != "" {
				launchCommand += " --mcp-config " + shellescape.Quote(cfg)
			}
		}
	}
	var selection claudeSelection
	var finished func()
	var guestCommand []string
	if managed {
		if err := s.requireMicroVMClaudeKit(); err != nil {
			return nil, err
		}
		login := input.Kind == "claude-login"
		if sharedRecord != nil && sharedRecord.Terminal {
			selection = sharedRecord.Account
		} else {
			selection, err = s.selectTerminalClaudeAccount(command, input.ClaudeAccountID, login, workspace)
		}
		if err != nil {
			return nil, err
		}
		if selection.ID != "" {
			if update {
				return nil, errGuestUpdateRequired
			}
			if !validClaudeID(selection.ID) || !validClaudeGuestID(selection.GuestID) || (login && selection.GuestID == "default") {
				return nil, errors.New("Claude 账号 ID 无效")
			}
			if login && s.mobileCLI.activeAccounts()[selection.ID] > 0 {
				return nil, errors.New("请先结束该账号正在执行的移动 CLI 轮次，再重新登录")
			}
			if existing, conflict := s.terminals.existingClaudeLogin(selection.ID, login); existing != nil || conflict != nil {
				return existing, conflict
			}
			if !login && selection.Subject == "" {
				return nil, errors.New("Claude 账号状态已变化，请重试")
			}
			if login {
				status, statusErr := client.BrowserStatus(s.lifetimeContext())
				if statusErr != nil || !status.Running {
					return nil, errors.New(microVMLoginBrowserOffline)
				}
				finished = func() {
					ctx, cancel := context.WithTimeout(s.lifetimeContext(), 12*time.Second)
					defer cancel()
					_ = s.confirmClaudeLogin(ctx, selection.ID)
				}
			}
			// cliWorkspace maps to Lima mount conventions; a MicroVM shares
			// projects under /workspace/<project-id>, so the managed script
			// must use the same path the PTY opens in.
			guestCommand = []string{"/bin/bash", "-lc", managedClaudeTerminalScript(workdir, launchCommand, selection.GuestID, selection.Subject, login)}
		} else if login {
			// selectTerminalClaudeAccount lets the ccs launcher bypass account
			// selection entirely; that launcher cannot run in this image.
			return nil, errors.New(microVMSharedCLIUnavailable)
		}
	}
	// A plain claude launcher hosts the CLI conversation through the channel
	// helper, so the paired phone sees and continues this terminal's session —
	// the same shared-CLI contract the SSH terminal provides.
	var conversation *mobileRecord
	if input.Kind == "claude" && command == "claude" {
		var script string
		script, conversation, err = s.prepareTerminalConversation(workspace, selection, input.sharedID)
		if err != nil {
			return nil, err
		}
		guestCommand = []string{"/bin/bash", "-lc", script}
	}
	if guestCommand == nil && input.Kind == "claude" {
		guestCommand = []string{"/bin/zsh", "-lc", launchCommand + "; exec /bin/zsh -l"}
	}
	if input.requestContext != nil {
		s.account.mu.Lock()
		if !s.mobileAuthorized(input.requestContext) {
			s.account.mu.Unlock()
			return nil, errMobileLocked
		}
	}
	session, err := s.terminals.startSessionWithPTY(nil, workspace, input.Kind, selection, finished, func() (terminalPTY, error) {
		conn, err := client.OpenPTY(s.lifetimeContext(), microvm.PTYOpenRequest{Cols: 100, Rows: 30, Workdir: workdir, Command: guestCommand})
		if err != nil {
			return nil, err
		}
		return newMicroVMPTY(conn), nil
	})
	if input.requestContext != nil {
		s.account.mu.Unlock()
	}
	if err == nil && conversation != nil {
		session.mu.Lock()
		session.sharedID = conversation.ID
		session.connectionID = conversation.Connection
		session.mu.Unlock()
		s.mobileCLI.mu.Lock()
		conversation.TerminalID = session.id
		if saveErr := writePrivate(mobileRecordPath(s.profile, conversation.ID), conversation); saveErr != nil {
			err = saveErr
		}
		s.mobileCLI.mu.Unlock()
		if err != nil {
			s.terminals.remove(session.id)
			return nil, err
		}
		s.prepareCLIConnection(session, conversation.ID)
		s.monitorClaudeAccount(session, conversation.ID)
	}
	if err == nil && input.Kind == "claude" && selection.ID != "" {
		s.noteClaudeSelection(selection.ID, workspace)
	}
	return session, err
}

// Framing remains inside this adapter; terminal subscriptions use their normal
// byte streams and reconnect to the same guest process.
type microVMPTY struct {
	conn    net.Conn
	writeMu sync.Mutex
	pending []byte
	done    chan struct{}
	once    sync.Once
	waitErr error
}

func newMicroVMPTY(conn net.Conn) *microVMPTY {
	return &microVMPTY{conn: conn, done: make(chan struct{})}
}
func (p *microVMPTY) finish(err error) { p.once.Do(func() { p.waitErr = err; close(p.done) }) }
func (p *microVMPTY) Read(b []byte) (int, error) {
	for len(p.pending) == 0 {
		kind, data, err := microvm.ReadPTYFrame(p.conn)
		if err != nil {
			p.finish(err)
			return 0, err
		}
		switch kind {
		case microvm.PTYMsgData:
			p.pending = data
		case microvm.PTYMsgExit:
			code, message, err := microvm.DecodePTYExit(data)
			if err == nil && code != 0 {
				err = fmt.Errorf("guest exited with code %d: %s", code, message)
			}
			p.finish(err)
			return 0, io.EOF
		}
	}
	n := copy(b, p.pending)
	p.pending = p.pending[n:]
	return n, nil
}
func (p *microVMPTY) frame(kind byte, data []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return microvm.WritePTYFrame(p.conn, kind, data)
}
func (p *microVMPTY) Write(b []byte) (int, error) {
	if err := p.frame(microvm.PTYMsgData, b); err != nil {
		return 0, err
	}
	return len(b), nil
}
func (p *microVMPTY) Resize(cols, rows uint16) error {
	return p.frame(microvm.PTYMsgResize, microvm.EncodePTYResize(cols, rows))
}
func (p *microVMPTY) Close() error { err := p.conn.Close(); p.finish(err); return err }
func (p *microVMPTY) Kill() error  { return p.Close() }
func (p *microVMPTY) Wait() error  { <-p.done; return p.waitErr }

func (s *Server) microVMGuestCommand(ctx context.Context, script string) ([]byte, error) {
	return s.microVMGuestCommandLimit(ctx, script, 64<<10)
}

// microVMGuestCommandLimit runs one guest script with an explicit output cap:
// probes stay at 64 KiB while the terminal-conversation channel needs the same
// 4 MiB headroom the SSH line allows.
func (s *Server) microVMGuestCommandLimit(ctx context.Context, script string, limit int) ([]byte, error) {
	client, err := s.microGuest.client()
	if err != nil {
		return nil, err
	}
	conn, err := client.OpenPTY(ctx, microvm.PTYOpenRequest{Cols: 120, Rows: 30, Workdir: "/home/work", Command: []string{"/bin/sh", "-c", "stty -onlcr; exec /bin/bash --noprofile --norc -c " + shellescape.Quote(script)}})
	if err != nil {
		return nil, err
	}
	p := newMicroVMPTY(conn)
	defer p.Close()
	stop := context.AfterFunc(ctx, func() { _ = p.Close() })
	defer stop()
	data, err := io.ReadAll(io.LimitReader(p, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("guest response exceeded limit")
	}
	if err = p.Wait(); err != nil {
		return data, err
	}
	return data, nil
}
