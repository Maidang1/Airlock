package views

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
	"github.com/sylvinus/agent-vm/internal/mygoclient/surfaces"
)

type workbenchState struct {
	mu              sync.Mutex
	selectedCLIAcct string
	draftPrompt     string
	dockMode        string // "claude" | "shell" | "browser"
	isolationLabel  string
	loginSurface    *surfaces.MacOSLoginSurface
	showLoginModal  bool
}

func (r *RootView) OpenMaintenanceModal(purpose string) {
	surf := surfaces.NewMacOSLoginSurface(r.Client, "/api/macos/maintenance", purpose, r.Invalidate)
	r.mu.Lock()
	if r.maintModal != nil && r.maintModal.surface != nil {
		r.maintModal.surface.Stop()
	}
	r.maintModal = &macOSMaintenanceModal{purpose: purpose, surface: surf}
	r.mu.Unlock()
	go func() { _ = surf.Open(context.Background()) }()
	r.Invalidate()
}

func (r *RootView) CloseMaintenanceModal() {
	r.mu.Lock()
	m := r.maintModal
	r.maintModal = nil
	r.mu.Unlock()
	if m != nil && m.surface != nil {
		m.surface.Stop()
	}
	r.Invalidate()
}

func (r *RootView) CreateTerminal(kind string) {
	r.CreateTerminalForWorkspace(kind, r.Store.Snapshot().Status.Workspace)
}

func (r *RootView) CreateTerminalForWorkspace(kind, targetWorkspace string) {
	r.createTerminalWithPrompt(kind, targetWorkspace, "")
}

func (r *RootView) createTerminalWithPrompt(kind, targetWorkspace, initialPrompt string) {
	snap := r.Store.Snapshot()
	r.workbench.mu.Lock()
	acctID := r.workbench.selectedCLIAcct
	r.workbench.mu.Unlock()
	go func() {
		create := func(workspace string) {
			r.createTerminal(kind, workspace, acctID, initialPrompt)
		}
		ws := targetWorkspace
		if ws == "" {
			ws = snap.Status.Workspace
		}
		if kind != "claude-login" && ws == "" && snap.Status.GuestSystem != "windows-remote" {
			if len(snap.Status.Projects) > 0 {
				ws = snap.Status.Projects[0]
				r.openProject(projectOpenRequest{Workspace: ws, Activate: true}, create)
				return
			} else if r.Bridge != nil {
				r.pickAndActivateProject(create)
				return
			}
		} else if ws != "" && ws != snap.Status.Workspace {
			r.openProject(projectOpenRequest{Workspace: ws, Activate: true}, create)
			return
		}
		create(ws)
	}()
}

func (r *RootView) createTerminal(kind, workspace, acctID, initialPrompt string) {
	var res core.TerminalSummary
	err := r.Client.PostJSON(context.Background(), "/api/terminals", map[string]string{
		"workspace":         workspace,
		"kind":              kind,
		"claude_account_id": acctID,
	}, &res)
	if err != nil {
		r.PushToast("创建终端失败：" + err.Error())
		return
	}
	if res.ID != "" {
		r.Store.UpsertTerminal(res)
		r.navigateTo(NavTerminal, res.ID)
		if strings.TrimSpace(initialPrompt) != "" {
			go r.deliverPromptToTerminal(res.ID, strings.TrimSpace(initialPrompt))
		}
	}
	r.Store.TriggerRefresh()
}

