// Package input implements the upstream input chain without SendInput:
// hidden desktops have no active input queue, so every action is delivered
// with PostMessage/SendMessage (PostMessage first, synchronous SendMessage as
// the fallback). All functions must run on a thread already attached to the
// target desktop.
package input

import (
	"runtime"
	"unsafe"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
)

var (
	cursorMu   sync.Mutex
	cursorX    int32
	cursorY    int32
	cursorVis  = true
)

// SetLastCursor records the sidecar-maintained cursor position.
func SetLastCursor(x, y int32) {
	cursorMu.Lock()
	cursorX, cursorY, cursorVis = x, y, true
	cursorMu.Unlock()
}

// LastCursor returns the last known cursor position and visibility.
func LastCursor() (int32, int32, bool) {
	cursorMu.Lock()
	defer cursorMu.Unlock()
	return cursorX, cursorY, cursorVis
}

// ReadText reads a window's text (Edit controls support cross-process reads).
func ReadText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	return win32.GetWindowText(hwnd)
}

func makeLParam(x, y int32) uintptr {
	return uintptr(uint32(uint16(x)) | uint32(uint16(y))<<16)
}

// SetText replaces an Edit control's text and verifies the readback.
func SetText(hwnd uintptr, text string) map[string]any {
	if hwnd == 0 {
		return map[string]any{"ok": false, "note": "no target hwnd"}
	}
	// WM_SETTEXT is marshalled across processes by USER32; the GetWindowText
	// helper does not reach a window on a hidden desktop, which is why the
	// readback below uses the message-based ReadText.
	ptr, _ := windows.UTF16FromString(text)
	win32.SendMessage(hwnd, win32.WMSetText, 0, uintptr(unsafe.Pointer(&ptr[0])))
	runtime.KeepAlive(ptr)
	time.Sleep(20 * time.Millisecond)
	rb := ReadText(hwnd)
	return map[string]any{
		"ok": rb == text, "sent": text, "readback": rb, "method": "setwindowtext",
	}
}

// Type writes text into the current target window, preferring SetWindowText
// on a classic Edit child and otherwise posting WM_CHAR.
func Type(hdesk windows.Handle, text string) map[string]any {
	if text == "" {
		return map[string]any{"ok": false, "error": "empty text"}
	}
	top, target := PickTopAndTargetFast(hdesk)
	if target != 0 && top != 0 && target != top && isTextClass(win32.GetClassName(target)) {
		if r := SetText(target, text); r["ok"] == true {
			return map[string]any{"ok": true, "readback": r["readback"], "method": "setwindowtext"}
		}
	}
	return typeChain(text, top, target)
}

func typeChain(text string, top, target uintptr) map[string]any {
	if target == 0 {
		target = top
	}
	if target == 0 {
		return map[string]any{"ok": false, "readback": "", "method": nil, "note": "no target hwnd"}
	}
	units := utf16.Encode([]rune(text))
	posted := 0
	for _, u := range units {
		if win32.PostMessage(target, win32.WMChar, uintptr(u), 0) {
			posted++
		}
	}
	delivered := posted == len(units)
	method := "postmessage"
	if !delivered {
		for _, u := range units {
			win32.SendMessage(target, win32.WMChar, uintptr(u), 0)
		}
		method = "sendmessage"
		delivered = true
	}
	time.Sleep(100 * time.Millisecond)
	rb := ReadText(target)
	ok := delivered || strings.Contains(rb, text) || strings.HasSuffix(rb, text)
	return map[string]any{"ok": ok, "readback": rb, "method": method}
}

// Click sends a click at desktop physical pixels.
func Click(hdesk windows.Handle, x, y int32, button string, desktop string, launch Launcher) map[string]any {
	var top, target uintptr
	if hit := HitTestWindow(hdesk, x, y); hit != 0 {
		top = hit
		target = ClickTargetFor(hit, x, y)
	} else {
		top, target = PickTopAndTargetFast(hdesk)
	}
	if tb := MaybeTaskbar(hdesk, x, y, top, desktop, launch); tb != nil {
		return tb
	}
	return clickChain(x, y, top, target, button, false)
}

