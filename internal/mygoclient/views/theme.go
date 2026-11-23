package views

import (
	"context"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/sylvinus/agent-vm/internal/mygoclient/core"
	"github.com/sylvinus/agent-vm/internal/mygoclient/surfaces"
)

const (
	NavTerminal       = "terminal"
	NavBrowser        = "browser"
	NavClaudeDesktop  = "claude_desktop"
	NavProxy          = "proxy"
	NavSafety         = "safety"
	NavClaudeAccounts = "claude_accounts"
	NavTailscale      = "tailscale"
	NavRemoteHosts    = "remote_hosts"
	NavBrowserMgmt    = "browser_mgmt"
	NavSettings       = "settings"
)

type Palette struct {
	Dark           bool
	ShellBg        ui.Color
	SheetBg        ui.Color
	SheetBorder    ui.Color
	Bg             ui.Color
	SubtleBg       ui.Color
	SidebarBg      ui.Color
	CardBg         ui.Color
	ElevatedBg     ui.Color
	CTABg          ui.Color
	CTABorder      ui.Color
	TrayBg         ui.Color
	TrayBorder     ui.Color
	ComposerBg     ui.Color
	ComposerBorder ui.Color
	LaunchBg       ui.Color
	LaunchFg       ui.Color
	PillBg         ui.Color
	PillBorder     ui.Color
	HoverBg        ui.Color
	ActiveNavBg    ui.Color
	Border         ui.Color
	Text           ui.Color
	Muted          ui.Color
	SubtleText     ui.Color
	Accent         ui.Color
	AccentSoft     ui.Color
	AccentHalo     ui.Color
	Success        ui.Color
	SuccessSoft    ui.Color
	Warning        ui.Color
	WarningSoft    ui.Color
	Danger         ui.Color
	DangerSoft     ui.Color
}

func PaletteFor(c *ui.Context) Palette {
	dark := false
	vibrancy := false
	if c != nil {
		if c.Theme() != nil {
			dark = c.Theme().Dark
		}
		vibrancy = c.Vibrancy()
	}
	if dark {
		shellBg := ui.Hex("#19191c")
		if vibrancy {
			shellBg = ui.RGBA(25, 25, 28, 0.62)
		}
		return Palette{
			Dark:           true,
			ShellBg:        shellBg,
			SheetBg:        ui.Hex("#222226"),
			SheetBorder:    ui.RGBA(255, 255, 255, 0.08),
			Bg:             ui.Hex("#222226"),
			SubtleBg:       ui.Hex("#1c1c20"),
			SidebarBg:      shellBg,
			CardBg:         ui.Hex("#28282d"),
			ElevatedBg:     ui.Hex("#2f2f35"),
			CTABg:          ui.RGBA(255, 255, 255, 0.075),
			CTABorder:      ui.RGBA(255, 255, 255, 0.105),
			TrayBg:         ui.Hex("#27272c"),
			TrayBorder:     ui.RGBA(255, 255, 255, 0.07),
			ComposerBg:     ui.Hex("#2e2e34"),
			ComposerBorder: ui.RGBA(255, 255, 255, 0.10),
			LaunchBg:       ui.Hex("#f5f5f7"),
			LaunchFg:       ui.Hex("#1d1d1f"),
			PillBg:         ui.RGBA(255, 255, 255, 0.045),
			PillBorder:     ui.RGBA(255, 255, 255, 0.085),
			HoverBg:        ui.RGBA(255, 255, 255, 0.055),
			ActiveNavBg:    ui.RGBA(255, 255, 255, 0.098),
			Border:         ui.RGBA(255, 255, 255, 0.08),
			Text:           ui.Hex("#f5f5f7"),
			Muted:          ui.Hex("#a1a1a6"),
			SubtleText:     ui.Hex("#6e6e73"),
			Accent:         ui.Hex("#0a84ff"),
			AccentSoft:     ui.RGBA(10, 132, 255, 0.18),
			AccentHalo:     ui.RGBA(10, 132, 255, 0.24),
			Success:        ui.Hex("#30d158"),
			SuccessSoft:    ui.RGBA(48, 209, 88, 0.16),
			Warning:        ui.Hex("#ff9f0a"),
			WarningSoft:    ui.RGBA(255, 159, 10, 0.16),
			Danger:         ui.Hex("#ff453a"),
			DangerSoft:     ui.RGBA(255, 69, 58, 0.16),
		}
	}
	shellBg := ui.Hex("#f3f3f5")
	if vibrancy {
		shellBg = ui.RGBA(243, 243, 245, 0.72)
	}
	return Palette{
		Dark:           false,
		ShellBg:        shellBg,
		SheetBg:        ui.Hex("#ffffff"),
		SheetBorder:    ui.RGBA(0, 0, 0, 0.065),
		Bg:             ui.Hex("#ffffff"),
		SubtleBg:       ui.Hex("#f5f5f7"),
		SidebarBg:      shellBg,
		CardBg:         ui.Hex("#ffffff"),
		ElevatedBg:     ui.Hex("#f4f4f6"),
		CTABg:          ui.Hex("#ffffff"),
		CTABorder:      ui.RGBA(0, 0, 0, 0.085),
		TrayBg:         ui.Hex("#f4f4f6"),
		TrayBorder:     ui.RGBA(0, 0, 0, 0.055),
		ComposerBg:     ui.Hex("#ffffff"),
		ComposerBorder: ui.RGBA(0, 0, 0, 0.075),
		LaunchBg:       ui.Hex("#1d1d1f"),
		LaunchFg:       ui.Hex("#ffffff"),
		PillBg:         ui.RGBA(0, 0, 0, 0.025),
		PillBorder:     ui.RGBA(0, 0, 0, 0.075),
		HoverBg:        ui.RGBA(0, 0, 0, 0.042),
		ActiveNavBg:    ui.RGBA(0, 0, 0, 0.062),
		Border:         ui.RGBA(0, 0, 0, 0.075),
		Text:           ui.Hex("#1d1d1f"),
		Muted:          ui.Hex("#6e6e73"),
		SubtleText:     ui.Hex("#8e8e93"),
		Accent:         ui.Hex("#007aff"),
		AccentSoft:     ui.RGBA(0, 122, 255, 0.11),
		AccentHalo:     ui.RGBA(0, 122, 255, 0.16),
		Success:        ui.Hex("#28cd41"),
		SuccessSoft:    ui.RGBA(40, 205, 65, 0.13),
		Warning:        ui.Hex("#ff9500"),
		WarningSoft:    ui.RGBA(255, 149, 0, 0.13),
		Danger:         ui.Hex("#ff3b30"),
		DangerSoft:     ui.RGBA(255, 59, 48, 0.13),
	}
}

