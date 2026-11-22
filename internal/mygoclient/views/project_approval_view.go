package views

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
	"github.com/sylvinus/agent-vm/internal/mygoclient/surfaces"
)

const projectOpenPath = "/api/projects/open"

type projectOpenRequest struct {
	Workspace string `json:"workspace"`
	Add       bool   `json:"add"`
	Activate  bool   `json:"activate"`
}

type macOSProjectApprovalModal struct {
	request      projectOpenRequest
	workspace    string
	grant        string
	surface      *surfaces.MacOSProjectApprovalSurface
	verifying    bool
	canceling    bool
	errMsg       string
	afterApprove func(string)
}

func (r *RootView) openProject(req projectOpenRequest, afterApprove func(string)) {
	r.projectOpenMu.Lock()
	r.mu.Lock()
	pending := r.projectApproval != nil
	r.mu.Unlock()
	if pending {
		r.projectOpenMu.Unlock()
		return
	}

	var resp core.ProjectOpenResponse
	err := r.Client.PostJSON(context.Background(), projectOpenPath, req, &resp)
	if err == nil && resp.Approval != "" {
		r.mu.Lock()
		m := &macOSProjectApprovalModal{request: req, afterApprove: afterApprove}
		r.projectApproval = m
		r.setProjectGrantLocked(m, resp)
		r.mu.Unlock()
	}
	r.projectOpenMu.Unlock()

	switch {
	case err != nil:
		r.PushToast(err.Error())
	case resp.Approval != "":
		if r.Invalidate != nil {
			r.Invalidate()
		}
	default:
		r.finishProjectOpen(req, resp, afterApprove)
	}
}

func (r *RootView) setProjectGrantLocked(m *macOSProjectApprovalModal, resp core.ProjectOpenResponse) {
	if m.surface != nil {
		m.surface.Stop()
	}
	m.workspace, m.grant = resp.Workspace, resp.Approval
	var surface *surfaces.MacOSProjectApprovalSurface
	surface = surfaces.NewMacOSProjectApprovalSurface(r.Client, m.workspace, m.grant, r.Invalidate,
		func() { r.verifyProjectApproval(m, surface) },
		func(reason string) { r.endProjectApproval(m, surface, reason) },
	)
	m.surface = surface
	if !m.canceling {
		surface.Start()
	}
}

func (r *RootView) finishProjectOpen(req projectOpenRequest, resp core.ProjectOpenResponse, afterApprove func(string)) {
	r.Store.TriggerRefresh()
	if afterApprove != nil {
		workspace := resp.Workspace
		if workspace == "" {
			workspace = req.Workspace
		}
		afterApprove(workspace)
	}
}

func (r *RootView) verifyProjectApproval(m *macOSProjectApprovalModal, surface *surfaces.MacOSProjectApprovalSurface) {
	r.mu.Lock()
	if r.projectApproval != m || m.surface != surface || m.verifying || m.canceling {
		r.mu.Unlock()
		return
	}
	m.verifying = true
	m.errMsg = ""
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}

	go func() {
		r.projectOpenMu.Lock()
		surface.Pause()
		r.mu.Lock()
		active := r.projectApproval == m && !m.canceling
		r.mu.Unlock()
		if !active {
			r.projectOpenMu.Unlock()
			return
		}

		resp, err := r.retryProjectOpen(m.request)
		r.mu.Lock()
		m.verifying = false
		complete := err == nil && resp.Approval == ""
		switch {
		case err != nil:
			m.errMsg = err.Error()
		case complete:
			surface.Stop()
			if !m.canceling {
				r.projectApproval = nil
			}
		case resp.Workspace != m.workspace || resp.Approval != m.grant:
			r.setProjectGrantLocked(m, resp)
		default:
			m.errMsg = "仍在等待授权，请点击虚拟 Mac 授权窗口中的「Use Project」。"
		}
		if !complete && !m.canceling && m.surface == surface {
			surface.Resume()
		}
		canceled := m.canceling
		r.mu.Unlock()
		r.projectOpenMu.Unlock()

		if complete && !canceled {
			r.PushToast("项目目录已授权")
			r.finishProjectOpen(m.request, resp, m.afterApprove)
		} else if r.Invalidate != nil {
			r.Invalidate()
		}
	}()
}

func (r *RootView) retryProjectOpen(req projectOpenRequest) (core.ProjectOpenResponse, error) {
	// A group can require approval for several member folders. Retry the
	// original project open even when the grant points at a different member.
	for attempt := 0; ; attempt++ {
		var resp core.ProjectOpenResponse
		err := r.Client.PostJSON(context.Background(), projectOpenPath, req, &resp)
		var httpErr *core.HTTPError
		if attempt == 3 || !errors.As(err, &httpErr) ||
			httpErr.StatusCode != http.StatusConflict || httpErr.Recovery != "project-operation-busy" {
			return resp, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (r *RootView) endProjectApproval(m *macOSProjectApprovalModal, surface *surfaces.MacOSProjectApprovalSurface, reason string) {
	r.projectOpenMu.Lock()
	r.mu.Lock()
	current := r.projectApproval == m && m.surface == surface && !m.canceling
	if current {
		r.projectApproval = nil
	}
	r.mu.Unlock()
	r.projectOpenMu.Unlock()
	if current {
		r.PushToast(reason)
		r.Store.TriggerRefresh()
	}
}

func (r *RootView) cancelProjectApproval(m *macOSProjectApprovalModal) {
	r.mu.Lock()
	if r.projectApproval != m || m.canceling {
		r.mu.Unlock()
		return
	}
	m.canceling = true
	m.surface.Stop()
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}

	go func() {
		r.projectOpenMu.Lock()
		// Verification may have returned a replacement grant before releasing the lock.
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		err := m.surface.Cancel(ctx)
		cancel()
		r.mu.Lock()
		r.projectApproval = nil
		r.mu.Unlock()
		r.projectOpenMu.Unlock()

		if err != nil {
			r.PushToast("取消项目授权失败：" + err.Error())
		}
		r.Store.TriggerRefresh()
	}()
}

func (r *RootView) renderProjectApprovalModal(c *ui.Context, pal Palette) {
	r.mu.Lock()
	m := r.projectApproval
	if m == nil || m.canceling {
		r.mu.Unlock()
		return
	}
	workspace, surface, verifying, errMsg := m.workspace, m.surface, m.verifying, m.errMsg
	r.mu.Unlock()

	open := true
	if ui.Modal(c.Key("mac_project_approval"), &open, func() {
		ui.Column(c).Width(760).Background(pal.CardBg).Border(1, pal.Border).Radius(12).Padding(16).Gap(10).Children(func() {
			ui.Text(c, "允许虚拟 Mac 访问项目目录").FontSize(15).Bold().TextColor(pal.Text)
			ui.Text(c, workspace).FontSize(12).TextColor(pal.Muted).SingleLine()
			ui.Text(c, "请在虚拟 Mac 的授权窗口中点击「Use Project」。").FontSize(12).TextColor(pal.Muted)
			ui.Box(c).FillWidth().Height(460).Radius(8).Border(1, pal.Border).Children(func() {
				surface.View(c)
			})
			if errMsg != "" {
				ui.Text(c, errMsg).FontSize(12).TextColor(pal.Danger)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				label := "验证授权"
				if verifying {
					label = "正在验证…"
				}
				if ui.Button(c, label).Disabled(verifying).Clicked() {
					r.verifyProjectApproval(m, surface)
				}
				if ui.Button(c, "取消").Clicked() {
					r.cancelProjectApproval(m)
				}
			})
		})
	}).Dismissed() {
		r.cancelProjectApproval(m)
	}
}
