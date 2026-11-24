package capture

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
)

// BGRAtoYCbCr converts a top-down BGRA canvas to 4:2:0 YCbCr in one pass.
//
// The generic path (BGRA -> RGB -> image.RGBA -> image/jpeg) walks three
// pixels per byte and calls through interfaces; at 1280x800 that dominated the
// frame time. Feeding image/jpeg an *image.YCbCr skips its per-pixel colour
// conversion entirely.
func BGRAtoYCbCr(bgra []byte, w, h int, dst *image.YCbCr) *image.YCbCr {
	if dst == nil || dst.Rect.Dx() != w || dst.Rect.Dy() != h {
		dst = image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	}
	yp := dst.Y
	cb := dst.Cb
	cr := dst.Cr
	for y := 0; y < h; y += 2 {
		row0 := y * w * 4
		row1 := row0 + w*4
		yi0 := y * dst.YStride
		yi1 := yi0 + dst.YStride
		ci := (y / 2) * dst.CStride
		have1 := y+1 < h
		for x := 0; x < w; x += 2 {
			i0 := row0 + x*4
			b0 := int(bgra[i0])
			g0 := int(bgra[i0+1])
			r0 := int(bgra[i0+2])
			y0 := (19595*r0 + 38470*g0 + 7471*b0 + 32768) >> 16
			yp[yi0+x] = uint8(y0)

			b1, g1, r1 := b0, g0, r0
			if x+1 < w {
				i1 := i0 + 4
				b1, g1, r1 = int(bgra[i1]), int(bgra[i1+1]), int(bgra[i1+2])
				yp[yi0+x+1] = uint8((19595*r1 + 38470*g1 + 7471*b1 + 32768) >> 16)
			}
			b2, g2, r2 := b0, g0, r0
			if have1 {
				j0 := row1 + x*4
				b2, g2, r2 = int(bgra[j0]), int(bgra[j0+1]), int(bgra[j0+2])
				yp[yi1+x] = uint8((19595*r2 + 38470*g2 + 7471*b2 + 32768) >> 16)
			}
			b3, g3, r3 := b2, g2, r2
			if have1 && x+1 < w {
				j1 := row1 + (x+1)*4
				b3, g3, r3 = int(bgra[j1]), int(bgra[j1+1]), int(bgra[j1+2])
				yp[yi1+x+1] = uint8((19595*r3 + 38470*g3 + 7471*b3 + 32768) >> 16)
			}
			// 2x2 average keeps Cb/Cr stable on alternating pixels. The +128
			// offset is folded into the shifted constant (128 << 18 for the
			// 4-pixel average).
			bs := b0 + b1 + b2 + b3
			gs := g0 + g1 + g2 + g3
			rs := r0 + r1 + r2 + r3
			pos := ci + x/2
			cbv := (-11056*rs - 21712*gs + 32768*bs + 4*(128<<16)) >> 18
			crv := (32768*rs - 27440*gs - 5328*bs + 4*(128<<16)) >> 18
			if cbv < 0 {
				cbv = 0
			} else if cbv > 255 {
				cbv = 255
			}
			if crv < 0 {
				crv = 0
			} else if crv > 255 {
				crv = 255
			}
			cb[pos] = uint8(cbv)
			cr[pos] = uint8(crv)
		}
	}
	return dst
}

// EncodeJPEGbgra encodes a top-down BGRA canvas as baseline JPEG.
func EncodeJPEGbgra(w io.Writer, bgra []byte, width, height, quality int, scratch *image.YCbCr) (int, error) {
	img := BGRAtoYCbCr(bgra, width, height, scratch)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return 0, err
	}
	n, err := w.Write(buf.Bytes())
	if err != nil {
		return 0, err
	}
	return n, nil
}

// JPEGbgra returns the encoded bytes; used by the streaming path.
func JPEGbgra(bgra []byte, width, height, quality int, scratch *image.YCbCr) ([]byte, error) {
	img := BGRAtoYCbCr(bgra, width, height, scratch)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
