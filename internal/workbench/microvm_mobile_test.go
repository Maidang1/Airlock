package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sylvinus/agent-vm/internal/microvm"
)

// The shared-terminal admission contract mirrors the SSH one for every state
// a phone conversation record can be in: archived or deleted records, a
// switch still in flight, launcher drift, and the ccs launcher the image
// cannot run. Only the honest refusal paths run before guest readiness, so a
// stopped VM must not mask them.
func TestMicroVMSharedTerminalAdmission(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	newRecord := func(t *testing.T) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := s.mobileCLI.create(s.profile, t.TempDir(), id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mutate := func(t *testing.T, id string, fn func(*mobileRecord)) {
		t.Helper()
		s.mobileCLI.mu.Lock()
		defer s.mobileCLI.mu.Unlock()
		record, err := s.mobileCLI.record(s.profile, id)
		if err != nil {
			t.Fatal(err)
		}
		fn(record)
		if err := writePrivate(mobileRecordPath(s.profile, id), record); err != nil {
			t.Fatal(err)
		}
	}
	configure := func(command string) {
		s.mu.Lock()
		s.preferences.ClaudeTerminalCommand = command
		s.mu.Unlock()
	}
	open := func(t *testing.T, id string) error {
		t.Helper()
		_, err := s.createTerminalLocked(terminalRequest{Kind: "claude", Workspace: t.TempDir(), sharedID: id})
		return err
	}
	for _, tc := range []struct {
		name    string
		setUp   func(t *testing.T) string
		command string
		wantErr string
	}{
		{name: "archived record", command: "claude", wantErr: "此会话已归档或删除",
			setUp: func(t *testing.T) string {
				id := newRecord(t)
				mutate(t, id, func(r *mobileRecord) { r.Archived = true })
				return id
			}},
		{name: "deleted record", command: "claude", wantErr: "此会话已归档或删除",
			setUp: func(t *testing.T) string {
				id := newRecord(t)
				mutate(t, id, func(r *mobileRecord) { r.Deleted = true })
				return id
			}},
		{name: "account switch preparing", command: "claude", wantErr: "账号交接尚未完成",
			setUp: func(t *testing.T) string {
				id := newRecord(t)
				mutate(t, id, func(r *mobileRecord) { r.Switch = &claudeAccountSwitch{ID: uuid.NewString(), Phase: "preparing"} })
				return id
			}},
		{name: "ccs launcher", command: "ccs main", wantErr: microVMSharedCLIUnavailable,
			setUp: func(t *testing.T) string {
				id := newRecord(t)
				mutate(t, id, func(r *mobileRecord) { r.Launcher = "ccs main"; r.Terminal = true })
				return id
			}},
		{name: "launcher drift", command: "claude --model haiku", wantErr: "主机启动命令与原会话不一致",
			setUp: func(t *testing.T) string {
				id := newRecord(t)
				mutate(t, id, func(r *mobileRecord) { r.Launcher = "claude"; r.Terminal = true })
				return id
			}},
		{name: "record kept another launcher", command: "claude", wantErr: "主机启动命令与原会话不一致",
			setUp: func(t *testing.T) string {
				id := newRecord(t)
				mutate(t, id, func(r *mobileRecord) { r.Launcher = "claude --model opus"; r.Terminal = true })
				return id
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configure(tc.command)
			id := tc.setUp(t)
			err := open(t, id)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("admission error %q, want %q", err, tc.wantErr)
			}
		})
	}
	// A consistent claude launcher passes every record gate and only stops at
	// guest readiness — the blanket shared-CLI refusal is gone.
	configure("claude")
	id := newRecord(t)
	mutate(t, id, func(r *mobileRecord) { r.Launcher = "claude"; r.Terminal = true })
	if err := open(t, id); err == nil || !strings.Contains(err.Error(), errTerminalNotReady.Error()) {
		t.Fatalf("consistent conversation must stop at readiness, got %v", err)
	}
}

// The channel request surfaces the same honest failures the SSH line does:
// oversized payloads never reach the guest, and a transport failure preserves
// the phone transcript instead of a silent empty state.
func TestMicroVMCLIChannelContract(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	err := s.runCLIChannel(context.Background(), "rpc", map[string]any{"text": strings.Repeat("a", 100<<10)}, &struct{}{})
	if err == nil || !strings.Contains(err.Error(), "消息过大") {
		t.Fatalf("oversize payload error %q", err)
	}
	var out map[string]any
	err = s.runCLIChannel(context.Background(), "view", map[string]string{"cli_id": "x"}, &out)
	if err == nil || !strings.Contains(err.Error(), "电脑未能读取会话状态") {
		t.Fatalf("transport failure error %q", err)
	}
}

