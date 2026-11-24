// Package frameserver is the HTTP frame data plane consumed by the Web panel.
// It mirrors the upstream endpoint set, headers, CORS reflection and port
// probing, but now lives in the Go sidecar instead of the Node host.
package frameserver

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dsh-vdesktop-go/internal/buildinfo"
	"dsh-vdesktop-go/internal/capture"
	"dsh-vdesktop-go/internal/desktop"
)

// Options configures the frame server.
type Options struct {
	Host        string // "" = all interfaces (upstream parity), "127.0.0.1" = loopback
	Port        int
	PortMax     int
	FrameDir    string
	MaxLongEdge int
	// InstanceKey is the single-instance key this sidecar owns; it is echoed by
	// /vdesk/version so the panel can log which sidecar it talks to.
	InstanceKey string
}

// Server is a running frame data plane.
type Server struct {
	srv         *http.Server
	port        int
	mgr         *desktop.Manager
	frameDir    string
	maxEdge     int
	instanceKey string
	startedAt   time.Time
	captureMu   sync.Mutex
}

var exposeHeaders = strings.Join([]string{
	"X-Frame-Width", "X-Frame-Height", "X-Source-Width", "X-Source-Height",
	"X-Channel", "X-Total-Ms", "X-Black", "X-Black-Reason",
	"X-Cursor-X", "X-Cursor-Y", "X-Cursor-Visible",
	"X-Build", "X-Build-Time", "X-Version", "X-Instance-Key",
	"X-Compose-Ms", "X-Encode-Ms", "X-Windows", "X-Printwindow-Ms", "X-Stretch-Ms",
}, ", ")

// Start binds the first free port in [Port, PortMax] and serves in background.
func Start(opts Options, mgr *desktop.Manager) (*Server, error) {
	if opts.Port == 0 {
		opts.Port = 8790
	}
	if opts.PortMax == 0 {
		opts.PortMax = opts.Port + 9
	}
	if opts.MaxLongEdge == 0 {
		opts.MaxLongEdge = 1280
	}
	if opts.FrameDir == "" {
		opts.FrameDir = filepath.Join(os.TempDir(), "dshv", "frames")
	}
	if err := os.MkdirAll(opts.FrameDir, 0o755); err != nil {
		return nil, err
	}
	s := &Server{mgr: mgr, frameDir: opts.FrameDir, maxEdge: opts.MaxLongEdge,
		instanceKey: opts.InstanceKey, startedAt: time.Now()}
	var ln net.Listener
	var lastErr error
	for port := opts.Port; port <= opts.PortMax; port++ {
		addr := fmt.Sprintf("%s:%d", opts.Host, port)
		l, err := net.Listen("tcp", addr)
		if err == nil {
			ln = l
			s.port = port
			break
		}
		lastErr = err
	}
	if ln == nil {
		return nil, fmt.Errorf("frame server: ports %d-%d all in use (%v)", opts.Port, opts.PortMax, lastErr)
	}
	s.srv = &http.Server{Handler: http.HandlerFunc(s.dispatch), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		if err := s.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("[dshv] frame server stopped: %v", err)
		}
	}()
	log.Printf("[dshv] frame server listening on %s (all interfaces=%v)", ln.Addr(), opts.Host == "")
	return s, nil
}

// Port returns the bound port.
func (s *Server) Port() int { return s.port }

// Close stops the HTTP server.
func (s *Server) Close() {
	if s.srv != nil {
		_ = s.srv.Close()
	}
}

