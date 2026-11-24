package capture

import (
	"fmt"
	"image"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

// Interval at which a cached window is repainted even without input. Windows
// on a hidden desktop still animate (clocks, spinners), but repainting every
// frame is what made the panel slow: PrintWindow costs ~30ms for a large
// window. Idle frames now compose from cache and only re-encode on change.
const (
	idleRepaint    = 500 * time.Millisecond
	dirtyBurstOnce = 1 // capture exactly the next frame(s) after input
)

type cachedWindow struct {
	rect     windows.Rect
	dib      *dib // full-size window bitmap from PrintWindow
	scaled   *dib // pre-scaled copy at canvas resolution (BitBlt per frame)
	scaleW   int
	scaleH   int
	captured time.Time
}

// CompositeCache keeps per-window bitmaps and the output canvas for one
// desktop, so a frame only repaints windows that changed.
type CompositeCache struct {
	mu       sync.Mutex
	outW     int
	outH     int
	canvas   *dib
	wins     map[uintptr]*cachedWindow
	scratch  *image.YCbCr
	lastJPEG  []byte
	lastHash  uint64
	lastBlack map[string]any
	pending   int
	vx, vy   int
	srcW     int
	srcH     int
}

// NewCompositeCache creates an empty cache.
func NewCompositeCache() *CompositeCache {
	return &CompositeCache{wins: map[uintptr]*cachedWindow{}}
}

// MarkDirty asks the next frame(s) to repaint every window. Input handlers call
// this so a keystroke or click shows up on the very next frame.
func (c *CompositeCache) MarkDirty() {
	c.mu.Lock()
	c.pending = dirtyBurstOnce
	c.mu.Unlock()
}

// Dispose releases every GDI object the cache owns.
func (c *CompositeCache) Dispose() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for h, w := range c.wins {
		if w.dib != nil {
			w.dib.cleanup()
		}
		if w.scaled != nil {
			w.scaled.cleanup()
		}
		delete(c.wins, h)
	}
	if c.canvas != nil {
		c.canvas.cleanup()
		c.canvas = nil
	}
	c.lastJPEG = nil
}

