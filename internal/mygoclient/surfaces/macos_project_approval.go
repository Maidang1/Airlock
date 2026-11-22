package surfaces

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
)

const (
	macOSProjectApprovalPath = "/api/macos/project-approval"
	projectApprovalPollDelay = 350 * time.Millisecond
)

type projectApprovalTarget struct {
	Window uint32 `json:"window,omitempty"`
	PID    int32  `json:"pid,omitempty"`
	Nonce  string `json:"nonce,omitempty"`
}

type projectApprovalRequest struct {
	Workspace string `json:"workspace"`
	Grant     string `json:"grant"`
	Action    string `json:"action"`
	projectApprovalTarget
	X *float64 `json:"x,omitempty"`
	Y *float64 `json:"y,omitempty"`
}

type projectApprovalReply struct {
	projectApprovalTarget
	Image []byte `json:"image"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type MacOSProjectApprovalSurface struct {
	client     *core.ControllerClient
	workspace  string
	grant      string
	invalidate func()
	onApproved func()
	onEnded    func(string)
	box        ui.Handle

	// The backend uses one operation lock for captures, clicks, and cancellation.
	requestMu  sync.Mutex
	startOnce  sync.Once
	cancelOnce sync.Once
	cancelErr  error

	mu           sync.Mutex
	done         chan struct{}
	stopped      bool
	paused       bool
	clickPending bool
	bitmap       *ui.Bitmap
	target       projectApprovalTarget
	hint         string
	frameError   string
}

func NewMacOSProjectApprovalSurface(client *core.ControllerClient, workspace, grant string, invalidate, onApproved func(), onEnded func(string)) *MacOSProjectApprovalSurface {
	return &MacOSProjectApprovalSurface{
		client: client, workspace: workspace, grant: grant,
		invalidate: invalidate, onApproved: onApproved, onEnded: onEnded,
		done: make(chan struct{}),
	}
}

func (s *MacOSProjectApprovalSurface) Start() {
	s.startOnce.Do(func() {
		go s.poll()
	})
}

func (s *MacOSProjectApprovalSurface) poll() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-timer.C:
			s.update(projectApprovalRequest{Action: "frame"})
			timer.Reset(projectApprovalPollDelay)
		}
	}
}

// Pause drains any outstanding panel request before the caller verifies the grant.
func (s *MacOSProjectApprovalSurface) Pause() {
	s.mu.Lock()
	s.paused = true
	s.mu.Unlock()
	s.requestMu.Lock()
	s.requestMu.Unlock()
}

func (s *MacOSProjectApprovalSurface) Resume() {
	s.mu.Lock()
	s.paused = false
	s.mu.Unlock()
}

func (s *MacOSProjectApprovalSurface) Stop() {
	s.mu.Lock()
	s.stopLocked()
	s.mu.Unlock()
}

func (s *MacOSProjectApprovalSurface) stopLocked() {
	if !s.stopped {
		s.stopped = true
		close(s.done)
	}
}

// Cancel stops local input and releases the pending mount on the controller.
func (s *MacOSProjectApprovalSurface) Cancel(ctx context.Context) error {
	s.Stop()
	s.cancelOnce.Do(func() {
		s.requestMu.Lock()
		defer s.requestMu.Unlock()
		var reply projectApprovalReply
		s.cancelErr = s.post(ctx, projectApprovalRequest{Action: "cancel"}, &reply)
		if projectApprovalEnded(s.cancelErr) {
			s.cancelErr = nil
		}
	})
	return s.cancelErr
}

func (s *MacOSProjectApprovalSurface) post(ctx context.Context, req projectApprovalRequest, reply *projectApprovalReply) error {
	req.Workspace = s.workspace
	req.Grant = s.grant
	return s.client.PostJSON(ctx, macOSProjectApprovalPath, req, reply)
}

func projectApprovalEnded(err error) bool {
	var httpErr *core.HTTPError
	if !errors.As(err, &httpErr) {
		return false
	}
	switch httpErr.StatusCode {
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	default:
		return httpErr.Recovery == "project-approval-ended"
	}
}

func projectApprovalBusy(err error) bool {
	var httpErr *core.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict &&
		httpErr.Recovery != "project-approval-ended"
}

func (s *MacOSProjectApprovalSurface) requestPanel(ctx context.Context, req projectApprovalRequest, reply *projectApprovalReply) error {
	for attempt := 0; ; attempt++ {
		err := s.post(ctx, req, reply)
		if req.Action != "click" || !projectApprovalBusy(err) || attempt == 2 {
			return err
		}
		select {
		case <-s.done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(projectApprovalPollDelay):
		}
	}
}

func (s *MacOSProjectApprovalSurface) update(req projectApprovalRequest) {
	s.requestMu.Lock()
	s.mu.Lock()
	inactive := s.stopped || s.paused
	s.mu.Unlock()
	if inactive {
		s.requestMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
	var reply projectApprovalReply
	err := s.requestPanel(ctx, req, &reply)
	cancel()

	var bmp *ui.Bitmap
	if err == nil && reply.Error == "" && req.Action == "frame" {
		bmp, err = ui.DecodeBitmap(reply.Image)
	}
	s.mu.Lock()
	var callback func()
	if !s.stopped {
		switch {
		case projectApprovalEnded(err):
			s.stopLocked()
			if s.onEnded != nil {
				callback = func() { s.onEnded(err.Error()) }
			}
		case projectApprovalBusy(err):
			// The controller was busy. Leave the last frame and hint in place.
		case err != nil:
			s.frameError = err.Error()
		case reply.Error != "":
			s.applyGuestErrorLocked(req.Action, reply.Error)
		case bmp != nil:
			s.bitmap, s.target = bmp, reply.projectApprovalTarget
			s.frameError = ""
		case req.Action == "click" && reply.OK:
			s.paused = true
			s.hint = ""
			callback = s.onApproved
		}
	}
	s.mu.Unlock()
	s.requestMu.Unlock()
	if s.invalidate != nil {
		s.invalidate()
	}
	if callback != nil {
		callback()
	}
}

func (s *MacOSProjectApprovalSurface) applyGuestErrorLocked(action, reason string) {
	switch reason {
	case "no_project_panel", "window_changed":
		s.bitmap = nil
		s.frameError = ""
	case "project_screen_permission":
		s.bitmap = nil
		s.frameError = "请在虚拟 Mac 的「系统设置 → 隐私与安全性 → 屏幕录制」中为 Cage Guest Window 授权。"
	case "project_button_not_hit":
		s.hint = "请点击授权窗口右下角的「Use Project」按钮"
	case "project_panel_still_open":
		s.hint = "授权窗口仍然打开。请点击「Use Project」，或在完成后点击「验证授权」。"
	default:
		if action == "frame" {
			s.bitmap = nil
		}
		s.frameError = "无法操作项目授权窗口：" + reason
	}
}

func (s *MacOSProjectApprovalSurface) View(c *ui.Context) ui.Element {
	s.mu.Lock()
	bmp, target := s.bitmap, s.target
	message := s.frameError
	if message == "" {
		message = s.hint
	}
	s.mu.Unlock()

	theme := c.Theme()
	return ui.Column(c).Fill().Background(theme.Surface).Children(func() {
		if bmp == nil {
			ui.Column(c).FillWidth().Grow(1).Center().Padding(16).Children(func() {
				if message == "" {
					ui.Text(c, "正在等待虚拟 Mac 的项目授权窗口…").TextColor(theme.TextMuted)
				} else {
					ui.Text(c, message).TextColor(theme.TextMuted)
				}
			})
			return
		}
		imgW, imgH := ui.ImageSize(bmp)
		ui.Box(c.Key("mac_project_approval_frame")).FillWidth().Grow(1).Basis(0).Bind(&s.box).
			Background(ui.Hex("#111827")).Label("项目授权窗口").Focusable().
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputPointerDown || ev.Button != 0 {
					return false
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.stopped || s.paused || s.clickPending {
					return false
				}
				boxRect := s.box.Bounds(c)
				fit := ComputeAspectFitRect(boxRect.W, boxRect.H, imgW, imgH)
				nx, ny, ok := MapPointNormalized(fit, ev.X, ev.Y)
				if !ok {
					return false
				}
				s.clickPending = true
				go func() {
					s.update(projectApprovalRequest{
						Action: "click", projectApprovalTarget: target, X: &nx, Y: &ny,
					})
					s.mu.Lock()
					s.clickPending = false
					s.mu.Unlock()
				}()
				return true
			}).Children(func() {
			ui.Image(c, bmp).Fit(ui.Contain).Fill()
		})
		if message != "" {
			ui.Text(c, message).Padding(8, 12).TextColor(theme.TextMuted)
		}
	})
}
