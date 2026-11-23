package views

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
	"github.com/sylvinus/agent-vm/internal/mygoclient/surfaces"
)

type guestOptionsView struct {
	HostMatchOnly bool   `json:"host_match_only"`
	Reselect      bool   `json:"reselect"`
	System        string `json:"system"`
	Available     bool   `json:"available"`
	Reason        string `json:"reason"`
	Fresh         bool   `json:"fresh"`
	Activate      bool   `json:"activate"`
	Pending       *struct {
		System string `json:"system"`
		ID     string `json:"id"`
	} `json:"pending"`
}

type macSetupPermView struct {
	Screen                 bool   `json:"screen"`
	Input                  bool   `json:"input"`
	Projects               bool   `json:"projects"`
	ProjectInstallRequired bool   `json:"project_install_required"`
	ProjectsError          string `json:"projects_error"`
	Sharing                bool   `json:"sharing"`
	SharingSummary         string `json:"sharing_summary"`
	ManagedCredential      bool   `json:"managed_credential"`
}

type onboardingState struct {
	mu                 sync.Mutex
	guestOpts          *guestOptionsView
	selectedOS         string
	mediaURL           string
	mediaSHA256        string
	editorTerms        bool
	busy               bool
	errMsg             string
	macErrMsg          string
	notice             string
	macPerms           *macSetupPermView
	setupSurface       *surfaces.MacOSLoginSurface
	loadedOpts         bool
	lastSetupOpenAt    time.Time
	lastPermsRefreshAt time.Time
	permsRefreshing    bool
}

func (r *RootView) ensureOnboardingData(snap core.Snapshot) {
	st := &r.onboarding
	now := time.Now()
	var openSurf *surfaces.MacOSLoginSurface
	var stopSurf *surfaces.MacOSLoginSurface
	var needPerms bool

	st.mu.Lock()
	needOpts := !st.loadedOpts
	if needOpts {
		st.loadedOpts = true
	}
	if !snap.Account.InitialMacSetup {
		if st.setupSurface != nil {
			stopSurf = st.setupSurface
			st.setupSurface = nil
		}
		st.macPerms = nil
		st.macErrMsg = ""
		st.lastSetupOpenAt = time.Time{}
		st.lastPermsRefreshAt = time.Time{}
	} else {
		if st.setupSurface == nil {
			st.setupSurface = surfaces.NewMacOSLoginSurface(r.Client, "/api/macos/first-setup", "", r.Invalidate)
		}
		if !snap.Status.VMRunning {
			if st.setupSurface.IsActive() || st.setupSurface.HasFrame() {
				stopSurf = st.setupSurface
			}
			st.macPerms = nil
			st.lastSetupOpenAt = time.Time{}
			st.lastPermsRefreshAt = time.Time{}
		} else {
			if !st.setupSurface.IsActive() && (st.lastSetupOpenAt.IsZero() || now.Sub(st.lastSetupOpenAt) >= 2*time.Second) {
				st.lastSetupOpenAt = now
				openSurf = st.setupSurface
			}
			permInterval := 8 * time.Second
			if st.macPerms == nil {
				permInterval = 3 * time.Second
			}
			if !st.permsRefreshing && (st.lastPermsRefreshAt.IsZero() || now.Sub(st.lastPermsRefreshAt) >= permInterval) {
				st.permsRefreshing = true
				st.lastPermsRefreshAt = now
				needPerms = true
			}
		}
	}
	st.mu.Unlock()

	if stopSurf != nil {
		stopSurf.Stop()
	}
	if openSurf != nil {
		go func(surf *surfaces.MacOSLoginSurface) {
			_ = surf.Open(context.Background())
		}(openSurf)
	}
	if needOpts {
		go r.refreshOnboardingOptions()
	}
	if needPerms {
		go r.refreshMacSetupPermissions()
	}
}

func (r *RootView) refreshMacSetupPermissions() {
	var perm macSetupPermView
	err := r.Client.PostJSON(context.Background(), "/api/macos/first-setup", map[string]string{"action": "permissions"}, &perm)
	st := &r.onboarding
	st.mu.Lock()
	st.permsRefreshing = false
	if err == nil {
		st.macPerms = &perm
		if perm.Projects {
			st.macErrMsg = ""
		}
	}
	st.mu.Unlock()
	r.Invalidate()
}