func (r *RootView) deliverPromptToTerminal(termID, prompt string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sess, err := r.Terminals.GetOrOpen(ctx, termID)
	if err != nil || sess == nil {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && sess.CLIStarting() {
		time.Sleep(150 * time.Millisecond)
	}
	time.Sleep(350 * time.Millisecond)
	_ = sess.SendInput(prompt + "\r")
}

func (r *RootView) submitWorkbenchDock(prompt string) {
	trimmed := strings.TrimSpace(prompt)
	snap := r.Store.Snapshot()
	r.workbench.mu.Lock()
	mode := r.workbench.dockMode
	if mode == "" {
		mode = "claude"
	}
	r.workbench.mu.Unlock()

	if mode == "browser" {
		r.SelectNav(NavBrowser)
		if trimmed != "" {
			target := normalizeBrowserURL(trimmed)
			go r.browserPost("/api/browser/new", map[string]any{"url": target})
		}
		return
	}

	if !snap.Status.Ready {
		go r.postSimple("/api/start", map[string]any{})
		r.PushToast("正在启动隔离环境，就绪后即可开启终端")
		return
	}
	r.createTerminalWithPrompt(mode, snap.Status.Workspace, trimmed)
}

// CloseTerminal removes a terminal session on the controller and updates local view state.
func (r *RootView) CloseTerminal(id string) {
	if id == "" {
		return
	}
	go func() {
		if err := r.Client.DeleteJSON(context.Background(), "/api/terminals/"+id, nil); err != nil {
			r.PushToast("关闭终端失败：" + err.Error())
			r.Store.TriggerRefresh()
			return
		}
		r.mu.Lock()
		if r.activeTermID == id {
			r.activeTermID = ""
		}
		r.mu.Unlock()
		r.Store.RemoveTerminal(id)
		r.Store.TriggerRefresh()
	}()
}

func (r *RootView) renderWorkbench(c *ui.Context, pal Palette, snap core.Snapshot) {
	if c.Shortcut(ui.Cmd, ui.KeyBackslash) {
		r.mu.Lock()
		r.sidebarCollapsed = !r.sidebarCollapsed
		r.mu.Unlock()
	}
	if c.Shortcut(ui.Cmd, ui.KeyComma) {
		r.OpenSettings()
	}
	if snap.Status.Ready {
		if c.Shortcut(ui.Cmd, ui.KeyN) {
			r.CreateTerminal("claude")
		}
		if c.Shortcut(ui.Cmd, ui.KeyT) {
			r.CreateTerminal("shell")
		}
	}

	r.mu.Lock()
	sbWidth := r.sidebarWidth
	collapsed := r.sidebarCollapsed
	activeNav := r.activeNav
	r.mu.Unlock()

	if collapsed {
		r.renderWorkbenchContent(c, pal, snap, activeNav, true)
	} else {
		baseTheme := c.Theme()
		splitTheme := *baseTheme
		splitTheme.Border = ui.Transparent
		splitTheme.Background = pal.ShellBg

		ui.Themed(c, &splitTheme).Background(pal.ShellBg).Fill().Children(func() {
			split := ui.Split(c, &sbWidth,
				func() {
					ui.Themed(c, baseTheme).Background(ui.Transparent).Fill().Children(func() {
						r.renderSidebar(c, pal, snap)
					})
				},
				func() {
					ui.Themed(c, baseTheme).Background(ui.Transparent).Fill().Children(func() {
						r.renderWorkbenchContent(c, pal, snap, activeNav, false)
					})
				},
			).SplitReset(248).Fill()

			if split.Changed() {
				r.mu.Lock()
				r.sidebarWidth = sbWidth
				r.mu.Unlock()
				r.Store.UpdateClientPreferences(func(p *core.ClientPreferences) {
					p.SidebarWidth = sbWidth
				})
			}
		})
	}

	r.renderModals(c, pal, snap)
}

func (r *RootView) renderWorkbenchContent(c *ui.Context, pal Palette, snap core.Snapshot, activeNav string, sidebarCollapsed bool) {
	// Manage macOS guest frame WebSockets only when the browser view is visible.
	wantMacBrowser := snap.Status.Ready && snap.Status.VMRunning && snap.Status.GuestSystem == "macos" && activeNav == NavBrowser
	r.MacBrowser.EnsureRunning(context.Background(), wantMacBrowser)
	r.MacClaude.EnsureRunning(context.Background(), false)

	shellRoot := ui.Column(c).Fill().Background(pal.ShellBg)
	shellRoot.Children(func() {
		r.renderTopToolbar(c, pal, snap, activeNav, sidebarCollapsed)

		sheetLeft := float32(0)
		if sidebarCollapsed {
			sheetLeft = 8
		}
		ui.Box(c).FillWidth().Grow(1).Padding(0, 8, 8, sheetLeft).Children(func() {
			sheet := ui.Column(c).
				Fill().
				Background(pal.SheetBg).
				Border(1, pal.SheetBorder).
				Radius(12).
				Clip()
			if !pal.Dark {
				sheet.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.03))
			} else {
				sheet.Shadow(0, 2, 14, 0, ui.RGBA(0, 0, 0, 0.34))
			}
			sheet.Children(func() {
				if snap.Status.Job.Running || snap.Status.Job.Error != "" || snap.Status.NetworkError != "" || snap.Status.ProjectError != "" {
					r.renderStatusAlerts(c, pal, snap)
				}

				ui.Box(c).FillWidth().Grow(1).Children(func() {
					switch activeNav {
					case NavTerminal, NavClaudeDesktop:
						r.renderTerminalWorkspace(c, pal, snap)
					case NavBrowser:
						r.renderBrowserView(c, pal, snap)
					case NavProxy:
						r.renderProxyView(c, pal, snap)
					case NavSafety:
						r.renderSafetyView(c, pal, snap)
					case NavClaudeAccounts:
						r.renderClaudeAccountsView(c, pal, snap)
					case NavTailscale:
						r.renderTailscaleView(c, pal, snap)
					case NavRemoteHosts:
						r.renderRemoteHostsView(c, pal, snap)
					case NavBrowserMgmt:
						r.renderBrowserMgmtView(c, pal, snap)
					case NavSettings:
						r.renderSettingsView(c, pal, snap)
					}
				})
			})
		})
	})
}

func navTitle(nav string) string {
	switch nav {
	case NavBrowser:
		return "隔离浏览器"
	case NavProxy:
		return "网络代理与节点（Mihomo）"
	case NavSafety:
		return "安全检查与出口"
	case NavClaudeAccounts:
		return "Claude 账号调度"
	case NavTailscale:
		return "Tailscale 私网"
	case NavRemoteHosts:
		return "远程 Cloud SSH"
	case NavBrowserMgmt:
		return "保险箱与文件管理"
	case NavSettings:
		return "通用、资源与诊断"
	default:
		return "项目工作台"
	}
}

func (r *RootView) activeTerminalSummary(snap core.Snapshot) (core.TerminalSummary, bool) {
	r.mu.Lock()
	activeID := r.activeTermID
	r.mu.Unlock()
	if activeID == "" {
		return core.TerminalSummary{}, false
	}
	for _, t := range snap.Terminals {
		if t.ID == activeID {
			return t, true
		}
	}
	return core.TerminalSummary{}, false
}

func compactGateStatusText(snap core.Snapshot) (string, bool) {
	if snap.Status.Ready && snap.Status.VMRunning {
		open := snap.Status.Safety.Gate != nil && snap.Status.Safety.Gate.Mode == "open"
		if open {
			if ip := strings.TrimSpace(snap.Status.Safety.ExitIP); ip != "" {
				return "已放行 · " + ip, true
			}
			return "已放行", true
		}
		return safetyStatusLabel(snap), false
	}
	if snap.Status.Job.Running {
		return "处理中", false
	}
	return "未启动", false
}

