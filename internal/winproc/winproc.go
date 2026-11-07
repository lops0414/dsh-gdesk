// Package winproc holds window and process helpers shared by the desktop,
// capture and input layers. It only depends on internal/win32.
package winproc

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
)

// ShellClasses are top-level classes that belong to the desktop shell.
var ShellClasses = map[string]bool{
	"Progman":              true,
	"WorkerW":              true,
	"Shell_TrayWnd":        true,
	"Shell_SecondaryTrayWnd": true,
	"TaskListThumbnailWnd": true,
	"ForegroundStaging":    true,
	"SysShadow":            true,
}

// WindowInfo is the cheap, cross-thread-safe subset of window metadata.
type WindowInfo struct {
	Hwnd    uintptr
	Class   string
	Visible bool
	PID     uint32
}

// WindowInfoFast queries only kernel-local properties (no WM_GETTEXT), which
// is safe on a frozen desktop.
func WindowInfoFast(hwnd uintptr) WindowInfo {
	_, pid := win32.GetWindowThreadProcessID(hwnd)
	return WindowInfo{
		Hwnd:    hwnd,
		Class:   win32.GetClassName(hwnd),
		Visible: win32.IsWindowVisible(hwnd),
		PID:     pid,
	}
}

// WindowInfoFull additionally reads the title and rectangle. GetWindowTextW
// is a cross-thread message and can block on a frozen desktop.
func WindowInfoFull(hwnd uintptr) (class, title string, visible bool, rect windows.Rect) {
	class = win32.GetClassName(hwnd)
	title = win32.GetWindowText(hwnd)
	visible = win32.IsWindowVisible(hwnd)
	rect, _ = win32.GetWindowRect(hwnd)
	return
}

// DesktopWindows enumerates the top-level windows of a desktop handle.
func DesktopWindows(hdesk windows.Handle) []uintptr {
	type res struct{ hs []uintptr }
	ch := make(chan res, 1)
	go func() { ch <- res{win32.EnumDesktopWindows(hdesk)} }()
	select {
	case r := <-ch:
		return r.hs
	case <-time.After(3 * time.Second):
		// A blocked window thread can hang EnumDesktopWindows; report nothing
		// rather than hanging the caller.
		return nil
	}
}

// ShellPIDs returns the desktop shell PID plus our own PID; those processes
// must never be terminated by close/sweep.
func ShellPIDs() map[uint32]bool {
	pids := map[uint32]bool{uint32(os.Getpid()): true}
	if sh := win32.GetShellWindow(); sh != 0 {
		if _, pid := win32.GetWindowThreadProcessID(sh); pid != 0 {
			pids[pid] = true
		}
	}
	return pids
}