func (r *RootView) reconnectMacSetupSurface() {
	st := &r.onboarding
	st.mu.Lock()
	surf := st.setupSurface
	if surf == nil {
		surf = surfaces.NewMacOSLoginSurface(r.Client, "/api/macos/first-setup", "", r.Invalidate)
		st.setupSurface = surf
	}
	st.macErrMsg = ""
	st.lastSetupOpenAt = time.Now()
	st.mu.Unlock()

	go func() {
		if err := surf.Open(context.Background()); err != nil {
			st := &r.onboarding
			st.mu.Lock()
			st.macErrMsg = err.Error()
			st.mu.Unlock()
			r.Invalidate()
			return
		}
		r.refreshMacSetupPermissions()
	}()
}

func (r *RootView) refreshOnboardingOptions() {
	var opts guestOptionsView
	if err := r.Client.GetJSON(context.Background(), "/api/environment/guest-systems", &opts); err == nil {
		st := &r.onboarding
		st.mu.Lock()
		st.guestOpts = &opts
		if st.selectedOS == "" {
			if opts.Pending != nil && opts.Pending.System != "" {
				st.selectedOS = opts.Pending.System
			} else if opts.System != "" && opts.Available {
				st.selectedOS = opts.System
			}
		}
		st.mu.Unlock()
		r.Invalidate()
	}
	snap := r.Store.Snapshot()
	if snap.Account.InitialMacSetup && snap.Status.VMRunning {
		r.refreshMacSetupPermissions()
		st := &r.onboarding
		st.mu.Lock()
		surf := st.setupSurface
		if surf == nil {
			surf = surfaces.NewMacOSLoginSurface(r.Client, "/api/macos/first-setup", "", r.Invalidate)
			st.setupSurface = surf
		}
		needOpen := !surf.IsActive()
		if needOpen {
			st.lastSetupOpenAt = time.Now()
		}
		st.mu.Unlock()
		if needOpen {
			_ = surf.Open(context.Background())
		}
	}
}

