// Package selftest runs the end-to-end acceptance flow against a real Win32
// GUI: create desktop -> launch app -> capture -> click -> type -> read text
// -> panel-coordinate click over HTTP -> close desktop -> verify no orphans.
package selftest

import (
	"crypto/sha256"
	"encoding/hex"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dsh-vdesktop-go/internal/desktop"
	"dsh-vdesktop-go/internal/frameserver"
	"dsh-vdesktop-go/internal/win32"
)

// Options configures the self test.
type Options struct {
	Exe       string
	OutDir    string
	FrameHost string
	FramePort int
}

type step struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	MS     int64  `json:"ms"`
}

type report struct {
	OK        bool     `json:"ok"`
	Desktop   string   `json:"desktop"`
	Steps     []step   `json:"steps"`
	Artifacts []string `json:"artifacts"`
	ElapsedMS int64    `json:"elapsedMs"`
	Error     string   `json:"error,omitempty"`
}

// Run executes the self test and returns the process exit code.
func Run(mgr *desktop.Manager, opts Options) (int, error) {
	if opts.OutDir == "" {
		opts.OutDir = filepath.Join(os.TempDir(), "dshv-selftest")
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return 1, err
	}
	if opts.Exe == "" {
		return 2, fmt.Errorf("--selftest-exe is required")
	}
	if opts.FrameHost == "" {
		opts.FrameHost = "127.0.0.1"
	}
	start := time.Now()
	rep := report{Desktop: fmt.Sprintf("dshv-selftest-%d", time.Now().UnixNano()%1_000_000)}
	add := func(name string, ok bool, detail string, t0 time.Time) {
		rep.Steps = append(rep.Steps, step{Name: name, OK: ok, Detail: detail, MS: time.Since(t0).Milliseconds()})
	}
	art := func(path string) { rep.Artifacts = append(rep.Artifacts, path) }

	name := rep.Desktop
	var sess *desktop.Session
	var top uintptr
	defer func() {
		if sess != nil {
			mgr.Close(name)
		}
	}()

	t := time.Now()
	res, err := mgr.Create(name, opts.Exe, "", false)
	if err != nil {
		add("desktop.create", false, err.Error(), t)
		return finish(rep, start, opts.OutDir, 1)
	}
	rep.Steps = append(rep.Steps, step{Name: "desktop.create", OK: true,
		Detail: fmt.Sprintf("hDesktop=%v pid=%v hwnd=%v windowReady=%v",
			res["hDesktop"], res["pid"], res["hwnd"], res["windowReady"]),
		MS: time.Since(t).Milliseconds()})
	sess, err = mgr.Ensure(name)
	if err != nil {
		return finish(rep, start, opts.OutDir, 1)
	}
	pid := uint32(toInt(res["pid"]))
	top = uintptr(toInt(res["hwnd"]))
	if top == 0 {
		top = findWindow(sess, pid)
	}
	if top == 0 {
		return finish(rep, start, opts.OutDir, 1)
	}


	// --- capture (printwindow channel) ---
	t = time.Now()
	shotPath := filepath.Join(opts.OutDir, "01-printwindow.png")
	shot, err := sess.CaptureShot(shotPath, 1280, "png", 80, false)
	if err != nil {
		add("capture.printwindow", false, err.Error(), t)
	} else {
		art(shotPath)
		add("capture.printwindow", true,
			fmt.Sprintf("%dx%d black=%v channel=%s bytes=%d", shot.Width, shot.Height, shot.Black, shot.Channel, shot.Bytes), t)
	}

	// --- capture (desktop channel, wallpaper + taskbar composition) ---
	t = time.Now()
	deskPath := filepath.Join(opts.OutDir, "02-desktop.png")
	desk, err := sess.CaptureShot(deskPath, 1280, "png", 80, true)
	if err != nil {
		add("capture.desktop", false, err.Error(), t)
	} else {
		art(deskPath)
		add("capture.desktop", true,
			fmt.Sprintf("%dx%d black=%v", desk.Width, desk.Height, desk.Black), t)
	}

	// --- type + read back ---
	t = time.Now()
	const sample = "hello 世界 from Go"
	typeRes, _ := sess.Type(sample)
	readRes, _ := sess.ReadText()
	got, _ := readRes["text"].(string)
	ok := strings.Contains(got, sample)
	add("input.type+read_text", ok,
		fmt.Sprintf("method=%v source=%v text=%q", typeRes["method"], readRes["source"], got), t)


	// --- save file ---
	t = time.Now()
	savePath := filepath.Join(opts.OutDir, "03-readback.txt")
	saved, err := sess.SaveFile(savePath)
	if err != nil {
		add("save.file", false, err.Error(), t)
	} else {
		art(savePath)
		add("save.file", true, fmt.Sprintf("chars=%v bytes=%v", saved["chars"], saved["bytes"]), t)
	}

	t = time.Now()
	afterTypePath := filepath.Join(opts.OutDir, "05-after-type.png")
	afterType, aerr := sess.CaptureShot(afterTypePath, 1280, "png", 80, false)
	hashBefore := fileHash(shotPath)
	hashAfterType := fileHash(afterTypePath)
	if aerr == nil {
		art(afterTypePath)
	}
	imgChanged := aerr == nil && hashBefore != "" && hashBefore != hashAfterType
	add("capture.after_type", imgChanged,
		fmt.Sprintf("before=%s after=%s changed=%v black=%v", hashBefore, hashAfterType, imgChanged, afterType.Black), t)

	// --- click via RPC (desktop physical pixels) ---
	t = time.Now()
	rect, _ := win32.GetWindowRect(top)
	cx := rect.Left + 600
	cy := rect.Top + (rect.Bottom-rect.Top) - 70
	clickRes, _ := sess.Click(cx, cy, "left")
	time.Sleep(300 * time.Millisecond)
	after, _ := sess.ReadText()
	afterText, _ := after["text"].(string)
	clickOK := strings.Contains(afterText, "canvas-click")
	add("input.click", clickOK,
		fmt.Sprintf("at=(%d,%d) res=%v clicks=%d", cx, cy, clickRes, strings.Count(afterText, "canvas-click")), t)

	t = time.Now()
	afterClickPath := filepath.Join(opts.OutDir, "06-after-click.png")
	afterClick, cerr2 := sess.CaptureShot(afterClickPath, 1280, "png", 80, false)
	hashAfterClick := fileHash(afterClickPath)
	if cerr2 == nil {
		art(afterClickPath)
	}
	clickImgChanged := cerr2 == nil && hashAfterType != "" && hashAfterType != hashAfterClick
	add("capture.after_click", clickImgChanged,
		fmt.Sprintf("before=%s after=%s changed=%v black=%v", hashAfterType, hashAfterClick, clickImgChanged, afterClick.Black), t)

	// --- panel takeover: frame coordinates over the HTTP data plane ---
	fsrv, err := frameserver.Start(frameserver.Options{
		Host: opts.FrameHost, Port: 8790, PortMax: 8799,
		FrameDir: filepath.Join(opts.OutDir, "frames"),
		InstanceKey: "selftest",
	}, mgr)
	panelOK := false
	panelDetail := ""
	if err != nil {
		panelDetail = "frame server: " + err.Error()
	} else {
		defer fsrv.Close()
		t = time.Now()
		framePath := filepath.Join(opts.OutDir, "04-panel-frame.png")
		status, fw, fh, sw, sh, body, ferr := fetchFrame(fsrv.Port(), name)
		if ferr != nil {
			panelDetail = ferr.Error()
		} else if status == http.StatusNoContent {
			panelDetail = "frame server returned 204 (visual unavailable)"
		} else if err := os.WriteFile(framePath, body, 0o644); err != nil {
			panelDetail = err.Error()
		} else {
			art(framePath)
			srcX := float64(cx) * float64(fw) / float64(sw)
			srcY := float64(cy) * float64(fh) / float64(sh)
			ires, ierr := postInput(fsrv.Port(), map[string]any{
				"desktop": name, "kind": "click",
				"x": srcX, "y": srcY,
				"frameWidth": fw, "frameHeight": fh,
				"srcWidth": sw, "srcHeight": sh,
			})
			if ierr != nil {
				panelDetail = ierr.Error()
			} else {
				time.Sleep(400 * time.Millisecond)
				final, _ := sess.ReadText()
				finalText, _ := final["text"].(string)
				panelOK = strings.Count(finalText, "canvas-click") > strings.Count(afterText, "canvas-click")
				panelDetail = fmt.Sprintf("frame=%dx%d src=%dx%d -> (%d,%d) result=%v clicks=%d",
					fw, fh, sw, sh, int(srcX), int(srcY), ires["method"],
					strings.Count(finalText, "canvas-click"))
			}
		}
		add("panel.input_event", panelOK, panelDetail, t)
	}

	// --- close + orphan check ---
	t = time.Now()
	closed, cerr := mgr.Close(name)
	sess = nil
	list, _ := mgr.List()
	names, _ := list["desktops"].([]string)
	stillThere := false
	for _, n := range names {
		if n == name {
			stillThere = true
		}
	}
	closeOK := cerr == nil && closed["closed"] == true && !stillThere
	add("desktop.close", closeOK,
		fmt.Sprintf("closed=%v orphans=%d", closed["closed"], len(names)), t)

	rep.OK = true
	for _, s := range rep.Steps {
		if !s.OK {
			rep.OK = false
		}
	}
	return finish(rep, start, opts.OutDir, 0)
}

