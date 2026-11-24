package win32

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procCreateMutexW = Kernel32.NewProc("CreateMutexW")

// CreateMutex creates or opens a named mutex. already is true when the name
// existed before this call (another process holds the single-instance lock).
// The caller should CloseHandle the returned handle when done.
func CreateMutex(name string) (windows.Handle, bool, error) {
	namep, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, false, err
	}
	r1, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namep)))
	runtime.KeepAlive(namep)
	if r1 == 0 {
		return 0, false, fmt.Errorf("CreateMutexW(%q): %w", name, errFromCall(e))
	}
	already := e == syscall.Errno(windows.ERROR_ALREADY_EXISTS)
	return windows.Handle(r1), already, nil
}