type navEntry struct {
	nav    string
	termID string
}

// RootView owns client-wide UI state across frames and delegates rendering to specialized panels.
type RootView struct {
	Store       *core.Store
	Client      *core.ControllerClient
	Bridge      core.HostBridge
	Audio       *core.AudioStream
	Clipboard   *core.ClipboardSync
	Devices     *core.AccountDeviceService
	Terminals   *surfaces.TerminalManager
	MacBrowser  *surfaces.MacOSWindowSurface
	MacClaude   *surfaces.MacOSWindowSurface
	VNC         *surfaces.VNCSurfaceManager
	VNCBridge   *surfaces.VNCBridge

	Invalidate func()

	mu               sync.Mutex
	activeNav        string
	returnNav        string
	lastSettingsNav  string
	navBack          []navEntry
	navForward       []navEntry
	sidebarWidth     float32
	sidebarCollapsed bool
	activeTermID     string
	expandedProjects map[string]bool
	showJobLog       bool
	maintModal       *macOSMaintenanceModal
	projectApproval  *macOSProjectApprovalModal
	projectOpenMu    sync.Mutex

	account      accountState
	onboarding   onboardingState
	workbench    workbenchState
	browser      browserViewState
	proxy        proxyState
	safety       safetyViewState
	claudeAcct   claudeAccountsState
	tailscale    tailscaleState
	remoteHosts  remoteHostsState
	browserMgmt  browserMgmtState
	settings     settingsViewState

	pendingToastMu sync.Mutex
	pendingToasts  []string
}

type macOSMaintenanceModal struct {
	purpose string
	surface *surfaces.MacOSLoginSurface
}