func (r *RootView) renderOnboarding(c *ui.Context, pal Palette, snap core.Snapshot) {
	r.ensureOnboardingData(snap)
	st := &r.onboarding
	st.mu.Lock()
	opts := st.guestOpts
	busy := st.busy
	errMsg := st.errMsg
	macErrMsg := st.macErrMsg
	notice := st.notice
	perms := st.macPerms
	surf := st.setupSurface
	st.mu.Unlock()

	PageScroll(c, pal, 940, 16, func() {
		ui.Column(c).Gap(12).FillWidth().Children(func() {
			TitleBarClearance(c)
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				SectionHeading(c, pal, "初始化 Airlock 隔离工作环境", "按向导完成客机部署、网络代理与安全验证后即可使用")
				ui.Row(c).Gap(8).Children(func() {
					if ui.Button(c, "刷新状态").Clicked() {
						go r.refreshOnboardingOptions()
						r.Store.TriggerRefresh()
					}
					if ui.Button(c, "导出诊断包").Clicked() {
						r.OpenDiagnosticsExport()
					}
				})
			})

			ErrorBanner(c, pal, errMsg)
			InfoBanner(c, pal, notice)

			// Step 1: Guest system choice
			Card(c, pal, func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "1. 选择隔离客机系统").FontSize(15).Bold().TextColor(pal.Text)
					if snap.Status.GuestSystem != "" {
						PillBadge(c, "当前客机："+snap.Status.GuestSystem, pal.Accent, pal.AccentSoft)
					}
				})
				if opts != nil {
					var choices []string
					if opts.System != "" && opts.Available {
						choices = append(choices, opts.System)
					}
					if len(choices) > 0 && opts.Pending == nil {
						ui.Row(c).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
							ui.Text(c, "客机系统镜像").FontSize(12).TextColor(pal.Muted)
							ui.Select(c, &st.selectedOS, choices)
						})
					} else if opts.Reason != "" {
						ui.Text(c, opts.Reason).FontSize(12).TextColor(pal.Warning)
					}
				}
			})

			// Step 2: Port conflict prevention, proxy configuration & exit node selection
			Card(c, pal, func() {
				ui.Text(c, "2. 端口防冲突与网络代理配置").FontSize(15).Bold().TextColor(pal.Text)
				KeyValueRow(c, pal, "当前代理状态", onboardingProxySummary(snap.Proxy, r.effectiveProxyPort(snap)))
				r.renderPortConfigBar(c, pal, snap, true)
				r.renderProxySourcesAndImport(c, pal, snap, true)
			})

			// Step 3 (macOS guest only): Interactive desktop & host permissions
			if snap.Account.InitialMacSetup {
				Card(c, pal, func() {
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "3. 完成 macOS 客机系统权限确认").FontSize(15).Bold().TextColor(pal.Text)
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							if ui.Button(c, "重新连接画面").Disabled(!snap.Status.VMRunning).Clicked() {
								r.reconnectMacSetupSurface()
							}
							if surf != nil {
								if ui.Button(c, "自动填入客机密码").Disabled(!snap.Status.VMRunning).Clicked() {
									go func() {
										if err := surf.FillPassword(context.Background()); err != nil {
											r.PushToast("自动填入失败：" + err.Error())
										}
									}()
								}
							}
						})
					})
					ui.Text(c, "若弹出 macOS 管理员授权窗口，请将用户名改为 cagesetup，密码与 Airlock 登录密码相同（也可先点击密码框再点「自动填入客机密码」）。").FontSize(12).TextColor(pal.Muted)
					var projectsError string
					if perms != nil {
						ui.Row(c).Gap(8).Wrap().Children(func() {
							permBadge(c, pal, "窗口录制", perms.Screen)
							permBadge(c, pal, "辅助功能输入", perms.Input)
							permBadge(c, pal, "文件系统扩展", perms.Projects)
							permBadge(c, pal, "屏幕共享检查", perms.Sharing)
						})
						if !perms.Projects {
							projectsError = perms.ProjectsError
						}
						if projectsError != "" {
							ErrorBanner(c, pal, projectsError)
						}
						if perms.SharingSummary != "" {
							ui.Text(c, perms.SharingSummary).FontSize(12).TextColor(pal.Muted)
						}
					}
					if macErrMsg != "" && macErrMsg != projectsError {
						ErrorBanner(c, pal, macErrMsg)
					}
					ui.Row(c).Gap(8).Wrap().Children(func() {
						for _, pair := range [][2]string{
							{"打开屏幕录制设置", "screen"},
							{"打开辅助功能设置", "input"},
							{"打开文件系统扩展", "projects"},
							{"打开屏幕共享设置", "sharing"},
							{"检查扩展与项目目录", "verify-projects"},
							{"确认屏幕共享已开启", "confirm-sharing"},
						} {
							p := pair
							if ui.Button(c, p[0]).Clicked() {
								go r.macFirstSetupAction(p[1])
							}
						}
						if ui.PrimaryButton(c, "完成首次权限设置").Disabled(busy).Clicked() {
							go r.macFirstSetupAction("finish")
						}
					})
					ui.Box(c).FillWidth().Height(460).Radius(8).Border(1, pal.Border).Children(func() {
						if !snap.Status.VMRunning {
							ui.Column(c).Fill().Center().Padding(20).Gap(6).Background(pal.ElevatedBg).Children(func() {
								ui.Text(c, "macOS 客机尚未启动").FontSize(13).Bold().TextColor(pal.Text)
								ui.Text(c, "请先在下方第 4 步点击「安装 / 启动环境」，客机启动后将自动加载首次设置画面。").FontSize(12).TextColor(pal.Muted)
							})
						} else if surf != nil {
							surf.View(c)
						}
					})
				})
			}

			// Final Step: Start VM, run safety check & enter workbench
			Card(c, pal, func() {
				finalTitle := "3. 安装启动、外网安全检查与进入工作台"
				if snap.Account.InitialMacSetup {
					finalTitle = "4. 安装启动、外网安全检查与进入工作台"
				}
				ui.Text(c, finalTitle).FontSize(15).Bold().TextColor(pal.Text)
				KeyValueRow(c, pal, "安全门控", safetyStatusLabel(snap))
				if snap.Status.Job.Running && snap.Status.Job.Kind != "proxy" && snap.Status.Job.Kind != "proxy-update" {
					ui.Column(c).Gap(6).FillWidth().Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c)
							ui.Text(c, snap.Status.Job.Message).FontSize(13).Bold().TextColor(pal.Text)
						})
						if sp := snap.Status.Job.SetupProgress; sp != nil {
							pct := float64(-1)
							if sp.Total > 0 && sp.Received != nil {
								pct = float64(*sp.Received) / float64(sp.Total)
							}
							ui.Progress(c, pct).FillWidth()
							if sp.Label != "" {
								info := sp.Label
								if sp.BytesPerSecond > 0 {
									info += fmt.Sprintf(" · %.1f MB/s", sp.BytesPerSecond/(1024*1024))
								}
								ui.Text(c, info).FontSize(11).TextColor(pal.Muted)
							}
						}
					})
				} else if snap.Status.Job.Kind != "proxy" && snap.Status.Job.Kind != "proxy-update" && snap.Status.Job.Error != "" {
					ErrorBanner(c, pal, snap.Status.Job.Error)
				}
				if snap.Status.Safety.Error != "" {
					ErrorBanner(c, pal, snap.Status.Safety.Error)
				}
				if !snap.Status.Ready && !snap.Status.Job.Running && snap.Proxy.Selected == "" {
					ui.Text(c, "提示：请先在第 2 步确认无冲突代理端口并选择一个真实出口节点（「设为出口」），再点击启动环境。").FontSize(12).TextColor(pal.Muted)
				}
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if !snap.Status.Ready && !snap.Status.Job.Running {
						if snap.Proxy.Selected != "" {
							if ui.PrimaryButton(c, "安装 / 启动环境").Disabled(busy || snap.Status.Job.Running).Clicked() {
								go r.startOnboardingInstall()
							}
						} else {
							if ui.Button(c, "安装 / 启动环境").Disabled(busy || snap.Status.Job.Running).Clicked() {
								go r.startOnboardingInstall()
							}
						}
					}
					if opts != nil && opts.Activate {
						if ui.PrimaryButton(c, "激活已安装的客机").Disabled(busy || snap.Status.Job.Running).Clicked() {
							go r.activateInstalledGuest()
						}
					}
					if snap.Status.VMRunning && ui.Button(c, "停止环境").Disabled(busy || snap.Status.Job.Running).Clicked() {
						go r.postSimple("/api/stop", nil)
					}
					if ui.Button(c, "执行外网安全检查").Disabled(busy || snap.Status.Job.Running || !snap.Status.VMRunning).Clicked() {
						go r.runSafetyCheckOnboarding()
					}
					if ui.PrimaryButton(c, "完成初始化并进入工作台").Disabled(busy || snap.Status.Job.Running || !snap.Status.Ready).Clicked() {
						go r.completeInitialization()
					}
				})
			})
		})
	})
}

