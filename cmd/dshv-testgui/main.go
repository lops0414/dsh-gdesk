// Command dshv-testgui is a small Win32 GUI used by the end-to-end self test.
// It is a real Win32 program (not a script): a top-level window with a
// multiline EDIT, a BUTTON and a STATIC, so capture/click/type/read_text can
// be verified against standard controls.
package main

import (
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"unsafe"

	"dsh-vdesktop-go/internal/win32"
)

const (
	idButton = 1001
	idEdit   = 1002
	idStatus = 1003

	wsOverlappedWindow = 0x00CF0000
	csHredraw          = 0x0002
	csVredraw          = 0x0001
	colorWindow        = 5
)

var (
	mainWnd uintptr
	edit    uintptr
	button  uintptr
	status  uintptr
	clicks  int32
	wndProc = syscall.NewCallback(windowProc)
)

func main() {
	win32.SetProcessDPIAwareness()
	hInst := win32.GetModuleHandle("")
	class := win32.UTF16("DshvTestGui")
	wc := win32.WNDCLASSEXW{
		CbSize:     uint32(unsafe.Sizeof(win32.WNDCLASSEXW{})),
		Style:      csHredraw | csVredraw,
		WndProc:    wndProc,
		Instance:   hInst,
		Cursor:     win32.LoadCursor(0, win32.IDCArrow),
		Background: colorWindow + 1,
		ClassName:  class,
	}
	if win32.RegisterClassEx(&wc) == 0 {
		fmt.Fprintln(os.Stderr, "RegisterClassExW failed:", win32.LastError())
		os.Exit(1)
	}
	mainWnd = win32.CreateWindowEx(0, "DshvTestGui", "dshv test gui",
		wsOverlappedWindow|win32.WSVisible, 80, 80, 900, 600, 0, 0, hInst)
	if mainWnd == 0 {
		fmt.Fprintln(os.Stderr, "CreateWindowExW failed:", win32.LastError())
		os.Exit(1)
	}
	win32.ShowWindow(mainWnd, win32.SWShow)
	win32.UpdateWindow(mainWnd)

	var msg win32.MSG
	for {
		r := win32.GetMessage(&msg, 0, 0, 0)
		if r <= 0 {
			break
		}
		win32.TranslateMessage(&msg)
		win32.DispatchMessage(&msg)
	}
	os.Exit(0)
}

func windowProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case win32.WMCreate:
		hInst := win32.GetModuleHandle("")
		edit = win32.CreateWindowEx(0x00000200, // WS_EX_CLIENTEDGE
			"EDIT", "", win32.WSChild|win32.WSVisible|win32.WSBorder|
				win32.WSVScroll|win32.ESMultiline|win32.ESAutoVScroll|win32.ESAutoHScroll,
			12, 12, 860, 470, hwnd, idEdit, hInst)
		button = win32.CreateWindowEx(0, "BUTTON", "Click Me",
			win32.WSChild|win32.WSVisible|win32.WSBorder|win32.BSDefPushButton,
			12, 495, 140, 34, hwnd, idButton, hInst)
		status = win32.CreateWindowEx(0, "STATIC", "clicks: 0",
			win32.WSChild|win32.WSVisible,
			170, 505, 300, 24, hwnd, idStatus, hInst)
		return 0
	case 0x0005: // WM_SIZE
		w := int32(lparam & 0xFFFF)
		h := int32((lparam >> 16) & 0xFFFF)
		if edit != 0 {
			win32.SetWindowPos(edit, 0, 12, 12, w-24, h-110, 0x0004) // SWP_NOZORDER
			win32.SetWindowPos(button, 0, 12, h-82, 140, 34, 0x0004)
			win32.SetWindowPos(status, 0, 170, h-72, 300, 24, 0x0004)
		}
		return 0
	case win32.WMLButtonDown:
		// Clicks on the top-level client area prove RPC click and panel
		// frame-coordinate click delivery (the edit covers most of the window).
		atomic.AddInt32(&clicks, 1)
		cur := win32.GetWindowText(edit)
		win32.SetWindowText(edit, cur+"canvas-click\r\n")
		win32.SetWindowText(status, fmt.Sprintf("clicks: %d", atomic.LoadInt32(&clicks)))
		return 0
	case win32.WMCommand:
		if int(wparam&0xFFFF) == idButton && (wparam>>16) == 0 {
			n := atomic.AddInt32(&clicks, 1)
			cur := win32.GetWindowText(edit)
			win32.SetWindowText(edit, cur+"clicked\r\n")
			win32.SetWindowText(status, fmt.Sprintf("clicks: %d", n))
			return 0
		}
	case win32.WMClose:
		win32.DestroyWindow(hwnd)
		return 0
	case win32.WMDestroy:
		win32.PostQuitMessage(0)
		return 0
	}
	return win32.DefWindowProc(hwnd, uint32(msg), wparam, lparam)
}