func NewRootView(
	store *core.Store,
	bridge core.HostBridge,
	audio *core.AudioStream,
	clip *core.ClipboardSync,
	termMgr *surfaces.TerminalManager,
	macBrowser *surfaces.MacOSWindowSurface,
	macClaude *surfaces.MacOSWindowSurface,
	vncMgr *surfaces.VNCSurfaceManager,
	vncBridge *surfaces.VNCBridge,
	invalidate func(),
) *RootView {
	client := store.Client()
	snap := store.Snapshot()
	w := snap.ClientPrefs.SidebarWidth
	if w < 200 || w > 360 {
		w = 248
	}
	rv := &RootView{
		Store:            store,
		Client:           client,
		Bridge:           bridge,
		Audio:            audio,
		Clipboard:        clip,
		Devices:          core.NewAccountDeviceService(client),
		Terminals:        termMgr,
		MacBrowser:       macBrowser,
		MacClaude:        macClaude,
		VNC:              vncMgr,
		VNCBridge:        vncBridge,
		Invalidate:       invalidate,
		activeNav:        NavTerminal,
		returnNav:        NavTerminal,
		lastSettingsNav:  NavProxy,
		expandedProjects: map[string]bool{},
		sidebarWidth:     w,
	}
	rv.workbench.dockMode = "claude"
	rv.workbench.isolationLabel = "默认隔离"
	rv.proxy.portStr = "7890"
	rv.proxy.intervalStr = "24"
	rv.remoteHosts.form.Port = 22
	rv.remoteHosts.portStr = "22"
	rv.remoteHosts.form.Auth.Kind = "agent"
	rv.remoteHosts.form.Platform = "linux"
	rv.settings.resourceCPUs = 4
	rv.settings.resourceMem = 8
	rv.settings.resourceDisk = 64

	store.SetOnToast(func(_ string, msg string) {
		rv.PushToast(msg)
	})
	return rv
}

func (r *RootView) PushToast(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	r.pendingToastMu.Lock()
	r.pendingToasts = append(r.pendingToasts, msg)
	r.pendingToastMu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}
}

// IsSettingsNav reports whether nav belongs to the unified Settings interface.
func IsSettingsNav(nav string) bool {
	switch nav {
	case NavProxy, NavSafety, NavTailscale, NavRemoteHosts, NavClaudeAccounts, NavBrowserMgmt, NavSettings:
		return true
	default:
		return false
	}
}

func (r *RootView) pushNavHistoryLocked(prevNav, prevTerm, nextNav, nextTerm string) {
	if prevNav == nextNav && prevTerm == nextTerm {
		return
	}
	r.navBack = append(r.navBack, navEntry{nav: prevNav, termID: prevTerm})
	if len(r.navBack) > 32 {
		r.navBack = r.navBack[len(r.navBack)-32:]
	}
	r.navForward = nil
}

func (r *RootView) CanGoBack() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.navBack) > 0
}

func (r *RootView) CanGoForward() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.navForward) > 0
}

func (r *RootView) GoBack() {
	r.mu.Lock()
	if len(r.navBack) == 0 {
		r.mu.Unlock()
		return
	}
	cur := navEntry{nav: r.activeNav, termID: r.activeTermID}
	prev := r.navBack[len(r.navBack)-1]
	r.navBack = r.navBack[:len(r.navBack)-1]
	r.navForward = append(r.navForward, cur)
	if IsSettingsNav(prev.nav) {
		r.lastSettingsNav = prev.nav
	}
	r.activeNav = prev.nav
	r.activeTermID = prev.termID
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}
}

func (r *RootView) GoForward() {
	r.mu.Lock()
	if len(r.navForward) == 0 {
		r.mu.Unlock()
		return
	}
	cur := navEntry{nav: r.activeNav, termID: r.activeTermID}
	next := r.navForward[len(r.navForward)-1]
	r.navForward = r.navForward[:len(r.navForward)-1]
	r.navBack = append(r.navBack, cur)
	if IsSettingsNav(next.nav) {
		r.lastSettingsNav = next.nav
	}
	r.activeNav = next.nav
	r.activeTermID = next.termID
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}
}

func (r *RootView) navigateTo(nav, termID string) {
	if nav == NavClaudeDesktop {
		nav = NavTerminal
	}
	r.mu.Lock()
	prevNav, prevTerm := r.activeNav, r.activeTermID
	if !IsSettingsNav(prevNav) && IsSettingsNav(nav) {
		r.returnNav = prevNav
	}
	if IsSettingsNav(nav) {
		r.lastSettingsNav = nav
	}
	r.pushNavHistoryLocked(prevNav, prevTerm, nav, termID)
	r.activeNav = nav
	r.activeTermID = termID
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}
}

func (r *RootView) SelectNav(section string) {
	if section == NavClaudeDesktop {
		section = NavTerminal
	}
	r.mu.Lock()
	termID := r.activeTermID
	if !IsSettingsNav(section) && section != NavTerminal {
		termID = ""
	}
	r.mu.Unlock()
	r.navigateTo(section, termID)
}

func (r *RootView) OpenSettings() {
	r.mu.Lock()
	target := r.lastSettingsNav
	if target == "" {
		target = NavProxy
	}
	prevNav, prevTerm := r.activeNav, r.activeTermID
	if !IsSettingsNav(prevNav) {
		r.returnNav = prevNav
	}
	r.pushNavHistoryLocked(prevNav, prevTerm, target, prevTerm)
	r.activeNav = target
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}
}

