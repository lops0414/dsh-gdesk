package win32

// Window station / desktop access rights.
const (
	DesktopReadObjects    = 0x0001
	DesktopCreateWindow   = 0x0002
	DesktopReadWindow     = 0x0008
	DesktopCreateMenu     = 0x0010
	DesktopEnumerate      = 0x0010
	DesktopExecuteApp     = 0x0020
	DesktopWriteWindow    = 0x0040
	DesktopAll            = 0x01FF
	DesktopReadOnly       = DesktopReadObjects | DesktopReadWindow | DesktopEnumerate
)

// Desktop / window metrics.
const (
	SMXVirtualScreen  = 76
	SMYVirtualScreen  = 77
	SMCXVirtualScreen = 78
	SMCYVirtualScreen = 79
	SMCXScreen        = 0
	SMCYScreen        = 1
)

// Window styles.
const (
	WSOverlapped   = 0x00000000
	WSPopup        = 0x80000000
	WSChild        = 0x40000000
	WSVisible      = 0x10000000
	WSDisabled     = 0x08000000
	WSClipSiblings = 0x04000000
	WSClipChildren = 0x02000000
	WSBorder       = 0x00800000
	WSDlgFrame     = 0x00400000
	WSVScroll      = 0x00200000
	WSHScroll      = 0x00100000
	WSSysMenu      = 0x00080000
	WSCaption      = 0x00C00000
	WSThickFrame   = 0x00040000
	WSMinimizeBox  = 0x00020000
	WSMaximizeBox  = 0x00010000
	WSGroup        = 0x00020000
	WSTabStop      = 0x00010000
)

// Extended window styles.
const (
	WSExTopmost      = 0x00000008
	WSExToolWindow   = 0x00000080
	WSExNoActivate   = 0x08000000
	WSExAppWindow    = 0x00040000
	WSExClientEdge   = 0x00000200
	WSExLayered      = 0x00080000
)

// ShowWindow commands.
const (
	SWHide            = 0
	SWShowNormal      = 1
	SWShowMinimized   = 2
	SWShowMaximized   = 3
	SWShowNoActivate  = 4
	SWShow            = 5
	SWMinimize        = 6
	SWMinimizeNoActive = 7
	SWShowNA          = 8
	SWRestore         = 9
)

// SetWindowPos flags.
const (
	SWPNoSize       = 0x0001
	SWPNoMove       = 0x0002
	SWPNoZOrder     = 0x0004
	SWPNoActivate   = 0x0010
	SWPFrameChanged = 0x0020
	SWPShowWindow   = 0x0040
	SWPHideWindow   = 0x0080
	SWPNoOwnerZOrder = 0x0200
	HWNDTop          = 0
	HWNDBottom       = 1
	HWNDTopmost      = ^uintptr(0) // -1
	HWNDNoTopmost    = ^uintptr(1) // -2
)

// Window long indexes.
const (
	GWLStyle   = -16
	GWLExStyle = -20
)

// Messages.
const (
	WMNull       = 0x0000
	WMCreate     = 0x0001
	WMDestroy    = 0x0002
	WMMove       = 0x0003
	WMSize       = 0x0005
	WMActivate   = 0x0006
	WMClose      = 0x0010
	WMQuit       = 0x0012
	WMEraseBkgnd = 0x0014
	WMPaint      = 0x000F
	WMNCHitTest  = 0x0084
	WMSysCommand = 0x0112
	WMKeyDown    = 0x0100
	WMKeyUp      = 0x0101
	WMChar       = 0x0102
	WMMouseMove  = 0x0200
	WMLButtonDown = 0x0201
	WMLButtonUp   = 0x0202
	WMRButtonDown = 0x0204
	WMRButtonUp   = 0x0205
	WMMButtonDown = 0x0207
	WMMButtonUp   = 0x0208
	WMMouseWheel  = 0x020A
	WMCommand     = 0x0111
	WMTimer       = 0x0113
	WMApp         = 0x8000
	WMSetText     = 0x000C
	WMGetText     = 0x000D
	WMGetTextLength = 0x000E
)

// WM_NCHITTEST result codes.
const (
	HTClient     = 1
	HTCaption    = 2
	HTClose      = 4
	HTMaxButton  = 9
	HTMinButton  = 8
	HTNCButton   = 20
)