func finish(rep report, start time.Time, outDir string, code int) (int, error) {
	rep.ElapsedMS = time.Since(start).Milliseconds()
	b, _ := json.MarshalIndent(rep, "", "  ")
	path := filepath.Join(outDir, "report.json")
	_ = os.WriteFile(path, b, 0o644)
	fmt.Println(string(b))
	if !rep.OK {
		return 1, fmt.Errorf("self test failed")
	}
	return code, nil
}

func findWindow(sess *desktop.Session, pid uint32) uintptr {
	for _, h := range win32.EnumDesktopWindows(sess.Desktop()) {
		if _, p := win32.GetWindowThreadProcessID(h); p == pid && win32.IsWindowVisible(h) {
			return h
		}
	}
	return 0
}

func findChildClass(top uintptr, class string) uintptr {
	for _, h := range win32.EnumChildWindows(top) {
		if win32.GetClassName(h) == class {
			return h
		}
	}
	return 0
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case uint32:
		return int(n)
	case uintptr:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func fileHash(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func fetchFrame(port int, desktopName string) (status, fw, fh, sw, sh int, body []byte, err error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/vdesk/frame?desktop=%s&channel=desktop&t=%d",
		port, desktopName, time.Now().UnixMilli())
	resp, err := http.Get(url)
	if err != nil {
		return 0, 0, 0, 0, 0, nil, err
	}
	defer resp.Body.Close()
	body, _ = io.ReadAll(resp.Body)
	fw, _ = strconv.Atoi(resp.Header.Get("X-Frame-Width"))
	fh, _ = strconv.Atoi(resp.Header.Get("X-Frame-Height"))
	sw, _ = strconv.Atoi(resp.Header.Get("X-Source-Width"))
	sh, _ = strconv.Atoi(resp.Header.Get("X-Source-Height"))
	return resp.StatusCode, fw, fh, sw, sh, body, nil
}

func postInput(port int, payload map[string]any) (map[string]any, error) {
	b, _ := json.Marshal(payload)
	resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/vdesk/input", port),
		"application/json", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(body, &out)
	return out, nil
}