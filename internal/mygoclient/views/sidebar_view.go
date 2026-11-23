package views

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
)

type sidebarSessionItem struct {
	id         string
	termID     string
	title      string
	kind       string
	age        string
	running    bool
	closed     bool
	isOpenTerm bool
}

func formatSessionAge(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var sec int64
	if err := json.Unmarshal(raw, &sec); err == nil && sec > 0 {
		return formatDurationShort(time.Since(time.Unix(sec, 0)))
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return formatDurationShort(time.Since(t))
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			return formatDurationShort(time.Since(time.Unix(n, 0)))
		}
	}
	return ""
}

func formatDurationShort(d time.Duration) string {
	if d < time.Minute {
		return "刚刚"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	days := int(d.Hours() / 24)
	if days < 30 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dmo", days/30)
}

func (r *RootView) renderSidebar(c *ui.Context, pal Palette, snap core.Snapshot) {
	r.mu.Lock()
	selectedNav := r.activeNav
	activeTermID := r.activeTermID
	expandedCopy := make(map[string]bool, len(r.expandedProjects))
	for k, v := range r.expandedProjects {
		expandedCopy[k] = v
	}
	r.mu.Unlock()

	if IsSettingsNav(selectedNav) {
		r.renderSettingsSidebar(c, pal, snap, selectedNav)
		return
	}

	bar := c.TitleBar()
	leftPad := float32(14)
	if bar.Left > 0 {
		leftPad = bar.Left + 8
	}

	// Build ordered unique project list.
	var projects []string
	seenProj := map[string]bool{}
	for _, p := range snap.Status.Projects {
		if p != "" && !seenProj[p] {
			seenProj[p] = true
			projects = append(projects, p)
		}
	}
	if snap.Status.Workspace != "" && !seenProj[snap.Status.Workspace] {
		seenProj[snap.Status.Workspace] = true
		projects = append([]string{snap.Status.Workspace}, projects...)
	}

	ui.Column(c).Fill().Background(pal.ShellBg).Children(func() {
		// 1. Borderless unified 44px macOS top chrome strip (traffic lights + monochrome chrome buttons)
		r.renderSidebarTopChrome(c, pal, snap, leftPad, projects)

		// 2. Primary full-width CTA button (Image 2 "+ New Conversation" equivalent)
		ui.Box(c).FillWidth().Padding(2, 10, 10, 10).Children(func() {
			cta := ui.ButtonBase(c.Key("sb_new_claude")).
				FillWidth().
				Height(36).
				Radius(9).
				Padding(0, 12).
				Gap(8).
				AlignItems(ui.Center).
				Background(pal.CTABg).
				Border(1, pal.CTABorder).
				Label("新建 Claude 终端")
			if !pal.Dark {
				cta.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.04))
			}
			if cta.Hovered() {
				cta.Background(pal.ElevatedBg)
			}
			cta.Children(func() {
				ui.Icon(c, IconPlus).FontSize(14).TextColor(pal.Text)
				ui.Text(c, "新建 Claude 终端").FontSize(13).FontWeight(500).TextColor(pal.Text).SingleLine()
			})
			if cta.Clicked() {
				if !snap.Status.Ready {
					go r.postSimple("/api/start", map[string]any{})
				} else {
					r.CreateTerminal("claude")
				}
			}
		})

		// 3. Top Workspace Navigation (Single-active rule: never highlight alongside a session/project)
		ui.Column(c).FillWidth().Padding(0, 10, 4, 10).Gap(2).Children(func() {
			isHomeNav := selectedNav == NavTerminal && activeTermID == ""
			homeNavKey := "__none__"
			if isHomeNav {
				homeNavKey = selectedNav
			}
			r.sidebarNavItem(c, pal, homeNavKey, NavTerminal, IconTerminal, "工作台概览", nil)
			r.sidebarNavItem(c, pal, selectedNav, NavBrowser, IconBrowser, "隔离浏览器", func() {
				if len(snap.BrowserTabs.Tabs) > 0 {
					ui.Text(c, fmt.Sprintf("%d", len(snap.BrowserTabs.Tabs))).
						FontSize(11.5).
						TextColor(pal.SubtleText).
						SingleLine()
				}
			})
		})

		// 4. Projects header
		ui.Row(c).FillWidth().Padding(14, 10, 5, 16).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "项目").FontSize(11.5).FontWeight(500).TextColor(pal.SubtleText).SingleLine()
			if IconButton(c, pal, "sb_add_proj", IconFolderPlus, "添加项目目录", false) {
				go r.pickAndOpenProject()
			}
		})

		// 5. Scrollable Project + Session tree
		ui.Scroll(c).FillWidth().Grow(1).Padding(0, 10, 8, 10).Children(func() {
			ui.Column(c).FillWidth().Gap(10).Children(func() {
				if len(projects) == 0 {
					ui.Column(c).FillWidth().Padding(8, 8).Gap(8).Children(func() {
						ui.Text(c, "尚未授权项目目录").FontSize(12).TextColor(pal.Muted)
						if CompactChipButton(c, pal, "sb_empty_add_proj", IconFolderPlus, "添加项目", false, false) {
							go r.pickAndOpenProject()
						}
					})
					return
				}

				for _, projPath := range projects {
					proj := projPath
					projName := filepath.Base(proj)
					if projName == "" || projName == "." {
						projName = proj
					}
					isCurrentProj := snap.Status.Workspace == proj

					var items []sidebarSessionItem
					openTermIDs := map[string]bool{}
					for _, t := range snap.Terminals {
						wsMatch := t.Workspace == proj || (t.Workspace == "" && proj == snap.Status.Workspace)
						if !wsMatch {
							continue
						}
						lbl := t.Title
						if lbl == "" {
							if t.Kind == "claude" {
								lbl = "Claude 终端"
							} else {
								lbl = "CLI · " + projName
							}
						}
						if t.Closed {
							lbl += "（已结束）"
						}
						openTermIDs[t.ID] = true
						items = append(items, sidebarSessionItem{
							id:         t.ID,
							termID:     t.ID,
							title:      lbl,
							kind:       t.Kind,
							running:    !t.Closed,
							closed:     t.Closed,
							isOpenTerm: true,
						})
					}
					for _, cs := range snap.CLISessions {
						if cs.Archived || cs.Workspace != proj {
							continue
						}
						if cs.TerminalID != "" && openTermIDs[cs.TerminalID] {
							continue
						}
						lbl := cs.Title
						if lbl == "" {
							lbl = cs.ID
						}
						items = append(items, sidebarSessionItem{
							id:         cs.ID,
							termID:     cs.TerminalID,
							title:      lbl,
							kind:       "claude",
							age:        formatSessionAge(cs.UpdatedAt),
							running:    cs.Running,
							isOpenTerm: false,
						})
					}

					ui.Column(c).FillWidth().Gap(2).Children(func() {
						projRow := ui.Row(c.Key("proj_row_"+proj)).
							FillWidth().
							Height(30).
							Padding(0, 6, 0, 10).
							Radius(8).
							Gap(7).
							AlignItems(ui.Center)
						if projRow.Hovered() {
							projRow.Background(pal.HoverBg)
						}

						projRow.Children(func() {
							trigger := ui.ButtonBase(c.Key("proj_btn_"+proj)).
								Grow(1).
								Shrink(1).
								Height(28).
								Gap(8).
								AlignItems(ui.Center).
								Label(projName)
							iconFg := pal.SubtleText
							if isCurrentProj {
								iconFg = pal.Text
							}
							trigger.Children(func() {
								ui.Icon(c, IconFolder).FontSize(14).TextColor(iconFg)
								lbl := ui.Text(c, projName).FontSize(13).TextColor(pal.Text).Grow(1).SingleLine().Shrink(1)
								if isCurrentProj {
									lbl.FontWeight(500)
								}
							})
							if trigger.Clicked() {
								r.SelectProjectHome(proj)
							}

							moreBtn := ui.ButtonBase(c.Key("proj_more_" + proj)).
								Size(22, 22).
								Center().
								Radius(5).
								Label("项目操作").
								Tooltip("项目操作")
							if moreBtn.Hovered() {
								moreBtn.Background(pal.HoverBg)
							}
							if projRow.Hovered() || moreBtn.Hovered() {
								moreBtn.Children(func() {
									ui.Icon(c, IconMoreDots).FontSize(12).TextColor(pal.Muted)
								})
							}
							moreBtn.Menu(func(m *ui.Menu) {
								if m.Item("打开项目主页").Chosen() {
									r.SelectProjectHome(proj)
								}
								if m.Item("新建 Claude 终端").Disabled(!snap.Status.Ready).Chosen() {
									r.CreateTerminalForWorkspace("claude", proj)
								}
								if m.Item("新建 CLI").Disabled(!snap.Status.Ready).Chosen() {
									r.CreateTerminalForWorkspace("shell", proj)
								}
								m.Separator()
								if m.Item("刷新项目文件缓存").Chosen() {
									go r.openOrSaveProject("/api/projects/refresh", proj)
								}
								if m.Item("保存项目状态").Chosen() {
									go r.openOrSaveProject("/api/projects/save", proj)
								}
								m.Separator()
								if m.Item("移除项目授权").Danger().Chosen() {
									go r.openOrSaveProject("/api/projects/remove", proj)
								}
							})

							if projRow.Hovered() {
								newBtn := ui.ButtonBase(c.Key("proj_new_" + proj)).
									Size(22, 22).
									Center().
									Radius(5).
									Disabled(!snap.Status.Ready).
									Label("新建终端").
									Tooltip("新建 Claude 终端")
								if newBtn.Hovered() && snap.Status.Ready {
									newBtn.Background(pal.HoverBg)
								}
								newBtn.Children(func() {
									ui.Icon(c, IconNewSession).FontSize(12).TextColor(pal.Muted)
								})
								if newBtn.Clicked() {
									r.CreateTerminalForWorkspace("claude", proj)
								}
							}
						})

						if len(items) == 0 {
							ui.Box(c).FillWidth().Height(26).Padding(0, 8, 0, 32).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "暂无会话").FontSize(12).TextColor(pal.SubtleText).SingleLine()
							})
						} else {
							ui.Column(c).FillWidth().Padding(0, 2, 0, 22).Gap(1).Children(func() {
								expanded := expandedCopy[proj]
								limit := 4
								visible := items
								if !expanded && len(items) > limit {
									visible = items[:limit]
								}
								for _, it := range visible {
									item := it
									isActive := selectedNav == NavTerminal && item.isOpenTerm && activeTermID == item.termID
									sRow := ui.Row(c.Key("sess_row_"+proj+"_"+item.id)).
										FillWidth().
										Height(28).
										Padding(0, 8, 0, 10).
										Radius(7).
										Gap(8).
										AlignItems(ui.Center)
									if isActive {
										sRow.Background(pal.ActiveNavBg)
									} else if sRow.Hovered() {
										sRow.Background(pal.HoverBg)
									}
									sRow.Children(func() {
										sBtn := ui.ButtonBase(c.Key("sess_btn_"+proj+"_"+item.id)).
											Grow(1).
											Shrink(1).
											Height(26).
											AlignItems(ui.Center).
											Label(item.title)
										fg := pal.Text
										if !item.isOpenTerm && !item.running {
											fg = pal.Muted
										}
										if item.closed {
											fg = pal.SubtleText
										}
										if isActive || sRow.Hovered() {
											fg = pal.Text
										}
										sBtn.Children(func() {
											txt := ui.Text(c, item.title).FontSize(12.5).TextColor(fg).Grow(1).SingleLine().Shrink(1)
											if isActive {
												txt.FontWeight(500)
											}
										})
										if sBtn.Clicked() {
											if item.isOpenTerm {
												r.navigateTo(NavTerminal, item.termID)
											} else {
												id := item.id
												go func() {
													if err := r.Client.PostJSON(context.Background(), "/api/cli/sessions/"+id+"/open", map[string]any{}, nil); err != nil {
														r.PushToast(err.Error())
													}
													r.Store.TriggerRefresh()
												}()
											}
										}

										if item.isOpenTerm && (item.closed || sRow.Hovered()) {
											closeBtn := ui.ButtonBase(c.Key("sess_close_" + item.termID)).
												Size(16, 16).
												Center().
												Radius(4).
												Label("关闭终端").
												Tooltip("关闭终端")
											if closeBtn.Hovered() {
												closeBtn.Background(pal.ActiveNavBg)
											}
											closeBtn.Children(func() {
												ui.Icon(c, IconClose).FontSize(10).TextColor(pal.Muted)
											})
											if closeBtn.Clicked() {
												r.CloseTerminal(item.termID)
											}
										} else if item.running {
											ActiveHaloDot(c, pal)
										} else if item.age != "" {
											ui.Text(c, item.age).FontSize(11).TextColor(pal.SubtleText).SingleLine()
										}
									})
								}
								if len(items) > limit {
									moreLbl := "展开显示"
									if expanded {
										moreLbl = "收起"
									}
									expBtn := ui.ButtonBase(c.Key("proj_expand_" + proj)).
										Padding(2, 10).
										Radius(5).
										Label(moreLbl)
									expBtn.Children(func() {
										ui.Text(c, moreLbl).FontSize(11).TextColor(pal.SubtleText).SingleLine()
									})
									if expBtn.Clicked() {
										r.mu.Lock()
										if r.expandedProjects == nil {
											r.expandedProjects = map[string]bool{}
										}
										r.expandedProjects[proj] = !expanded
										r.mu.Unlock()
									}
								}
							})
						}
					})
				}
			})
		})

		// 6. Quiet borderless bottom footer: Settings row + whisper-quiet status menu trigger
		ui.Column(c).
			FillWidth().
			Padding(4, 10, 10, 10).
			Gap(2).
			Children(func() {
				if phase, _ := snap.Update["phase"].(string); phase == "available" || phase == "downloading" || phase == "ready" || phase == "failed" {
					msg, _ := snap.Update["message"].(string)
					ui.Column(c).FillWidth().Background(pal.AccentSoft).Border(1, pal.Accent).Radius(9).Padding(8, 10).Gap(4).Margin(0, 0, 4, 0).Children(func() {
						ui.Text(c, "发现应用更新："+phase).FontSize(11).FontWeight(600).TextColor(pal.Accent)
						if msg != "" {
							ui.Text(c, msg).FontSize(11).TextColor(pal.Text)
						}
						if phase == "available" || phase == "ready" || phase == "failed" {
							if CompactChipButton(c, pal, "sb_update_view", nil, "查看并安装", true, false) {
								r.SelectNav(NavSettings)
							}
						}
					})
				}

				settingsRow := ui.ButtonBase(c.Key("sb_settings")).
					FillWidth().
					Height(32).
					Padding(0, 6, 0, 10).
					Radius(8).
					Gap(9).
					AlignItems(ui.Center).
					Label("设置")
				if settingsRow.Hovered() {
					settingsRow.Background(pal.HoverBg)
				}
				settingsRow.Children(func() {
					ui.Icon(c, IconSettings).FontSize(14.5).TextColor(pal.Muted)
					ui.Text(c, "设置").FontSize(13).TextColor(pal.Text).Grow(1).SingleLine()

					muteLabel := "静音"
					muteIcon := IconVolume
					if snap.ClientPrefs.AudioMuted {
						muteLabel = "已静音"
						muteIcon = IconVolumeMute
					}
					muteBtn := ui.ButtonBase(c.Key("sb_mute")).
						Size(22, 22).
						Center().
						Radius(5).
						Label(muteLabel).
						Tooltip(muteLabel)
					if snap.ClientPrefs.AudioMuted {
						muteBtn.Background(pal.AccentSoft)
					} else if muteBtn.Hovered() {
						muteBtn.Background(pal.HoverBg)
					}
					muteFg := pal.SubtleText
					if snap.ClientPrefs.AudioMuted {
						muteFg = pal.Accent
					}
					muteBtn.Children(func() {
						ui.Icon(c, muteIcon).FontSize(12.5).TextColor(muteFg)
					})
					if muteBtn.Clicked() {
						r.Store.UpdateClientPreferences(func(p *core.ClientPreferences) {
							p.AudioMuted = !p.AudioMuted
						})
					}
				})
				if settingsRow.Clicked() {
					r.OpenSettings()
				}

				connName := "本机 Airlock"
				if snap.Context.Mode == "remote" {
					if snap.Context.Name != "" {
						connName = snap.Context.Name
					} else {
						connName = "远程主机"
					}
				}
				dotColor := pal.SubtleText
				statusLabel := "已停止"
				if snap.Status.Ready && snap.Status.VMRunning {
					dotColor = pal.Success
					statusLabel = "运行中"
				} else if snap.Status.Job.Running {
					dotColor = pal.Warning
					statusLabel = "处理中"
				}

				ui.Row(c).FillWidth().Padding(0, 4, 0, 0).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					envBtn := ui.ButtonBase(c.Key("sb_env_status")).
						Grow(1).
						Shrink(1).
						Height(26).
						Padding(0, 10).
						Radius(7).
						Gap(7).
						AlignItems(ui.Center).
						Label(connName + " · " + statusLabel).
						Tooltip("管理隔离环境运行状态")
					if envBtn.Hovered() {
						envBtn.Background(pal.HoverBg)
					}
					envBtn.Children(func() {
						StatusDot(c, dotColor, 6)
						ui.Text(c, connName+" · "+statusLabel).FontSize(11.5).TextColor(pal.SubtleText).SingleLine().Shrink(1)
					})
					envBtn.Menu(func(m *ui.Menu) {
						if m.Item("刷新状态").Chosen() {
							r.Store.TriggerRefresh()
						}
						if !snap.Status.VMRunning {
							if m.Item("启动隔离环境").Disabled(snap.Status.Job.Running).Chosen() {
								go r.postSimple("/api/start", map[string]any{})
							}
						} else {
							if m.Item("重启隔离环境").Disabled(snap.Status.Job.Running).Chosen() {
								go r.postSimple("/api/proxy/restart", map[string]any{})
							}
							if m.Item("停止环境").Danger().Disabled(snap.Status.Job.Running).Chosen() {
								go r.postSimple("/api/stop", nil)
							}
						}
						m.Separator()
						if m.Item("远程 Cloud SSH 主机…").Chosen() {
							r.SelectNav(NavRemoteHosts)
						}
					})

					if !snap.Status.VMRunning {
						if CompactChipButton(c, pal, "sb_start_vm", nil, "启动环境", false, snap.Status.Job.Running) {
							go r.postSimple("/api/start", map[string]any{})
						}
					}
				})
			})
	})
}

