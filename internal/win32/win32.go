// Package win32 is a thin, dependency-free binding layer over the Win32 APIs
// that dsh-vdesktop-go needs. It uses only the Go standard library and
// golang.org/x/sys/windows; no CGO and no third-party Win32 wrapper.
package win32

import (
	"runtime"
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	User32   = windows.NewLazySystemDLL("user32.dll")
	Gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	Kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	Shell32  = windows.NewLazySystemDLL("shell32.dll")
	Advapi32 = windows.NewLazySystemDLL("advapi32.dll")
)

var (
	procCreateDesktopW     = User32.NewProc("CreateDesktopW")
	procOpenDesktopW       = User32.NewProc("OpenDesktopW")
	procCloseDesktop       = User32.NewProc("CloseDesktop")
	procSetThreadDesktop   = User32.NewProc("SetThreadDesktop")
	procSwitchDesktop      = User32.NewProc("SwitchDesktop")
	procGetThreadDesktop   = User32.NewProc("GetThreadDesktop")
	procEnumDesktopsW      = User32.NewProc("EnumDesktopsW")
	procEnumDesktopWindows = User32.NewProc("EnumDesktopWindows")
	procGetProcessWindowSt = User32.NewProc("GetProcessWindowStation")
	procGetUserObjectInfoW = User32.NewProc("GetUserObjectInformationW")

	procEnumWindows       = User32.NewProc("EnumWindows")
	procEnumChildWindows  = User32.NewProc("EnumChildWindows")
	procGetClassNameW     = User32.NewProc("GetClassNameW")
	procGetWindowTextW    = User32.NewProc("GetWindowTextW")
	procGetWindowTextLenW = User32.NewProc("GetWindowTextLengthW")
	procGetWindowRect     = User32.NewProc("GetWindowRect")
	procGetClientRect     = User32.NewProc("GetClientRect")
	procScreenToClient    = User32.NewProc("ScreenToClient")
	procClientToScreen    = User32.NewProc("ClientToScreen")
	procIsWindowVisible   = User32.NewProc("IsWindowVisible")
	procIsWindow          = User32.NewProc("IsWindow")
	procIsIconic          = User32.NewProc("IsIconic")
	procIsZoomed          = User32.NewProc("IsZoomed")
	procGetWindowLongW    = User32.NewProc("GetWindowLongW")
	procGetWindowThreadPID = User32.NewProc("GetWindowThreadProcessId")
	procGetShellWindow    = User32.NewProc("GetShellWindow")
	procGetForeground     = User32.NewProc("GetForegroundWindow")
	procSetForeground     = User32.NewProc("SetForegroundWindow")
	procSetFocus          = User32.NewProc("SetFocus")
	procGetFocus          = User32.NewProc("GetFocus")
	procAttachThreadInput = User32.NewProc("AttachThreadInput")
	procPostMessageW      = User32.NewProc("PostMessageW")
	procSendMessageW      = User32.NewProc("SendMessageW")
	procSetWindowTextW    = User32.NewProc("SetWindowTextW")
	procSetCursorPos      = User32.NewProc("SetCursorPos")
	procGetCursorPos      = User32.NewProc("GetCursorPos")
	procGetSystemMetrics  = User32.NewProc("GetSystemMetrics")
	procSetDpiCtx         = User32.NewProc("SetProcessDpiAwarenessContext")
	procSetDPIAware       = User32.NewProc("SetProcessDPIAware")
	procPrintWindow       = User32.NewProc("PrintWindow")
	procGetWindowDC       = User32.NewProc("GetWindowDC")
	procGetDC             = User32.NewProc("GetDC")
	procReleaseDC         = User32.NewProc("ReleaseDC")
	procShowWindow        = User32.NewProc("ShowWindow")
	procRedrawWindow      = User32.NewProc("RedrawWindow")
	procSetTimer          = User32.NewProc("SetTimer")
	procKillTimer         = User32.NewProc("KillTimer")
	procSetWindowPos      = User32.NewProc("SetWindowPos")
	procFindWindowW       = User32.NewProc("FindWindowW")
	procCreateWindowExW   = User32.NewProc("CreateWindowExW")
	procDestroyWindow     = User32.NewProc("DestroyWindow")
	procGetMessageW       = User32.NewProc("GetMessageW")
	procPeekMessageW      = User32.NewProc("PeekMessageW")
	procTranslateMessage  = User32.NewProc("TranslateMessage")
	procDispatchMessageW  = User32.NewProc("DispatchMessageW")
	procDefWindowProcW    = User32.NewProc("DefWindowProcW")
	procRegisterClassExW  = User32.NewProc("RegisterClassExW")
	procPostQuitMessage   = User32.NewProc("PostQuitMessage")
	procGetModuleHandleW  = Kernel32.NewProc("GetModuleHandleW")
	procLoadCursorW       = User32.NewProc("LoadCursorW")
	procBeginPaint        = User32.NewProc("BeginPaint")
	procEndPaint          = User32.NewProc("EndPaint")
	procGetClientRect2    = User32.NewProc("GetClientRect")
	procInvalidateRect    = User32.NewProc("InvalidateRect")
	procUpdateWindow      = User32.NewProc("UpdateWindow")
	procSetWindowLongW    = User32.NewProc("SetWindowLongW")
	procSetWindowLongPtrW = User32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW   = User32.NewProc("CallWindowProcW")
	procGetDlgItem        = User32.NewProc("GetDlgItem")
	procSendDlgItemMsg    = User32.NewProc("SendDlgItemMessageW")
	procGetMessagePos     = User32.NewProc("GetMessagePos")

	procCreateDCW         = Gdi32.NewProc("CreateDCW")
	procDeleteDC          = Gdi32.NewProc("DeleteDC")
	procCreateCompatibleDC = Gdi32.NewProc("CreateCompatibleDC")
	procCreateBitmap      = Gdi32.NewProc("CreateBitmap")
	procCreateDIBSection  = Gdi32.NewProc("CreateDIBSection")
	procSelectObject      = Gdi32.NewProc("SelectObject")
	procDeleteObject      = Gdi32.NewProc("DeleteObject")
	procBitBlt            = Gdi32.NewProc("BitBlt")
	procStretchBlt        = Gdi32.NewProc("StretchBlt")
	procGetDIBits         = Gdi32.NewProc("GetDIBits")

	procTerminateProcess   = Kernel32.NewProc("TerminateProcess")
	procExitThread         = Kernel32.NewProc("ExitThread")
	procGetExitCodeThread  = Kernel32.NewProc("GetExitCodeThread")
	procQueryFullProcNameW = Kernel32.NewProc("QueryFullProcessImageNameW")
)