// Frame renders and encodes one desktop frame, reusing cached window bitmaps.
func (c *CompositeCache) Frame(hdesk windows.Handle, outW, outH, quality int) ([]byte, Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	t0 := time.Now()
	perf := map[string]int64{}
	res := Result{Channel: "desktop", Perf: perf, Scale: 1}

	vx, vy, vw, vh := VirtualScreen()
	if vw <= 0 || vh <= 0 {
		return nil, res, fmt.Errorf("bad virtual screen")
	}
	if outW <= 0 || outH <= 0 {
		outW, outH = vw, vh
	}
	if c.canvas == nil || c.outW != outW || c.outH != outH {
		if c.canvas != nil {
			c.canvas.cleanup()
		}
		n, err := newDIB(outW, outH, 32)
		if err != nil {
			return nil, res, err
		}
		c.canvas = n
		c.outW, c.outH = outW, outH
		c.lastJPEG = nil
		c.lastHash = 0
	}
	c.vx, c.vy, c.srcW, c.srcH = vx, vy, vw, vh
	canvas := c.canvas
	if wp := loadWallpaperBGRA(outW, outH); wp != nil {
		copy(canvas.bytes(), wp)
	}

	// Enumerate in Z order (top to bottom), then paint bottom-up.
	type win struct {
		hwnd uintptr
		rect windows.Rect
	}
	var wins []win
	for _, h := range winproc.DesktopWindows(hdesk) {
		if !win32.IsWindowVisible(h) {
			continue
		}
		r, ok := win32.GetWindowRect(h)
		if !ok {
			continue
		}
		w, hh := int(r.Right-r.Left), int(r.Bottom-r.Top)
		if w <= 4 || hh <= 4 {
			continue
		}
		cls := win32.GetClassName(h)
		if cls == "Progman" || cls == "WorkerW" || winproc.IsHelperClass(cls) {
			continue
		}
		wins = append(wins, win{h, r})
	}

	now := time.Now()
	dirty := c.pending > 0
	if dirty {
		c.pending--
	}
	sx := float64(outW) / float64(vw)
	sy := float64(outH) / float64(vh)
	var printMs, stretchMs int64
	painted := map[uintptr]bool{}
	for i := len(wins) - 1; i >= 0; i-- {
		w := wins[i]
		ww := int(w.rect.Right - w.rect.Left)
		wh := int(w.rect.Bottom - w.rect.Top)
		wc := c.wins[w.hwnd]
		if wc == nil || wc.rect != w.rect || wc.dib.w != ww || wc.dib.h != wh {
			if wc == nil {
				wc = &cachedWindow{}
				c.wins[w.hwnd] = wc
			} else if wc.dib != nil {
				wc.dib.cleanup()
			}
			d, err := newDIB(ww, wh, 32)
			if err != nil {
				continue
			}
			wc.dib = d
			wc.rect = w.rect
			wc.captured = time.Time{}
		}
		dx := int(float64(int(w.rect.Left)-vx)*sx + 0.5)
		dy := int(float64(int(w.rect.Top)-vy)*sy + 0.5)
		dw := int(float64(ww)*sx + 0.5)
		dh := int(float64(wh)*sy + 0.5)
		if dw <= 0 || dh <= 0 {
			continue
		}
		needCapture := dirty || now.Sub(wc.captured) > idleRepaint
		if needCapture {
			tp := time.Now()
			if !win32.PrintWindow(w.hwnd, wc.dib.dc, win32.PW_RENDERFULLCONTENT) {
				if src := win32.GetWindowDC(w.hwnd); src != 0 {
					win32.BitBlt(wc.dib.dc, 0, 0, int32(ww), int32(wh), src, 0, 0, win32.SRCCOPY)
					win32.ReleaseDC(w.hwnd, src)
				}
			}
			wc.captured = now
			printMs += time.Since(tp).Milliseconds()
		}
		// Scale once per capture/size change. StretchBlt of a 2.6MP window every
		// frame was the remaining per-frame cost (~10ms); a 1:1 BitBlt is ~1ms.
		if needCapture || wc.scaled == nil || wc.scaleW != dw || wc.scaleH != dh {
			if wc.scaled != nil {
				wc.scaled.cleanup()
				wc.scaled = nil
			}
			ts := time.Now()
			sd, err := newDIB(dw, dh, 32)
			if err == nil {
				if win32.StretchBlt(sd.dc, 0, 0, int32(dw), int32(dh),
					wc.dib.dc, 0, 0, int32(ww), int32(wh), win32.SRCCOPY) {
					wc.scaled = sd
					wc.scaleW, wc.scaleH = dw, dh
				} else {
					sd.cleanup()
				}
			}
			stretchMs += time.Since(ts).Milliseconds()
		}
		painted[w.hwnd] = true
		if wc.scaled == nil {
			continue
		}
		win32.BitBlt(canvas.dc, int32(dx), int32(dy), int32(dw), int32(dh),
			wc.scaled.dc, 0, 0, win32.SRCCOPY)
	}
	for h, wc := range c.wins {
		if !painted[h] {
			if wc.dib != nil {
				wc.dib.cleanup()
			}
			if wc.scaled != nil {
				wc.scaled.cleanup()
			}
			delete(c.wins, h)
		}
	}

	bgra := canvas.bytes()
	hash := hashBGRA(bgra)
	res.Width, res.Height = outW, outH
	res.SourceWidth, res.SourceHeight = vw, vh
	res.Origin = [2]int{vx, vy}
	res.Perf["windows"] = int64(len(wins))
	res.Perf["printwindow_ms"] = printMs
	res.Perf["stretch_ms"] = stretchMs
	if hash == c.lastHash && c.lastJPEG != nil {
		res.Bytes = int64(len(c.lastJPEG))
		res.Unchanged = true
		res.Black = isBlackInfo(c.lastBlack)
		res.BlackInfo = c.lastBlack
		res.Perf["compose_ms"] = time.Since(t0).Milliseconds()
		res.Perf["encode_ms"] = 0
		res.Perf["total_ms"] = time.Since(t0).Milliseconds()
		return c.lastJPEG, res, nil
	}
	te := time.Now()
	info := IsBlackBGRA(bgra, outW, outH)
	res.Black = info["black"].(bool)
	res.BlackInfo = info
	jpeg, err := JPEGbgra(bgra, outW, outH, quality, c.scratch)
	if err != nil {
		return nil, res, err
	}
	c.lastJPEG = jpeg
	c.lastHash = hash
	c.lastBlack = info
	res.Bytes = int64(len(jpeg))
	res.Perf["compose_ms"] = time.Since(t0).Milliseconds()
	res.Perf["encode_ms"] = time.Since(te).Milliseconds()
	res.Perf["total_ms"] = time.Since(t0).Milliseconds()
	return jpeg, res, nil
}

func isBlackInfo(v map[string]any) bool {
	b, _ := v["black"].(bool)
	return b
}

// hashBGRA hashes every word of the canvas. Sampling would be faster but can
// miss a small repaint (a caret, a checkbox), so the whole buffer is hashed.
func hashBGRA(b []byte) uint64 {
	const prime = 1099511628211
	h := uint64(14695981039346656037)
	n := len(b) &^ 7
	for i := 0; i < n; i += 8 {
		h ^= *(*uint64)(unsafe.Pointer(&b[i]))
		h *= prime
	}
	return h
}
