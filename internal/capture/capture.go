// Package capture implements the GDI capture pipelines ported from the
// upstream Python sidecar: a display-DC chain for the live desktop, and a
// PrintWindow composition for per-window rendering.
package capture

import (
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"dsh-vdesktop-go/internal/winproc"

	"dsh-vdesktop-go/internal/win32"
)

// Result mirrors the upstream capture return structure.
type Result struct {
	ImagePath    string         `json:"imagePath"`
	Bytes        int64          `json:"bytes"`
	Width        int            `json:"width"`
	Height       int            `json:"height"`
	SourceWidth  int            `json:"sourceWidth"`
	SourceHeight int            `json:"sourceHeight"`
	Scale        float64        `json:"scale"`
	Origin       [2]int         `json:"origin"`
	Channel      string         `json:"channel"`
	Black        bool           `json:"black"`
	BlackInfo    map[string]any `json:"black_info"`
	Perf         map[string]int64 `json:"perf,omitempty"`
	Unchanged    bool           `json:"unchanged,omitempty"`
}

// VirtualScreen returns the virtual screen rect in physical pixels.
func VirtualScreen() (x, y, w, h int) {
	return int(win32.GetSystemMetrics(win32.SMXVirtualScreen)),
		int(win32.GetSystemMetrics(win32.SMYVirtualScreen)),
		int(win32.GetSystemMetrics(win32.SMCXVirtualScreen)),
		int(win32.GetSystemMetrics(win32.SMCYVirtualScreen))
}

func makeBMI(w, h, bpp int) win32.BITMAPINFO {
	return win32.BITMAPINFO{Header: win32.BITMAPINFOHEADER{
		Size:        uint32(unsafe.Sizeof(win32.BITMAPINFOHEADER{})),
		Width:       int32(w),
		Height:      int32(-h), // top-down
		Planes:      1,
		BitCount:    uint16(bpp),
		Compression: win32.BI_RGB,
	}}
}

// dib is an owned top-down DIB section plus its memory DC.
type dib struct {
	w, h int
	bpp  int
	dc   uintptr
	bmp  uintptr
	bits unsafe.Pointer
}

func newDIB(w, h, bpp int) (*dib, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("bad DIB size %dx%d", w, h)
	}
	bmi := makeBMI(w, h, bpp)
	dc := win32.CreateCompatibleDC(0)
	if dc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	bmp, bits := win32.CreateDIBSection(dc, &bmi, win32.DIB_RGB_COLORS)
	if bmp == 0 {
		win32.DeleteDC(dc)
		return nil, fmt.Errorf("CreateDIBSection failed")
	}
	win32.SelectObject(dc, bmp)
	return &dib{w: w, h: h, bpp: bpp, dc: dc, bmp: bmp, bits: bits}, nil
}

func (d *dib) stride() int { return ((d.w*d.bpp/8 + 3) / 4) * 4 }

func (d *dib) bytes() []byte {
	n := d.stride() * d.h
	return unsafe.Slice((*byte)(d.bits), n)
}

func (d *dib) cleanup() {
	if d.bmp != 0 {
		win32.DeleteObject(d.bmp)
	}
	if d.dc != 0 {
		win32.DeleteDC(d.dc)
	}
}

