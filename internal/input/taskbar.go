package input

import (
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

// Launcher starts a process on the target desktop (supplied by the session
// manager so this package stays free of process-creation logic).
type Launcher func(exe, args string) error

var (
	tbMu  sync.RWMutex
	tbCfg = winproc.DefaultTaskbarConfig()
)

// SetTaskbarConfig replaces the taskbar slot table (config-file override).
func SetTaskbarConfig(c winproc.TaskbarConfig) {
	if len(c.Buttons) == 0 {
		return
	}
	if c.BtnLeft == 0 {
		c.BtnLeft = 48
	}
	if c.BtnWidth == 0 {
		c.BtnWidth = 48
	}
	tbMu.Lock()
	tbCfg = c
	tbMu.Unlock()
}

// GetTaskbarConfig returns the active taskbar slot table.
func GetTaskbarConfig() winproc.TaskbarConfig {
	tbMu.RLock()
	defer tbMu.RUnlock()
	return tbCfg
}

// MaybeTaskbar turns a click on Shell_TrayWnd into the equivalent window
// management action. It returns nil when the click is not on the taskbar.
func MaybeTaskbar(hdesk windows.Handle, x, y int32, top uintptr, desktop string, launch Launcher) map[string]any {
	if top == 0 || win32.GetClassName(top) != "Shell_TrayWnd" {
		return nil
	}
	return taskbarAction(hdesk, x, y, top, desktop, launch)
}

func taskbarAction(hdesk windows.Handle, x, y int32, tray uintptr, desktop string, launch Launcher) map[string]any {
	rects := winproc.TaskbarRects(tray)
	var shellPID uint32
	if _, pid := win32.GetWindowThreadProcessID(tray); pid != 0 {
		shellPID = pid
	}
	in := func(name string) bool {
		r, ok := rects[name]
		if !ok {
			return false
		}
		return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
	}
	if in("Start") {
		return map[string]any{"ok": true, "method": "taskbar", "action": "start",
			"detail": "开始按钮：v1 最佳努力（开始菜单需真实输入通道）"}
	}
	if in("TrayShowDesktopButtonWClass") {
		apps := winproc.AppWindows(hdesk, shellPID, nil)
		var visible []winproc.WindowInfo
		for _, a := range apps {
			if !win32.IsIconic(a.Hwnd) {
				visible = append(visible, a)
			}
		}
		if len(visible) > 0 {
			for _, a := range visible {
				win32.ShowWindow(a.Hwnd, win32.SWMinimize)
			}
			return map[string]any{"ok": true, "method": "taskbar",
				"action": "show_desktop_minimize",
				"detail": fmt.Sprintf("已最小化 %d 个应用窗", len(visible))}
		}
		if len(apps) > 0 {
			for _, a := range apps {
				win32.ShowWindow(a.Hwnd, win32.SWRestore)
			}
			return map[string]any{"ok": true, "method": "taskbar",
				"action": "show_desktop_restore",
				"detail": fmt.Sprintf("已恢复 %d 个应用窗", len(apps))}
		}
		return map[string]any{"ok": true, "method": "taskbar",
			"action": "show_desktop", "detail": "无应用窗可切换"}
	}
	if in("MSTaskListWClass") || in("TrayNotifyWnd") {
		if r := taskbarIndexAction(hdesk, x, shellPID, desktop, launch); r != nil {
			return r
		}
		apps := winproc.AppWindows(hdesk, shellPID, nil)
		if len(apps) > 0 {
			pick := apps[0]
			note := "已激活 " + win32.GetWindowText(pick.Hwnd)
			if len(apps) > 1 {
				var iconic *winproc.WindowInfo
				for i := range apps {
					if win32.IsIconic(apps[i].Hwnd) {
						iconic = &apps[i]
						break
					}
				}
				if iconic != nil {
					pick = *iconic
				}
				note = fmt.Sprintf("已激活 %s（任务栏共 %d 个应用按钮，取最前）",
					win32.GetWindowText(pick.Hwnd), len(apps))
			}
			if win32.IsIconic(pick.Hwnd) {
				win32.ShowWindow(pick.Hwnd, win32.SWRestore)
			}
			win32.SetForegroundWindow(pick.Hwnd)
			return map[string]any{"ok": true, "method": "taskbar",
				"action": "activate", "detail": note}
		}
		if pinned := pinnedTaskbarApps(); len(pinned) > 0 {
			exe := pinned[0]
			if desktop != "" && launch != nil {
				if err := launch(exe, ""); err != nil {
					return map[string]any{"ok": true, "method": "taskbar",
						"action": "launch_pinned", "detail": "固定项启动失败: " + err.Error()}
				}
				return map[string]any{"ok": true, "method": "taskbar",
					"action": "launch_pinned", "detail": "已启动固定项 " + exe}
			}
			return map[string]any{"ok": true, "method": "taskbar",
				"action": "pinned", "detail": "固定项 " + exe + "（v1 未自动启动）"}
		}
		return map[string]any{"ok": true, "method": "taskbar",
			"action": "app_button", "detail": "任务栏无运行中/固定应用"}
	}
	return nil
}

// taskbarIndexAction maps x onto the configured slot table.
func taskbarIndexAction(hdesk windows.Handle, x int32, shellPID uint32, desktop string, launch Launcher) map[string]any {
	cfg := GetTaskbarConfig()
	if x < cfg.BtnLeft || cfg.BtnWidth <= 0 {
		return nil
	}
	idx := int((x - cfg.BtnLeft) / cfg.BtnWidth)
	if idx < 0 || idx >= len(cfg.Buttons) {
		return nil
	}
	btn := cfg.Buttons[idx]
	apps := winproc.AppWindows(hdesk, shellPID, nil)
	var match []winproc.WindowInfo
	for _, a := range apps {
		ok := false
		for _, c := range btn.Classes {
			if a.Class == c {
				ok = true
				break
			}
		}
		if !ok && len(btn.ExeNames) > 0 {
			exe := winproc.CachedProcessName(a.PID)
			for _, n := range btn.ExeNames {
				if exe == n {
					ok = true
					break
				}
			}
		}
		if ok {
			match = append(match, a)
		}
	}
	if len(match) > 0 {
		pick := match[0]
		for _, a := range match {
			if win32.IsIconic(a.Hwnd) {
				pick = a
				break
			}
		}
		for _, a := range match {
			if win32.IsIconic(a.Hwnd) {
				win32.ShowWindow(a.Hwnd, win32.SWRestore)
			}
		}
		win32.ShowWindow(pick.Hwnd, win32.SWRestore)
		win32.SetForegroundWindow(pick.Hwnd)
		return map[string]any{"ok": true, "method": "taskbar",
			"action": "activate_by_index",
			"detail": fmt.Sprintf("按钮#%d → %s（匹配 %d 窗）", idx+1, btn.Key, len(match))}
	}
	if btn.Exe == "" {
		return map[string]any{"ok": true, "method": "taskbar",
			"action": "noop_by_index",
			"detail": fmt.Sprintf("按钮#%d 无运行中窗且无固定目标", idx+1)}
	}
	if desktop == "" || launch == nil {
		return map[string]any{"ok": true, "method": "taskbar",
			"action": "launch_by_index",
			"detail": fmt.Sprintf("按钮#%d 需启动 %s（缺 desktop 名）", idx+1, btn.Exe)}
	}
	if err := launch(btn.Exe, btn.Args); err != nil {
		return map[string]any{"ok": true, "method": "taskbar",
			"action": "launch_by_index",
			"detail": fmt.Sprintf("按钮#%d 启动失败 %s: %v", idx+1, btn.Exe, err)}
	}
	return map[string]any{"ok": true, "method": "taskbar",
		"action": "launch_by_index",
		"detail": fmt.Sprintf("按钮#%d 已启动 %s", idx+1, btn.Exe)}
}

func pinnedTaskbarApps() []string {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\Taskband`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	sub, err := registry.OpenKey(k, "Buttons", registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer sub.Close()
	names, err := sub.ReadValueNames(0)
	if err != nil {
		return nil
	}
	var out []string
	for _, name := range names {
		if s, _, err := sub.GetStringValue(name); err == nil && s != "" {
			out = append(out, s)
		}
	}
	return out
}