// Package dxgi is a minimal DXGI Desktop Duplication probe.
//
// It calls d3d11.dll / dxgi.dll through raw COM vtables (stdlib syscall only,
// no CGO) and grabs exactly one frame of the ACTIVE output. It exists to answer
// one question with evidence: what does Desktop Duplication actually see while
// our apps live on a non-active HDESK?
package dxgi

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"syscall"
	"time"
	"unsafe"
)

var (
	d3d11 = syscall.NewLazyDLL("d3d11.dll")
	dxgi  = syscall.NewLazyDLL("dxgi.dll")
	ole32 = syscall.NewLazyDLL("ole32.dll")

	procD3D11CreateDevice = d3d11.NewProc("D3D11CreateDevice")
	procCreateDXGIFactory1 = dxgi.NewProc("CreateDXGIFactory1")
	procCoInitializeEx     = ole32.NewProc("CoInitializeEx")
)

const (
	// HRESULTs
	sOK              = 0
	dxgiErrorTimeout = 0x887A0027
	dxgiErrorWait     = 0x887A0028
	dxgiErrorNotFound = 0x887A0002
	dxgiErrorAccess   = 0x887A002B // DXGI_ERROR_SESSION_DISCONNECTED-ish family
)

var (
	iidIDXGIFactory1 = newGUID(0x770AAE78, 0xF26F, 0x4DBA, [8]byte{0xA8, 0x29, 0x25, 0x3C, 0x83, 0xD1, 0xB3, 0x87})
	iidIDXGIOutput1  = newGUID(0x00CDDEA8, 0x939B, 0x4B83, [8]byte{0xA3, 0x40, 0xA6, 0x85, 0x22, 0x66, 0x66, 0xCC})
	iidTexture2D     = newGUID(0x6F15AAF2, 0xD208, 0x4E89, [8]byte{0x9A, 0xB4, 0x48, 0x95, 0x35, 0xD3, 0x4F, 0x9C})
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func newGUID(d1 uint32, d2, d3 uint16, d4 [8]byte) guid {
	return guid{Data1: d1, Data2: d2, Data3: d3, Data4: d4}
}

type texture2DDesc struct {
	Width          uint32
	Height         uint32
	MipLevels      uint32
	ArraySize      uint32
	Format         uint32
	SampleCount    uint32
	SampleQuality  uint32
	Usage          uint32
	BindFlags      uint32
	CPUAccessFlags uint32
	MiscFlags      uint32
}

type mappedSubresource struct {
	Data       unsafe.Pointer
	RowPitch   uint32
	DepthPitch uint32
}

// comCall invokes vtable[index] of the COM object at p.
func comCall(p uintptr, index int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(p))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	all := append([]uintptr{p}, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

func hresult(r uintptr) int32 { return int32(r) }

func comRelease(p uintptr) {
	if p != 0 {
		comCall(p, 2) // IUnknown::Release
	}
}

func hresultName(hr int32) string {
	switch uint32(hr) {
	case 0x887A0002:
		return "DXGI_ERROR_NOT_FOUND"
	case 0x887A0027:
		return "DXGI_ERROR_WAIT_TIMEOUT"
	case 0x887A0028:
		return "DXGI_ERROR_WAIT_TIMEOUT"
	case 0x887A0004:
		return "DXGI_ERROR_UNSUPPORTED"
	case 0x887A0001:
		return "DXGI_ERROR_INVALID_CALL"
	case 0x80070005:
		return "E_ACCESSDENIED"
	}
	return fmt.Sprintf("hr=0x%08X", uint32(hr))
}

// Grab captures one frame of the active display and writes it as PNG.
// It also reports what it saw (adapter/output, size, first-row checksum).
type Report struct {
	Adapter     string
	Output      string
	Width       int
	Height      int
	RowPitch    int
	Hash        uint64
	Skipped     bool
	Attempts    int
	Accumulated uint32
	MinLuma     int
	MaxLuma     int
	NonBlack    int
}

// Grab writes one PNG and returns a report.
func Grab(outPath string) (*Report, error) {
	// MTA so COM calls from one goroutine are fine.
	procCoInitializeEx.Call(0, 0)

	device, context, err := createDevice()
	if err != nil {
		return nil, err
	}
	defer comRelease(device)
	defer comRelease(context)

	factory, err := createFactory()
	if err != nil {
		return nil, err
	}
	defer comRelease(factory)

	duplication, width, height, adapterName, outputName, err := duplicateDesktop(factory, device)
	if err != nil {
		return nil, err
	}
	defer comRelease(duplication)

	rep := &Report{Width: width, Height: height, Adapter: adapterName, Output: outputName}

	// Acquire; DDA's first frame after DuplicateOutput is commonly empty, so
	// take a few frames and keep the last one. A frame must be released before
	// the next AcquireNextFrame, otherwise DXGI returns INVALID_CALL.
	var resource uintptr
	var frameInfo [64]byte
	got := 0
	for attempt := 1; attempt <= 60; attempt++ {
		rep.Attempts = attempt
		if resource != 0 {
			comRelease(resource)
			comCall(duplication, 14) // ReleaseFrame of the previous one
			resource = 0
		}
		var res uintptr
		r := comCall(duplication, 8, // AcquireNextFrame(timeoutMs, &info, &resource)
			500, uintptr(unsafe.Pointer(&frameInfo[0])), uintptr(unsafe.Pointer(&res)))
		hr := hresult(r)
		if hr == 0 && res != 0 {
			resource = res
			got++
			rep.Accumulated = *(*uint32)(unsafe.Pointer(&frameInfo[16]))
			if got >= 4 {
				break
			}
			time.Sleep(80 * time.Millisecond)
			continue
		}
		if uint32(hr) == 0x887A0027 { // timeout: nothing changed yet
			time.Sleep(80 * time.Millisecond)
			continue
		}
		return nil, fmt.Errorf("AcquireNextFrame: %s", hresultName(hr))
	}
	if resource == 0 {
		return nil, fmt.Errorf("AcquireNextFrame: no frame")
	}
	defer func() {
		if resource != 0 {
			comRelease(resource)
		}
		comCall(duplication, 14) // ReleaseFrame
	}()

	var tex uintptr
	if hr := hresult(comCall(resource, 0, // QueryInterface(IID_ID3D11Texture2D)
		uintptr(unsafe.Pointer(&iidTexture2D)), uintptr(unsafe.Pointer(&tex)))); hr != sOK || tex == 0 {
		return nil, fmt.Errorf("QueryInterface(ID3D11Texture2D): %s", hresultName(hr))
	}
	defer comRelease(tex)

	var desc texture2DDesc
	comCall(tex, 10, uintptr(unsafe.Pointer(&desc))) // ID3D11Texture2D::GetDesc
	width, height = int(desc.Width), int(desc.Height)
	rep.Width, rep.Height = width, height

	stagingDesc := texture2DDesc{
		Width:          desc.Width,
		Height:         desc.Height,
		MipLevels:      1,
		ArraySize:      1,
		Format:         desc.Format, // normally 87 = B8G8R8A8_UNORM
		SampleCount:    1,
		SampleQuality:  0,
		Usage:          3,      // D3D11_USAGE_STAGING
		CPUAccessFlags: 0x20000, // D3D11_CPU_ACCESS_READ
	}
	var staging uintptr
	if hr := hresult(comCall(device, 5, // CreateTexture2D(&desc, nil, &staging)
		uintptr(unsafe.Pointer(&stagingDesc)), 0, uintptr(unsafe.Pointer(&staging)))); hr != sOK {
		return nil, fmt.Errorf("CreateTexture2D(staging): %s", hresultName(hr))
	}
	defer comRelease(staging)

	comCall(context, 47, staging, tex) // CopyResource

	var mapped mappedSubresource
	if hr := hresult(comCall(context, 14, // Map(staging, 0, READ, 0, &mapped)
		staging, 0, 1, 0, uintptr(unsafe.Pointer(&mapped)))); hr != sOK {
		return nil, fmt.Errorf("Map: %s", hresultName(hr))
	}
	defer comCall(context, 15, staging, 0) // Unmap

	rep.RowPitch = int(mapped.RowPitch)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	var hash uint64 = 14695981039346656037
	rep.MinLuma, rep.MaxLuma = 255, 0
	for y := 0; y < height; y++ {
		src := unsafe.Slice((*byte)(unsafe.Add(mapped.Data, uintptr(y)*uintptr(mapped.RowPitch))), width*4)
		dst := img.Pix[y*img.Stride : y*img.Stride+width*4]
		for x := 0; x < width; x++ {
			b, g, r := src[x*4], src[x*4+1], src[x*4+2]
			dst[x*4] = r
			dst[x*4+1] = g
			dst[x*4+2] = b
			dst[x*4+3] = 0xFF
			if x%16 == 0 && y%16 == 0 {
				luma := (299*int(r) + 587*int(g) + 114*int(b)) / 1000
				if luma < rep.MinLuma {
					rep.MinLuma = luma
				}
				if luma > rep.MaxLuma {
					rep.MaxLuma = luma
				}
				if luma > 8 {
					rep.NonBlack++
				}
				hash ^= uint64(b)<<16 | uint64(g)<<8 | uint64(r)
				hash *= 1099511628211
			}
		}
	}
	rep.Hash = hash
	if err := os.MkdirAll(dirOf(outPath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return nil, err
	}
	return rep, nil
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}

func createDevice() (uintptr, uintptr, error) {
	var device, context uintptr
	var featureLevel uint32
	r, _, _ := procD3D11CreateDevice.Call(
		0, 1 /*HARDWARE*/, 0, 0x20 /*BGRA_SUPPORT*/, 0, 0, 7,
		uintptr(unsafe.Pointer(&device)), uintptr(unsafe.Pointer(&featureLevel)),
		uintptr(unsafe.Pointer(&context)))
	if hr := hresult(r); hr != sOK || device == 0 {
		return 0, 0, fmt.Errorf("D3D11CreateDevice: %s", hresultName(hr))
	}
	return device, context, nil
}

func createFactory() (uintptr, error) {
	var factory uintptr
	r, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory)))
	if hr := hresult(r); hr != sOK || factory == 0 {
		return 0, fmt.Errorf("CreateDXGIFactory1: %s", hresultName(hr))
	}
	return factory, nil
}