func safetyStatusLabel(snap core.Snapshot) string {
	g := snap.Status.Safety.Gate
	if g == nil {
		return "未检查"
	}
	switch g.Mode {
	case "open":
		if snap.Status.Safety.ExitIP != "" {
			return "已放行（检测站出口 " + snap.Status.Safety.ExitIP + "）"
		}
		return "已放行"
	case "checking":
		return "正在检查"
	default:
		return "外网关闭"
	}
}

func permBadge(c *ui.Context, pal Palette, label string, ok bool) {
	if ok {
		PillBadge(c, "✓ "+label, pal.Success, pal.SuccessSoft)
	} else {
		PillBadge(c, "○ "+label, pal.Warning, pal.WarningSoft)
	}
}

func (r *RootView) startOnboardingInstall() {
	st := &r.onboarding
	st.mu.Lock()
	sys := st.selectedOS
	media := strings.TrimSpace(st.mediaURL)
	sha := strings.TrimSpace(st.mediaSHA256)
	terms := st.editorTerms
	st.busy = true
	st.errMsg = ""
	st.mu.Unlock()
	r.Invalidate()

	_ = r.Client.PostJSON(context.Background(), "/api/environment/initialization", map[string]string{"action": "install"}, nil)
	err := r.Client.PostJSON(context.Background(), "/api/start", map[string]any{
		"guest_system": sys,
		"media":        media,
		"sha256":       sha,
		"editor_terms": terms,
	}, nil)
	st.mu.Lock()
	st.busy = false
	if err != nil {
		st.errMsg = err.Error()
	} else {
		st.notice = "已开始安装/启动隔离客机环境"
	}
	st.mu.Unlock()
	r.Store.TriggerRefresh()
	r.Invalidate()
}

