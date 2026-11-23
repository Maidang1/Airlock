package views

import (
	"github.com/egoist/mygo/ui"
)

func svgIcon(paths string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` + paths + `</svg>`))
}

var (
	// Brand & Window
	IconCageBrand     = svgIcon(`<rect x="4" y="4" width="16" height="16" rx="4"/><path d="M9 9h6v6H9z"/><path d="M9 4v16M15 4v16"/>`)
	IconSidebarToggle = svgIcon(`<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M9 4v16"/>`)
	IconSearch        = svgIcon(`<circle cx="11" cy="11" r="7"/><line x1="20" y1="20" x2="16.2" y2="16.2"/>`)
	IconFilter        = svgIcon(`<line x1="4" y1="7" x2="20" y2="7"/><line x1="7" y1="12" x2="17" y2="12"/><line x1="10" y1="17" x2="14" y2="17"/>`)
	IconMoreVertical  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="5.5" r="1.6"/><circle cx="12" cy="12" r="1.6"/><circle cx="12" cy="18.5" r="1.6"/></svg>`))

	IconAirlockEmblemLight = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 64 64" fill="none"><defs><linearGradient id="airlockMetalL" x1="32" y1="10" x2="32" y2="54" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#e8e9ed"/><stop offset="55%" stop-color="#c7c9d1"/><stop offset="100%" stop-color="#d8dade"/></linearGradient></defs><rect x="10" y="10" width="44" height="44" rx="14" fill="url(#airlockMetalL)" stroke="rgba(0,0,0,0.06)" stroke-width="1"/><rect x="20" y="20" width="24" height="24" rx="7" fill="#ffffff" stroke="rgba(0,0,0,0.06)" stroke-width="0.9"/><circle cx="32" cy="32" r="4.5" fill="url(#airlockMetalL)"/></svg>`))
	IconAirlockEmblemDark  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 64 64" fill="none"><defs><linearGradient id="airlockMetalD" x1="32" y1="10" x2="32" y2="54" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#585860"/><stop offset="55%" stop-color="#3a3a41"/><stop offset="100%" stop-color="#47474f"/></linearGradient></defs><rect x="10" y="10" width="44" height="44" rx="14" fill="url(#airlockMetalD)" stroke="rgba(255,255,255,0.10)" stroke-width="1"/><rect x="20" y="20" width="24" height="24" rx="7" fill="#222226" stroke="rgba(255,255,255,0.10)" stroke-width="0.9"/><circle cx="32" cy="32" r="4.5" fill="url(#airlockMetalD)"/></svg>`))

	// Sidebar Navigation
	IconTerminal      = svgIcon(`<polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/>`)
	IconBrowser       = svgIcon(`<circle cx="12" cy="12" r="9"/><line x1="3" y1="12" x2="21" y2="12"/><path d="M12 3a14 14 0 0 1 0 18a14 14 0 0 1 0-18z"/>`)
	IconClaudeDesktop = svgIcon(`<rect x="3" y="4" width="18" height="14" rx="2"/><line x1="8" y1="21" x2="16" y2="21"/><line x1="12" y1="18" x2="12" y2="21"/>`)
	IconProxy         = svgIcon(`<circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="12" r="2.5"/><circle cx="6" cy="18" r="2.5"/><path d="M8.3 7.2L15.7 10.8M15.7 13.2L8.3 16.8"/>`)
	IconShield        = svgIcon(`<path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6l7-3z"/><polyline points="9 12 11 14 15 10"/>`)
	IconTailscale     = svgIcon(`<circle cx="12" cy="5" r="2"/><circle cx="6" cy="12" r="2"/><circle cx="18" cy="12" r="2"/><circle cx="12" cy="19" r="2"/><line x1="10.6" y1="6.4" x2="7.4" y2="10.6"/><line x1="13.4" y1="6.4" x2="16.6" y2="10.6"/><line x1="7.4" y1="13.4" x2="10.6" y2="17.6"/><line x1="16.6" y1="13.4" x2="13.4" y2="17.6"/>`)
	IconCloudSSH      = svgIcon(`<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><circle cx="7" cy="7.5" r="0.8"/><circle cx="7" cy="16.5" r="0.8"/>`)
	IconAccounts      = svgIcon(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>`)
	IconVault         = svgIcon(`<rect x="3" y="11" width="18" height="10" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/><circle cx="12" cy="16" r="1"/>`)
	IconSettings      = svgIcon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.79 1 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>`)

	// Actions & Controls
	IconFolder      = svgIcon(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/>`)
	IconFolderPlus  = svgIcon(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/><line x1="12" y1="11" x2="12" y2="16"/><line x1="9.5" y1="13.5" x2="14.5" y2="13.5"/>`)
	IconNewSession  = svgIcon(`<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/>`)
	IconMoreDots    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="currentColor"><circle cx="6" cy="12" r="1.5"/><circle cx="12" cy="12" r="1.5"/><circle cx="18" cy="12" r="1.5"/></svg>`))
	IconSparkles    = svgIcon(`<path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z"/>`)
	IconLog         = svgIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="13" y2="17"/>`)
	IconPlus        = svgIcon(`<line x1="12" y1="5" x2="12" y2="19"/><line x1="5" y1="12" x2="19" y2="12"/>`)
	IconClose       = svgIcon(`<line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/>`)
	IconArrowLeft   = svgIcon(`<polyline points="15 18 9 12 15 6"/>`)
	IconArrowRight  = svgIcon(`<polyline points="9 18 15 12 9 6"/>`)
	IconNavBack     = svgIcon(`<line x1="19" y1="12" x2="5" y2="12"/><polyline points="11 18 5 12 11 6"/>`)
	IconNavForward  = svgIcon(`<line x1="5" y1="12" x2="19" y2="12"/><polyline points="13 6 19 12 13 18"/>`)
	IconArrowUp     = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round"><line x1="12" y1="19" x2="12" y2="5"/><polyline points="5 12 12 5 19 12"/></svg>`))
	IconRefresh     = svgIcon(`<polyline points="23 4 23 10 17 10"/><path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10"/>`)
	IconLock        = svgIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`)
	IconIncognito   = svgIcon(`<path d="M3 11h18"/><path d="M6 11l2-6h8l2 6"/><circle cx="8.5" cy="16" r="2.5"/><circle cx="15.5" cy="16" r="2.5"/><path d="M11 16h2"/>`)
	IconUpload      = svgIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" y1="3" x2="12" y2="15"/>`)
	IconDownload    = svgIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/>`)
	IconPlay        = svgIcon(`<polygon points="6 4 20 12 6 20 6 4"/>`)
	IconStop        = svgIcon(`<rect x="6" y="6" width="12" height="12" rx="2"/>`)
	IconVolume      = svgIcon(`<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/>`)
	IconVolumeMute  = svgIcon(`<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><line x1="22" y1="9" x2="16" y2="15"/><line x1="16" y1="9" x2="22" y2="15"/>`)
	IconChevronDown = svgIcon(`<polyline points="6 9 12 15 18 9"/>`)
)

func StatusDot(c *ui.Context, color ui.Color, size float32) ui.Element {
	if size <= 0 {
		size = 6
	}
	return ui.Box(c).Size(size, size).Radius(size / 2).Background(color)
}

func ActiveHaloDot(c *ui.Context, pal Palette) ui.Element {
	return ui.Box(c).Size(14, 14).Radius(7).Background(pal.AccentHalo).Center().Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(pal.Accent)
	})
}

func IconButton(c *ui.Context, pal Palette, key string, icon *ui.SVG, label string, disabled bool) bool {
	btn := ui.ButtonBase(c.Key(key)).
		Size(26, 26).
		Center().
		Radius(6).
		Disabled(disabled).
		Label(label).
		Tooltip(label)
	if !disabled && btn.Hovered() {
		btn.Background(pal.HoverBg)
	}
	fg := pal.Muted
	if disabled {
		fg = pal.SubtleText
	} else if btn.Hovered() {
		fg = pal.Text
	}
	btn.Children(func() {
		ui.Icon(c, icon).FontSize(14).TextColor(fg)
	})
	return btn.Clicked()
}

func CompactChipButton(c *ui.Context, pal Palette, key string, icon *ui.SVG, text string, primary bool, disabled bool) bool {
	btn := ui.ButtonBase(c.Key(key)).
		Height(27).
		Padding(0, 10).
		Radius(7).
		Gap(5).
		AlignItems(ui.Center).
		Disabled(disabled).
		Label(text)
	fg := pal.Text
	if primary {
		fg = ui.Hex("#ffffff")
		btn.Background(pal.Accent)
	} else {
		btn.Background(pal.PillBg).Border(1, pal.PillBorder)
		if !disabled && btn.Hovered() {
			btn.Background(pal.HoverBg)
		}
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).FontSize(12).TextColor(fg)
		}
		if text != "" {
			ui.Text(c, text).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
		}
	})
	return btn.Clicked()
}

// NativeTabChip renders a Safari-style compact tab with optional inline close button.
func NativeTabChip(c *ui.Context, pal Palette, key string, icon *ui.SVG, title string, active bool, onClose func()) bool {
	row := ui.Row(c.Key("tab_" + key)).
		Height(28).
		Padding(0, 8).
		Radius(7).
		Gap(6).
		AlignItems(ui.Center)
	if active {
		row.Background(pal.CardBg).
			Border(1, pal.SheetBorder).
			Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.04))
	} else if row.Hovered() {
		row.Background(pal.HoverBg)
	}

	activated := false
	row.Children(func() {
		trigger := ui.ButtonBase(c.Key("tab_btn_" + key)).
			Gap(5).
			AlignItems(ui.Center).
			Label(title)
		fg := pal.Muted
		if active || trigger.Hovered() {
			fg = pal.Text
		}
		trigger.Children(func() {
			if icon != nil {
				ui.Icon(c, icon).FontSize(12).TextColor(fg)
			}
			lbl := ui.Text(c, title).FontSize(12).TextColor(fg).SingleLine()
			if active {
				lbl.FontWeight(500)
			}
		})
		if trigger.Clicked() {
			activated = true
		}
		if onClose != nil {
			closeBtn := ui.ButtonBase(c.Key("tab_close_" + key)).
				Size(16, 16).
				Center().
				Radius(4).
				Label("关闭")
			if closeBtn.Hovered() {
				closeBtn.Background(pal.HoverBg)
			}
			closeBtn.Children(func() {
				ui.Icon(c, IconClose).FontSize(10).TextColor(pal.Muted)
			})
			if closeBtn.Clicked() {
				onClose()
			}
		}
	})
	return activated
}
