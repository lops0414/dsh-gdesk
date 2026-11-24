package desktop

import (
	"errors"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/capture"
	"dsh-vdesktop-go/internal/input"
	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

const (
	inputTimeout     = 5 * time.Second
	closeTimeout     = 3 * time.Second
	pwTimeout        = 10 * time.Second
	processesTimeout = 5 * time.Second
	activateTimeout  = 5 * time.Second
)

// ErrTimeout is returned when a desktop operation exceeds its deadline.
var ErrTimeout = errors.New("input timeout")

// Session is one virtual desktop. Operations run on the caller's goroutine
// and address windows through the desktop handle, so no thread has to stay
// attached to the desktop (an attached thread keeps CloseDesktop busy).
type Session struct {
	Name  string
	hdesk windows.Handle

	mu     sync.Mutex
	hb     *heartbeat
	closed bool
	capMu  sync.Mutex
	cache  *capture.CompositeCache
}

func newSession(name string, hdesk windows.Handle) *Session {
	return &Session{Name: name, hdesk: hdesk}
}

// MarkCaptureDirty makes the next frame repaint every window. Input paths call
// it so the panel shows a keystroke/click on the very next frame instead of
// waiting for the idle repaint interval.
func (s *Session) MarkCaptureDirty() {
	s.capMu.Lock()
	c := s.cache
	s.capMu.Unlock()
	if c != nil {
		c.MarkDirty()
	}
}

// FrameJPEG returns one encoded frame for the streaming path, reusing cached
// window bitmaps. The cache is per desktop and owned by the session.
func (s *Session) FrameJPEG(maxLongEdge, quality int) ([]byte, capture.Result, error) {
	s.capMu.Lock()
	if s.cache == nil {
		s.cache = capture.NewCompositeCache()
	}
	c := s.cache
	s.capMu.Unlock()

	_, _, vw, vh := capture.VirtualScreen()
	ow, oh := vw, vh
	if long := maxInt(vw, vh); long > maxLongEdge && maxLongEdge > 0 {
		sc := float64(maxLongEdge) / float64(long)
		ow = maxInt(1, int(float64(vw)*sc+0.5))
		oh = maxInt(1, int(float64(vh)*sc+0.5))
	}
	type out struct {
		jpeg []byte
		res  capture.Result
		err  error
	}
	ch := make(chan out, 1)
	go func() {
		j, r, err := c.Frame(s.hdesk, ow, oh, quality)
		ch <- out{j, r, err}
	}()
	select {
	case o := <-ch:
		return o.jpeg, o.res, o.err
	case <-time.After(pwTimeout):
		return nil, capture.Result{}, ErrTimeout
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// callWithTimeout runs fn and abandons it after d. Abandoning is safe here:
// fn only makes stateless Win32 calls, it holds no desktop attachment.
func callWithTimeout(d time.Duration, fn func() (any, error)) (any, error) {
	type result struct {
		v   any
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn()
		ch <- result{v, err}
	}()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-time.After(d):
		return nil, ErrTimeout
	}
}

func (s *Session) stopWorkers() {
	s.mu.Lock()
	s.closed = true
	hb := s.hb
	s.hb = nil
	s.mu.Unlock()
	if hb != nil {
		hb.stop()
	}
}

func (s *Session) close(primary map[uint32]bool) {
	s.stopWorkers()
	s.capMu.Lock()
	if s.cache != nil {
		s.cache.Dispose()
		s.cache = nil
	}
	s.capMu.Unlock()
	pids := winproc.KillablePIDs(s.hdesk)
	winproc.TerminatePIDs(pids)
	winproc.WaitExited(pids, 2*time.Second)
	win32.CloseDesktop(s.hdesk)
}

func (s *Session) launch(exe, args string) error {
	_, err := CreateProcessOnDesktop(s.hdesk, s.Name, exe, args, "", 0)
	return err
}

// InputCall runs fn with the standard input deadline.
func (s *Session) InputCall(fn func() (any, error), timeout time.Duration) (any, error) {
	return callWithTimeout(timeout, fn)
}

// CaptureShot captures through the PrintWindow composition.
func (s *Session) CaptureShot(out string, maxLongEdge int, format string, quality int, fullDesktop bool) (capture.Result, error) {
	v, err := callWithTimeout(pwTimeout, func() (any, error) {
		return capture.Shot(s.hdesk, out, maxLongEdge, format, quality, fullDesktop)
	})
	if err != nil {
		return capture.Result{}, err
	}
	return v.(capture.Result), nil
}

// CaptureZoom captures a scaled region.
func (s *Session) CaptureZoom(out string, region [4]int, scale float64, format string, quality int) (capture.Result, error) {
	v, err := callWithTimeout(pwTimeout, func() (any, error) {
		return capture.Zoom(s.hdesk, out, region, scale, format, quality)
	})
	if err != nil {
		return capture.Result{}, err
	}
	return v.(capture.Result), nil
}

// Type writes text into the target window.
func (s *Session) Type(text string) (map[string]any, error) {
	defer s.MarkCaptureDirty()
	v, err := callWithTimeout(inputTimeout, func() (any, error) {
		return input.Type(s.hdesk, text), nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return v.(map[string]any), nil
}

// Click clicks desktop physical pixels.
func (s *Session) Click(x, y int32, button string) (map[string]any, error) {
	defer s.MarkCaptureDirty()
	v, err := callWithTimeout(inputTimeout, func() (any, error) {
		return input.Click(s.hdesk, x, y, button, s.Name, s.launch), nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": "input timeout"}, nil
	}
	return v.(map[string]any), nil
}

// Keyboard runs a keyboard action.
func (s *Session) Keyboard(action, text, key string, keys []string, repeat, delay int) (map[string]any, error) {
	defer s.MarkCaptureDirty()
	v, err := callWithTimeout(30*time.Second, func() (any, error) {
		return input.Keyboard(s.hdesk, action, text, key, keys, repeat, delay), nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return v.(map[string]any), nil
}

// Mouse runs a mouse action.
func (s *Session) Mouse(action string, x, y, x2, y2, steps, delta int32) (map[string]any, error) {
	defer s.MarkCaptureDirty()
	v, err := callWithTimeout(30*time.Second, func() (any, error) {
		return input.Mouse(s.hdesk, action, x, y, x2, y2, steps, delta, s.Name, s.launch), nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return v.(map[string]any), nil
}

// ReadText reads the target window's text.
func (s *Session) ReadText() (map[string]any, error) {
	v, err := callWithTimeout(inputTimeout, func() (any, error) {
		return input.ReadTextTarget(s.hdesk), nil
	})
	if err != nil {
		return map[string]any{"ok": false, "text": "", "source": "input_timeout"}, nil
	}
	return v.(map[string]any), nil
}

// InputEvent handles the panel's frame-coordinate input.
func (s *Session) InputEvent(params map[string]any) (map[string]any, error) {
	defer s.MarkCaptureDirty()
	v, err := callWithTimeout(inputTimeout, func() (any, error) {
		return input.InputEvent(s.hdesk, params, s.Name, s.launch), nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": "input timeout"}, nil
	}
	return v.(map[string]any), nil
}

// Cursor returns the sidecar-maintained cursor position.
func (s *Session) Cursor() map[string]any {
	x, y, vis := input.LastCursor()
	return map[string]any{"ok": true, "x": x, "y": y, "visible": vis}
}

// SaveFile reads the target text and writes it to path.
func (s *Session) SaveFile(path string) (map[string]any, error) {
	v, err := callWithTimeout(inputTimeout, func() (any, error) {
		top, target := input.PickTopAndTargetFast(s.hdesk)
		if top == 0 && target == 0 {
			return nil, errors.New("no top window on desktop " + s.Name)
		}
		if target == 0 {
			target = top
		}
		text := input.ReadText(target)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return nil, err
		}
		st, _ := os.Stat(path)
		var size int64
		if st != nil {
			size = st.Size()
		}
		return map[string]any{"ok": true, "path": path, "chars": len([]rune(text)),
			"bytes": size, "readback": text}, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

// Processes lists the desktop's application windows.
func (s *Session) Processes() (map[string]any, error) {
	v, err := callWithTimeout(processesTimeout, func() (any, error) {
		var shellPID uint32
		if tray := win32.FindWindow("Shell_TrayWnd", ""); tray != 0 {
			_, shellPID = win32.GetWindowThreadProcessID(tray)
		}
		apps := winproc.AppWindows(s.hdesk, shellPID, []string{"CabinetWClass"})
		out := []map[string]any{}
		for _, a := range apps {
			iconic := win32.IsIconic(a.Hwnd)
			if a.Class == "CabinetWClass" && (iconic || !a.Visible) {
				continue
			}
			out = append(out, map[string]any{
				"hwnd": int(a.Hwnd), "class": a.Class,
				"title": win32.GetWindowText(a.Hwnd), "iconic": iconic, "pid": a.PID,
			})
		}
		return map[string]any{"ok": true, "processes": out}, nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return v.(map[string]any), nil
}

// Activate restores and focuses a window.
func (s *Session) Activate(hwnd uintptr) (map[string]any, error) {
	v, err := callWithTimeout(activateTimeout, func() (any, error) {
		if hwnd == 0 {
			return map[string]any{"ok": false, "error": "hwnd required"}, nil
		}
		if win32.IsIconic(hwnd) {
			win32.ShowWindow(hwnd, win32.SWRestore)
		}
		cur := windows.GetCurrentThreadId()
		_, tgt := win32.GetWindowThreadProcessID(hwnd)
		attached := false
		if tgt != 0 && tgt != cur {
			attached = win32.AttachThreadInput(cur, tgt, true)
		}
		setFg := false
		func() {
			defer func() {
				if attached {
					win32.AttachThreadInput(cur, tgt, false)
				}
			}()
			win32.SetWindowPos(hwnd, win32.HWNDTop, 0, 0, 0, 0,
				win32.SWPNoSize|win32.SWPNoMove)
			setFg = win32.SetForegroundWindow(hwnd)
			win32.SetFocus(hwnd)
		}()
		visible := win32.IsWindowVisible(hwnd)
		iconic := win32.IsIconic(hwnd)
		fg := win32.GetForegroundWindow()
		ok := setFg || (visible && !iconic)
		return map[string]any{"ok": ok, "method": "activate", "hwnd": int(hwnd),
			"setFgOk": setFg, "visible": visible, "iconic": iconic, "fg": int(fg)}, nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return v.(map[string]any), nil
}

// CloseWindow posts WM_CLOSE to a single window.
func (s *Session) CloseWindow(hwnd uintptr) (map[string]any, error) {
	v, err := callWithTimeout(closeTimeout, func() (any, error) {
		if hwnd == 0 {
			return map[string]any{"ok": false, "error": "hwnd required"}, nil
		}
		posted := win32.PostMessage(hwnd, win32.WMClose, 0, 0)
		return map[string]any{"ok": true, "method": "close_window",
			"hwnd": int(hwnd), "posted": posted}, nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": "close_window timeout"}, nil
	}
	return v.(map[string]any), nil
}

// Launch starts a process on the desktop and returns immediately (the
// upstream async launch contract).
func (s *Session) Launch(exe, args string) (map[string]any, error) {
	v, err := callWithTimeout(inputTimeout, func() (any, error) {
		info, err := CreateProcessOnDesktop(s.hdesk, s.Name, exe, args, "", 0)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"pid": info.PID, "hwnd": info.Hwnd, "title": info.Title,
			"windowReady": false, "windowRect": info.WindowRect,
			"elapsedMs": info.ElapsedMS, "desktop": s.Name,
		}, nil
	})
	if err != nil {
		return map[string]any{"ok": false, "error": "launch timeout"}, nil
	}
	return v.(map[string]any), nil
}

// Desktop returns the underlying handle (used by the frame server).
func (s *Session) Desktop() windows.Handle { return s.hdesk }