// ------------------------------------------------------------------ types ---

// POINT mirrors the Win32 POINT structure.
type POINT struct {
	X, Y int32
}

// MSG mirrors the Win32 MSG structure on x64.
type MSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
}

// BITMAPINFOHEADER mirrors the Win32 structure.
type BITMAPINFOHEADER struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// BITMAPINFO holds a bitmap header plus one colour entry (enough for BI_RGB).
type BITMAPINFO struct {
	Header BITMAPINFOHEADER
	Colors [1]uint32
}

// WNDCLASSEXW mirrors the Win32 structure (used by the E2E test GUI).
type WNDCLASSEXW struct {
	CbSize        uint32
	Style         uint32
	WndProc       uintptr
	ClsExtra      int32
	WndExtra      int32
	Instance      uintptr
	Icon          uintptr
	Cursor        uintptr
	Background    uintptr
	MenuName      *uint16
	ClassName     *uint16
	IconSm        uintptr
}

// ----------------------------------------------------------------- helpers ---

// LastError returns the calling thread's most recent Win32 error.
func LastError() error { return windows.GetLastError() }

// UTF16 returns a NUL-terminated UTF-16 pointer for s.
func UTF16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return p
}

func ok1(r1 uintptr, err error) (bool, error) {
	if r1 != 0 {
		return true, nil
	}
	if err != nil && !errors.Is(err, syscall.Errno(0)) {
		return false, err
	}
	return false, LastError()
}

func errFromCall(err error) error {
	if err != nil && !errors.Is(err, syscall.Errno(0)) {
		return err
	}
	if e := LastError(); e != nil && !errors.Is(e, syscall.Errno(0)) {
		return e
	}
	return syscall.EINVAL
}

// --------------------------------------------------------------- desktops ---

