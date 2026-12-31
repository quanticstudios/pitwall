package web

// The server side of RFC 6455, as much of it as the protocol needs: the
// upgrade, masked client frames, fragments, ping, close with a code and a
// reason. Stdlib only; the protocol's frames are small JSON objects.

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// writeTimeout is how long a client may take to read a frame; a var for
// tests.
var writeTimeout = 30 * time.Second

const (
	wsGUID     = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxMessage = 16 << 20

	opContinue = 0x0
	opText     = 0x1
	opBinary   = 0x2
	opClose    = 0x8
	opPing     = 0x9
	opPong     = 0xA
)

// closeErr ends a connection with a WebSocket close code and a reason a
// person can read.
type closeErr struct {
	code   int
	reason string
}

func (e closeErr) Error() string { return e.reason }

var (
	errTooBig   = closeErr{1009, "frame over 16 MiB"}
	errProtocol = closeErr{1002, "protocol error"}
)

type conn struct {
	name               string // hello's client.name
	allProviders       bool   // hello.capabilities includes "allProviders"
	sidebar            bool   // hello.capabilities includes "sidebarState"
	refs               bool   // and "refsChanged"
	nc                 net.Conn
	br                 *bufio.Reader
	lines              bool     // JSON lines on the daemon's socket, not WebSocket (lines.go)
	gitWrite           bool     // hello carried the git.write token (git.go)
	fleetAct           bool     // hello carried the fleet.act token (git.go)
	scopes             []string // the other scopes hello's tokens carry (scopes.go)
	richChecks         bool     // hello asked for RichChecks (git.go)
	readTimeout        time.Duration
	extendedChatFrames bool // negotiated in hello before commands and subscriptions
	wmu                sync.Mutex

	// The outgoing queue and the subscriptions, see stream.go.
	mu         sync.Mutex
	q          []out
	held       int  // pushed delta batches in q
	bytes      int  // and their size
	frames     int  // results, errors and removed in q, see wait
	fbytes     int  // and their size
	overloaded bool // an asynchronous frame could not fit; connection is closing
	subs       map[string]*sub
	list       bool   // subscribed to the session list
	listFull   bool   // the next list frame is the whole list
	listEpoch  uint64 // increments on each explicit session list subscription
	wake       chan struct{}
	drained    chan struct{} // closed and replaced when the writer takes a frame; mu guards it
	dead       chan struct{} // closed when the writer stops
}

func newConn(nc net.Conn, br *bufio.Reader, lines bool) *conn {
	return &conn{nc: nc, br: br, lines: lines, subs: map[string]*sub{},
		wake: make(chan struct{}, 1), drained: make(chan struct{}), dead: make(chan struct{})}
}

// upgrade answers a WebSocket upgrade request and takes the connection
// over from net/http.
func upgrade(w http.ResponseWriter, r *http.Request) (*conn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if k, err := base64.StdEncoding.DecodeString(key); err != nil || len(k) != 16 ||
		!headerHas(r.Header, "Connection", "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "not a WebSocket upgrade", http.StatusBadRequest)
		return nil, errors.New("not a WebSocket upgrade")
	}
	nc, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil, err
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	nc.SetDeadline(time.Time{}) // drop the server's header timeout
	c := newConn(nc, brw.Reader, false)
	_, err = c.writeRaw(writeTimeout, []byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+
		base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n"))
	if err != nil {
		nc.Close()
		return nil, err
	}
	return c, nil
}

// headerHas reports whether the comma-separated header name holds token.
func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for t := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// read returns the next text or binary message, answering pings on the
// way. A close from the client is a closeErr with code 1000.
func (c *conn) read() ([]byte, error) {
	if c.lines {
		return c.readLine()
	}
	var msg []byte
	inMsg := false
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.br, h[:]); err != nil {
			return nil, err
		}
		fin, op, n := h[0]&0x80 != 0, h[0]&0x0f, uint64(h[1]&0x7f)
		if h[0]&0x70 != 0 || h[1]&0x80 == 0 { // reserved bits, or a client frame not masked
			return nil, errProtocol
		}
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(c.br, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(c.br, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		control := op >= opClose
		if control && (n > 125 || !fin) {
			return nil, errProtocol
		}
		if n > maxMessage-uint64(len(msg)) { // checked before anything is allocated
			return nil, errTooBig
		}
		var mask [4]byte
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return nil, err
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(c.br, p); err != nil {
			return nil, err
		}
		for i := range p {
			p[i] ^= mask[i%4]
		}
		if c.readTimeout > 0 {
			c.nc.SetReadDeadline(time.Now().Add(c.readTimeout))
		}
		switch {
		case op == opClose:
			return nil, closeErr{1000, ""}
		case op == opPing:
			if err := c.write(opPong, p); err != nil {
				return nil, err
			}
		case op == opPong:
		case (op == opText || op == opBinary) && !inMsg, op == opContinue && inMsg:
			msg, inMsg = append(msg, p...), true
			if fin {
				return msg, nil
			}
		default:
			return nil, errProtocol
		}
	}
}

// write sends one unfragmented frame. A client that takes more than
// writeTimeout to read it loses the connection.
func (c *conn) write(op byte, p []byte) error {
	if c.lines {
		_, err := c.writeRaw(writeTimeout, p, []byte{'\n'})
		return err
	}
	hdr := []byte{0x80 | op}
	switch n := len(p); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = binary.BigEndian.AppendUint16(append(hdr, 126), uint16(n))
	default:
		hdr = binary.BigEndian.AppendUint64(append(hdr, 127), uint64(n))
	}
	_, err := c.writeRaw(writeTimeout, hdr, p)
	return err
}

func (c *conn) writeRaw(timeout time.Duration, bufs ...[]byte) (int64, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.nc.SetWriteDeadline(time.Now().Add(timeout))
	b := net.Buffers(bufs)
	return b.WriteTo(c.nc)
}

// close sends a close frame with code and reason, and closes the
// connection without waiting for the client's. A client that does not
// read gets a second to take the frame.
func (c *conn) close(code int, reason string) {
	c.sendClose(code, reason)
	c.nc.Close()
}

// closeDrain is close for the goroutine that reads c. After the close
// frame it sends FIN and discards what the client still sends until the
// client hangs up or a second passes. Closing a socket with unread input
// sends a reset in place of FIN, and Windows then drops the close frame
// the client has received but not yet read.
func (c *conn) closeDrain(code int, reason string) {
	c.sendClose(code, reason)
	if cw, ok := c.nc.(interface{ CloseWrite() error }); ok && cw.CloseWrite() == nil {
		c.nc.SetReadDeadline(time.Now().Add(time.Second))
		io.Copy(io.Discard, c.br)
	}
	c.nc.Close()
}

func (c *conn) sendClose(code int, reason string) {
	if c.lines {
		c.writeRaw(time.Second, mustJSON(map[string]any{"type": "close", "code": code, "reason": reason}), []byte{'\n'})
		return
	}
	if len(reason) > 123 {
		// RFC 6455 control frames hold at most 125 bytes: 2 for code + 123 for UTF-8 reason.
		reason = trimUTF8(reason, 123)
	}
	p := append(binary.BigEndian.AppendUint16(nil, uint16(code)), reason...)
	c.writeRaw(time.Second, []byte{0x80 | opClose, byte(len(p))}, p)
}

func trimUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