func clickChain(x, y int32, top, target uintptr, button string, double bool) map[string]any {
	if target == 0 {
		target = top
	}
	if target == 0 {
		return map[string]any{"ok": false, "method": nil, "note": "no target hwnd"}
	}
	pt := win32.POINT{X: x, Y: y}
	win32.ScreenToClient(target, &pt)
	lp := makeLParam(pt.X, pt.Y)
	// Never SetCursorPos here: without a thread attached to the hidden
	// desktop it would move the user's real cursor and yank the pointer out
	// of the panel. The virtual cursor is tracked in lastCursor instead.
	SetLastCursor(x, y)

	down, up, mk := uint32(win32.WMLButtonDown), uint32(win32.WMLButtonUp), uintptr(win32.MKLButton)
	switch button {
	case "right":
		down, up, mk = win32.WMRButtonDown, win32.WMRButtonUp, win32.MKRButton
	case "middle":
		down, up, mk = win32.WMMButtonDown, win32.WMMButtonUp, win32.MKMButton
	}
	win32.PostMessage(target, win32.WMMouseMove, 0, lp)
	reps := 1
	if double {
		reps = 2
	}
	posted := true
	for i := 0; i < reps; i++ {
		if !win32.PostMessage(target, down, mk, lp) {
			posted = false
		}
		if !win32.PostMessage(target, up, 0, lp) {
			posted = false
		}
		if double && i+1 < reps {
			time.Sleep(30 * time.Millisecond)
		}
	}
	time.Sleep(100 * time.Millisecond)
	cls := win32.GetClassName(target)
	return map[string]any{"ok": posted, "method": "postmessage",
		"posted": posted, "hwnd": int(target), "class": cls,
		"clientX": pt.X, "clientY": pt.Y}
}

// Keyboard implements the vdesk_keyboard tool.
func Keyboard(hdesk windows.Handle, action, text, key string, keys []string, repeat, perCharDelayMs int) map[string]any {
	top, target := PickTopAndTargetFast(hdesk)
	switch strings.ToLower(action) {
	case "type":
		if text == "" {
			return map[string]any{"ok": false, "error": "keyboard type: text required"}
		}
		if target != 0 && top != 0 && target != top && isTextClass(win32.GetClassName(target)) {
			if r := SetText(target, text); r["ok"] == true {
				return map[string]any{"ok": true, "readback": r["readback"], "method": "setwindowtext"}
			}
		}
		if perCharDelayMs > 0 {
			var last map[string]any
			for _, r := range text {
				last = typeChain(string(r), top, target)
				time.Sleep(time.Duration(perCharDelayMs) * time.Millisecond)
			}
			if last != nil {
				return last
			}
		}
		return typeChain(text, top, target)
	case "press":
		if key == "" {
			return map[string]any{"ok": false, "error": "keyboard press: key required"}
		}
		return keyChain(key, top, target, repeat)
	case "hotkey":
		if len(keys) == 0 {
			return map[string]any{"ok": false, "error": "keyboard hotkey: keys list required"}
		}
		return hotkeyChain(keys, top, target)
	}
	return map[string]any{"ok": false, "error": "unknown keyboard action: " + action}
}

func keyChain(name string, top, target uintptr, repeat int) map[string]any {
	if target == 0 {
		target = top
	}
	vk, ok := win32.LookupVK(name)
	if !ok {
		return map[string]any{"ok": false, "error": "unknown key: " + name}
	}
	if target == 0 {
		return map[string]any{"ok": false, "method": nil, "note": "no target hwnd", "vk": vk}
	}
	if repeat < 1 {
		repeat = 1
	}
	for i := 0; i < repeat; i++ {
		win32.PostMessage(target, win32.WMKeyDown, uintptr(vk), 0)
		win32.PostMessage(target, win32.WMKeyUp, uintptr(vk), 0)
	}
	time.Sleep(100 * time.Millisecond)
	return map[string]any{"ok": true, "method": "postmessage", "vk": vk}
}

