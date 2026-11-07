package desktop

import (
	"runtime"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
)

// heartbeat runs in a separate helper process (created with
// --heartbeat-desktop). A process can be killed, which is the only reliable
// way to release a thread attached to a hidden desktop: Windows keeps
// CloseDesktop failing with ERROR_BUSY while any attached thread exists, and
// a Go goroutine's OS thread cannot be terminated from another goroutine.
type heartbeat struct {
	cmd *exec.Cmd
}

func startHeartbeat(name string) (*heartbeat, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe,
		"--heartbeat-desktop", name,
		"--parent-pid", strconv.Itoa(os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &heartbeat{cmd: cmd}, nil
}

func (hb *heartbeat) stop() {
	if hb == nil || hb.cmd == nil || hb.cmd.Process == nil {
		return
	}
	_ = hb.cmd.Process.Kill()
	_, _ = hb.cmd.Process.Wait()
}

// RunHeartbeatHelper is the helper process body: attach to the desktop, show a
// 2x2 topmost window and nudge it every 300ms until the parent dies or the
// desktop disappears. The process exits without detaching; process death
// releases the desktop reference.
func RunHeartbeatHelper(name string, parentPID uint32) int {
	runtime.LockOSThread()
	hdesk := win32.OpenDesktop(name, win32.DesktopAll)
	if hdesk == 0 {
		return 3
	}
	if err := win32.SetThreadDesktop(hdesk); err != nil {
		return 4
	}
	vx, vy, vw, vh := virtualScreen()
	x0, y0 := int32(vx+vw-10), int32(vy+vh-10)
	hwnd := win32.CreateWindowEx(
		win32.WSExToolWindow|win32.WSExTopmost|win32.WSExNoActivate,
		"Static", "", win32.WSPopup, x0, y0, 2, 2, 0, 0, 0)
	if hwnd == 0 {
		return 5
	}
	win32.ShowWindow(hwnd, win32.SWShowNoActivate)
	offset, vis := 0, true
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		if parentPID != 0 {
			if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, parentPID); err == nil {
				ev, _ := windows.WaitForSingleObject(h, 0)
				windows.CloseHandle(h)
				if ev == windows.WAIT_OBJECT_0 {
					return 0
				}
			}
		}
		offset = (offset + 1) % 4
		nx := x0
		if offset%2 == 1 {
			nx = x0 + 1
		} else {
			nx = x0 - 1
		}
		win32.SetWindowPos(hwnd, win32.HWNDTopmost, nx, y0, 2, 2,
			win32.SWPNoActivate|win32.SWPShowWindow)
		vis = !vis
		if vis {
			win32.ShowWindow(hwnd, win32.SWShowNoActivate)
		} else {
			win32.ShowWindow(hwnd, win32.SWHide)
		}
		flags := uint32(win32.RDWInvalidate | win32.RDWFrame | win32.RDWAllChildren)
		for _, h := range []uintptr{
			hwnd, win32.FindWindow("Progman", ""), win32.FindWindow("WorkerW", ""),
		} {
			if h != 0 {
				win32.RedrawWindow(h, nil, flags)
			}
		}
	}
	return 0
}