// KillablePIDs returns PIDs that own visible, non-shell top-level windows on
// the given desktop, excluding the shell and ourselves.
func KillablePIDs(hdesk windows.Handle) []uint32 {
	excluded := ShellPIDs()
	seen := map[uint32]bool{}
	for _, h := range DesktopWindows(hdesk) {
		info := WindowInfoFast(h)
		if info.Class == "" || ShellClasses[info.Class] || !info.Visible {
			continue
		}
		if info.PID != 0 && !excluded[info.PID] {
			seen[info.PID] = true
		}
	}
	out := make([]uint32, 0, len(seen))
	for pid := range seen {
		out = append(out, pid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// TerminatePIDs terminates each PID; returns pid->exitCode (0 means failed).
func TerminatePIDs(pids []uint32) map[uint32]uint32 {
	out := map[uint32]uint32{}
	for _, pid := range pids {
		code, ok := win32.TerminateProcessByPID(pid)
		if !ok {
			out[pid] = 0
			continue
		}
		out[pid] = code
	}
	return out
}

// WaitExited polls until all PIDs are gone or the timeout elapses; it
// re-terminates survivors.
func WaitExited(pids []uint32, timeout time.Duration) []uint32 {
	deadline := time.Now().Add(timeout)
	alive := append([]uint32(nil), pids...)
	for len(alive) > 0 && time.Now().Before(deadline) {
		still := alive[:0]
		for _, pid := range alive {
			if !ProcessAlive(pid) {
				continue
			}
			still = append(still, pid)
		}
		alive = still
		if len(alive) > 0 {
			for _, pid := range alive {
				win32.TerminateProcessByPID(pid)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	return alive
}

// ProcessAlive reports whether pid still has a running process.
func ProcessAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// ProcessName returns the lower-case executable file name for a PID.
func ProcessName(pid uint32) string {
	path := win32.QueryFullProcessImageName(pid)
	if path == "" {
		return ""
	}
	return strings.ToLower(filepath.Base(path))
}

var exeNameCache sync.Map

// CachedProcessName is ProcessName with a memo (the taskbar path calls it a
// lot and the mapping never changes for a live PID).
func CachedProcessName(pid uint32) string {
	if v, ok := exeNameCache.Load(pid); ok {
		return v.(string)
	}
	name := ProcessName(pid)
	exeNameCache.Store(pid, name)
	return name
}

// nonAppClasses are per-process helper/overlay windows that must never be
// mistaken for the application's main window.
var nonAppClasses = map[string]bool{
	"UAC_InputIndicatorOverlayWnd": true,
	"UAC Input Indicator":          true,
	"Touch Tooltip Window":         true,
	"CicLoaderWndClass":            true,
	"CiceroUIWndFrame":             true,
	"IME":                          true,
	"MSCTFIME UI":                  true,
	"Default IME":                  true,
}

// IsAppClass reports whether a class looks like a real application window.
func IsAppClass(cls string) bool {
	if cls == "" || ShellClasses[cls] || cls == "Static" {
		return false
	}
	return !nonAppClasses[cls]
}

// IsHitTestClass keeps shell windows (taskbar) but drops helper overlays.
func IsHitTestClass(cls string) bool {
	if cls == "" || cls == "Static" {
		return false
	}
	return !nonAppClasses[cls]
}

// IsHelperClass reports per-process helper/overlay windows that should be
// ignored when composing a desktop frame (their PrintWindow result is black).
func IsHelperClass(cls string) bool { return nonAppClasses[cls] }

// FindFirstWindowOfPID polls a desktop for the first visible, app-sized
// window owned by pid. Small helper/overlay windows are skipped so the caller
// gets the real main window.
func FindFirstWindowOfPID(hdesk windows.Handle, pid uint32, timeout time.Duration) (hwnd uintptr, title string, rect windows.Rect, ok bool) {
	deadline := time.Now().Add(timeout)
	for {
		type res struct {
			hwnd  uintptr
			title string
			rect  windows.Rect
		}
		ch := make(chan res, 1)
		go func() {
			var fallback res
			for _, h := range win32.EnumDesktopWindows(hdesk) {
				_, p := win32.GetWindowThreadProcessID(h)
				if p != pid || !win32.IsWindowVisible(h) {
					continue
				}
				cls := win32.GetClassName(h)
				if !IsAppClass(cls) {
					continue
				}
				_, t, _, r := WindowInfoFull(h)
				cand := res{h, t, r}
				if r.Right-r.Left >= 200 && r.Bottom-r.Top >= 120 {
					ch <- cand
					return
				}
				if fallback.hwnd == 0 {
					fallback = cand
				}
			}
			ch <- fallback
		}()
		select {
		case r := <-ch:
			if r.hwnd != 0 {
				return r.hwnd, r.title, r.rect, true
			}
		case <-time.After(time.Second):
			// enumeration hung; retry until the overall deadline
		}
		if timeout <= 0 || time.Now().After(deadline) {
			return 0, "", windows.Rect{}, false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TaskbarRects returns the screen rectangles of the shell tray's children,
// keyed by class name.
func TaskbarRects(tray uintptr) map[string]windows.Rect {
	out := map[string]windows.Rect{}
	interesting := map[string]bool{
		"Start": true, "MSTaskListWClass": true, "TrayNotifyWnd": true,
		"TrayShowDesktopButtonWClass": true, "TrayClockWClass": true,
	}
	for _, h := range win32.EnumChildWindows(tray) {
		cls := win32.GetClassName(h)
		if !interesting[cls] || !win32.IsWindowVisible(h) {
			continue
		}
		if r, ok := win32.GetWindowRect(h); ok {
			out[cls] = r
		}
	}
	return out
}

// AppWindows lists non-shell application windows (including minimized) in
// Z-order. excludePID drops one process unless the class is allow-listed.
func AppWindows(hdesk windows.Handle, excludePID uint32, allowClasses []string) []WindowInfo {
	me := uint32(os.Getpid())
	var out []WindowInfo
	for _, h := range DesktopWindows(hdesk) {
		info := WindowInfoFast(h)
		if info.Class == "" || info.PID == me || info.Class == "Static" || ShellClasses[info.Class] {
			continue
		}
		if excludePID != 0 && info.PID == excludePID {
			allowed := false
			for _, c := range allowClasses {
				if info.Class == c {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
		}
		r, ok := win32.GetWindowRect(h)
		if !ok || r.Right-r.Left <= 4 || r.Bottom-r.Top <= 4 {
			continue
		}
		iconic := win32.IsIconic(h)
		if !info.Visible && !iconic {
			continue
		}
		out = append(out, info)
	}
	return out
}

// TaskbarButton describes one taskbar slot mapping.
type TaskbarButton struct {
	Key      string   `json:"key"`
	Exe      string   `json:"exe"`
	Args     string   `json:"args"`
	ExeNames []string `json:"exeNames"`
	Classes  []string `json:"classes"`
}

// TaskbarConfig is the (configurable) taskbar slot table and geometry.
type TaskbarConfig struct {
	BtnLeft int32           `json:"btnLeft"`
	BtnWidth int32          `json:"btnWidth"`
	Buttons []TaskbarButton `json:"buttons"`
}

// DefaultTaskbarConfig reproduces the upstream hard-coded table verbatim.
func DefaultTaskbarConfig() TaskbarConfig {
	return TaskbarConfig{
		BtnLeft:  48,
		BtnWidth: 48,
		Buttons: []TaskbarButton{
			{Key: "wps", Exe: `D:\Tools\WPS Office\ksolaunch.exe`,
				Args:     "/prometheus /fromksolaunch /from=taskbar",
				ExeNames: []string{"ksolaunch.exe", "wps.exe", "wpscloudsvr.exe", "et.exe", "wpp.exe"}},
			{Key: "vscode", Exe: `D:\Tools\Microsoft VS Code\Code.exe`,
				ExeNames: []string{"code.exe"}},
			{Key: "chrome", Exe: `C:\Program Files\Google\Chrome\Application\chrome.exe`,
				ExeNames: []string{"chrome.exe"}},
			{Key: "explorer", Exe: `C:\Windows\explorer.exe`,
				ExeNames: []string{"explorer.exe"}, Classes: []string{"CabinetWClass"}},
			{Key: "unknown"},
			{Key: "chrome", Exe: `C:\Program Files\Google\Chrome\Application\chrome.exe`,
				ExeNames: []string{"chrome.exe"}},
		},
	}
}