package frameserver

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// wsGUID is the RFC 6455 handshake magic.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Frame header (little endian), 26 bytes, then the JPEG payload:
//
//	0..1  'V' 'D'
//	2     version (1)
//	3     flags: bit0 black, bit1 cursor visible, bit2 unchanged
//	4..5  width         6..7  height
//	8..9  source width  10..11 source height
//	12..13 cursor x     14..15 cursor y
//	16..17 total ms     18..19 compose ms   20..21 encode ms
//	22..25 sequence
const streamHeaderSize = 26

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("desktop")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "desktop required"})
		return
	}
	sess, err := s.mgr.Ensure(name)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	quality := 72
	if q := r.URL.Query().Get("q"); q != "" {
		if n, e := strconv.Atoi(q); e == nil && n >= 1 && n <= 100 {
			quality = n
		}
	}
	maxEdge := s.maxEdge
	if v := r.URL.Query().Get("w"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 320 && n <= 4096 {
			maxEdge = n
		}
	}
	fps := 60
	if v := r.URL.Query().Get("fps"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 1 && n <= 120 {
			fps = n
		}
	}

	conn, _, err := upgradeWebSocket(w, r)
	if err != nil {
		return // upgrade already wrote the error
	}
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		readWSControl(conn, done)
		close(done)
		conn.Close()
	}()

	interval := time.Second / time.Duration(fps)
	forceRefresh := r.URL.Query().Get("refresh") == "1"
	seq := uint32(0)
	for {
		select {
		case <-done:
			return
		default:
		}
		start := time.Now()
		if forceRefresh {
			sess.MarkCaptureDirty()
		}
		jpeg, res, err := sess.FrameJPEG(maxEdge, quality)
		if err != nil {
			return
		}
		cursor := sess.Cursor()
		seq++
		frame := make([]byte, streamHeaderSize+len(jpeg))
		frame[0], frame[1], frame[2] = 'V', 'D', 1
		var flags byte
		if res.Black {
			flags |= 1
		}
		if v, _ := cursor["visible"].(bool); v {
			flags |= 2
		}
		if res.Unchanged {
			flags |= 4
		}
		frame[3] = flags
		binary.LittleEndian.PutUint16(frame[4:], uint16(res.Width))
		binary.LittleEndian.PutUint16(frame[6:], uint16(res.Height))
		binary.LittleEndian.PutUint16(frame[8:], uint16(res.SourceWidth))
		binary.LittleEndian.PutUint16(frame[10:], uint16(res.SourceHeight))
		cx, _ := toInt16(cursor["x"])
		cy, _ := toInt16(cursor["y"])
		binary.LittleEndian.PutUint16(frame[12:], uint16(cx))
		binary.LittleEndian.PutUint16(frame[14:], uint16(cy))
		binary.LittleEndian.PutUint16(frame[16:], uint16(clampU16(res.Perf["total_ms"])))
		binary.LittleEndian.PutUint16(frame[18:], uint16(clampU16(res.Perf["compose_ms"])))
		binary.LittleEndian.PutUint16(frame[20:], uint16(clampU16(res.Perf["encode_ms"])))
		binary.LittleEndian.PutUint32(frame[22:], seq)
		copy(frame[streamHeaderSize:], jpeg)

		// Latest-frame-wins: a slow client must not build a backlog. If the
		// socket cannot take the frame within 250ms, drop the connection and
		// let the page reconnect.
		_ = conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		if err := writeWSBinary(conn, frame); err != nil {
			return
		}
		if wait := interval - time.Since(start); wait > 0 {
			select {
			case <-done:
				return
			case <-time.After(wait):
			}
		}
	}
}

func clampU16(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return v
}

func toInt16(v any) (int16, bool) {
	switch n := v.(type) {
	case int:
		return int16(n), true
	case int32:
		return int16(n), true
	case float64:
		return int16(n), true
	}
	return 0, false
}

// upgradeWebSocket performs the RFC 6455 handshake and returns the raw conn.
func upgradeWebSocket(w http.ResponseWriter, r *http.Request) (net.Conn, *bufio.ReadWriter, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		!headerHas(r.Header.Get("Connection"), "upgrade") {
		http.Error(w, "expected websocket upgrade", http.StatusBadRequest)
		return nil, nil, fmt.Errorf("not an upgrade")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "unsupported websocket version", http.StatusBadRequest)
		return nil, nil, fmt.Errorf("bad version")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, nil, fmt.Errorf("missing key")
	}
	h := sha1.New()
	h.Write([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(h.Sum(nil))

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return nil, nil, fmt.Errorf("no hijacker")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}
	// Frame writes are tiny header + large payload; Nagle would hold the header
	// for an ACK (~20-40ms) and cap the stream at ~40fps.
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		conn.Close()
		return nil, nil, err
	}
	if err := rw.Flush(); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, rw, nil
}

func headerHas(v, token string) bool {
	for _, part := range strings.Split(v, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

// writeWSBinary writes one unmasked binary frame in a single writev.
func writeWSBinary(conn net.Conn, payload []byte) error {
	var hdr [10]byte
	n := len(payload)
	hdr[0] = 0x82 // FIN + opcode binary
	hn := 2
	switch {
	case n < 126:
		hdr[1] = byte(n)
	case n <= 65535:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:], uint16(n))
		hn = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:], uint64(n))
		hn = 10
	}
	bufs := net.Buffers{hdr[:hn], payload}
	_, err := bufs.WriteTo(conn)
	return err
}

// readWSControl consumes client frames so close/ping are handled; the stream
// owns no client data frames.
func readWSControl(conn net.Conn, done <-chan struct{}) {
	br := bufio.NewReader(conn)
	for {
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return
		}
		opcode := h[0] & 0x0f
		masked := h[1]&0x80 != 0
		n := int(h[1] & 0x7f)
		switch n {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(br, ext[:]); err != nil {
				return
			}
			n = int(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(br, ext[:]); err != nil {
				return
			}
			n = int(binary.BigEndian.Uint64(ext[:]))
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(br, mask[:]); err != nil {
				return
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch opcode {
		case 0x8: // close
			_ = writeWSBinaryClose(conn)
			return
		case 0x9: // ping
			_ = writeWSPong(conn, payload)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

func writeWSBinaryClose(conn net.Conn) error {
	_, err := conn.Write([]byte{0x88, 0x00})
	return err
}

func writeWSPong(conn net.Conn, payload []byte) error {
	var hdr [2]byte
	hdr[0] = 0x8a
	if len(payload) > 125 {
		payload = payload[:125]
	}
	hdr[1] = byte(len(payload))
	if _, err := conn.Write(hdr[:]); err != nil {
		return err
	}
	_, err := conn.Write(payload)
	return err
}
