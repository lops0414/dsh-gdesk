package desktop

import (
	"fmt"
	"log"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

var (
	defaultOnce sync.Once
	defaultH    windows.Handle
)

// defaultDesktopHandle opens (once) the interactive "Default" desktop; workers
// detach to it before exiting.
func defaultDesktopHandle() windows.Handle {
	defaultOnce.Do(func() {
		defaultH = win32.OpenDesktop("Default", win32.DesktopAll)
	})
	return defaultH
}

func virtualScreen() (x, y, w, h int) {
	return int(win32.GetSystemMetrics(win32.SMXVirtualScreen)),
		int(win32.GetSystemMetrics(win32.SMYVirtualScreen)),
		int(win32.GetSystemMetrics(win32.SMCXVirtualScreen)),
		int(win32.GetSystemMetrics(win32.SMCYVirtualScreen))
}

func redrawWindow(h uintptr, flags uint32) {
	win32.RedrawWindow(h, nil, flags)
}

var shellClassesAll = map[string]bool{
	"Progman": true, "WorkerW": true,
	"Shell_TrayWnd": true, "Shell_SecondaryTrayWnd": true,
}

// shellPIDsOnDesktop lists PIDs owning shell-class windows on a desktop.
func shellPIDsOnDesktop(hdesk windows.Handle) []uint32 {
	seen := map[uint32]bool{}
	var out []uint32
	for _, h := range winproc.DesktopWindows(hdesk) {
		cls := win32.GetClassName(h)
		if !shellClassesAll[cls] {
			continue
		}
		if _, pid := win32.GetWindowThreadProcessID(h); pid != 0 && !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out
}

// primaryShellPIDs is the baseline captured before any worker attaches to a
// virtual desktop (the RPC thread always stays on Default).
func primaryShellPIDs() map[uint32]bool {
	out := map[uint32]bool{}
	for _, h := range win32.EnumWindows() {
		cls := win32.GetClassName(h)
		if !shellClassesAll[cls] {
			continue
		}
		if _, pid := win32.GetWindowThreadProcessID(h); pid != 0 {
			out[pid] = true
		}
	}
	return out
}

// Manager owns every HDESK handle and its per-desktop workers.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	primary  map[uint32]bool
	// pinned are handles whose CloseDesktop returned ERROR_BUSY (another
	// process still had threads on that desktop). A long-lived sidecar that
	// leaked one would keep an orphan desktop alive forever, so they are
	// retried periodically instead of being dropped.
	pinned []pinnedDesktop
}

type pinnedDesktop struct {
	name string
	h    windows.Handle
}

// NewManager creates an empty session manager.
func NewManager() *Manager {
	m := &Manager{
		sessions: map[string]*Session{},
		primary:  primaryShellPIDs(),
	}
	go m.reapLoop(10 * time.Second)
	return m
}

// reapLoop releases pinned desktop handles once the conflicting process is
// gone. Without it a BUSY CloseDesktop in the long-lived RPC sidecar pins the
// desktop for the rest of the session (observed: sweeps kept reporting it).
func (m *Manager) reapLoop(every time.Duration) {
	for range time.Tick(every) {
		if names := m.ReapPinned(); len(names) > 0 {
			log.Printf("[dshv] released pinned desktop handle(s): %v", names)
		}
	}
}

// ReapPinned retries every pinned handle and returns the names it released.
func (m *Manager) ReapPinned() []string {
	m.mu.Lock()
	list := m.pinned
	m.pinned = nil
	m.mu.Unlock()

	var still []pinnedDesktop
	var released []string
	for _, p := range list {
		if err := win32.CloseDesktopEx(p.h); err == nil {
			released = append(released, p.name)
		} else {
			still = append(still, p)
		}
	}
	if len(still) > 0 {
		m.mu.Lock()
		m.pinned = append(m.pinned, still...)
		m.mu.Unlock()
	}
	return released
}

// closeDesktopRetry closes h, retrying up to attempts*100ms, and pins the
// handle when it stays busy so a later reap can release it.
func (m *Manager) closeDesktopRetry(h windows.Handle, name string, attempts int) bool {
	if h == 0 {
		return true
	}
	for attempt := 0; attempt < attempts; attempt++ {
		if err := win32.CloseDesktopEx(h); err == nil {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.mu.Lock()
	m.pinned = append(m.pinned, pinnedDesktop{name: name, h: h})
	m.mu.Unlock()
	return false
}

// Ensure returns the cached session or opens the desktop by name.
func (m *Manager) Ensure(name string) (*Session, error) {
	if name == "" {
		return nil, fmt.Errorf("desktop name required")
	}
	m.mu.Lock()
	if s := m.sessions[name]; s != nil && !s.closed {
		m.mu.Unlock()
		return s, nil
	}
	m.mu.Unlock()
	h := win32.OpenDesktop(name, win32.DesktopAll)
	if h == 0 {
		return nil, fmt.Errorf("desktop %q not found", name)
	}
	s := newSession(name, h)
	m.mu.Lock()
	if old := m.sessions[name]; old != nil && !old.closed {
		m.mu.Unlock()
		win32.CloseDesktop(h)
		return old, nil
	}
	m.sessions[name] = s
	m.mu.Unlock()
	return s, nil
}

// Create makes a desktop, launches the app (and optionally a shell), and
// returns the upstream-shaped result map.
func (m *Manager) Create(name, exe, args string, withShell bool) (map[string]any, error) {
	hdesk, err := win32.CreateDesktop(name, win32.DesktopAll)
	if err != nil {
		return nil, err
	}
	s := newSession(name, hdesk)
	m.mu.Lock()
	if old := m.sessions[name]; old != nil && !old.closed {
		old.close(m.primary)
	}
	m.sessions[name] = s
	m.mu.Unlock()

	proc, err := CreateProcessOnDesktop(hdesk, name, exe, args, "", 5*time.Second)
	if err != nil {
		s.close(m.primary)
		m.mu.Lock()
		delete(m.sessions, name)
		m.mu.Unlock()
		return nil, err
	}
	shellPid := uint32(0)
	shellReady := false
	var shellErr any
	if withShell {
		if existing := shellPIDsOnDesktop(hdesk); len(existing) > 0 {
			shellPid = existing[0]
			shellReady = true
		} else {
			sp, err := CreateProcessOnDesktop(hdesk, name, `C:\Windows\explorer.exe`, "", "", 3*time.Second)
			if err != nil {
				shellErr = err.Error()
			} else {
				shellPid = sp.PID
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					if len(shellPIDsOnDesktop(hdesk)) > 0 {
						shellReady = true
						break
					}
					time.Sleep(150 * time.Millisecond)
				}
			}
		}
	}
	if hb, err := startHeartbeat(name); err == nil {
		s.hb = hb
	}
	return map[string]any{
		"name": name, "hDesktop": int(hdesk),
		"pid": proc.PID, "hwnd": proc.Hwnd, "windowReady": proc.WindowReady,
		"withShell": withShell, "shellPid": shellPid,
		"shellReady": shellReady, "shellErr": shellErr,
		"primaryShellPids": sortedKeys(m.primary),
	}, nil
}

// Close stops workers, kills desktop processes and closes the desktop.
func (m *Manager) Close(name string) (map[string]any, error) {
	m.ReapPinned()
	m.mu.Lock()
	s := m.sessions[name]
	delete(m.sessions, name)
	m.mu.Unlock()

	var h windows.Handle
	if s != nil {
		h = s.hdesk
		s.stopWorkers()
	} else {
		h = win32.OpenDesktop(name, win32.DesktopAll)
	}
	result := map[string]any{
		"closed": false, "name": name,
		"switchedBackToDefault":    false,
		"killedShellPids":          []uint32{},
		"vdeskShellPidsEnumerated": []uint32{},
		"primaryShellPidsExcluded": sortedKeys(m.primary),
	}
	if h == 0 {
		result["closed"] = true
		return result, nil
	}
	vdeskShell := shellPIDsOnDesktop(h)
	vdeskOnly := map[uint32]bool{}
	for _, pid := range vdeskShell {
		if !m.primary[pid] {
			vdeskOnly[pid] = true
		}
	}
	kill := map[uint32]bool{}
	for _, pid := range winproc.KillablePIDs(h) {
		kill[pid] = true
	}
	for pid := range vdeskOnly {
		kill[pid] = true
	}
	pids := sortedKeys(kill)
	winproc.TerminatePIDs(pids)
	winproc.WaitExited(pids, 2*time.Second)
	// A terminated process needs a moment to release its desktop windows.
	time.Sleep(300 * time.Millisecond)

	m.closeDesktopRetry(h, name, 30)
	// Verify without leaking a handle: OpenDesktop creates a new reference,
	// so it must be closed again immediately.
	for attempt := 0; attempt < 3; attempt++ {
		probe := win32.OpenDesktop(name, win32.DesktopReadObjects)
		if probe == 0 {
			result["closed"] = true
			break
		}
		win32.CloseDesktop(probe)
		time.Sleep(200 * time.Millisecond)
	}
	result["killedShellPids"] = sortedKeys(vdeskOnly)
	result["vdeskShellPidsEnumerated"] = vdeskShell
	return result, nil
}

// List returns every dshv-* desktop.
func (m *Manager) List() (map[string]any, error) {
	all, err := win32.EnumDesktops(win32.GetProcessWindowStation())
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, n := range all {
		if len(n) >= 5 && n[:5] == "dshv-" {
			names = append(names, n)
		}
	}
	return map[string]any{"desktops": names, "count": len(names)}, nil
}

// Sweep closes every dshv-* desktop, killing its processes first.
func (m *Manager) Sweep() (map[string]any, error) {
	m.ReapPinned()
	all, err := win32.EnumDesktops(win32.GetProcessWindowStation())
	if err != nil {
		return nil, fmt.Errorf("enumerate_desktops failed: %w", err)
	}
	swept := []string{}
	remaining := []string{}
	killErrors := []string{}
	for _, name := range all {
		if len(name) < 5 || name[:5] != "dshv-" {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					remaining = append(remaining, name)
					killErrors = append(killErrors, fmt.Sprintf("%s: panic %v", name, r))
				}
			}()
			m.mu.Lock()
			s := m.sessions[name]
			delete(m.sessions, name)
			m.mu.Unlock()
			if s != nil {
				s.stopWorkers()
			}
			h := win32.OpenDesktop(name, win32.DesktopAll)
			if h == 0 {
				remaining = append(remaining, name)
				killErrors = append(killErrors, name+": open failed")
				return
			}
			pids := winproc.KillablePIDs(h)
			// A shell started on the virtual desktop (explorer.exe launched by
			// Create) has no "killable" app window, but it still holds the
			// desktop open, so CloseDesktop would fail and the orphan would
			// survive every sweep. Kill the vdesk-only shells too; the primary
			// window station baseline is never touched.
			seen := map[uint32]bool{}
			for _, pid := range pids {
				seen[pid] = true
			}
			for _, pid := range shellPIDsOnDesktop(h) {
				if !m.primary[pid] && !seen[pid] {
					seen[pid] = true
					pids = append(pids, pid)
				}
			}
			if len(pids) > 0 {
				winproc.TerminatePIDs(pids)
				winproc.WaitExited(pids, 1500*time.Millisecond)
			}
			// Shorter retry than Close: a desktop owned by another live sidecar
			// legitimately stays busy, and its handle is pinned for the reaper.
			m.closeDesktopRetry(h, name, 5)
			probe := win32.OpenDesktop(name, win32.DesktopReadObjects)
			if probe != 0 {
				win32.CloseDesktop(probe)
				remaining = append(remaining, name)
				return
			}
			swept = append(swept, name)
		}()
	}
	return map[string]any{"swept": swept, "remainingCount": len(remaining),
		"killErrors": killErrors}, nil
}

// SessionCount reports live sessions (used by the CLI self-test).
func (m *Manager) SessionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// CloseAll shuts every session down (process exit path).
func (m *Manager) CloseAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.sessions))
	for n := range m.sessions {
		names = append(names, n)
	}
	m.mu.Unlock()
	for _, n := range names {
		m.Close(n)
	}
}

func sortedKeys[V any](m map[uint32]V) []uint32 {
	out := make([]uint32, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