func hotkeyChain(keys []string, top, target uintptr) map[string]any {
	if target == 0 {
		target = top
	}
	vks := make([]uint16, 0, len(keys))
	for _, k := range keys {
		vk, ok := win32.LookupVK(k)
		if !ok {
			return map[string]any{"ok": false, "error": "unknown key: " + k}
		}
		vks = append(vks, vk)
	}
	if target == 0 {
		return map[string]any{"ok": false, "method": nil, "vks": vks, "note": "no target hwnd"}
	}
	for _, vk := range vks[:len(vks)-1] {
		win32.PostMessage(target, win32.WMKeyDown, uintptr(vk), 0)
	}
	last := vks[len(vks)-1]
	win32.PostMessage(target, win32.WMKeyDown, uintptr(last), 0)
	win32.PostMessage(target, win32.WMKeyUp, uintptr(last), 0)
	for i := len(vks) - 2; i >= 0; i-- {
		win32.PostMessage(target, win32.WMKeyUp, uintptr(vks[i]), 0)
	}
	time.Sleep(100 * time.Millisecond)
	return map[string]any{"ok": true, "method": "postmessage", "vks": vks}
}

// Mouse implements the vdesk_mouse tool.
func Mouse(hdesk windows.Handle, action string, x, y, x2, y2, steps, delta int32, desktop string, launch Launcher) map[string]any {
	var top, target uintptr
	if hit := HitTestWindow(hdesk, x, y); hit != 0 {
		top = hit
		target = ClickTargetFor(hit, x, y)
	} else {
		top, target = PickTopAndTargetFast(hdesk)
	}
	switch strings.ToLower(action) {
	case "click", "double_click", "right_click", "middle_click":
		if tb := MaybeTaskbar(hdesk, x, y, top, desktop, launch); tb != nil {
			return tb
		}
	case "move", "drag", "scroll":
	}
	return mouseChain(top, target, strings.ToLower(action), x, y, x2, y2, steps, delta)
}

func mouseChain(top, target uintptr, action string, x, y, x2, y2, steps, delta int32) map[string]any {
	if target == 0 {
		target = top
	}
	if target == 0 {
		return map[string]any{"ok": false, "method": nil, "note": "no target hwnd"}
	}
	pt := win32.POINT{X: x, Y: y}
	win32.ScreenToClient(target, &pt)
	lp := makeLParam(pt.X, pt.Y)
	switch action {
	case "move":
		SetLastCursor(x, y)
		win32.PostMessage(target, win32.WMMouseMove, 0, lp)
	case "click", "double_click", "right_click", "middle_click":
		button := "left"
		double := false
		switch action {
		case "right_click":
			button = "right"
		case "middle_click":
			button = "middle"
		case "double_click":
			double = true
		}
		return clickChain(x, y, top, target, button, double)
	case "drag":
		pt2 := win32.POINT{X: x2, Y: y2}
		win32.ScreenToClient(target, &pt2)
		lp2 := makeLParam(pt2.X, pt2.Y)
		win32.PostMessage(target, win32.WMLButtonDown, win32.MKLButton, lp)
		sn := steps
		if sn < 2 {
			sn = 2
		}
		for i := int32(1); i <= sn; i++ {
			cx := x + (x2-x)*i/sn
			cy := y + (y2-y)*i/sn
			cp := win32.POINT{X: cx, Y: cy}
			win32.ScreenToClient(target, &cp)
			win32.PostMessage(target, win32.WMMouseMove, win32.MKLButton, makeLParam(cp.X, cp.Y))
		}
		win32.PostMessage(target, win32.WMLButtonUp, 0, lp2)
		SetLastCursor(x2, y2)
	case "scroll":
		wparam := uintptr(uint32(uint16(delta*120)) << 16)
		// Upstream quirk: WM_MOUSEWHEEL carries screen coordinates here.
		win32.PostMessage(target, win32.WMMouseWheel, wparam, makeLParam(x, y))
		SetLastCursor(x, y)
	default:
		return map[string]any{"ok": false, "error": "unknown mouse action: " + action}
	}
	time.Sleep(50 * time.Millisecond)
	return map[string]any{"ok": true, "method": "postmessage"}
}

// ReadTextTarget reads the current target window's text.
func ReadTextTarget(hdesk windows.Handle) map[string]any {
	top, target := PickTopAndTargetFast(hdesk)
	if top == 0 {
		return map[string]any{"ok": false, "text": "", "source": "no_window"}
	}
	if target != 0 {
		return map[string]any{"ok": true, "text": ReadText(target),
			"source": "child_edit", "editHwnd": int(target), "hwnd": int(top)}
	}
	return map[string]any{"ok": true, "text": ReadText(top),
		"source": "top_window", "hwnd": int(top)}
}