func (s *Server) cors(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	// The DSH Desktop app serves its page from the dsh-app:// custom scheme,
	// so reflecting only http(s) origins would block the panel's fetch.
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Expose-Headers", exposeHeaders)
		w.Header().Set("Access-Control-Allow-Private-Network", "true")
	}
}

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	s.cors(w, r)
	// Build identity on every response: the panel uses it to tell a stale
	// sidecar from the one this build shipped.
	h := w.Header()
	h.Set("X-Version", buildinfo.Version)
	h.Set("X-Build", buildinfo.Commit)
	h.Set("X-Build-Time", strconv.FormatInt(buildinfo.Unix(), 10))
	if s.instanceKey != "" {
		h.Set("X-Instance-Key", s.instanceKey)
	}
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.Header().Set("Access-Control-Allow-Private-Network", "true")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/vdesk/version":
		s.handleVersion(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/vdesk/desktops":
		s.handleDesktops(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/vdesk/frame":
		s.handleFrame(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/vdesk/stream":
		s.handleStream(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/vdesk/input":
		s.handleInput(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/vdesk/processes":
		s.handleProcesses(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/vdesk/launch":
		s.forward("desktop.launch")(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/vdesk/activate":
		s.forward("desktop.activate")(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/vdesk/close_window":
		s.forward("desktop.close_window")(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/vdesk/close_desktop":
		s.forward("desktop.close")(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readBody(r *http.Request) (map[string]any, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	params := map[string]any{}
	if len(strings.TrimSpace(string(body))) == 0 {
		return params, nil
	}
	if err := json.Unmarshal(body, &params); err != nil {
		return nil, err
	}
	return params, nil
}

// handleVersion reports the build, process and instance identity of this data
// plane. The panel probes it on every port so it can prefer the newest build
// instead of the first responder (the old-binary hazard from the handoff doc).
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	desktops := []string{}
	count := 0
	if res, err := s.mgr.List(); err == nil {
		if list, ok := res["desktops"].([]string); ok {
			desktops = list
		}
		if n, ok := res["count"].(int); ok {
			count = n
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"name":         "dshv-desktop",
		"version":      buildinfo.Version,
		"commit":       buildinfo.Commit,
		"buildTime":    buildinfo.Unix(),
		"builtAt":      buildinfo.BuiltAt,
		"goVersion":    buildinfo.GoVersion(),
		"pid":          os.Getpid(),
		"port":         s.port,
		"instanceKey":  s.instanceKey,
		"startedAt":    s.startedAt.UTC().Format(time.RFC3339),
		"uptimeMs":     time.Since(s.startedAt).Milliseconds(),
		"desktops":     desktops,
		"desktopCount": count,
	})
}

func (s *Server) handleDesktops(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.List()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleFrame(w http.ResponseWriter, r *http.Request) {
	desktopName := r.URL.Query().Get("desktop")
	if desktopName == "" {
		writeJSON(w, 400, map[string]any{"error": "desktop required"})
		return
	}
	slug := sanitize(desktopName)
	format := "png"
	ext := ".png"
	if f := r.URL.Query().Get("fmt"); f == "jpeg" || f == "jpg" {
		format, ext = "jpeg", ".jpg"
	}
	quality := 78
	if q := r.URL.Query().Get("q"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n >= 1 && n <= 100 {
			quality = n
		}
	}
	out := filepath.Join(s.frameDir, "vdesk-"+slug+ext)
	sess, err := s.mgr.Ensure(desktopName)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	cursor := sess.Cursor()
	fullDesktop := r.URL.Query().Get("channel") != "printwindow"
	maxEdge := s.maxEdge
	if w := r.URL.Query().Get("w"); w != "" {
		if n, err := strconv.Atoi(w); err == nil && n >= 320 && n <= 4096 {
			maxEdge = n
		}
	}
	// Capture writes a shared file per desktop; serialize so two clients cannot
	// read a half-written frame. The streaming path (jpeg + desktop channel)
	// reuses the per-session window cache and encodes straight into memory.
	// refresh=1 forces a repaint (benchmark / "always repaint" clients).
	if r.URL.Query().Get("refresh") == "1" {
		sess.MarkCaptureDirty()
	}
	var data []byte
	var res capture.Result
	if format == "jpeg" && fullDesktop {
		data, res, err = sess.FrameJPEG(maxEdge, quality)
	} else {
		s.captureMu.Lock()
		res, err = sess.CaptureShot(out, maxEdge, format, quality, fullDesktop)
		if err == nil {
			data, err = os.ReadFile(out)
		}
		s.captureMu.Unlock()
	}
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	h := w.Header()
	cursorX := fmt.Sprint(cursor["x"])
	cursorY := fmt.Sprint(cursor["y"])
	cursorVis := "0"
	if v, ok := cursor["visible"].(bool); ok && v {
		cursorVis = "1"
	}
	if res.Black {
		h.Set("Cache-Control", "no-store")
		h.Set("X-Black", "1")
		h.Set("X-Black-Reason", fmt.Sprint(res.BlackInfo["reason"]))
		h.Set("X-Cursor-X", cursorX)
		h.Set("X-Cursor-Y", cursorY)
		h.Set("X-Cursor-Visible", cursorVis)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(data) == 0 {
		writeJSON(w, 500, map[string]any{"error": "no frame on disk"})
		return
	}
	h.Set("Content-Type", "image/"+format)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Width", strconv.Itoa(res.Width))
	h.Set("X-Frame-Height", strconv.Itoa(res.Height))
	h.Set("X-Source-Width", strconv.Itoa(res.SourceWidth))
	h.Set("X-Source-Height", strconv.Itoa(res.SourceHeight))
	h.Set("X-Channel", res.Channel)
	h.Set("X-Total-Ms", fmt.Sprint(res.Perf["total_ms"]))
	h.Set("X-Compose-Ms", fmt.Sprint(res.Perf["compose_ms"]))
	h.Set("X-Encode-Ms", fmt.Sprint(res.Perf["encode_ms"]))
	h.Set("X-Windows", fmt.Sprint(res.Perf["windows"]))
	h.Set("X-Printwindow-Ms", fmt.Sprint(res.Perf["printwindow_ms"]))
	h.Set("X-Stretch-Ms", fmt.Sprint(res.Perf["stretch_ms"]))
	h.Set("X-Cursor-X", cursorX)
	h.Set("X-Cursor-Y", cursorY)
	h.Set("X-Cursor-Visible", cursorVis)
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func (s *Server) handleInput(w http.ResponseWriter, r *http.Request) {
	params, err := readBody(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
		return
	}
	name, _ := params["desktop"].(string)
	if name == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "missing desktop"})
		return
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	res, err := sess.InputEvent(params)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("desktop")
	if name == "" {
		writeJSON(w, 400, map[string]any{"error": "desktop required"})
		return
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	res, err := sess.Processes()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) forward(method string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		params, err := readBody(r)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
			return
		}
		name, _ := params["desktop"].(string)
		if name == "" {
			name, _ = params["name"].(string)
		}
		if name == "" {
			writeJSON(w, 400, map[string]any{"error": "desktop required"})
			return
		}
		sess, err := s.mgr.Ensure(name)
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		var res any
		switch method {
		case "desktop.launch":
			exe, _ := params["exe"].(string)
			args, _ := params["args"].(string)
			res, err = sess.Launch(exe, args)
		case "desktop.activate":
			res, err = sess.Activate(uintptr(toInt(params["hwnd"])))
		case "desktop.close_window":
			res, err = sess.CloseWindow(uintptr(toInt(params["hwnd"])))
		case "desktop.close":
			res, err = s.mgr.Close(name)
		}
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, res)
	}
}

func toInt(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

func sanitize(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}