// CreateDesktop creates a desktop in the calling process's window station.
func CreateDesktop(name string, access uint32) (windows.Handle, error) {
	namep := UTF16(name)
	r1, _, e := procCreateDesktopW.Call(uintptr(unsafe.Pointer(namep)), 0, 0, 0,
		uintptr(access), 0)
	runtime.KeepAlive(namep)
	if r1 == 0 {
		return 0, fmt.Errorf("CreateDesktopW(%q): %w", name, errFromCall(e))
	}
	return windows.Handle(r1), nil
}

// OpenDesktop opens an existing desktop by name; the handle is 0 when absent.
func OpenDesktop(name string, access uint32) windows.Handle {
	namep := UTF16(name)
	r1, _, _ := procOpenDesktopW.Call(uintptr(unsafe.Pointer(namep)), 0, 0,
		uintptr(access))
	runtime.KeepAlive(namep)
	return windows.Handle(r1)
}

// SwitchDesktop makes h the input desktop of the calling window station. The
// caller needs DESKTOP_SWITCHDESKTOP access; the thread must not be attached to
// the target desktop.
func SwitchDesktop(h windows.Handle) (bool, error) {
	if h == 0 {
		return false, fmt.Errorf("SwitchDesktop: nil desktop")
	}
	r1, _, e := procSwitchDesktop.Call(uintptr(h))
	if r1 == 0 {
		return false, errFromCall(e)
	}
	return true, nil
}

// CloseDesktop closes a desktop handle.
func CloseDesktop(h windows.Handle) bool {	if h == 0 {
		return true
	}
	r1, _, _ := procCloseDesktop.Call(uintptr(h))
	return r1 != 0
}

// CloseDesktopEx closes a desktop handle and reports why it failed.
func CloseDesktopEx(h windows.Handle) error {
	if h == 0 {
		return nil
	}
	r1, _, e := procCloseDesktop.Call(uintptr(h))
	if r1 != 0 {
		return nil
	}
	return errFromCall(e)
}

// SetThreadDesktop attaches the calling thread to the given desktop.
func SetThreadDesktop(h windows.Handle) error {
	r1, _, e := procSetThreadDesktop.Call(uintptr(h))
	if r1 == 0 {
		return fmt.Errorf("SetThreadDesktop: %w", errFromCall(e))
	}
	return nil
}

// GetThreadDesktop returns the desktop of the calling thread.
func GetThreadDesktop(threadID uint32) windows.Handle {
	r1, _, _ := procGetThreadDesktop.Call(uintptr(threadID))
	return windows.Handle(r1)
}

// GetProcessWindowStation returns the calling process's window station.
func GetProcessWindowStation() windows.Handle {
	r1, _, _ := procGetProcessWindowSt.Call()
	return windows.Handle(r1)
}

// GetCurrentThreadID returns the calling thread's Win32 thread id.
func GetCurrentThreadID() uint32 {
	r1, _, _ := Kernel32.NewProc("GetCurrentThreadId").Call()
	return uint32(r1)
}

// GetUserObjectName returns the kernel object name of a handle (UOI_NAME).
func GetUserObjectName(h windows.Handle) string {
	buf := make([]uint16, 256)
	var needed uint32
	r1, _, _ := procGetUserObjectInfoW.Call(uintptr(h), 2, // UOI_NAME
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)))
	if r1 == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// EnumDesktops lists desktop names of the given window station.
func EnumDesktops(hwinsta windows.Handle) ([]string, error) {
	var names []string
	cb := windows.NewCallback(func(name *uint16, lparam uintptr) uintptr {
		if name != nil {
			names = append(names, windows.UTF16PtrToString(name))
		}
		return 1
	})
	r1, _, e := procEnumDesktopsW.Call(uintptr(hwinsta), cb, 0)
	if r1 == 0 {
		return names, fmt.Errorf("EnumDesktopsW: %w", errFromCall(e))
	}
	return names, nil
}

// EnumDesktopWindows lists top-level windows of a desktop handle.
func EnumDesktopWindows(h windows.Handle) []uintptr {
	var out []uintptr
	cb := windows.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		out = append(out, hwnd)
		return 1
	})
	procEnumDesktopWindows.Call(uintptr(h), cb, 0)
	return out
}