func (r *RootView) renderSidebarTopChrome(c *ui.Context, pal Palette, snap core.Snapshot, leftPad float32, projects []string) {
	ui.Row(c).
		FillWidth().
		Height(44).
		Padding(0, 8, 0, leftPad).
		Justify(ui.End).
		AlignItems(ui.Center).
		Gap(2).
		DragWindow().
		Children(func() {
			if IconButton(c, pal, "sb_collapse", IconSidebarToggle, "收起侧边栏 (⌘\\)", false) {
				r.mu.Lock()
				r.sidebarCollapsed = true
				r.mu.Unlock()
			}
			if IconButton(c, pal, "sb_back", IconNavBack, "后退", !r.CanGoBack()) {
				r.GoBack()
			}
			if IconButton(c, pal, "sb_fwd", IconNavForward, "前进", !r.CanGoForward()) {
				r.GoForward()
			}

			searchBtn := ui.ButtonBase(c.Key("sb_search")).
				Size(26, 26).
				Center().
				Radius(6).
				Label("快速跳转").
				Tooltip("快速跳转")
			if searchBtn.Hovered() {
				searchBtn.Background(pal.HoverBg)
			}
			fg := pal.Muted
			if searchBtn.Hovered() {
				fg = pal.Text
			}
			searchBtn.Children(func() {
				ui.Icon(c, IconSearch).FontSize(14).TextColor(fg)
			})
			searchBtn.Menu(func(m *ui.Menu) {
				if m.Item("工作台概览").Chosen() {
					r.SelectProjectHome("")
				}
				if m.Item("隔离浏览器").Chosen() {
					r.SelectNav(NavBrowser)
				}
				if len(snap.Terminals) > 0 {
					m.Separator()
					for _, t := range snap.Terminals {
						term := t
						lbl := term.Title
						if lbl == "" {
							lbl = "终端"
						}
						if m.Item("终端 · " + lbl).Chosen() {
							r.navigateTo(NavTerminal, term.ID)
						}
					}
				}
				if len(projects) > 0 {
					m.Separator()
					for _, p := range projects {
						proj := p
						if m.Item("项目 · " + filepath.Base(proj)).Chosen() {
							r.SelectProjectHome(proj)
						}
					}
				}
				m.Separator()
				if m.Item("打开设置…").Chosen() {
					r.OpenSettings()
				}
			})
		})
}

