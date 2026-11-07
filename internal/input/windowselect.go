package input

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

// isTextClass recognises classic Edit controls and RichEdit variants
// (RichEditD2DPT is what the Windows 11 Notepad text area uses).
func isTextClass(cls string) bool {
	return cls == "Edit" || strings.HasPrefix(cls, "RichEdit")
}

var targetClassPriority = []string{"Notepad"}

func isSelfPID(pid uint32) bool { return pid == uint32(os.Getpid()) }

// FindEditChildFast finds the first visible Edit child using only
// kernel-local calls (safe on a frozen desktop).
func FindEditChildFast(top uintptr) uintptr {
	if top == 0 {
		return 0
	}
	for _, h := range win32.EnumChildWindows(top) {
		if isTextClass(win32.GetClassName(h)) && win32.IsWindowVisible(h) {
			return h
		}
	}
	return 0
}

// PickTopAndTargetFast mirrors upstream `_pick_top_and_target_fast`, with the
// same helpers it uses to avoid per-process overlay windows.
func PickTopAndTargetFast(hdesk windows.Handle) (top, target uintptr) {
	var firstBig, firstVisible uintptr
	for _, h := range winproc.DesktopWindows(hdesk) {
		info := winproc.WindowInfoFast(h)
		if !info.Visible || !winproc.IsAppClass(info.Class) {
			continue
		}
		if isSelfPID(info.PID) {
			continue
		}
		r, hasRect := win32.GetWindowRect(h)
		big := hasRect && r.Right-r.Left >= 300 && r.Bottom-r.Top >= 300
		if firstVisible == 0 {
			firstVisible = h
		}
		if big && firstBig == 0 {
			firstBig = h
		}
		for _, c := range targetClassPriority {
			if info.Class == c {
				top = h
				break
			}
		}
		if top != 0 {
			break
		}
	}
	if top == 0 {
		if firstBig != 0 {
			top = firstBig
		} else {
			top = firstVisible
		}
	}
	if top != 0 {
		target = FindEditChildFast(top)
	}
	return top, target
}

// HitTestWindow returns the topmost visible window containing (x,y) in screen
// coordinates; non-shell windows are considered before shell windows.
func HitTestWindow(hdesk windows.Handle, x, y int32) uintptr {
	type entry struct {
		hwnd uintptr
		r    windows.Rect
	}
	var nonShell, shell []entry
	for _, h := range winproc.DesktopWindows(hdesk) {
		info := winproc.WindowInfoFast(h)
		if !info.Visible || !winproc.IsHitTestClass(info.Class) || isSelfPID(info.PID) {
			continue
		}
		r, ok := win32.GetWindowRect(h)
		if !ok {
			continue
		}
		e := entry{h, r}
		if winproc.ShellClasses[info.Class] {
			shell = append(shell, e)
		} else {
			nonShell = append(nonShell, e)
		}
	}
	for _, bucket := range [][]entry{nonShell, shell} {
		for _, e := range bucket {
			if x >= e.r.Left && x < e.r.Right && y >= e.r.Top && y < e.r.Bottom {
				return e.hwnd
			}
		}
	}
	return 0
}

// EditChildAt returns the first visible Edit child whose rect contains the
// point, or 0 when the point is outside the text area.
func EditChildAt(top uintptr, x, y int32) uintptr {
	if top == 0 {
		return 0
	}
	for _, h := range win32.EnumChildWindows(top) {
		if !isTextClass(win32.GetClassName(h)) || !win32.IsWindowVisible(h) {
			continue
		}
		r, ok := win32.GetWindowRect(h)
		if !ok {
			continue
		}
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			return h
		}
	}
	return 0
}

// ChildAt returns the deepest visible child containing the point (used for
// the classic taskbar, whose buttons live in child windows).
func ChildAt(top uintptr, x, y int32) uintptr {
	var best uintptr
	for _, h := range win32.EnumChildWindows(top) {
		if !win32.IsWindowVisible(h) {
			continue
		}
		r, ok := win32.GetWindowRect(h)
		if !ok {
			continue
		}
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			deeper := ChildAt(h, x, y)
			if deeper != 0 {
				best = deeper
			} else {
				best = h
			}
		}
	}
	return best
}

// ClickTargetFor picks the click target: Edit child first, then (for the
// taskbar only) its deepest child, otherwise the top-level window.
func ClickTargetFor(top uintptr, x, y int32) uintptr {
	if t := EditChildAt(top, x, y); t != 0 {
		return t
	}
	if top != 0 && win32.GetClassName(top) == "Shell_TrayWnd" {
		return ChildAt(top, x, y)
	}
	return 0
}