// EnumWindows lists the top-level windows of the calling thread's desktop.
func EnumWindows() []uintptr {
	var out []uintptr
	cb := windows.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		out = append(out, hwnd)
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

// EnumChildWindows lists child windows (recursively) of hwnd.
func EnumChildWindows(hwnd uintptr) []uintptr {
	var out []uintptr
	cb := windows.NewCallback(func(child uintptr, lparam uintptr) uintptr {
		out = append(out, child)
		return 1
	})
	procEnumChildWindows.Call(hwnd, cb, 0)
	return out
}

// ---------------------------------------------------------------- windows ---

// GetClassName returns the window class name.
func GetClassName(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// GetWindowText returns the window text.
//
// Deliberately implemented with WM_GETTEXT/WM_GETTEXTLENGTH instead of the
// GetWindowTextW helper: on a non-input desktop the helper does not reach a
// window in another process (it returns an empty string), while an explicit
// SendMessage of the two system messages is marshalled correctly by USER32.
func GetWindowText(hwnd uintptr) string {
	n := int(SendMessage(hwnd, WMGetTextLength, 0, 0))
	if n <= 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	SendMessage(hwnd, WMGetText, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	runtime.KeepAlive(buf)
	return windows.UTF16ToString(buf)
}

// GetWindowTextLength returns the text length in UTF-16 units.
func GetWindowTextLength(hwnd uintptr) int {
	return int(SendMessage(hwnd, WMGetTextLength, 0, 0))
}

// GetWindowRect returns the window rectangle in screen coordinates.
func GetWindowRect(hwnd uintptr) (windows.Rect, bool) {
	var r windows.Rect
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

// GetClientRect returns the client rectangle (origin is always 0,0).
func GetClientRect(hwnd uintptr) (windows.Rect, bool) {
	var r windows.Rect
	ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

// ScreenToClient converts a screen point to client coordinates of hwnd.
func ScreenToClient(hwnd uintptr, p *POINT) bool {
	ok, _, _ := procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(p)))
	return ok != 0
}

// ClientToScreen converts a client point to screen coordinates of hwnd.
func ClientToScreen(hwnd uintptr, p *POINT) bool {
	ok, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(p)))
	return ok != 0
}

// IsWindowVisible reports WS_VISIBLE.
func IsWindowVisible(hwnd uintptr) bool {
	ok, _, _ := procIsWindowVisible.Call(hwnd)
	return ok != 0
}

// IsWindow reports whether hwnd is a valid window handle.
func IsWindow(hwnd uintptr) bool {
	ok, _, _ := procIsWindow.Call(hwnd)
	return ok != 0
}

// IsIconic reports whether the window is minimized.
func IsIconic(hwnd uintptr) bool {
	ok, _, _ := procIsIconic.Call(hwnd)
	return ok != 0
}

// IsZoomed reports whether the window is maximized.
func IsZoomed(hwnd uintptr) bool {
	ok, _, _ := procIsZoomed.Call(hwnd)
	return ok != 0
}

// GetWindowLong returns a window long value (e.g. GWL_STYLE).
func GetWindowLong(hwnd uintptr, index int32) int32 {
	r1, _, _ := procGetWindowLongW.Call(hwnd, uintptr(index))
	return int32(r1)
}

// SetWindowLong sets a window long value.
func SetWindowLong(hwnd uintptr, index int32, value int32) int32 {
	r1, _, _ := procSetWindowLongW.Call(hwnd, uintptr(index), uintptr(value))
	return int32(r1)
}

// SetWindowLongPtr sets a pointer-sized window value (e.g. GWLP_WNDPROC).
func SetWindowLongPtr(hwnd uintptr, index int32, value uintptr) uintptr {
	r1, _, _ := procSetWindowLongPtrW.Call(hwnd, uintptr(index), value)
	return r1
}

// CallWindowProc invokes the previous window procedure of a subclassed window.
func CallWindowProc(prev uintptr, hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	r1, _, _ := procCallWindowProcW.Call(prev, hwnd, uintptr(msg), wparam, lparam)
	return r1
}

// GetWindowThreadProcessID returns the owning thread and process IDs.
func GetWindowThreadProcessID(hwnd uintptr) (threadID, pid uint32) {
	var p uint32
	r1, _, _ := procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	return uint32(r1), p
}

// GetShellWindow returns the desktop's shell window (Progman).
func GetShellWindow() uintptr {
	r1, _, _ := procGetShellWindow.Call()
	return r1
}

// GetForegroundWindow returns the foreground window of the calling desktop.
func GetForegroundWindow() uintptr {
	r1, _, _ := procGetForeground.Call()
	return r1
}

// SetForegroundWindow attempts to bring hwnd to the foreground.
func SetForegroundWindow(hwnd uintptr) bool {
	r1, _, _ := procSetForeground.Call(hwnd)
	return r1 != 0
}

// SetFocus sets keyboard focus within the calling thread's queue.
func SetFocus(hwnd uintptr) uintptr {
	r1, _, _ := procSetFocus.Call(hwnd)
	return r1
}

// GetFocus returns the focus window of the calling thread's queue.
func GetFocus() uintptr {
	r1, _, _ := procGetFocus.Call()
	return r1
}

// AttachThreadInput attaches/detaches input queues.
func AttachThreadInput(attach, attachTo uint32, on bool) bool {
	var flag uintptr
	if on {
		flag = 1
	}
	r1, _, _ := procAttachThreadInput.Call(uintptr(attach), uintptr(attachTo), flag)
	return r1 != 0
}

// PostMessage posts a message to the window's queue.
func PostMessage(hwnd uintptr, msg uint32, wparam, lparam uintptr) bool {
	r1, _, _ := procPostMessageW.Call(hwnd, uintptr(msg), wparam, lparam)
	return r1 != 0
}

// SendMessage sends a message synchronously.
func SendMessage(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	r1, _, _ := procSendMessageW.Call(hwnd, uintptr(msg), wparam, lparam)
	return r1
}

// SetWindowText replaces the window text.
func SetWindowText(hwnd uintptr, text string) bool {
	p := UTF16(text)
	r1, _, _ := procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return r1 != 0
}

// SetCursorPos moves the cursor on the calling thread's desktop.
func SetCursorPos(x, y int32) bool {
	r1, _, _ := procSetCursorPos.Call(uintptr(x), uintptr(y))
	return r1 != 0
}

// GetCursorPos reads the cursor position of the calling thread's desktop.
func GetCursorPos() (POINT, bool) {
	var p POINT
	r1, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p, r1 != 0
}

// GetSystemMetrics returns a system metric.
func GetSystemMetrics(index int32) int32 {
	r1, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int32(r1)
}

// SetProcessDPIAwareness enables PER_MONITOR_AWARE_V2 with fallbacks.
func SetProcessDPIAwareness() {
	if r1, _, _ := procSetDpiCtx.Call(uintptr(0xFFFFFFFFFFFFFFFC)); r1 != 0 { // -4
		return
	}
	if r1, _, _ := procSetDPIAware.Call(); r1 != 0 {
		return
	}
}

// PrintWindow asks a window to render into hdc.
func PrintWindow(hwnd uintptr, hdc uintptr, flags uint32) bool {
	r1, _, _ := procPrintWindow.Call(hwnd, hdc, uintptr(flags))
	return r1 != 0
}

// GetWindowDC returns the DC for the whole window (including non-client area).
func GetWindowDC(hwnd uintptr) uintptr {
	r1, _, _ := procGetWindowDC.Call(hwnd)
	return r1
}

// GetDC returns the client-area DC.
func GetDC(hwnd uintptr) uintptr {
	r1, _, _ := procGetDC.Call(hwnd)
	return r1
}

// ReleaseDC releases a DC obtained with GetDC/GetWindowDC.
func ReleaseDC(hwnd, hdc uintptr) {
	procReleaseDC.Call(hwnd, hdc)
}

// ShowWindow changes a window's show state.
func ShowWindow(hwnd uintptr, cmd int32) bool {
	r1, _, _ := procShowWindow.Call(hwnd, uintptr(cmd))
	return r1 != 0
}

// RedrawWindow invalidates and/or redraws a window region.
func RedrawWindow(hwnd uintptr, rect *windows.Rect, flags uint32) bool {
	var r uintptr
	if rect != nil {
		r = uintptr(unsafe.Pointer(rect))
	}
	r1, _, _ := procRedrawWindow.Call(hwnd, r, 0, uintptr(flags))
	return r1 != 0
}

// SetWindowPos changes position/size/Z-order.
func SetWindowPos(hwnd, insertAfter uintptr, x, y, cx, cy int32, flags uint32) bool {
	r1, _, _ := procSetWindowPos.Call(hwnd, insertAfter, uintptr(x), uintptr(y),
		uintptr(cx), uintptr(cy), uintptr(flags))
	return r1 != 0
}

// FindWindow finds a top-level window by class and title.
func FindWindow(class, title string) uintptr {
	var cp, tp *uint16
	if class != "" {
		cp = UTF16(class)
	}
	if title != "" {
		tp = UTF16(title)
	}
	r1, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cp)), uintptr(unsafe.Pointer(tp)))
	runtime.KeepAlive(cp)
	runtime.KeepAlive(tp)
	return r1
}