func (r *RootView) renderTopToolbar(c *ui.Context, pal Palette, snap core.Snapshot, activeNav string, sidebarCollapsed bool) {
	leftPad := float32(14)
	if sidebarCollapsed {
		bar := c.TitleBar()
		if bar.Left > 0 {
			leftPad = bar.Left + 8
		}
	}

	gateText, gateOpen := compactGateStatusText(snap)
	dotColor := pal.SubtleText
	if snap.Status.Ready && snap.Status.VMRunning {
		if gateOpen {
			dotColor = pal.Success
		} else {
			dotColor = pal.Warning
		}
	} else if snap.Status.Job.Running {
		dotColor = pal.Warning
	}

	ui.Row(c).
		FillWidth().
		Height(44).
		Padding(0, 14, 0, leftPad).
		Justify(ui.SpaceBetween).
		AlignItems(ui.Center).
		DragWindow().
		Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				if sidebarCollapsed {
					if IconButton(c, pal, "tb_expand_sb", IconSidebarToggle, "展开侧边栏 (⌘\\)", false) {
						r.mu.Lock()
						r.sidebarCollapsed = false
						r.mu.Unlock()
					}
					if IconButton(c, pal, "tb_back", IconNavBack, "后退", !r.CanGoBack()) {
						r.GoBack()
					}
					if IconButton(c, pal, "tb_fwd", IconNavForward, "前进", !r.CanGoForward()) {
						r.GoForward()
					}
				}
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if IsSettingsNav(activeNav) {
					if CompactChipButton(c, pal, "tb_settings_done", nil, "完成", false, false) {
						r.CloseSettings()
					}
					return
				}

				gateBtn := ui.ButtonBase(c.Key("tb_gate_status")).
					Height(24).
					Padding(0, 9).
					Radius(999).
					Gap(6).
					AlignItems(ui.Center).
					Label(gateText).
					Tooltip("点击查看出口门控与代理详情")
				if gateBtn.Hovered() {
					gateBtn.Background(pal.HoverBg)
				}
				gateBtn.Children(func() {
					StatusDot(c, dotColor, 6)
					ui.Text(c, gateText).FontSize(11.5).TextColor(pal.Muted).SingleLine()
				})
				gateBtn.Menu(func(m *ui.Menu) {
					m.Item("出口门控：" + safetyStatusLabel(snap)).Disabled(true)
					if snap.Status.Safety.ExitIP != "" {
						m.Item("公网出口 IP：" + snap.Status.Safety.ExitIP).Disabled(true)
					}
					m.Item("UDP / IPv6 默认阻断 · 断网防直连").Disabled(true)
					m.Separator()
					if m.Item("安全检查 ›").Chosen() {
						r.SelectNav(NavSafety)
					}
					if m.Item("节点设置 ›").Chosen() {
						r.SelectNav(NavProxy)
					}
					if m.Item("立即复检外网安全").Disabled(!snap.Status.VMRunning).Chosen() {
						go r.postSimple("/api/safety/check", map[string]any{})
					}
				})

				moreBtn := ui.ButtonBase(c.Key("tb_more_menu")).
					Size(26, 26).
					Center().
					Radius(6).
					Label("更多操作").
					Tooltip("更多操作")
				if moreBtn.Hovered() {
					moreBtn.Background(pal.HoverBg)
				}
				fg := pal.Muted
				if moreBtn.Hovered() {
					fg = pal.Text
				}
				moreBtn.Children(func() {
					ui.Icon(c, IconMoreVertical).FontSize(14).TextColor(fg)
				})
				moreBtn.Menu(func(m *ui.Menu) {
					if snap.Status.GuestSystem == "macos" && snap.Status.VMRunning {
						if m.Item("客机登录画面").Chosen() {
							r.openMacLoginModal()
						}
					}
					if snap.Status.EnvironmentUpdateRequired {
						if m.Item("组件需更新 · 前往设置").Chosen() {
							r.SelectNav(NavSettings)
						}
					}
					if snap.Status.Job.Log != "" {
						lbl := "查看任务日志"
						r.mu.Lock()
						if r.showJobLog {
							lbl = "隐藏任务日志"
						}
						r.mu.Unlock()
						if m.Item(lbl).Chosen() {
							r.mu.Lock()
							r.showJobLog = !r.showJobLog
							r.mu.Unlock()
						}
					}
					if m.Item("刷新状态").Chosen() {
						r.Store.TriggerRefresh()
					}
					m.Separator()
					if m.Item("导出诊断包").Chosen() {
						r.OpenDiagnosticsExport()
					}
				})
			})
		})
}

func (r *RootView) renderStatusAlerts(c *ui.Context, pal Palette, snap core.Snapshot) {
	ui.Column(c).FillWidth().Padding(10, 16, 4, 16).Gap(6).Children(func() {
		if snap.Status.Job.Running {
			ui.Row(c).Background(pal.AccentSoft).Border(1, pal.Accent).Radius(8).Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, snap.Status.Job.Message).FontSize(12).FontWeight(600).TextColor(pal.Accent).Grow(1)
				if sp := snap.Status.Job.SetupProgress; sp != nil && sp.Total > 0 && sp.Received != nil {
					ui.Progress(c, float64(*sp.Received)/float64(sp.Total)).Width(140)
				}
			})
		}
		r.renderActionableErrorBanner(c, pal, snap, "job_err", snap.Status.Job.Error)
		r.renderActionableErrorBanner(c, pal, snap, "net_err", snap.Status.NetworkError)
		ErrorBanner(c, pal, snap.Status.ProjectError)
		r.mu.Lock()
		showLog := r.showJobLog
		r.mu.Unlock()
		if showLog && snap.Status.Job.Log != "" {
			ui.Scroll(c).MaxHeight(160).FillWidth().Background(pal.SubtleBg).Border(1, pal.Border).Radius(8).Padding(10).Children(func() {
				ui.Text(c, snap.Status.Job.Log).FontSize(11).TextColor(pal.Text).Selectable()
			})
		}
	})
}

