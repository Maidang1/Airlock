package workbench

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// Managed Claude accounts run through the guest CLI kit: python3,
// /usr/local/bin/cage-claude-account, /usr/local/bin/client_runtime.py and the
// /usr/local/lib/cage-claude-bin shim. The MicroVM development image ships the
// kit; images built before it existed answer with a missing marker. Report
// that state honestly instead of probing an account helper that cannot exist.
const microVMClaudeKitProbe = `if test -x /usr/local/bin/cage-claude-account && test -r /usr/local/bin/client_runtime.py; then printf cage-kit-ok; else printf cage-kit-missing; fi`

const (
	microVMClaudeKitMissing     = "MicroVM 镜像缺少托管账号组件，请运行 make microvm-image 重建镜像并重启环境后再试"
	microVMClaudeKitUnreachable = "暂时无法确认 MicroVM 的托管账号组件，请确认环境已启动后重试"
	microVMLoginBrowserOffline  = "MicroVM 登录浏览器尚未启动，请先打开浏览器再重试登录"
	microVMSharedCLIUnavailable = "MicroVM 镜像未安装共享 CLI 启动器，请在设置中将 Claude 终端命令改回 claude"
	microVMKitCacheTTL          = time.Minute
)

type microVMClaudeKitCache struct {
	mu      sync.Mutex
	checked time.Time
	ok      bool
	probe   func(parent context.Context) (supported, reachable bool)
}

// probeMicroVMClaudeKit asks the guest whether the CLI kit is installed. A
// transport failure is reported as reachable=false so callers can distinguish
// "image too old" from "guest not answering".
func (s *Server) probeMicroVMClaudeKit(parent context.Context) (supported, reachable bool) {
	if s.microGuest == nil {
		return true, true
	}
	if probe := s.microClaudeKit.probe; probe != nil {
		return probe(parent)
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	data, _ := s.guestControl(ctx, microVMClaudeKitProbe, "")
	output := strings.TrimSpace(string(data))
	switch {
	case output == "cage-kit-ok":
		return true, true
	case output == "cage-kit-missing":
		return false, true
	}
	return false, false
}

// microVMClaudeKitSupported serves panel reads from a short-lived cache so a
// GET does not pay a guest round trip on every poll.
func (s *Server) microVMClaudeKitSupported(parent context.Context) (supported, reachable bool) {
	if s.microGuest == nil {
		return true, true
	}
	s.microClaudeKit.mu.Lock()
	fresh := time.Since(s.microClaudeKit.checked) < microVMKitCacheTTL
	cached := s.microClaudeKit.ok
	s.microClaudeKit.mu.Unlock()
	if fresh {
		return cached, true
	}
	supported, reachable = s.probeMicroVMClaudeKit(parent)
	if reachable {
		s.microClaudeKit.mu.Lock()
		s.microClaudeKit.checked, s.microClaudeKit.ok = time.Now(), supported
		s.microClaudeKit.mu.Unlock()
	}
	return supported, reachable
}

// microVMClaudeKitCachedOK reports the last known kit state without probing.
// Background polling uses it: an unprobed MicroVM reports false so polls never
// touch a guest whose account panel the user has not opened.
func (s *Server) microVMClaudeKitCachedOK() bool {
	if s.microGuest == nil {
		return true
	}
	s.microClaudeKit.mu.Lock()
	defer s.microClaudeKit.mu.Unlock()
	return s.microClaudeKit.ok && time.Since(s.microClaudeKit.checked) < 24*time.Hour
}

// requireMicroVMClaudeKit guards terminal admission for managed sessions. It
// refreshes a stale cache so a freshly rebuilt image is picked up without a
// server restart.
func (s *Server) requireMicroVMClaudeKit() error {
	if s.microGuest == nil {
		return nil
	}
	supported, reachable := s.microVMClaudeKitSupported(s.lifetimeContext())
	if !reachable {
		return errors.New(microVMClaudeKitUnreachable)
	}
	if !supported {
		return errors.New(microVMClaudeKitMissing)
	}
	return nil
}