// CreateWindowEx creates a window.
func CreateWindowEx(exStyle uint32, class, title string, style uint32, x, y, w, h int32,
	parent, menu, instance uintptr) uintptr {
	cp, tp := UTF16(class), UTF16(title)
	r1, _, _ := procCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(cp)),
		uintptr(unsafe.Pointer(tp)), uintptr(style), uintptr(x), uintptr(y),
		uintptr(w), uintptr(h), parent, menu, instance, 0)
	runtime.KeepAlive(cp)
	runtime.KeepAlive(tp)
	return r1
}
// DestroyWindow destroys a window.
func DestroyWindow(hwnd uintptr) bool {
	r1, _, _ := procDestroyWindow.Call(hwnd)
	return r1 != 0
}

// PeekMessage creates the thread's message queue when needed.
func PeekMessage(remove bool) bool {
	var msg MSG
	const pmNoRemove = 0
	var flags uintptr = pmNoRemove
	if remove {
		flags = 1 // PM_REMOVE
	}
	r1, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, flags)
	return r1 != 0
}

// GetMessage retrieves a message; returns -1 on error, 0 on WM_QUIT.
func GetMessage(msg *MSG, hwnd uintptr, min, max uint32) int32 {
	r1, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(msg)), hwnd,
		uintptr(min), uintptr(max))
	return int32(r1)
}