// displayDC opens the DISPLAY DC with patient retries: a freshly created
// desktop attaches the display driver lazily.
func displayDC(timeout time.Duration) (uintptr, error) {
	deadline := time.Now().Add(timeout)
	for {
		h := win32.CreateDC("DISPLAY")
		if h != 0 && int64(h) > 0 {
			return h, nil
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("CreateDC(DISPLAY) failed after %s", timeout)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// grabDisplay captures a rect of the calling thread's desktop through the
// empirically required chain: display -> DDB -> DIB section.
func grabDisplay(x, y, w, h int) ([]byte, error) {
	dcDisplay, err := displayDC(15 * time.Second)
	if err != nil {
		return nil, err
	}
	defer win32.DeleteDC(dcDisplay)

	ddbDC := win32.CreateCompatibleDC(0)
	ddb := win32.CreateBitmap(int32(w), int32(h), 1, 24)
	if ddbDC == 0 || ddb == 0 {
		if ddbDC != 0 {
			win32.DeleteDC(ddbDC)
		}
		return nil, fmt.Errorf("CreateBitmap failed")
	}
	defer func() {
		win32.DeleteObject(ddb)
		win32.DeleteDC(ddbDC)
	}()
	win32.SelectObject(ddbDC, ddb)
	if !win32.BitBlt(ddbDC, 0, 0, int32(w), int32(h), dcDisplay, int32(x), int32(y),
		win32.SRCCOPY|win32.CAPTUREBLT) {
		return nil, fmt.Errorf("BitBlt(display->DDB) failed")
	}

	sec, err := newDIB(w, h, 24)
	if err != nil {
		return nil, err
	}
	defer sec.cleanup()
	if !win32.BitBlt(sec.dc, 0, 0, int32(w), int32(h), ddbDC, 0, 0, win32.SRCCOPY) {
		return nil, fmt.Errorf("BitBlt(DDB->DIB) failed")
	}
	raw := sec.bytes()
	pitch := sec.stride()
	out := make([]byte, w*h*3)
	for row := 0; row < h; row++ {
		copy(out[row*w*3:(row+1)*w*3], raw[row*pitch:row*pitch+w*3])
	}
	return out, nil
}

// stretchBGR scales a top-down 24bpp BGR buffer with StretchBlt, matching the
// upstream scaling path.
func stretchBGR(src []byte, sw, sh, dw, dh int) ([]byte, error) {
	in, err := newDIB(sw, sh, 24)
	if err != nil {
		return nil, err
	}
	defer in.cleanup()
	copy(in.bytes(), src)
	out, err := newDIB(dw, dh, 24)
	if err != nil {
		return nil, err
	}
	defer out.cleanup()
	if !win32.StretchBlt(out.dc, 0, 0, int32(dw), int32(dh), in.dc, 0, 0,
		int32(sw), int32(sh), win32.SRCCOPY) {
		return nil, fmt.Errorf("StretchBlt failed")
	}
	raw := out.bytes()
	pitch := out.stride()
	buf := make([]byte, dw*dh*3)
	for row := 0; row < dh; row++ {
		copy(buf[row*dw*3:(row+1)*dw*3], raw[row*pitch:row*pitch+dw*3])
	}
	return buf, nil
}

func bgrToRGB(b []byte) []byte {
	out := make([]byte, len(b))
	for i := 0; i+2 < len(b); i += 3 {
		out[i] = b[i+2]
		out[i+1] = b[i+1]
		out[i+2] = b[i]
	}
	return out
}

func bgraToRGB(b []byte) []byte {
	n := len(b) / 4
	out := make([]byte, n*3)
	for i := 0; i < n; i++ {
		out[i*3] = b[i*4+2]
		out[i*3+1] = b[i*4+1]
		out[i*3+2] = b[i*4]
	}
	return out
}

// Encode writes an RGB top-down buffer to path as png or jpeg.
func Encode(path, format string, rgb []byte, w, h, quality int) (int64, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := rgb[y*w*3 : (y+1)*w*3]
		dst := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w; x++ {
			dst[x*4] = row[x*3]
			dst[x*4+1] = row[x*3+1]
			dst[x*4+2] = row[x*3+2]
			dst[x*4+3] = 0xFF
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	switch format {
	case "png":
		err = png.Encode(f, img)
	case "jpeg", "jpg":
		err = jpeg.Encode(f, img, &jpeg.Options{Quality: quality})
	default:
		return 0, fmt.Errorf("unknown format %q", format)
	}
	if err != nil {
		return 0, err
	}
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// IsBlack reports the upstream black-frame heuristic (64x64 nearest sampling).
func IsBlack(rgb []byte, w, h int) map[string]any {
	if w <= 0 || h <= 0 || len(rgb) < w*h*3 {
		return map[string]any{"black": true, "mean": 0.0, "std": 0.0, "dark_ratio": 1.0, "samples": 0}
	}
	sx, sy := w/64, h/64
	if sx < 1 {
		sx = 1
	}
	if sy < 1 {
		sy = 1
	}
	var n, dark int
	var sum, sum2 float64
	for y := 0; y < h; y += sy {
		for x := 0; x < w; x += sx {
			i := (y*w + x) * 3
			l := 0.299*float64(rgb[i]) + 0.587*float64(rgb[i+1]) + 0.114*float64(rgb[i+2])
			sum += l
			sum2 += l * l
			if l < 8 {
				dark++
			}
			n++
		}
	}
	if n == 0 {
		return map[string]any{"black": true, "mean": 0.0, "std": 0.0, "dark_ratio": 1.0, "samples": 0}
	}
	mean := sum / float64(n)
	variance := sum2/float64(n) - mean*mean
	if variance < 0 {
		variance = 0
	}
	std := sqrt(variance)
	dr := float64(dark) / float64(n)
	black := (mean < 5.0 && std < 2.0) || dr > 0.99
	return map[string]any{"black": black, "mean": mean, "std": std,
		"dark_ratio": dr, "samples": n}
}

// IsBlackBGRA is IsBlack for a top-down BGRA canvas; it avoids building an RGB
// copy just for the black-frame check.
func IsBlackBGRA(bgra []byte, w, h int) map[string]any {
	if w <= 0 || h <= 0 || len(bgra) < w*h*4 {
		return map[string]any{"black": true, "mean": 0.0, "std": 0.0, "dark_ratio": 1.0, "samples": 0}
	}
	sx, sy := w/64, h/64
	if sx < 1 {
		sx = 1
	}
	if sy < 1 {
		sy = 1
	}
	var n, dark int
	var sum, sum2 float64
	for y := 0; y < h; y += sy {
		for x := 0; x < w; x += sx {
			i := (y*w + x) * 4
			l := 0.299*float64(bgra[i+2]) + 0.587*float64(bgra[i+1]) + 0.114*float64(bgra[i])
			sum += l
			sum2 += l * l
			if l < 8 {
				dark++
			}
			n++
		}
	}
	if n == 0 {
		return map[string]any{"black": true, "mean": 0.0, "std": 0.0, "dark_ratio": 1.0, "samples": 0}
	}
	mean := sum / float64(n)
	variance := sum2/float64(n) - mean*mean
	if variance < 0 {
		variance = 0
	}
	std := sqrt(variance)
	dr := float64(dark) / float64(n)
	black := (mean < 5.0 && std < 2.0) || dr > 0.99
	return map[string]any{"black": black, "mean": mean, "std": std,
		"dark_ratio": dr, "samples": n}
}

func sqrt(v float64) float64 {
	if v <= 0 {
		return 0
	}
	x := v
	for i := 0; i < 20; i++ {
		x = 0.5 * (x + v/x)
	}
	return x
}

// Shot captures one frame of the calling thread's desktop using the
// PrintWindow composition when fullDesktop is true, otherwise only app
// windows on a black canvas.
// ComposeDesktop renders the desktop's top-level windows (and optionally the
// wallpaper) into an RGB buffer of the virtual screen. It works from any
// thread: windows are enumerated through the desktop handle, not EnumWindows.
func ComposeDesktop(hdesk windows.Handle, fullDesktop bool, outW, outH int) (rgb []byte, vx, vy, vw, vh int, perf map[string]int64, err error) {
	canvas, vx, vy, vw, vh, perf, err := composeCanvas(hdesk, fullDesktop, outW, outH)
	if err != nil {
		return nil, vx, vy, vw, vh, perf, err
	}
	defer canvas.cleanup()
	tc := time.Now()
	rgb = bgraToRGB(canvas.bytes())
	perf["convert_ms"] = time.Since(tc).Milliseconds()
	return rgb, vx, vy, vw, vh, perf, nil
}

// composeCanvas renders the desktop into a BGRA canvas. Callers own the result
// and must call cleanup.
func composeCanvas(hdesk windows.Handle, fullDesktop bool, outW, outH int) (canvas *dib, vx, vy, vw, vh int, perf map[string]int64, err error) {
	t0 := time.Now()
	perf = map[string]int64{}
	vx, vy, vw, vh = VirtualScreen()
	if vw <= 0 || vh <= 0 {
		return nil, vx, vy, vw, vh, perf, fmt.Errorf("bad virtual screen %d,%d,%d,%d", vx, vy, vw, vh)
	}
	if outW <= 0 || outH <= 0 {
		outW, outH = vw, vh
	}
	canvas, err = newDIB(outW, outH, 32)
	if err != nil {
		return nil, vx, vy, vw, vh, perf, err
	}
	if fullDesktop {
		if wp := loadWallpaperBGRA(outW, outH); wp != nil {
			copy(canvas.bytes(), wp)
		}
	}

	type win struct {
		hwnd uintptr
		rect windows.Rect
		cls  string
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
		if w <= 0 || hh <= 0 {
			continue
		}
		cls := win32.GetClassName(h)
		if cls == "Progman" || cls == "WorkerW" || winproc.IsHelperClass(cls) {
			continue
		}
		if !fullDesktop && cls == "Shell_TrayWnd" {
			continue
		}
		if w <= 4 && hh <= 4 {
			continue
		}
		wins = append(wins, win{h, r, cls})
	}
	sx := float64(outW) / float64(vw)
	sy := float64(outH) / float64(vh)
	var printMs, stretchMs int64
	for i := len(wins) - 1; i >= 0; i-- { // enumeration is top->bottom
		w := wins[i]
		ww := int(w.rect.Right - w.rect.Left)
		wh := int(w.rect.Bottom - w.rect.Top)
		tmp, err := newDIB(ww, wh, 32)
		if err != nil {
			continue
		}
		tp := time.Now()
		ok := win32.PrintWindow(w.hwnd, tmp.dc, win32.PW_RENDERFULLCONTENT)
		if !ok {
			if src := win32.GetWindowDC(w.hwnd); src != 0 {
				win32.BitBlt(tmp.dc, 0, 0, int32(ww), int32(wh), src, 0, 0, win32.SRCCOPY)
				win32.ReleaseDC(w.hwnd, src)
			}
		}
		printMs += time.Since(tp).Milliseconds()
		dx := int(float64(int(w.rect.Left)-vx)*sx + 0.5)
		dy := int(float64(int(w.rect.Top)-vy)*sy + 0.5)
		dw := int(float64(ww)*sx + 0.5)
		dh := int(float64(wh)*sy + 0.5)
		if dw > 0 && dh > 0 {
			ts := time.Now()
			// Compose scaled directly into the output canvas: this avoids
			// building a full-resolution canvas and rescaling it every frame.
			win32.StretchBlt(canvas.dc, int32(dx), int32(dy), int32(dw), int32(dh),
				tmp.dc, 0, 0, int32(ww), int32(wh), win32.SRCCOPY)
			stretchMs += time.Since(ts).Milliseconds()
		}
		tmp.cleanup()
	}
	tc := time.Now()
	_ = tc
	perf["printwindow_ms"] = printMs
	perf["stretch_ms"] = stretchMs
	perf["windows"] = int64(len(wins))
	perf["compose_ms"] = time.Since(t0).Milliseconds()
	return canvas, vx, vy, vw, vh, perf, nil
}

// Shot captures one frame using the PrintWindow composition and encodes it.
func Shot(hdesk windows.Handle, out string, maxLongEdge int, format string, quality int, fullDesktop bool) (Result, error) {
	t0 := time.Now()
	res := Result{ImagePath: out, Channel: "desktop", Perf: map[string]int64{}}
	if !fullDesktop {
		res.Channel = "printwindow"
	}
	_, _, vw0, vh0 := VirtualScreen()
	ow, oh := vw0, vh0
	scale := 1.0
	if long := max(vw0, vh0); long > maxLongEdge && maxLongEdge > 0 {
		scale = float64(maxLongEdge) / float64(long)
		ow = max(1, int(float64(vw0)*scale+0.5))
		oh = max(1, int(float64(vh0)*scale+0.5))
	}
	canvas, vx, vy, vw, vh, perf, err := composeCanvas(hdesk, fullDesktop, ow, oh)
	if err != nil {
		return res, err
	}
	defer canvas.cleanup()
	res.Perf = perf
	res.Width, res.Height = ow, oh
	res.SourceWidth, res.SourceHeight = vw, vh
	res.Scale = scale
	res.Origin = [2]int{vx, vy}

	te := time.Now()
	var n int64
	if format == "jpeg" || format == "jpg" {
		info := IsBlackBGRA(canvas.bytes(), ow, oh)
		res.Black = info["black"].(bool)
		res.BlackInfo = info
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return res, err
		}
		f, ferr := os.Create(out)
		if ferr != nil {
			return res, ferr
		}
		written, werr := EncodeJPEGbgra(f, canvas.bytes(), ow, oh, quality, nil)
		if werr == nil {
			werr = f.Close()
		} else {
			f.Close()
		}
		if werr != nil {
			return res, werr
		}
		n = int64(written)
	} else {
		rgb := bgraToRGB(canvas.bytes())
		info := IsBlack(rgb, ow, oh)
		res.Black = info["black"].(bool)
		res.BlackInfo = info
		n, err = Encode(out, format, rgb, ow, oh, quality)
		if err != nil {
			return res, err
		}
	}
	res.Perf["encode_ms"] = time.Since(te).Milliseconds()
	res.Perf["pixels"] = int64(ow * oh)
	res.Bytes = n
	res.Perf["total_ms"] = time.Since(t0).Milliseconds()
	return res, nil
}

// Zoom renders the desktop, crops the requested physical-pixel region and
// scales it up, then encodes it.
func Zoom(hdesk windows.Handle, out string, region [4]int, scale float64, format string, quality int) (Result, error) {
	if scale < 1.0 {
		scale = 1.0
	}
	if scale > 4.0 {
		scale = 4.0
	}
	rgb, vx, vy, vw, vh, _, err := ComposeDesktop(hdesk, true, 0, 0)
	if err != nil {
		return Result{}, err
	}
	x, y, w, h := region[0], region[1], region[2], region[3]
	if x < vx {
		x = vx
	}
	if y < vy {
		y = vy
	}
	if x+w > vx+vw {
		w = vx + vw - x
	}
	if y+h > vy+vh {
		h = vy + vh - y
	}
	if w <= 0 || h <= 0 {
		return Result{}, fmt.Errorf("region outside virtual screen")
	}
	crop := make([]byte, w*h*3)
	for row := 0; row < h; row++ {
		src := ((y-vy+row)*vw + (x - vx)) * 3
		copy(crop[row*w*3:(row+1)*w*3], rgb[src:src+w*3])
	}
	dw := max(1, int(float64(w)*scale+0.5))
	dh := max(1, int(float64(h)*scale+0.5))
	up := scaleRGB(crop, w, h, dw, dh)
	n, err := Encode(out, format, up, dw, dh, quality)
	if err != nil {
		return Result{}, err
	}
	return Result{
		ImagePath: out, Bytes: n, Width: dw, Height: dh,
		SourceWidth: w, SourceHeight: h, Scale: scale,
		Origin: [2]int{x, y}, Channel: "gdi_zoom",
		BlackInfo: map[string]any{"sourceRect": []int{x, y, w, h}},
	}, nil
}
// scaleRGB performs a bilinear RGB resize (stand-in for Pillow/StretchBlt).
func scaleRGB(src []byte, sw, sh, dw, dh int) []byte {
	dst := make([]byte, dw*dh*3)
	if sw == dw && sh == dh {
		copy(dst, src)
		return dst
	}
	for y := 0; y < dh; y++ {
		fy := (float64(y)+0.5)*float64(sh)/float64(dh) - 0.5
		y0 := int(fy)
		if y0 < 0 {
			y0 = 0
		}
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		wy := fy - float64(y0)
		if wy < 0 {
			wy = 0
		}
		for x := 0; x < dw; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(dw) - 0.5
			x0 := int(fx)
			if x0 < 0 {
				x0 = 0
			}
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			wx := fx - float64(x0)
			if wx < 0 {
				wx = 0
			}
			di := (y*dw + x) * 3
			for c := 0; c < 3; c++ {
				p00 := float64(src[(y0*sw+x0)*3+c])
				p10 := float64(src[(y0*sw+x1)*3+c])
				p01 := float64(src[(y1*sw+x0)*3+c])
				p11 := float64(src[(y1*sw+x1)*3+c])
				v := p00*(1-wx)*(1-wy) + p10*wx*(1-wy) + p01*(1-wx)*wy + p11*wx*wy
				dst[di+c] = byte(v + 0.5)
			}
		}
	}
	return dst
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// TaskbarRects / AppWindows used to live here; they now live in winproc so
// both the capture and input layers can share them without an import cycle.
