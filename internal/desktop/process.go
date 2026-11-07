package desktop

import (
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

// ProcInfo is the upstream-shaped launch result.
type ProcInfo struct {
	PID         uint32
	Hwnd        uintptr
	Title       string
	WindowReady bool
	WindowRect  []int32
	ElapsedMS   int64
}

// CreateProcessOnDesktop starts exe with STARTUPINFO.lpDesktop set to the
// desktop name, then optionally waits for its first visible window.
func CreateProcessOnDesktop(hdesk windows.Handle, desktop, exe, args, cwd string, wait time.Duration) (ProcInfo, error) {
	cmdline := `"` + exe + `"`
	if args != "" {
		cmdline += " " + args
	}
	cmd, err := windows.UTF16FromString(cmdline)
	if err != nil {
		return ProcInfo{}, err
	}
	si := &windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	si.Desktop = win32.UTF16(desktop)
	var cwdPtr *uint16
	if cwd != "" {
		cwdPtr, _ = windows.UTF16PtrFromString(cwd)
	}
	var pi windows.ProcessInformation
	t0 := time.Now()
	if err := windows.CreateProcess(nil, &cmd[0], nil, nil, false, 0, nil,
		cwdPtr, si, &pi); err != nil {
		return ProcInfo{}, fmt.Errorf("CreateProcessW(%q): %w", cmdline, err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)

	info := ProcInfo{PID: pi.ProcessId}
	if wait > 0 && hdesk != 0 {
		if hwnd, title, rect, ok := winproc.FindFirstWindowOfPID(hdesk, pi.ProcessId, wait); ok {
			info.Hwnd = hwnd
			info.Title = title
			info.WindowReady = true
			info.WindowRect = []int32{rect.Left, rect.Top, rect.Right, rect.Bottom}
		}
	}
	info.ElapsedMS = time.Since(t0).Milliseconds()
	return info, nil
}