// WM_SYSCOMMAND values.
const (
	SCSize     = 0xF000
	SCMinimize = 0xF020
	SCMaximize = 0xF030
	SCRestore  = 0xF120
	SCClose    = 0xF060
)

// Mouse key state bits.
const (
	MKLButton = 0x0001
	MKRButton = 0x0002
	MKMButton = 0x0010
)

// RedrawWindow flags.
const (
	RDWInvalidate  = 0x0001
	RDWFrame       = 0x0400
	RDWAllChildren = 0x0080
	RDWNoErase     = 0x0020
)

// Button messages / notification codes (used by the E2E test GUI).
const (
	BMClick   = 0x00F5
	BNClicked = 0
	EMSetSel  = 0x00B1
	EMReplaceSel = 0x00C2
)

// Scroll bar / edit styles used by the test GUI.
const (
	ESPLeft    = 0x0100
	ESMultiline = 0x0004
	ESAutoVScroll = 0x0040
	ESAutoHScroll = 0x0080
	BSDefPushButton = 0x0001
	BSGroupBox = 0x0007
	SSLeft     = 0x0000
	CWUSEDEFAULT = ^uintptr(0) >> 1 // 0x80000000 as uintptr
)

// Paint / DC structures.
const (
	SRCCOPY    = 0x00CC0020
	CAPTUREBLT = 0x40000000
	BI_RGB     = 0
	DIB_RGB_COLORS = 0
	PW_RENDERFULLCONTENT = 2
)

// GDI object stock IDs.
const (
	IDCArrow = 32512
	IDCIBeam = 32513
)

// Registry.
const (
	WallpaperStyleFit = "3"
)

// Message-box / misc.
const (
	INFINITE = 0xFFFFFFFF
)

// VKTable maps key names to virtual-key codes.
var VKTable = buildVKTable()

func buildVKTable() map[string]uint16 {
	m := map[string]uint16{
		"lbutton": 0x01, "rbutton": 0x02, "cancel": 0x03, "back": 0x03,
		"mbutton": 0x04, "shift": 0x10, "ctrl": 0x11, "control": 0x11,
		"menu": 0x12, "alt": 0x12, "pause": 0x13, "altgr": 0x14,
		"space": 0x20, "prior": 0x21, "pageup": 0x21, "next": 0x22,
		"pagedown": 0x22, "end": 0x23, "home": 0x24, "left": 0x25,
		"up": 0x26, "right": 0x27, "down": 0x28, "select": 0x29,
		"print": 0x2A, "execute": 0x2B, "printscreen": 0x2C, "snap": 0x2C,
		"insert": 0x2D, "delete": 0x2E, "help": 0x2F, "numlock": 0x90,
		"scroll": 0x91, "browser_back": 0xA6, "browser_forward": 0xA7,
		"browser_refresh": 0xA7, "volume_mute": 0xAD, "volume_down": 0xAE,
		"volume_up": 0xAF, "apps": 0x5D,
		"backspace": 0x08, "tab": 0x09, "enter": 0x0D, "return": 0x0D,
		"escape": 0x1B, "esc": 0x1B, "capslock": 0x14, "win": 0x5B,
		"lwin": 0x5B, "rwin": 0x5C, "deadchar": 0xF6,
	}
	for i := 0; i < 10; i++ {
		m[string(rune('0'+i))] = uint16(0x30 + i)
	}
	for i := 0; i < 26; i++ {
		m[string(rune('a'+i))] = uint16(0x41 + i)
	}
	for i := 1; i <= 24; i++ {
		m["f"+itoa(i)] = uint16(0x70 + i - 1)
	}
	return m
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// LookupVK resolves a key name to a virtual-key code.
func LookupVK(name string) (uint16, bool) {
	lower := lowerASCII(name)
	if vk, ok := VKTable[lower]; ok {
		return vk, true
	}
	if len([]rune(lower)) == 1 {
		r := []rune(lower)[0]
		if r >= 'a' && r <= 'z' {
			return uint16(r - 'a' + 'A'), true
		}
		return uint16(r), true
	}
	return 0, false
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// ExtendedVK lists virtual keys that require KEYEVENTF_EXTENDEDKEY semantics.
var ExtendedVK = map[uint16]bool{
	0x21: true, 0x22: true, 0x23: true, 0x24: true,
	0x25: true, 0x26: true, 0x27: true, 0x28: true,
	0x2D: true, 0x2E: true, 0x2C: true,
	0x153: true, 0x154: true, 0x155: true, 0x156: true,
}