// Directory mapping must speak the MicroVM mount convention: group folders
// become /workspace/<project-id> guests, and the primary folder is excluded
// because the conversation already runs inside it.
func TestMicroVMAdditionalDirectories(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	primary, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secondary, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved := sharedProjects{Paths: []string{primary, secondary}, Groups: []projectGroup{{Workspace: primary, Name: "group", Folders: []string{primary, secondary}}}}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.profile, "projects.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	directories, err := s.microVMAdditionalDirectories(primary)
	if err != nil {
		t.Fatal(err)
	}
	_, want := microVMProjectPath(secondary)
	if len(directories) != 1 || directories[0] != want {
		t.Fatalf("directories %v, want [%s]", directories, want)
	}
	if _, err := s.microVMAdditionalDirectories(secondary); err != nil {
		t.Fatal(err)
	}
	directories, err = s.microVMAdditionalDirectories(secondary)
	_, guestPrimary := microVMProjectPath(primary)
	if err != nil || len(directories) != 1 || directories[0] != guestPrimary {
		t.Fatalf("reverse group lookup: %v %v", directories, err)
	}
}

func TestMicroVMConversationScript(t *testing.T) {
	script := microVMConversationScript("/workspace/project-abc", "python3 -I -c 'BOOT' launch '{\"id\":1}'")
	// shellescape emits bare tokens when they carry no shell metacharacters,
	// so the cd target appears unquoted; both forms must stay valid.
	if !strings.HasPrefix(script, "cd /workspace/project-abc && ") {
		t.Fatalf("script must cd into the guest project root first: %s", script)
	}
	for _, want := range []string{"CAGE_WORKBENCH=1", "bash -lic", "python3 -I -c", "exec bash -i"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q: %s", want, script)
		}
	}
	// A project id needing quoting must still be escaped.
	quoted := microVMConversationScript("/workspace/project-abc; rm -rf /", "x")
	if !strings.Contains(quoted, "cd '/workspace/project-abc; rm -rf /' ") {
		t.Fatalf("script must quote shell metacharacters in the project root: %s", quoted)
	}
}

// The headless runner is transport-only: the Process surface replaces Command,
// stdin stays supervised, and an unavailable guest fails honestly before any
// shell is built.
func TestMicroVMMobileRunnerContract(t *testing.T) {
	s := testServer(t)
	s.microGuest = &microVMRuntime{}
	runner := s.microVMMobileRunner([]string{"claude"})
	if runner.Command != nil || runner.Process == nil || !runner.SupervisedStdin {
		t.Fatal("runner must use the transport-neutral process surface")
	}
	if _, err := runner.Process(context.Background(), t.TempDir(), []string{"--print"}); err == nil || !strings.Contains(err.Error(), errTerminalNotReady.Error()) {
		t.Fatalf("process error %q", err)
	}
}

// microVMCLIProcess drives one vsock PTY session: input frames reach the
// guest, output streams back through Attach, exit codes surface in Wait, and
// closing stdin ends the lease by tearing the connection down.
func TestMicroVMCLIProcessContract(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	process := newMicroVMCLIProcess(host)
	prompt := make(chan []byte, 1)
	go func() {
		kind, data, err := microvm.ReadPTYFrame(guest)
		if err != nil || kind != microvm.PTYMsgData {
			prompt <- nil
			return
		}
		prompt <- data
		_ = microvm.WritePTYFrame(guest, microvm.PTYMsgData, []byte(`{"type":"result","subtype":"success"}`))
		_ = microvm.WritePTYFrame(guest, microvm.PTYMsgExit, microvm.EncodePTYExit(0, ""))
	}()
	var output bytes.Buffer
	if err := process.Attach(&output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	input, err := process.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := input.Write([]byte("\"hi\"\n")); err != nil {
		t.Fatal(err)
	}
	if got := <-prompt; string(got) != "\"hi\"\n" {
		t.Fatalf("guest received %q", got)
	}
	if err := process.Wait(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(output.String(), "success") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(output.String(), "success") {
		t.Fatalf("streamed output missing: %q", output.String())
	}
	// The lease ends with a connection close, not a silent no-op.
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
}

// A nonzero guest exit becomes the Wait error the runner reports to the turn.
func TestMicroVMCLIProcessExitError(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	process := newMicroVMCLIProcess(host)
	go func() {
		_ = microvm.WritePTYFrame(guest, microvm.PTYMsgData, []byte("partial"))
		_ = microvm.WritePTYFrame(guest, microvm.PTYMsgExit, microvm.EncodePTYExit(130, "supervisor lease ended"))
	}()
	var output bytes.Buffer
	if err := process.Attach(&output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	err := process.Wait()
	if err == nil || !strings.Contains(err.Error(), "130") || !strings.Contains(err.Error(), "lease ended") {
		t.Fatalf("exit error %v", err)
	}
}
