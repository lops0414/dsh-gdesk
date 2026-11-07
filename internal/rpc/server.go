// Package rpc implements the line-delimited JSON-RPC 2.0 server that the JS
// host shell talks to. Method names, parameters and result shapes match the
// upstream Python sidecar exactly.
package rpc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"dsh-vdesktop-go/internal/desktop"
	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

// Standard JSON-RPC / upstream error codes.
const (
	EParse          = -32700
	EInvalidRequest = -32600
	EMethodNotFound = -32601
	EInvalidParams  = -32602
	EInternal       = -32603
)

// RPCError carries a JSON-RPC code.
type RPCError struct {
	Code int
	Msg  string
	Data any
}

func (e *RPCError) Error() string { return e.Msg }

func badParams(format string, args ...any) error {
	return &RPCError{Code: EInvalidParams, Msg: fmt.Sprintf(format, args...)}
}

type request struct {
	ID     *json.Number    `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type response struct {
	ID     any       `json:"id"`
	Result any       `json:"result,omitempty"`
	Error  *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Server dispatches requests to the desktop manager.
type Server struct {
	mgr *desktop.Manager
	mu  sync.Mutex
}

// New creates a server bound to a manager.
func New(mgr *desktop.Manager) *Server { return &Server{mgr: mgr} }

// Serve reads one JSON request per line until EOF.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<20)
	w := bufio.NewWriter(out)
	enc := json.NewEncoder(w)
	send := func(resp response) {
		if err := enc.Encode(resp); err != nil {
			log.Printf("[dshv] write response: %v", err)
		}
		_ = w.Flush()
	}
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			// Strip a UTF-8 BOM and surrounding whitespace, like upstream.
			if len(line) >= 3 && line[0] == 0xEF && line[1] == 0xBB && line[2] == 0xBF {
				line = line[3:]
			}
			trimmed := trimSpace(line)
			if len(trimmed) > 0 {
				s.handleLine(trimmed, send)
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func trimSpace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r' || b[start] == '\n') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r' || b[end-1] == '\n') {
		end--
	}
	return b[start:end]
}

func (s *Server) handleLine(line []byte, send func(response)) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		send(response{ID: nil, Error: &rpcError{Code: EParse, Message: err.Error()}})
		return
	}
	var id any
	if req.ID != nil {
		id = json.Number(*req.ID)
	}
	start := time.Now()
	result, err := s.dispatch(req.Method, req.Params)
	ms := time.Since(start).Milliseconds()
	log.Printf("[dshv] dispatch %s %dms", req.Method, ms)
	if err != nil {
		if re, ok := err.(*RPCError); ok {
			send(response{ID: id, Error: &rpcError{Code: re.Code, Message: re.Msg, Data: re.Data}})
			return
		}
		send(response{ID: id, Error: &rpcError{Code: EInternal, Message: err.Error()}})
		return
	}
	send(response{ID: id, Result: result})
}

func (s *Server) dispatch(method string, raw json.RawMessage) (any, error) {
	if method == "" {
		return nil, &RPCError{Code: EInvalidRequest, Msg: "method must be string"}
	}
	params := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, badParams("params must be an object: %v", err)
		}
	}
	fn, ok := s.handlers()[method]
	if !ok {
		return nil, &RPCError{Code: EMethodNotFound, Msg: "unknown method: " + method}
	}
	return fn(params)
}

func (s *Server) handlers() map[string]func(map[string]any) (any, error) {
	return map[string]func(map[string]any) (any, error){
		"desktop.create":       s.desktopCreate,
		"desktop.close":        s.desktopClose,
		"desktop.list":         s.desktopList,
		"desktop.sweep":        s.desktopSweep,
		"desktop.launch":       s.desktopLaunch,
		"desktop.processes":    s.desktopProcesses,
		"desktop.activate":     s.desktopActivate,
		"desktop.close_window": s.desktopCloseWindow,

		"capture.shot":   s.captureShot,
		"capture.zoom":   s.captureZoom,
		"capture.cursor": s.captureCursor,

		"input.type":       s.inputType,
		"input.click":      s.inputClick,
		"input.keyboard":   s.inputKeyboard,
		"input.mouse":      s.inputMouse,
		"input.read_text":  s.inputReadText,
		"input_event":      s.inputEvent,
		"save.file":        s.saveFile,
		"debug.probe_surface": s.probeSurface,
		"debug.probe_v2":      s.probeV2,
		"debug.windows":       s.debugWindows,
	}
}

func (s *Server) debugWindows(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	wins := []map[string]any{}
	for _, h := range winproc.DesktopWindows(sess.Desktop()) {
		_, pid := win32.GetWindowThreadProcessID(h)
		r, _ := win32.GetWindowRect(h)
		children := []map[string]any{}
		for _, c := range win32.EnumChildWindows(h) {
			children = append(children, map[string]any{
				"hwnd": int(c), "class": win32.GetClassName(c),
				"visible": win32.IsWindowVisible(c),
				"textLen": win32.GetWindowTextLength(c),
			})
		}
		wins = append(wins, map[string]any{
			"hwnd": int(h), "class": win32.GetClassName(h), "pid": pid,
			"visible": win32.IsWindowVisible(h),
			"rect":    []int32{r.Left, r.Top, r.Right, r.Bottom},
			"title":   win32.GetWindowText(h),
			"children": children,
		})
	}
	return map[string]any{"desktop": name, "windows": wins}, nil
}

// ------------------------------------------------------------------ params ---

func reqString(p map[string]any, keys ...string) (string, error) {
	for _, k := range keys {
		if v, ok := p[k].(string); ok && v != "" {
			return v, nil
		}
	}
	return "", badParams("missing required param: %s", keys[0])
}

func strValue(p map[string]any, key, def string) string {
	if v, ok := p[key].(string); ok && v != "" {
		return v
	}
	return def
}

func intValue(p map[string]any, key string, def int) int {
	switch v := p[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return def
}

func floatValue(p map[string]any, key string, def float64) float64 {
	switch v := p[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return def
}

func boolValue(p map[string]any, key string, def bool) bool {
	if v, ok := p[key].(bool); ok {
		return v
	}
	return def
}

func stringList(p map[string]any, key string) []string {
	arr, ok := p[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func regionValue(p map[string]any, key string) ([4]int, bool) {
	arr, ok := p[key].([]any)
	if !ok || len(arr) < 4 {
		return [4]int{}, false
	}
	var out [4]int
	for i := 0; i < 4; i++ {
		switch v := arr[i].(type) {
		case float64:
			out[i] = int(v)
		case int:
			out[i] = v
		default:
			return [4]int{}, false
		}
	}
	return out, true
}

// --------------------------------------------------------------- handlers ---

func (s *Server) desktopCreate(p map[string]any) (any, error) {
	name, err := reqString(p, "name")
	if err != nil {
		return nil, err
	}
	exe, err := reqString(p, "exe")
	if err != nil {
		return nil, err
	}
	args := strValue(p, "args", "")
	if arr, ok := p["args"].([]any); ok {
		args = ""
		for i, v := range arr {
			if i > 0 {
				args += " "
			}
			args += fmt.Sprint(v)
		}
	}
	return s.mgr.Create(name, exe, args, boolValue(p, "withShell", true))
}

func (s *Server) desktopClose(p map[string]any) (any, error) {
	name, err := reqString(p, "name", "desktop")
	if err != nil {
		return nil, err
	}
	return s.mgr.Close(name)
}

func (s *Server) desktopList(p map[string]any) (any, error) {
	return s.mgr.List()
}

func (s *Server) desktopSweep(p map[string]any) (any, error) {
	return s.mgr.Sweep()
}

func (s *Server) desktopLaunch(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop", "name")
	if err != nil {
		return nil, err
	}
	exe, err := reqString(p, "exe")
	if err != nil {
		return nil, err
	}
	args := strValue(p, "args", "")
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Launch(exe, args)
}

func (s *Server) desktopProcesses(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Processes()
}

func (s *Server) desktopActivate(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	hwnd := uintptr(intValue(p, "hwnd", 0))
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Activate(hwnd)
}

func (s *Server) desktopCloseWindow(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	hwnd := uintptr(intValue(p, "hwnd", 0))
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.CloseWindow(hwnd)
}

func (s *Server) captureShot(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	out, err := reqString(p, "out")
	if err != nil {
		return nil, err
	}
	format := strValue(p, "fmt", "png")
	quality := intValue(p, "quality", 80)
	maxLongEdge := intValue(p, "maxLongEdge", 1280)
	channel := strValue(p, "channel", "desktop")
	fullDesktop := channel != "printwindow"
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	res, err := sess.CaptureShot(out, maxLongEdge, format, quality, fullDesktop)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"out": res.ImagePath, "bytes": res.Bytes,
		"width": res.Width, "height": res.Height,
		"sourceWidth": res.SourceWidth, "sourceHeight": res.SourceHeight,
		"channel": res.Channel, "black": res.Black, "blackInfo": res.BlackInfo,
		"perf": res.Perf,
		"timing": map[string]any{
			"captureMs": res.Perf["total_ms"], "heartbeatMs": 0,
			"encodeMs": 0, "totalMs": res.Perf["total_ms"],
		},
	}, nil
}

func (s *Server) captureZoom(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	out, err := reqString(p, "out")
	if err != nil {
		return nil, err
	}
	region, ok := regionValue(p, "region")
	if !ok {
		return nil, badParams("capture.zoom: region [x,y,w,h] required")
	}
	scale := floatValue(p, "scale", 2.0)
	format := strValue(p, "fmt", "png")
	quality := intValue(p, "quality", 80)
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	res, err := sess.CaptureZoom(out, region, scale, format, quality)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"imagePath": res.ImagePath, "width": res.Width, "height": res.Height,
		"sourceRect": []int{res.Origin[0], res.Origin[1], res.SourceWidth, res.SourceHeight},
		"scale":      res.Scale, "channel": res.Channel,
	}, nil
}

func (s *Server) captureCursor(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Cursor(), nil
}

func (s *Server) inputType(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	text, err := reqString(p, "text")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Type(text)
}

func (s *Server) inputClick(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	x := intValue(p, "x", 0)
	y := intValue(p, "y", 0)
	button := strValue(p, "button", "left")
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Click(int32(x), int32(y), button)
}

func (s *Server) inputKeyboard(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Keyboard(
		strValue(p, "action", "type"),
		strValue(p, "text", ""),
		strValue(p, "key", ""),
		stringList(p, "keys"),
		intValue(p, "repeat", 1),
		intValue(p, "perCharDelayMs", 0),
	)
}

func (s *Server) inputMouse(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.Mouse(
		strValue(p, "action", "move"),
		int32(intValue(p, "x", 0)), int32(intValue(p, "y", 0)),
		int32(intValue(p, "x2", 0)), int32(intValue(p, "y2", 0)),
		int32(intValue(p, "steps", 12)), int32(intValue(p, "delta", 0)),
	)
}

func (s *Server) inputReadText(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.ReadText()
}

func (s *Server) inputEvent(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return map[string]any{"ok": false, "error": "missing desktop"}, nil
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return map[string]any{"ok": false, "error": "open desktop failed: " + err.Error()}, nil
	}
	return sess.InputEvent(p)
}

func (s *Server) saveFile(p map[string]any) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	path, err := reqString(p, "path")
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	return sess.SaveFile(path)
}

func (s *Server) probeSurface(p map[string]any) (any, error) {
	return s.probe(p, "surface_probe")
}

func (s *Server) probeV2(p map[string]any) (any, error) {
	return s.probe(p, "surface_probe2")
}

// probe is a simplified port of the upstream debug probes: it captures both
// channels before and after writing text, and reports paths plus a byte hash.
func (s *Server) probe(p map[string]any, defDir string) (any, error) {
	name, err := reqString(p, "desktop")
	if err != nil {
		return nil, err
	}
	outDir := strValue(p, "outDir", defDir)
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		return nil, err
	}
	capturePhase := func(tag string) map[string]any {
		out := map[string]any{}
		for _, ch := range []string{"printwindow", "desktop"} {
			path := outDir + `\` + tag + "_" + ch + ".jpg"
			res, err := sess.CaptureShot(path, 1280, "jpeg", 80, ch == "desktop")
			if err != nil {
				out[ch] = map[string]any{"error": err.Error()}
				continue
			}
			out[ch] = map[string]any{"path": res.ImagePath, "bytes": res.Bytes,
				"w": res.Width, "h": res.Height}
		}
		return out
	}
	before := capturePhase("empty")
	if _, err := sess.Type("Hello World"); err != nil {
		return nil, err
	}
	time.Sleep(500 * time.Millisecond)
	after := capturePhase("typed")
	return map[string]any{"empty": before, "typed": after, "outDir": outDir}, nil
}
