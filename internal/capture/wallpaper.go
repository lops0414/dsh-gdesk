package capture

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows/registry"
)

var (
	wpMu       sync.Mutex
	wpCacheKey string
	wpCache    []byte
)

// loadWallpaperBGRA renders the user's wallpaper into a vw*vh BGRA buffer.
// Upstream needs Pillow for this; Go's standard decoders remove that
// dependency while keeping the same WallpaperStyle semantics (3 = fit with
// letterboxing, everything else = fill/crop).
//
// The decoded/scaled wallpaper is cached: decoding a JPEG and resizing it on
// every frame dominated the frame time.
func loadWallpaperBGRA(vw, vh int) []byte {
	wp, style := readWallpaperSetting()
	key := fmt.Sprintf("%dx%d|%s|%s", vw, vh, wp, style)
	wpMu.Lock()
	defer wpMu.Unlock()
	if key == wpCacheKey {
		return wpCache
	}
	data := renderWallpaperFile(vw, vh, wp, style)
	if data != nil {
		wpCacheKey, wpCache = key, data
	}
	return data
}

func renderWallpaperFile(vw, vh int, wp, style string) []byte {
	candidates := []string{}
	if wp != "" {
		candidates = append(candidates, wp)
	}
	if up := os.Getenv("USERPROFILE"); up != "" {
		candidates = append(candidates, filepath.Join(up, "AppData", "Roaming",
			"Microsoft", "Windows", "Themes", "TransposedWallpaper.jpg"))
	}
	candidates = append(candidates, `C:\Windows\System32\config\systemprofile\AppData\Roaming\Microsoft\Windows\Themes\TransposedWallpaper.jpg`)

	for _, path := range candidates {
		if path == "" {
			continue
		}
		if st, err := os.Stat(path); err != nil || st.IsDir() {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			continue
		}
		return renderWallpaper(img, vw, vh, style == "3")
	}
	return nil
}

func readWallpaperSetting() (wallpaper, style string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Control Panel\Desktop`, registry.QUERY_VALUE)
	if err != nil {
		return "", ""
	}
	defer k.Close()
	wallpaper, _, _ = k.GetStringValue("Wallpaper")
	style, _, _ = k.GetStringValue("WallpaperStyle")
	return wallpaper, style
}

func renderWallpaper(img image.Image, vw, vh int, fit bool) []byte {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	rgb := make([]byte, sw*sh*3)
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := (y*sw + x) * 3
			rgb[i] = byte(r >> 8)
			rgb[i+1] = byte(g >> 8)
			rgb[i+2] = byte(bl >> 8)
		}
	}
	out := make([]byte, vw*vh*4)
	if fit {
		scale := minf(float64(vw)/float64(sw), float64(vh)/float64(sh))
		dw := max(1, int(float64(sw)*scale+0.5))
		dh := max(1, int(float64(sh)*scale+0.5))
		scaled := scaleRGB(rgb, sw, sh, dw, dh)
		ox := (vw - dw) / 2
		oy := (vh - dh) / 2
		for y := 0; y < dh; y++ {
			cy := oy + y
			if cy < 0 || cy >= vh {
				continue
			}
			for x := 0; x < dw; x++ {
				cx := ox + x
				if cx < 0 || cx >= vw {
					continue
				}
				si := (y*dw + x) * 3
				di := (cy*vw + cx) * 4
				out[di] = scaled[si+2]
				out[di+1] = scaled[si+1]
				out[di+2] = scaled[si]
				out[di+3] = 0xFF
			}
		}
		return out
	}
	// Fill: scale to cover, then centre-crop.
	scale := maxf(float64(vw)/float64(sw), float64(vh)/float64(sh))
	dw := max(1, int(float64(sw)*scale+0.5))
	dh := max(1, int(float64(sh)*scale+0.5))
	scaled := scaleRGB(rgb, sw, sh, dw, dh)
	ox := (dw - vw) / 2
	oy := (dh - vh) / 2
	for y := 0; y < vh; y++ {
		for x := 0; x < vw; x++ {
			si := ((y+oy)*dw + (x + ox)) * 3
			di := (y*vw + x) * 4
			out[di] = scaled[si+2]
			out[di+1] = scaled[si+1]
			out[di+2] = scaled[si]
			out[di+3] = 0xFF
		}
	}
	return out
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}