func (r *RootView) renderSettingsSidebar(c *ui.Context, pal Palette, snap core.Snapshot, selectedNav string) {
	bar := c.TitleBar()
	leftPad := float32(14)
	if bar.Left > 0 {
		leftPad = bar.Left + 8
	}

	ui.Column(c).Fill().Background(pal.ShellBg).Children(func() {
		r.renderSidebarTopChrome(c, pal, snap, leftPad, nil)

		ui.Box(c).FillWidth().Padding(0, 10, 8, 10).Children(func() {
			backBtn := ui.ButtonBase(c.Key("sb_settings_back")).
				FillWidth().
				Height(32).
				Padding(0, 10).
				Radius(8).
				Gap(7).
				AlignItems(ui.Center).
				Label("返回主页")
			if backBtn.Hovered() {
				backBtn.Background(pal.HoverBg)
			}
			backBtn.Children(func() {
				ui.Icon(c, IconArrowLeft).FontSize(13.5).TextColor(pal.Muted)
				ui.Text(c, "返回主页").FontSize(12.5).FontWeight(500).TextColor(pal.Muted).SingleLine()
			})
			if backBtn.Clicked() {
				r.CloseSettings()
			}
		})

		ui.Box(c).FillWidth().Padding(2, 16, 8, 16).Children(func() {
			ui.Text(c, "Airlock 设置").FontSize(13).FontWeight(600).TextColor(pal.Text).SingleLine()
		})

		ui.Scroll(c).FillWidth().Grow(1).Padding(2, 10, 8, 10).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				r.sidebarGroupLabel(c, pal, "网络与环境")
				r.sidebarNavItem(c, pal, selectedNav, NavProxy, IconProxy, "网络代理与节点", func() {
					if snap.Proxy.NetworkOpen {
						StatusDot(c, pal.Success, 6)
					} else if snap.Proxy.StateLabel != "" {
						StatusDot(c, pal.Warning, 6)
					}
				})
				r.sidebarNavItem(c, pal, selectedNav, NavSafety, IconShield, "安全检查与出口", nil)
				r.sidebarNavItem(c, pal, selectedNav, NavTailscale, IconTailscale, "Tailscale 私网", func() {
					if snap.Tailscale.Connected {
						StatusDot(c, pal.Success, 6)
					}
				})
				r.sidebarNavItem(c, pal, selectedNav, NavRemoteHosts, IconCloudSSH, "远程 Cloud SSH", func() {
					if len(snap.Hosts) > 0 {
						ui.Text(c, fmt.Sprintf("%d", len(snap.Hosts))).FontSize(11.5).TextColor(pal.SubtleText).SingleLine()
					}
				})

				r.sidebarGroupLabel(c, pal, "账号与数据")
				r.sidebarNavItem(c, pal, selectedNav, NavClaudeAccounts, IconAccounts, "Claude 账号调度", nil)
				r.sidebarNavItem(c, pal, selectedNav, NavBrowserMgmt, IconVault, "保险箱与文件管理", func() {
					if len(snap.DesktopFileRequests) > 0 {
						ui.Text(c, fmt.Sprintf("%d", len(snap.DesktopFileRequests))).FontSize(11.5).TextColor(pal.SubtleText).SingleLine()
					}
				})

				r.sidebarGroupLabel(c, pal, "系统与诊断")
				r.sidebarNavItem(c, pal, selectedNav, NavSettings, IconSettings, "通用、资源与诊断", nil)
			})
		})

		ui.Row(c).
			FillWidth().
			Padding(8, 16, 12, 16).
			Justify(ui.SpaceBetween).
			AlignItems(ui.Center).
			Children(func() {
				ver := snap.Build.Version
				if ver == "" {
					ver = "Airlock"
				} else {
					ver = "Airlock " + ver
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					StatusDot(c, pal.Success, 6)
					ui.Text(c, "服务正常 · "+ver).FontSize(11).TextColor(pal.SubtleText).SingleLine()
				})
			})
	})
}