func (r *RootView) activateInstalledGuest() {
	st := &r.onboarding
	st.mu.Lock()
	st.busy = true
	st.errMsg = ""
	st.mu.Unlock()
	r.Invalidate()

	err := r.Client.PostJSON(context.Background(), "/api/environment/guest-systems/activate", map[string]any{}, nil)
	st.mu.Lock()
	st.busy = false
	if err != nil {
		st.errMsg = err.Error()
	}
	st.mu.Unlock()
	if err == nil {
		_ = r.Client.Bootstrap(context.Background())
	}
	r.Store.TriggerRefresh()
	r.Invalidate()
}

func (r *RootView) macFirstSetupAction(action string) {
	st := &r.onboarding
	st.mu.Lock()
	st.busy = true
	st.macErrMsg = ""
	st.mu.Unlock()
	r.Invalidate()

	var perm macSetupPermView
	err := r.Client.PostJSON(context.Background(), "/api/macos/first-setup", map[string]string{"action": action}, &perm)
	var stopSurf *surfaces.MacOSLoginSurface
	st.mu.Lock()
	st.busy = false
	if err != nil {
		st.macErrMsg = err.Error()
	} else {
		if action == "permissions" || action == "verify-projects" || action == "confirm-sharing" || action == "check-sharing" {
			st.macPerms = &perm
			if perm.Projects || action == "verify-projects" {
				st.macErrMsg = ""
			}
		}
		if action == "finish" && st.setupSurface != nil {
			stopSurf = st.setupSurface
			st.setupSurface = nil
		}
	}
	st.mu.Unlock()
	if stopSurf != nil {
		stopSurf.Stop()
	}
	r.Store.TriggerRefresh()
	r.Invalidate()
}

func onboardingProxySummary(px core.ProxyStatusView, port int) string {
	if px.Selected != "" {
		return fmt.Sprintf("%s（端口 %d）", proxySummaryLabel(px), port)
	}
	if len(px.Sources) > 0 {
		return fmt.Sprintf("已导入 %d 个订阅源 · 请在下方选择真实出口节点（目标端口 %d）", len(px.Sources), port)
	}
	return fmt.Sprintf("尚未配置（目标端口 %d）", port)
}

func proxySummaryLabel(px core.ProxyStatusView) string {
	label := strings.TrimSpace(px.StateLabel)
	if label == "" {
		label = "尚未配置"
	}
	if sel := selectedProxyNodeName(px); sel != "" {
		return label + " · " + sel
	}
	return label
}

func (r *RootView) runSafetyCheckOnboarding() {
	st := &r.onboarding
	st.mu.Lock()
	st.busy = true
	st.errMsg = ""
	st.notice = ""
	st.mu.Unlock()
	r.Invalidate()

	_, err := r.Store.RunTrackedJob(context.Background(), "/api/safety/check", map[string]any{})
	st.mu.Lock()
	st.busy = false
	if err != nil {
		st.errMsg = err.Error()
	} else {
		st.notice = "已完成外网安全检查"
	}
	st.mu.Unlock()
	r.Invalidate()
}

func (r *RootView) completeInitialization() {
	st := &r.onboarding
	st.mu.Lock()
	st.busy = true
	st.errMsg = ""
	st.mu.Unlock()
	r.Invalidate()

	err := r.Client.PostJSON(context.Background(), "/api/environment/initialization", map[string]string{"action": "complete"}, nil)
	st.mu.Lock()
	st.busy = false
	if err != nil {
		st.errMsg = err.Error()
	} else if st.setupSurface != nil {
		st.setupSurface.Stop()
		st.setupSurface = nil
	}
	st.mu.Unlock()
	r.Store.TriggerRefresh()
	r.Invalidate()
}

func (r *RootView) postSimple(path string, body any) {
	err := r.Client.PostJSON(context.Background(), path, body, nil)
	if err != nil {
		r.PushToast(err.Error())
	}
	r.Store.TriggerRefresh()
}