func (r *RootView) renderActionableErrorBanner(c *ui.Context, pal Palette, snap core.Snapshot, id, msg string) {
	if msg == "" {
		return
	}
	if strings.Contains(msg, "需要重启环境") {
		ui.Row(c).
			FillWidth().
			Background(pal.DangerSoft).
			Border(1, pal.Danger).
			Radius(8).
			Padding(8, 12).
			Gap(10).
			AlignItems(ui.Center).
			Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(pal.Danger).Grow(1).Selectable()
				if CompactChipButton(c, pal, "restart_env_"+id, IconRefresh, "立即重启环境", true, snap.Status.Job.Running) {
					go r.postSimple("/api/proxy/restart", map[string]any{})
				}
			})
		return
	}
	ErrorBanner(c, pal, msg)
}

func (r *RootView) renderTerminalWorkspace(c *ui.Context, pal Palette, snap core.Snapshot) {
	activeTerm, hasActiveTerm := r.activeTerminalSummary(snap)
	if !hasActiveTerm {
		r.mu.Lock()
		if r.activeTermID != "" {
			r.activeTermID = ""
		}
		r.mu.Unlock()
	}

	ui.Column(c).Fill().Background(pal.SheetBg).Gap(0).Children(func() {
		if !snap.Status.Ready || !hasActiveTerm {
			r.renderProjectHome(c, pal, snap)
			return
		}

		projName := "工作区"
		if activeTerm.Workspace != "" {
			projName = filepath.Base(activeTerm.Workspace)
		} else if snap.Status.Workspace != "" {
			projName = filepath.Base(snap.Status.Workspace)
		}
		termTitle := activeTerm.Title
		if termTitle == "" {
			if activeTerm.Kind == "claude" {
				termTitle = "Claude 终端"
			} else {
				termTitle = "CLI"
			}
		}
		kindLabel := "CLI"
		if activeTerm.Kind == "claude" {
			kindLabel = "Claude Code"
		}

		// Compact sheet header inside the floating card
		ui.Row(c).
			FillWidth().
			Height(44).
			Padding(0, 16).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Justify(ui.SpaceBetween).
			AlignItems(ui.Center).
			Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(1).Children(func() {
					ui.Text(c, projName).FontSize(13).TextColor(pal.Muted).SingleLine()
					ui.Text(c, "/").FontSize(13).TextColor(pal.SubtleText).SingleLine()
					ui.Text(c, termTitle).FontSize(13).FontWeight(600).TextColor(pal.Text).SingleLine().Shrink(1)
					ui.Row(c).Background(pal.PillBg).Border(1, pal.PillBorder).Radius(999).Padding(2, 8).Gap(5).AlignItems(ui.Center).Children(func() {
						dot := pal.Success
						stText := "运行中 · " + kindLabel
						if activeTerm.Closed {
							dot = pal.SubtleText
							stText = "已结束"
						}
						StatusDot(c, dot, 6)
						ui.Text(c, stText).FontSize(11).TextColor(pal.Muted).SingleLine()
					})
				})

				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if CompactChipButton(c, pal, "term_upload_file", IconUpload, "传入文件", false, false) {
						go r.uploadFilesToTerminal(activeTerm.ID)
					}
					if CompactChipButton(c, pal, "term_back_home", nil, "工作台概览", false, false) {
						r.SelectProjectHome(snap.Status.Workspace)
					}
					if CompactChipButton(c, pal, "term_close_top", nil, "关闭", false, false) {
						r.CloseTerminal(activeTerm.ID)
					}
				})
			})

		// Active Ghostty Terminal View
		ui.Column(c).FillWidth().Grow(1).Gap(0).Children(func() {
			sess, err := r.Terminals.GetOrOpen(context.Background(), activeTerm.ID)
			if err != nil {
				ui.Box(c).FillWidth().Padding(10, 14).Children(func() {
					ErrorBanner(c, pal, "终端连接失败："+err.Error())
				})
				return
			}
			if sess == nil {
				return
			}
			cliStarting := sess.CLIStarting()
			loginURL := sess.DetectedLoginURL()
			lerr := sess.LastError()
			if cliStarting || loginURL != "" || activeTerm.Closed || lerr != "" {
				ui.Column(c).FillWidth().Padding(8, 14).Gap(8).Children(func() {
					if cliStarting {
						ui.Row(c).Background(pal.AccentSoft).Border(1, pal.Accent).Radius(8).Padding(7, 10).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c)
							ui.Text(c, "Claude CLI 正在启动并载入安全沙盒…").FontSize(12).TextColor(pal.Accent)
						})
					}
					if loginURL != "" {
						ui.Row(c).Background(pal.WarningSoft).Border(1, pal.Warning).Radius(8).Padding(8, 12).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "检测到 Claude 官方登录授权链接，建议在隔离浏览器中打开完成授权").FontSize(12).TextColor(pal.Text).Grow(1)
							if ui.PrimaryButton(c, "在隔离浏览器打开").Clicked() {
								go func(u string) {
									if err := sess.OpenLoginURL(context.Background(), u); err == nil {
										r.SelectNav(NavBrowser)
										r.Store.TriggerRefresh()
									}
								}(loginURL)
							}
							if ui.Button(c, "忽略").Clicked() {
								sess.DismissLoginURL()
							}
						})
					}
					if activeTerm.Closed {
						ui.Row(c).Background(pal.ElevatedBg).Border(1, pal.Border).Radius(8).Padding(8, 12).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "终端会话已结束，可查看输出历史或关闭以释放会话额度").FontSize(12).TextColor(pal.Muted).Grow(1)
							if CompactChipButton(c, pal, "term_close_ended_"+activeTerm.ID, IconClose, "关闭终端", false, false) {
								r.CloseTerminal(activeTerm.ID)
							}
						})
					}
					if lerr != "" {
						ErrorBanner(c, pal, lerr)
					}
				})
			}
			ui.Box(c).FillWidth().Grow(1).Children(func() {
				sess.View(c)
			})
		})
	})
}