func (r *RootView) sidebarGroupLabel(c *ui.Context, pal Palette, title string) {
	ui.Box(c).FillWidth().Padding(10, 10, 4, 10).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(500).TextColor(pal.SubtleText).SingleLine()
	})
}

func (r *RootView) sidebarCountPill(c *ui.Context, pal Palette, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(pal.SubtleText).SingleLine()
}

func (r *RootView) sidebarNavItem(c *ui.Context, pal Palette, selectedNav, id string, icon *ui.SVG, label string, trailing func()) {
	selected := selectedNav == id
	btn := ui.ButtonBase(c.Key("nav_" + id)).
		FillWidth().
		Height(32).
		Padding(0, 10).
		Radius(8).
		Gap(9).
		AlignItems(ui.Center).
		Label(label)

	fg := pal.Text
	iconFg := pal.Muted
	if selected {
		btn.Background(pal.ActiveNavBg)
		iconFg = pal.Text
	} else if btn.Hovered() {
		btn.Background(pal.HoverBg)
		iconFg = pal.Text
	}

	btn.Children(func() {
		ui.Icon(c, icon).FontSize(15).TextColor(iconFg)
		txt := ui.Text(c, label).FontSize(13).TextColor(fg).Grow(1).SingleLine()
		if selected {
			txt.FontWeight(500)
		}
		if trailing != nil {
			trailing()
		}
	})
	if btn.Clicked() {
		r.SelectNav(id)
	}
}