// TranslateMessage translates accelerator messages.
func TranslateMessage(msg *MSG) {
	procTranslateMessage.Call(uintptr(unsafe.Pointer(msg)))
}

// DispatchMessage dispatches a message to its window procedure.
func DispatchMessage(msg *MSG) uintptr {
	r1, _, _ := procDispatchMessageW.Call(uintptr(unsafe.Pointer(msg)))
	return r1
}

// DefWindowProc is the default window procedure.
func DefWindowProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	r1, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wparam, lparam)
	return r1
}

// PostQuitMessage posts WM_QUIT to the calling thread's queue.
func PostQuitMessage(code int32) {
	procPostQuitMessage.Call(uintptr(code))
}

// GetModuleHandle returns the module handle for the given module (empty = exe).
func GetModuleHandle(name string) uintptr {
	var p *uint16
	if name != "" {
		p = UTF16(name)
	}
	r1, _, _ := procGetModuleHandleW.Call(uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return r1
}

// LoadCursor loads a system cursor (id 0 is ignored when name is set).
func LoadCursor(instance uintptr, id uintptr) uintptr {
	r1, _, _ := procLoadCursorW.Call(instance, id)
	return r1
}

// RegisterClassEx registers a window class; returns the atom (0 on failure).
func RegisterClassEx(wc *WNDCLASSEXW) uint16 {
	r1, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(wc)))
	return uint16(r1)
}

// InvalidateRect marks a rectangle for repaint.
func InvalidateRect(hwnd uintptr, rect *windows.Rect, erase bool) bool {
	var p uintptr
	if rect != nil {
		p = uintptr(unsafe.Pointer(rect))
	}
	var e uintptr
	if erase {
		e = 1
	}
	r1, _, _ := procInvalidateRect.Call(hwnd, p, e)
	return r1 != 0
}

// UpdateWindow sends WM_PAINT if the update region is non-empty.
func UpdateWindow(hwnd uintptr) bool {
	r1, _, _ := procUpdateWindow.Call(hwnd)
	return r1 != 0
}

// -------------------------------------------------------------------- GDI ---

// CreateDC creates a DC for a device (e.g. "DISPLAY").
func CreateDC(driver string) uintptr {
	p := UTF16(driver)
	r1, _, _ := procCreateDCW.Call(uintptr(unsafe.Pointer(p)), 0, 0, 0)
	runtime.KeepAlive(p)
	return r1
}