func homeQuickPill(c *ui.Context, pal Palette, key, label string, dotColor *ui.Color, icon *ui.SVG, hint string, disabled bool) bool {
	btn := ui.ButtonBase(c.Key(key)).
		Height(30).
		Padding(0, 12).
		Radius(999).
		Gap(6).
		AlignItems(ui.Center).
		Background(pal.PillBg).
		Border(1, pal.PillBorder).
		Disabled(disabled).
		Label(label)
	if !disabled && btn.Hovered() {
		btn.Background(pal.HoverBg)
	}
	fg := pal.Muted
	if btn.Hovered() && !disabled {
		fg = pal.Text
	}
	btn.Children(func() {
		if dotColor != nil {
			StatusDot(c, *dotColor, 6)
		} else if icon != nil {
			ui.Icon(c, icon).FontSize(12.5).TextColor(pal.SubtleText)
		}
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
		if hint != "" {
			ui.Text(c, hint).FontSize(11).TextColor(pal.SubtleText).SingleLine()
		}
	})
	return btn.Clicked()
}

func formatGuestDisplayLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "linux":
		return "Linux"
	case "macos":
		return "macOS"
	case "windows-remote":
		return "Windows"
	default:
		return raw
	}
}

func (r *RootView) renderProjectHome(c *ui.Context, pal Palette, snap core.Snapshot) {
	ws := snap.Status.Workspace
	projName := "未选择项目"
	pathLabel := "尚未选择项目目录"
	if ws != "" {
		projName = filepath.Base(ws)
		pathLabel = ws
	}

	guestLabel := formatGuestDisplayLabel(snap.Status.GuestSystem)
	connName := "本机"
	if snap.Context.Mode == "remote" {
		if snap.Context.Name != "" {
			connName = snap.Context.Name
		} else {
			connName = "远程主机"
		}
	}
	vmRunning := snap.Status.Ready && snap.Status.VMRunning
	gateSummary, gateOpen := compactGateStatusText(snap)
	safetyDot := pal.SubtleText
	if vmRunning {
		if gateOpen {
			safetyDot = pal.Success
		} else {
			safetyDot = pal.Warning
		}
	} else if snap.Status.Job.Running {
		safetyDot = pal.Warning
	}

	// Build unique project list for tray switcher
	var projects []string
	seenProj := map[string]bool{}
	for _, p := range snap.Status.Projects {
		if p != "" && !seenProj[p] {
			seenProj[p] = true
			projects = append(projects, p)
		}
	}
	if ws != "" && !seenProj[ws] {
		projects = append([]string{ws}, projects...)
	}

	// Find an active/recent open terminal in current workspace for quick resume pill
	var resumeTerm *core.TerminalSummary
	for i := range snap.Terminals {
		t := &snap.Terminals[i]
		if !t.Closed && (ws == "" || t.Workspace == ws || t.Workspace == "") {
			resumeTerm = t
			break
		}
	}

	r.workbench.mu.Lock()
	selAcct := r.workbench.selectedCLIAcct
	draft := r.workbench.draftPrompt
	mode := r.workbench.dockMode
	if mode == "" {
		mode = "claude"
	}
	isoLabel := r.workbench.isolationLabel
	if isoLabel == "" {
		isoLabel = "默认隔离"
	}
	r.workbench.mu.Unlock()
	origDraft := draft

	ui.Column(c).Fill().Background(pal.SheetBg).Gap(0).Children(func() {
		// 1. Airy Centered Hero (Image 2 signature calm aesthetic)
		ui.Column(c).FillWidth().Grow(1).Center().Padding(20, 32, 12, 32).Gap(0).Children(func() {
			emblem := IconAirlockEmblemLight
			if pal.Dark {
				emblem = IconAirlockEmblemDark
			}
			ui.Image(c, emblem).Size(56, 56)

			heroTitle := "欢迎回来，当前工作区 " + projName
			if ws == "" {
				heroTitle = "欢迎使用 Airlock 隔离工作台"
			}
			ui.Box(c).Margin(14, 0, 0, 0).Children(func() {
				ui.Text(c, heroTitle).FontSize(22).FontWeight(500).TextColor(pal.Text)
			})

			subtitle := fmt.Sprintf("%s %s 隔离沙盒尚未启动 · 启动环境后即可安全运行 Claude Code", connName, guestLabel)
			if vmRunning {
				subtitle = fmt.Sprintf("%s %s 隔离沙盒运行中 · 宿主机未授权目录完全不可见", connName, guestLabel)
			} else if snap.Status.Job.Running {
				msg := snap.Status.Job.Message
				if msg == "" {
					msg = "正在准备隔离沙盒环境…"
				}
				subtitle = fmt.Sprintf("%s %s · %s", connName, guestLabel, msg)
			}
			ui.Box(c).Margin(6, 0, 0, 0).Children(func() {
				ui.Text(c, subtitle).FontSize(13).TextColor(pal.Muted)
			})

			// Minimalist Quick-Access Pill Row
			ui.Row(c).Margin(20, 0, 0, 0).Gap(8).Wrap().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				if !snap.Status.VMRunning {
					if snap.Status.CanRestore {
						if homeQuickPill(c, pal, "pill_restore", "恢复备份", nil, IconRefresh, "", snap.Status.Job.Running) {
							go r.postSimple("/api/restore", nil)
						}
					}
					if homeQuickPill(c, pal, "pill_start", "启动环境", nil, IconPlay, "", snap.Status.Job.Running) {
						go r.postSimple("/api/start", map[string]any{})
					}
				}
				if resumeTerm != nil {
					tTitle := resumeTerm.Title
					if tTitle == "" {
						tTitle = "终端"
					}
					green := pal.Success
					if homeQuickPill(c, pal, "pill_resume_"+resumeTerm.ID, "继续 "+tTitle, &green, nil, "", false) {
						r.navigateTo(NavTerminal, resumeTerm.ID)
					}
				}
				if homeQuickPill(c, pal, "pill_new_cli", "新建 CLI", nil, IconTerminal, "⌘T", snap.Status.Job.Running) {
					if !snap.Status.Ready {
						go r.postSimple("/api/start", map[string]any{})
					} else {
						r.CreateTerminal("shell")
					}
				}
				browserLbl := "隔离浏览器"
				if len(snap.BrowserTabs.Tabs) > 0 {
					browserLbl = fmt.Sprintf("隔离浏览器 (%d)", len(snap.BrowserTabs.Tabs))
				}
				if homeQuickPill(c, pal, "pill_browser", browserLbl, nil, IconBrowser, "", false) {
					r.SelectNav(NavBrowser)
				}
				if homeQuickPill(c, pal, "pill_safety", "安全检查", nil, IconShield, "", false) {
					r.SelectNav(NavSafety)
				}
				if ws == "" {
					if homeQuickPill(c, pal, "pill_pick_proj", "切换或添加目录 ›", nil, IconFolderPlus, "", false) {
						go r.pickAndOpenProject()
					}
				}
			})
		})

		// 2. Bottom Two-Layer Floating Dock (1:1 match to approved design & cropped mockup)
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(0, 24, 24, 24).Children(func() {
			ui.Column(c).
				MaxWidth(740).
				FillWidth().
				Background(pal.TrayBg).
				Border(1, pal.TrayBorder).
				Radius(18).
				Padding(6).
				Gap(0).
				Children(func() {
					// Outer Tray Header Row
					ui.Row(c).
						FillWidth().
						Padding(4, 10, 7, 10).
						Justify(ui.SpaceBetween).
						AlignItems(ui.Center).
						Gap(12).
						Children(func() {
							ui.Row(c).Gap(14).AlignItems(ui.Center).Shrink(1).Children(func() {
								// Project switcher trigger
								projBtn := ui.ButtonBase(c.Key("dock_proj_btn")).
									Height(22).
									Padding(0, 5).
									Radius(6).
									Gap(5).
									AlignItems(ui.Center).
									Label(projName)
								if projBtn.Hovered() {
									projBtn.Background(pal.HoverBg)
								}
								projBtn.Children(func() {
									ui.Icon(c, IconFolder).FontSize(13).TextColor(pal.Muted)
									ui.Text(c, projName).FontSize(12).TextColor(pal.Muted).SingleLine().Shrink(1)
									ui.Icon(c, IconChevronDown).FontSize(11).TextColor(pal.SubtleText)
								})
								projBtn.Menu(func(m *ui.Menu) {
									m.Item(pathLabel).Disabled(true)
									if len(projects) > 0 {
										m.Separator()
										for _, p := range projects {
											proj := p
											if m.Item(filepath.Base(proj)).Checked(proj == ws).Chosen() {
												r.SelectProjectHome(proj)
											}
										}
									}
									m.Separator()
									if m.Item("切换或添加目录 ›").Chosen() {
										go r.pickAndOpenProject()
									}
								})

								// Exit gate trigger
								gateBtn := ui.ButtonBase(c.Key("dock_gate_btn")).
									Height(22).
									Padding(0, 5).
									Radius(6).
									Gap(5).
									AlignItems(ui.Center).
									Label(gateSummary)
								if gateBtn.Hovered() {
									gateBtn.Background(pal.HoverBg)
								}
								gateBtn.Children(func() {
									ui.Icon(c, IconShield).FontSize(13).TextColor(pal.Muted)
									StatusDot(c, safetyDot, 6)
									ui.Text(c, gateSummary).FontSize(12).TextColor(pal.Muted).SingleLine().Shrink(1)
									ui.Icon(c, IconChevronDown).FontSize(11).TextColor(pal.SubtleText)
								})
								gateBtn.Menu(func(m *ui.Menu) {
									m.Item("出口状态：" + safetyStatusLabel(snap)).Disabled(true)
									m.Item("客机公网 UDP / IPv6 默认阻断").Disabled(true)
									m.Separator()
									if m.Item("安全检查 ›").Chosen() {
										r.SelectNav(NavSafety)
									}
									if m.Item("节点设置 ›").Chosen() {
										r.SelectNav(NavProxy)
									}
								})
							})

							specParts := []string{connName + " " + guestLabel}
							if snap.Resources.CPUs > 0 && snap.Resources.MemoryGiB > 0 {
								specParts = append(specParts, fmt.Sprintf("%dC %dG", snap.Resources.CPUs, snap.Resources.MemoryGiB))
							}
							ui.Text(c, strings.Join(specParts, " · ")).
								FontSize(11.5).
								TextColor(pal.SubtleText).
								SingleLine()
						})

					// Inner Elevated Composer Card
					innerCard := ui.Column(c).
						FillWidth().
						Background(pal.ComposerBg).
						Border(1, pal.ComposerBorder).
						Radius(13).
						Padding(13, 14, 10, 14).
						Gap(10)
					if !pal.Dark {
						innerCard.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.04))
					} else {
						innerCard.Shadow(0, 3, 14, 0, ui.RGBA(0, 0, 0, 0.28))
					}

					innerCard.Children(func() {
						placeholder := "输入任务直接启动 Claude Code，或按 ⌘N / ⌘T 快速打开隔离终端…"
						if mode == "shell" {
							placeholder = "输入命令行任务直接启动 CLI，或留空点击右侧按钮开启终端…"
						} else if mode == "browser" {
							placeholder = "输入网址或搜索词，在隔离浏览器中打开…"
						}
						inp := ui.TextAreaBase(c.Key("dock_prompt"), &draft).
							FillWidth().
							Lines(1, 4).
							FontSize(13.5).
							TextColor(pal.Text).
							PlaceholderColor(pal.SubtleText).
							Placeholder(placeholder).
							Label("输入任务提示词")

						inp.OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter || k.Mods != 0 {
								return false
							}
							txt := k.Text()
							k.SetText("")
							r.workbench.mu.Lock()
							r.workbench.draftPrompt = ""
							r.workbench.mu.Unlock()
							r.submitWorkbenchDock(txt)
							return true
						})

						if draft != origDraft {
							r.workbench.mu.Lock()
							r.workbench.draftPrompt = draft
							r.workbench.mu.Unlock()
						}

						// Inner Composer Bottom Control Bar
						ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(1).Children(func() {
								plusBtn := ui.ButtonBase(c.Key("dock_plus_btn")).
									Size(28, 28).
									Center().
									Radius(7).
									Label("快捷操作").
									Tooltip("添加项目或新建会话")
								if plusBtn.Hovered() {
									plusBtn.Background(pal.HoverBg)
								}
								plusBtn.Children(func() {
									ui.Icon(c, IconPlus).FontSize(14).TextColor(pal.Muted)
								})
								plusBtn.Menu(func(m *ui.Menu) {
									if m.Item("添加宿主机项目目录…").Chosen() {
										go r.pickAndOpenProject()
									}
									m.Separator()
									if m.Item("新建 Claude 终端 (⌘N)").Disabled(!snap.Status.Ready).Chosen() {
										r.CreateTerminal("claude")
									}
									if m.Item("新建 CLI (⌘T)").Disabled(!snap.Status.Ready).Chosen() {
										r.CreateTerminal("shell")
									}
									if m.Item("打开隔离浏览器").Chosen() {
										r.SelectNav(NavBrowser)
									}
								})

								modeLabel := "Claude Code"
								modeIcon := IconSparkles
								switch mode {
								case "shell":
									modeLabel = "系统命令行"
									modeIcon = IconTerminal
								case "browser":
									modeLabel = "隔离浏览器"
									modeIcon = IconBrowser
								}
								modeBtn := ui.ButtonBase(c.Key("dock_mode_btn")).
									Height(28).
									Padding(0, 8).
									Radius(7).
									Gap(5).
									AlignItems(ui.Center).
									Label(modeLabel)
								if modeBtn.Hovered() {
									modeBtn.Background(pal.HoverBg)
								}
								modeBtn.Children(func() {
									ui.Icon(c, modeIcon).FontSize(13.5).TextColor(pal.Muted)
									ui.Text(c, modeLabel).FontSize(12.5).FontWeight(500).TextColor(pal.Text).SingleLine()
									ui.Icon(c, IconChevronDown).FontSize(11).TextColor(pal.SubtleText)
								})
								modeBtn.Menu(func(m *ui.Menu) {
									if m.Item("Claude Code · ⌘N").Checked(mode == "claude").Chosen() {
										r.workbench.mu.Lock()
										r.workbench.dockMode = "claude"
										r.workbench.mu.Unlock()
									}
									if m.Item("系统命令行 · ⌘T").Checked(mode == "shell").Chosen() {
										r.workbench.mu.Lock()
										r.workbench.dockMode = "shell"
										r.workbench.mu.Unlock()
									}
									if m.Item("隔离浏览器").Checked(mode == "browser").Chosen() {
										r.workbench.mu.Lock()
										r.workbench.dockMode = "browser"
										r.workbench.mu.Unlock()
									}
								})

								acctLabel := "自动调度账号"
								for _, a := range snap.ClaudePanel.Accounts {
									if a.ID == selAcct {
										acctLabel = a.Label
									}
								}
								acctBtn := ui.ButtonBase(c.Key("dock_acct_btn")).
									Height(28).
									Padding(0, 8).
									Radius(7).
									Gap(5).
									AlignItems(ui.Center).
									Label(acctLabel)
								if acctBtn.Hovered() {
									acctBtn.Background(pal.HoverBg)
								}
								acctBtn.Children(func() {
									ui.Text(c, acctLabel).FontSize(12).TextColor(pal.Muted).SingleLine()
									ui.Icon(c, IconChevronDown).FontSize(11).TextColor(pal.SubtleText)
								})
								acctBtn.Menu(func(m *ui.Menu) {
									if m.Item("自动调度 / 默认账号").Checked(selAcct == "").Chosen() {
										r.workbench.mu.Lock()
										r.workbench.selectedCLIAcct = ""
										r.workbench.mu.Unlock()
									}
									for _, a := range snap.ClaudePanel.Accounts {
										acct := a
										if m.Item(acct.Label).Checked(selAcct == acct.ID).Chosen() {
											r.workbench.mu.Lock()
											r.workbench.selectedCLIAcct = acct.ID
											r.workbench.mu.Unlock()
										}
									}
									m.Separator()
									if m.Item("管理 Claude 账号 ›").Chosen() {
										r.SelectNav(NavClaudeAccounts)
									}
								})
							})

							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								isoBtn := ui.ButtonBase(c.Key("dock_iso_btn")).
									Height(28).
									Padding(0, 8).
									Radius(7).
									Gap(5).
									AlignItems(ui.Center).
									Label(isoLabel)
								if isoBtn.Hovered() {
									isoBtn.Background(pal.HoverBg)
								}
								isoBtn.Children(func() {
									ui.Icon(c, IconLock).FontSize(12.5).TextColor(pal.Muted)
									ui.Text(c, isoLabel).FontSize(12).TextColor(pal.Muted).SingleLine()
									ui.Icon(c, IconChevronDown).FontSize(11).TextColor(pal.SubtleText)
								})
								isoBtn.Menu(func(m *ui.Menu) {
									if m.Item("默认隔离（仅挂载已授权项目）").Checked(isoLabel == "默认隔离").Chosen() {
										r.workbench.mu.Lock()
										r.workbench.isolationLabel = "默认隔离"
										r.workbench.mu.Unlock()
									}
									if m.Item("宿主机其余目录完全不可见").Disabled(true) != nil {
									}
									m.Separator()
									if m.Item("查看安全检查与隔离边界 ›").Chosen() {
										r.SelectNav(NavSafety)
									}
									if m.Item("切换或添加目录 ›").Chosen() {
										go r.pickAndOpenProject()
									}
								})

								if IconButton(c, pal, "dock_quick_cli", IconTerminal, "新建 CLI (⌘T)", snap.Status.Job.Running) {
									if !snap.Status.Ready {
										go r.postSimple("/api/start", map[string]any{})
									} else {
										r.CreateTerminal("shell")
									}
								}

								launchBtn := ui.ButtonBase(c.Key("dock_launch_btn")).
									Size(32, 32).
									Radius(16).
									Center().
									Background(pal.LaunchBg).
									Disabled(snap.Status.Job.Running).
									Label("启动会话").
									Tooltip("启动会话")
								launchBtn.Children(func() {
									ui.Icon(c, IconArrowUp).FontSize(14).TextColor(pal.LaunchFg)
								})
								if launchBtn.Clicked() {
									r.workbench.mu.Lock()
									txt := r.workbench.draftPrompt
									r.workbench.draftPrompt = ""
									r.workbench.mu.Unlock()
									r.submitWorkbenchDock(txt)
								}
							})
						})
					})
				})
		})
	})
}