func (r *RootView) pickAndOpenProject() {
	r.pickAndActivateProject(nil)
}

func (r *RootView) pickAndActivateProject(afterApprove func(string)) {
	if r.Bridge == nil {
		return
	}
	paths, err := r.Bridge.OpenDialog(core.NativeDialogOptions{
		Title:     "选择要授权给 Airlock 的项目目录",
		Directory: true,
	})
	if err != nil {
		r.PushToast("无法打开项目目录选择器：" + err.Error())
		return
	}
	if len(paths) == 0 {
		return
	}
	chosen := paths[0]
	if r.Store.Snapshot().Context.Mode == "remote" {
		if _, err := r.Client.RunFileCommand(context.Background(), "share-project", "write", chosen); err != nil {
			r.PushToast("共享项目到远程环境失败：" + err.Error())
			return
		}
		r.PushToast("已将本机项目挂载到远程环境")
		r.Store.TriggerRefresh()
		if afterApprove != nil {
			afterApprove(chosen)
		}
		return
	}
	r.openProject(projectOpenRequest{Workspace: chosen, Add: true, Activate: true}, afterApprove)
}

func (r *RootView) activateProject(workspace string, add bool) {
	r.openProject(projectOpenRequest{Workspace: workspace, Add: add, Activate: true}, nil)
}

func (r *RootView) openOrSaveProject(path, workspace string) {
	if err := r.Client.PostJSON(context.Background(), path, map[string]string{"workspace": workspace}, nil); err != nil {
		r.PushToast(err.Error())
	} else {
		r.Store.TriggerRefresh()
	}
}