// DeleteDC deletes a DC.
func DeleteDC(hdc uintptr) bool {
	r1, _, _ := procDeleteDC.Call(hdc)
	return r1 != 0
}

// CreateCompatibleDC creates a memory DC.
func CreateCompatibleDC(hdc uintptr) uintptr {
	r1, _, _ := procCreateCompatibleDC.Call(hdc)
	return r1
}

// CreateBitmap creates a DDB.
func CreateBitmap(w, h, planes, bits int32) uintptr {
	r1, _, _ := procCreateBitmap.Call(uintptr(w), uintptr(h), uintptr(planes), uintptr(bits), 0)
	return r1
}

// CreateDIBSection creates a top-down DIB section and returns its handle and
// the address of the pixel bits.
func CreateDIBSection(hdc uintptr, bmi *BITMAPINFO, usage uint32) (uintptr, unsafe.Pointer) {
	var bits unsafe.Pointer
	r1, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(bmi)),
		uintptr(usage), uintptr(unsafe.Pointer(&bits)), 0, 0)
	return r1, bits
}

// SelectObject selects a GDI object into a DC.
func SelectObject(hdc, obj uintptr) uintptr {
	r1, _, _ := procSelectObject.Call(hdc, obj)
	return r1
}

// DeleteObject deletes a GDI object.
func DeleteObject(obj uintptr) bool {
	r1, _, _ := procDeleteObject.Call(obj)
	return r1 != 0
}

// BitBlt copies pixels between DCs.
func BitBlt(dst uintptr, dx, dy, w, h int32, src uintptr, sx, sy int32, rop uint32) bool {
	r1, _, _ := procBitBlt.Call(dst, uintptr(dx), uintptr(dy), uintptr(w), uintptr(h),
		src, uintptr(sx), uintptr(sy), uintptr(rop))
	return r1 != 0
}

// StretchBlt copies and scales pixels between DCs.
func StretchBlt(dst uintptr, dx, dy, dw, dh int32, src uintptr, sx, sy, sw, sh int32, rop uint32) bool {
	r1, _, _ := procStretchBlt.Call(dst, uintptr(dx), uintptr(dy), uintptr(dw),
		uintptr(dh), src, uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh),
		uintptr(rop))
	return r1 != 0
}

// SetTimer creates or updates a window timer.
func SetTimer(hwnd uintptr, id uintptr, ms uint32) uintptr {
	r1, _, _ := procSetTimer.Call(hwnd, id, uintptr(ms), 0)
	return r1
}

// KillTimer destroys a window timer.
func KillTimer(hwnd, id uintptr) bool {
	r1, _, _ := procKillTimer.Call(hwnd, id)
	return r1 != 0
}

// GetDIBits copies bitmap bits into a buffer.
func GetDIBits(hdc, hbm uintptr, start, lines uint32, bits unsafe.Pointer, bmi *BITMAPINFO, usage uint32) int32 {
	r1, _, _ := procGetDIBits.Call(hdc, hbm, uintptr(start), uintptr(lines),
		uintptr(bits), uintptr(unsafe.Pointer(bmi)), uintptr(usage))
	return int32(r1)
}

// ---------------------------------------------------------------- process ---

// ExitThread terminates the calling thread.
func ExitThread(code uint32) {
	procExitThread.Call(uintptr(code))
}

// OpenThread opens a thread for querying.
func OpenThread(threadID uint32) (windows.Handle, error) {
	return windows.OpenThread(windows.THREAD_QUERY_LIMITED_INFORMATION, false, threadID)
}

// ThreadActive reports whether a thread is still running.
func ThreadActive(h windows.Handle) bool {
	var code uint32
	r1, _, _ := procGetExitCodeThread.Call(uintptr(h), uintptr(unsafe.Pointer(&code)))
	if r1 == 0 {
		return false
	}
	return code == 259
}

// TerminateProcessByPID terminates a process.
func TerminateProcessByPID(pid uint32) (uint32, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateProcess(h, 0); err != nil {
		return 0, false
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return 0, true
	}
	return code, true
}

// QueryFullProcessImageName returns the full image path of a process.
func QueryFullProcessImageName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	r1, _, _ := procQueryFullProcNameW.Call(uintptr(h), 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r1 == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}