func (r *RootView) uploadFilesToTerminal(termID string) {
	if r.Bridge == nil {
		return
	}
	paths, err := r.Bridge.OpenDialog(core.NativeDialogOptions{
		Title:    "选择要传入当前终端的文件",
		Multiple: true,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	args := append([]string{"terminal", termID}, paths...)
	res, err := r.Client.RunFileCommand(context.Background(), "upload-files", args...)
	if err != nil {
		r.PushToast("上传文件失败：" + err.Error())
		return
	}
	r.PushToast("文件已上传到隔离环境附件目录")
	_ = res
}

func (r *RootView) openMacLoginModal() {
	surf := surfaces.NewMacOSLoginSurface(r.Client, "/api/macos/login", "", r.Invalidate)
	r.workbench.mu.Lock()
	if r.workbench.loginSurface != nil {
		r.workbench.loginSurface.Stop()
	}
	r.workbench.loginSurface = surf
	r.workbench.showLoginModal = true
	r.workbench.mu.Unlock()
	go func() { _ = surf.Open(context.Background()) }()
	r.Invalidate()
}

func (r *RootView) renderModals(c *ui.Context, pal Palette, _ core.Snapshot) {
	r.workbench.mu.Lock()
	showLogin := r.workbench.showLoginModal
	loginSurf := r.workbench.loginSurface
	r.workbench.mu.Unlock()

	if showLogin {
		if ui.Modal(c, &showLogin, func() {
			ui.Column(c).Width(760).Background(pal.CardBg).Border(1, pal.Border).Radius(12).Padding(16).Gap(10).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "macOS 客机登录控制台").FontSize(15).FontWeight(600).TextColor(pal.Text)
					ui.Row(c).Gap(8).Children(func() {
						if loginSurf != nil {
							if ui.Button(c, "填入密码").Clicked() {
								go func() { _ = loginSurf.FillPassword(context.Background()) }()
							}
						}
						if ui.Button(c, "关闭").Clicked() {
							r.workbench.mu.Lock()
							r.workbench.showLoginModal = false
							if r.workbench.loginSurface != nil {
								r.workbench.loginSurface.Stop()
								r.workbench.loginSurface = nil
							}
							r.workbench.mu.Unlock()
						}
					})
				})
				if loginSurf != nil {
					ui.Box(c).FillWidth().Height(460).Radius(8).Border(1, pal.Border).Children(func() {
						loginSurf.View(c)
					})
				}
			})
		}).Dismissed() {
			r.workbench.mu.Lock()
			r.workbench.showLoginModal = false
			if r.workbench.loginSurface != nil {
				r.workbench.loginSurface.Stop()
				r.workbench.loginSurface = nil
			}
			r.workbench.mu.Unlock()
		}
	}

	r.mu.Lock()
	mm := r.maintModal
	r.mu.Unlock()
	if mm != nil {
		open := true
		if ui.Modal(c, &open, func() {
			ui.Column(c).Width(780).Background(pal.CardBg).Border(1, pal.Border).Radius(12).Padding(16).Gap(10).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "macOS 客机系统维护："+mm.purpose).FontSize(15).FontWeight(600).TextColor(pal.Text)
					ui.Row(c).Gap(8).Children(func() {
						if mm.surface != nil {
							if ui.Button(c, "填入密码").Clicked() {
								go func() { _ = mm.surface.FillPassword(context.Background()) }()
							}
						}
						if ui.Button(c, "完成并关闭").Clicked() {
							r.CloseMaintenanceModal()
						}
					})
				})
				if mm.surface != nil {
					ui.Box(c).FillWidth().Height(480).Radius(8).Border(1, pal.Border).Children(func() {
						mm.surface.View(c)
					})
				}
			})
		}).Dismissed() {
			r.CloseMaintenanceModal()
		}
	}
	r.renderProjectApprovalModal(c, pal)
}