func (r *RootView) CloseSettings() {
	r.mu.Lock()
	ret := r.returnNav
	if ret == "" || IsSettingsNav(ret) {
		ret = NavTerminal
	}
	prevNav, prevTerm := r.activeNav, r.activeTermID
	r.pushNavHistoryLocked(prevNav, prevTerm, ret, prevTerm)
	r.activeNav = ret
	r.mu.Unlock()
	if r.Invalidate != nil {
		r.Invalidate()
	}
}

func (r *RootView) SelectProjectHome(workspace string) {
	r.navigateTo(NavTerminal, "")
	if workspace != "" && workspace != r.Store.Snapshot().Status.Workspace {
		go r.activateProject(workspace, false)
	}
}

func (r *RootView) ActiveNav() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeNav
}

func (r *RootView) OpenDiagnosticsExport() {
	if r.Bridge == nil {
		return
	}
	go func() {
		dest, err := r.Bridge.SaveDialog(core.NativeDialogOptions{
			Title:       "导出诊断包",
			DefaultPath: "cage-diagnostics.zip",
			ButtonLabel: "导出",
		})
		if err != nil || dest == "" {
			return
		}
		res, err := r.Client.RunFileCommand(context.Background(), "diagnostics", dest)
		if err != nil {
			r.PushToast("导出诊断包失败：" + err.Error())
			return
		}
		_ = res
		r.PushToast("已导出诊断包至：" + dest)
		_ = r.Bridge.ShowItemInFolder(dest)
	}()
}

// View is the root MyGo ui.View entry point called on the UI thread for every frame.
func (r *RootView) View(c *ui.Context) {
	r.drainToasts(c)
	snap := r.Store.Snapshot()
	ApplyThemePreference(c, snap.ClientPrefs.ThemeMode)
	pal := PaletteFor(c)
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(pal.ShellBg)
	}

	r.Terminals.SetStyle(snap.Appearance.CodeFontSize, pal.Dark)
	r.Terminals.Reconcile(snap.Terminals)

	// Keep guest media streams synchronized with environment readiness & preferences.
	r.Audio.SetMuted(snap.ClientPrefs.AudioMuted)
	r.Audio.SetVolume(snap.ClientPrefs.AudioVolume)
	streamActive := snap.Connected && !snap.Locked && snap.Account.Unlocked && snap.Status.Ready && snap.Status.VMRunning
	r.Audio.EnsureRunning(context.Background(), streamActive && !snap.ClientPrefs.AudioMuted)
	r.Clipboard.EnsureRunning(context.Background(), streamActive)

	if snap.Booting {
		r.renderBootLoading(c, pal)
		return
	}
	if snap.BootError != "" && !snap.Connected {
		r.renderBootError(c, pal, snap)
		return
	}
	if snap.StatusLoaded && snap.Status.StorageRecovery.Required {
		r.renderStorageRecovery(c, pal, snap)
		return
	}
	if snap.Connected && ((snap.Context.ClientOnly && snap.Context.Mode != "remote") || (snap.Context.DesktopGateway && snap.Context.Mode == "none")) {
		r.renderRemoteHostsView(c, pal, snap)
		return
	}
	if !snap.AccountLoaded {
		r.renderBootLoading(c, pal)
		return
	}
	r.account.mu.Lock()
	hasPendingRK := r.account.pendingRecoveryKey != ""
	r.account.mu.Unlock()
	if hasPendingRK || !snap.Account.Exists || snap.Locked || !snap.Account.Unlocked {
		r.renderAccountGate(c, pal, snap)
		return
	}
	if snap.Context.Mode != "remote" {
		if !snap.InitLoaded {
			r.renderBootLoading(c, pal)
			return
		}
		if snap.Account.InitialMacSetup || snap.Init.Required {
			if snap.Account.MacOSAccountHost && !snap.Account.MacOSCredentialsReady {
				r.renderMacOSCredentialsGate(c, pal, snap)
				return
			}
			r.renderOnboarding(c, pal, snap)
			return
		}
		if snap.Account.MacOSAccountHost && snap.Account.GuestSystem == "macos" && !snap.Account.MacOSCredentialsReady {
			r.renderMacOSCredentialsGate(c, pal, snap)
			return
		}
	}
	r.renderWorkbench(c, pal, snap)
}

