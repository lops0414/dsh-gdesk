// Package instance enforces a single long-lived sidecar per instance key.
//
// A named mutex is the only process-wide primitive that survives a crashed
// previous instance and is released automatically when the process dies, which
// matches the Windows semantics we need (unlike a lock file, which would go
// stale and block the next session).
package instance

import (
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
)

// Lock is a held single-instance named mutex.
type Lock struct {
	Name   string
	handle windows.Handle
}

// Acquire takes the named lock. When another process already holds it, the
// returned Lock still carries Name but no handle, and already is true.
func Acquire(key string) (*Lock, bool, error) {
	name := `Local\dshv-desktop-go-` + sanitize(key)
	h, already, err := win32.CreateMutex(name)
	if err != nil {
		return nil, false, err
	}
	if already {
		windows.CloseHandle(h)
		return &Lock{Name: name}, true, nil
	}
	return &Lock{Name: name, handle: h}, false, nil
}

// AcquireWait retries until timeout. It absorbs the short window in which a
// previous instance (plugin reload) has not finished exiting yet.
func AcquireWait(key string, timeout time.Duration) (*Lock, bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		l, already, err := Acquire(key)
		if err != nil || !already || !time.Now().Before(deadline) {
			return l, already, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Release closes the underlying handle; safe on a nil lock or a conflicting
// acquisition (which never held a handle).
func (l *Lock) Release() {
	if l == nil || l.handle == 0 {
		return
	}
	windows.CloseHandle(l.handle)
	l.handle = 0
}

func sanitize(key string) string {
	var b strings.Builder
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "default"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}