// duplicateDesktop walks adapters/outputs until DuplicateOutput succeeds.
func duplicateDesktop(factory, device uintptr) (dup uintptr, w, h int, adapterName, outputName string, err error) {
	var lastErr error = fmt.Errorf("no output")
	for ai := uintptr(0); ai < 4; ai++ {
		var adapter uintptr
		hr := hresult(comCall(factory, 12, ai, uintptr(unsafe.Pointer(&adapter)))) // EnumAdapters1
		if hr != sOK || adapter == 0 {
			break
		}
		for oi := uintptr(0); oi < 4; oi++ {
			var output uintptr
			hr = hresult(comCall(adapter, 7, oi, uintptr(unsafe.Pointer(&output)))) // EnumOutputs
			if hr != sOK || output == 0 {
				break
			}
			var out1 uintptr
			hr = hresult(comCall(output, 0, // QI IDXGIOutput1
				uintptr(unsafe.Pointer(&iidIDXGIOutput1)), uintptr(unsafe.Pointer(&out1))))
			if hr == sOK && out1 != 0 {
				var d uintptr
				hr = hresult(comCall(out1, 22, device, uintptr(unsafe.Pointer(&d)))) // DuplicateOutput
				if hr == sOK && d != 0 {
					dup = d
					comRelease(out1)
					comRelease(output)
					comRelease(adapter)
					return dup, 0, 0, fmt.Sprintf("adapter[%d]", ai), fmt.Sprintf("output[%d]", oi), nil
				}
				lastErr = fmt.Errorf("DuplicateOutput(%d,%d): %s", ai, oi, hresultName(hr))
				comRelease(out1)
			} else {
				lastErr = fmt.Errorf("QI IDXGIOutput1(%d,%d): %s", ai, oi, hresultName(hr))
			}
			comRelease(output)
		}
		comRelease(adapter)
	}
	return 0, 0, 0, "", "", lastErr
}