func (r *RootView) drainToasts(c *ui.Context) {
	r.pendingToastMu.Lock()
	items := r.pendingToasts
	r.pendingToasts = nil
	r.pendingToastMu.Unlock()
	for _, msg := range items {
		c.Toast(msg)
	}
}

// ApplyThemePreference synchronizes MyGo ThemeSource without thrashing.
func ApplyThemePreference(c *ui.Context, mode string) {
	if c == nil {
		return
	}
	var want *ui.Theme
	switch mode {
	case "dark":
		want = ui.DarkTheme()
	case "light":
		want = ui.LightTheme()
	default:
		if c.Theme() != nil && c.Theme().Dark {
			want = ui.DarkTheme()
		} else {
			want = ui.LightTheme()
		}
	}
	if want != nil {
		if want.Dark {
			want = want.WithAccent(ui.Hex("#0a84ff"))
			want.Background = ui.Hex("#222226")
			want.Surface = ui.Hex("#2e2e34")
			want.SurfaceHover = ui.Hex("#3a3a41")
			want.SurfacePressed = ui.Hex("#46464e")
			want.Border = ui.RGBA(255, 255, 255, 0.10)
			want.Text = ui.Hex("#f5f5f7")
			want.TextMuted = ui.Hex("#a1a1a6")
		} else {
			want = want.WithAccent(ui.Hex("#007aff"))
			want.Background = ui.Hex("#ffffff")
			want.Surface = ui.Hex("#f4f4f6")
			want.SurfaceHover = ui.Hex("#eaecef")
			want.SurfacePressed = ui.Hex("#dfe2e7")
			want.Border = ui.RGBA(0, 0, 0, 0.085)
			want.Text = ui.Hex("#1d1d1f")
			want.TextMuted = ui.Hex("#6e6e73")
		}
		want.Font = "-apple-system, SF Pro Text, PingFang SC, Helvetica Neue, sans-serif"
		want.Radius = 8
		c.SetTheme(want)
	}
}

// SyncNativeAppTheme mirrors client theme preference onto mygo.Theme (safe only when app is running).
func SyncNativeAppTheme(mode string) {
	switch mode {
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

// Shared UI card & layout helpers used across all views to avoid repetition.

func Card(c *ui.Context, pal Palette, fn func()) ui.Element {
	col := ui.Column(c).
		Background(pal.CardBg).
		Border(1, pal.Border).
		Radius(12).
		Padding(16, 18).
		Gap(10)
	if !pal.Dark {
		col.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.035))
	}
	return col.Children(fn)
}

func InsetDivider(c *ui.Context, pal Palette) {
	ui.Box(c).FillWidth().Height(1).Background(pal.Border)
}

func SectionHeading(c *ui.Context, pal Palette, title, subtitle string) {
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(pal.Text)
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(12).TextColor(pal.Muted)
		}
	})
}

func PillBadge(c *ui.Context, label string, fg, bg ui.Color) ui.Element {
	return ui.Box(c).Background(bg).Radius(999).Padding(2, 9).Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg)
	})
}

func ErrorBanner(c *ui.Context, pal Palette, msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	ui.Row(c).Background(pal.DangerSoft).Border(1, pal.Danger).Radius(8).Padding(9, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, msg).FontSize(12).TextColor(pal.Danger).Grow(1)
	})
}

func InfoBanner(c *ui.Context, pal Palette, msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	ui.Row(c).Background(pal.AccentSoft).Border(1, pal.Accent).Radius(8).Padding(9, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, msg).FontSize(12).TextColor(pal.Accent).Grow(1)
	})
}

func KeyValueRow(c *ui.Context, pal Palette, label, value string) {
	ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(16).Padding(4, 0).Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(pal.Text)
		ui.Text(c, value).FontSize(13).TextColor(pal.Muted)
	})
}

// PageScroll centers a maxWidth content column inside a transparent scrollable container
// so secondary panels inherit the floating SheetBg seamlessly.
func PageScroll(c *ui.Context, pal Palette, maxWidth, pad float32, fn func()) {
	if maxWidth > 860 {
		maxWidth = 860
	}
	_ = pal
	ui.Scroll(c).Fill().Background(ui.Transparent).Padding(24, 32).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Box(c).MaxWidth(maxWidth).FillWidth().Children(fn)
		})
	})
}

// TitleBarClearance adds a draggable top strip for full-window views without a sidebar
// so macOS traffic lights never overlap content.
func TitleBarClearance(c *ui.Context) {
	bar := c.TitleBar()
	if bar.Height > 0 {
		ui.Box(c).FillWidth().Height(bar.Bottom + 6).DragWindow()
	}
}