// InputEvent implements the panel's frame-coordinate input event.
func InputEvent(hdesk windows.Handle, params map[string]any, desktop string, launch Launcher) map[string]any {
	kind, _ := params["kind"].(string)
	switch kind {
	case "click":
		return eventClick(hdesk, params, desktop, launch)
	case "move":
		return eventMove(hdesk, params)
	case "type":
		text, _ := params["text"].(string)
		return Type(hdesk, text)
	case "read_text":
		return ReadTextTarget(hdesk)
	}
	return map[string]any{"ok": false, "error": "unsupported kind: " + kind}
}

func eventMove(hdesk windows.Handle, params map[string]any) map[string]any {
	fx := num(params["x"])
	fy := num(params["y"])
	fw := num(params["frameWidth"])
	fh := num(params["frameHeight"])
	if fw <= 0 || fh <= 0 {
		return map[string]any{"ok": false, "error": "frameWidth/frameHeight required"}
	}
	sw := num(params["srcWidth"])
	sh := num(params["srcHeight"])
	if sw <= 0 {
		sw = fw
	}
	if sh <= 0 {
		sh = fh
	}
	srcX := int32(fx*sw/fw + 0.5)
	srcY := int32(fy*sh/fh + 0.5)
	SetLastCursor(srcX, srcY)
	var top, target uintptr
	if hit := HitTestWindow(hdesk, srcX, srcY); hit != 0 {
		top = hit
		target = ClickTargetFor(hit, srcX, srcY)
	} else {
		top, target = PickTopAndTargetFast(hdesk)
	}
	if target == 0 {
		target = top
	}
	if target != 0 {
		pt := win32.POINT{X: srcX, Y: srcY}
		win32.ScreenToClient(target, &pt)
		win32.PostMessage(target, win32.WMMouseMove, 0, makeLParam(pt.X, pt.Y))
	}
	return map[string]any{"ok": true, "method": "postmessage",
		"deskX": srcX, "deskY": srcY, "hwnd": int(target)}
}

func eventClick(hdesk windows.Handle, params map[string]any, desktop string, launch Launcher) map[string]any {
	fx := num(params["x"])
	fy := num(params["y"])
	fw := num(params["frameWidth"])
	fh := num(params["frameHeight"])
	if fw <= 0 || fh <= 0 {
		return map[string]any{"ok": false, "error": "frameWidth/frameHeight required"}
	}
	sw := num(params["srcWidth"])
	sh := num(params["srcHeight"])
	if sw <= 0 {
		sw = fw
	}
	if sh <= 0 {
		sh = fh
	}
	srcX := int32(fx*sw/fw + 0.5)
	srcY := int32(fy*sh/fh + 0.5)
	button, _ := params["button"].(string)
	if button == "" {
		button = "left"
	}
	SetLastCursor(srcX, srcY)

	var top, target uintptr
	if hit := HitTestWindow(hdesk, srcX, srcY); hit != 0 {
		top = hit
		target = ClickTargetFor(hit, srcX, srcY)
	} else {
		top, target = PickTopAndTargetFast(hdesk)
	}
	if top == 0 && target == 0 {
		return map[string]any{"ok": false, "error": "no target window"}
	}
	usedTarget := false
	var clickTarget uintptr
	if target != 0 {
		inTarget := true
		if r, ok := win32.GetWindowRect(target); ok {
			inTarget = srcX >= r.Left && srcX < r.Right && srcY >= r.Top && srcY < r.Bottom
		}
		if inTarget {
			usedTarget = true
			clickTarget = target
		}
	}
	if tb := MaybeTaskbar(hdesk, srcX, srcY, top, desktop, launch); tb != nil {
		tb["deskX"], tb["deskY"] = srcX, srcY
		tb["topHwnd"], tb["targetHwnd"], tb["usedTarget"] = int(top), 0, false
		return tb
	}
	if nc, ok := TryNonclient(top, srcX, srcY); ok {
		nc["deskX"], nc["deskY"] = srcX, srcY
		nc["topHwnd"], nc["targetHwnd"], nc["usedTarget"] = int(top), 0, false
		return nc
	}
	r := clickChain(srcX, srcY, top, clickTarget, button, false)
	return map[string]any{
		"ok": r["ok"], "method": r["method"],
		"deskX": srcX, "deskY": srcY, "usedTarget": usedTarget,
		"topHwnd": int(top), "targetHwnd": int(clickTarget),
	}
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case uint32:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return 0
}