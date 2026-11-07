package input

import (
	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
)

// TryNonclient implements upstream `_try_nonclient_action`: when a click lands
// on a standard DWM caption button, send the equivalent window-management
// message instead of a client-area click. Self-drawn captions (Electron etc.)
// are recognised by their midpoint HTCLIENT and pass through unchanged.
func TryNonclient(top uintptr, x, y int32) (map[string]any, bool) {
	if top == 0 {
		return nil, false
	}
	style := win32.GetWindowLong(top, win32.GWLStyle)
	if style&win32.WSCaption == 0 {
		return nil, false
	}
	lp := uintptr(uint32(uint16(x)) | uint32(uint16(y))<<16)
	code := int32(win32.SendMessage(top, win32.WMNCHitTest, 0, lp))
	if code != win32.HTClose && code != win32.HTMinButton &&
		code != win32.HTMaxButton && code != win32.HTNCButton && code != win32.HTCaption {
		return nil, false
	}
	r, ok := win32.GetWindowRect(top)
	if !ok {
		return nil, false
	}
	if code == win32.HTCaption {
		off := r.Right - x
		if off > 135 || y < r.Top || y >= r.Top+40 {
			return nil, false
		}
		switch {
		case off <= 45:
			code = win32.HTClose
		case off <= 90:
			code = win32.HTMaxButton
		default:
			code = win32.HTMinButton
		}
		if !dwmCaption(top, r) {
			return nil, false
		}
	}
	if code == win32.HTNCButton {
		off := r.Right - x
		if off > 135 {
			return nil, false
		}
		switch {
		case off <= 45:
			code = win32.HTClose
		case off <= 90:
			code = win32.HTMaxButton
		default:
			code = win32.HTMinButton
		}
		if !dwmCaption(top, r) {
			return nil, false
		}
	}
	var okPost bool
	var action string
	switch code {
	case win32.HTClose:
		okPost = win32.PostMessage(top, win32.WMClose, 0, 0)
		action = "close"
	case win32.HTMinButton:
		okPost = win32.PostMessage(top, win32.WMSysCommand, uintptr(win32.SCMinimize), 0)
		action = "minimize"
	default:
		if win32.IsZoomed(top) {
			okPost = win32.PostMessage(top, win32.WMSysCommand, uintptr(win32.SCRestore), 0)
			action = "restore"
		} else {
			okPost = win32.PostMessage(top, win32.WMSysCommand, uintptr(win32.SCMaximize), 0)
			action = "maximize"
		}
	}
	return map[string]any{
		"ok": okPost, "method": "nonclient", "action": action, "hitcode": code,
	}, true
}

// dwmCaption distinguishes a real DWM caption (midpoint reports HTCAPTION)
// from an Electron self-drawn caption (midpoint reports HTCLIENT).
func dwmCaption(top uintptr, r windows.Rect) bool {
	midX := r.Left + (r.Right-r.Left)/2
	midY := r.Top + 13
	midLp := uintptr(uint32(uint16(midX)) | uint32(uint16(midY))<<16)
	mid := int32(win32.SendMessage(top, win32.WMNCHitTest, 0, midLp))
	return mid == win32.HTCaption
}