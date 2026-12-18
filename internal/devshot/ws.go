package devshot

// The client side of RFC 6455, as much as a DevTools connection needs:
// the upgrade, masked text frames out, whole messages in. Stdlib only.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
)

const (
	wsGUID     = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxMessage = 64 << 20 // a full-page screenshot in base64 fits

	opContinue = 0x0
	opText     = 0x1
	opBinary   = 0x2
	opClose    = 0x8
)

// dialWS opens a WebSocket to raw, a ws:// URL, and returns the
// connection and a reader positioned at the first frame.
func dialWS(ctx context.Context, raw string) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ws" {
		return nil, nil, fmt.Errorf("bad DevTools address %q", raw)
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, nil, err
	}
	var k [16]byte
	rand.Read(k[:])
	key := base64.StdEncoding.EncodeToString(k[:])
	if dl, ok := ctx.Deadline(); ok {
		nc.SetDeadline(dl)
	}
	_, err = fmt.Fprintf(nc, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", u.RequestURI(), u.Host, key)
	br := bufio.NewReader(nc)
	var resp *http.Response
	if err == nil {
		resp, err = http.ReadResponse(br, nil)
	}
	if err == nil {
		resp.Body.Close()
		sum := sha1.Sum([]byte(key + wsGUID))
		if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
			err = fmt.Errorf("DevTools refused the connection: %s", resp.Status)
		}
	}
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return nc, br, nil
}

// writeFrame sends p as one frame, masked as a client's must be.
func writeFrame(w io.Writer, op byte, p []byte, mask bool) error {
	hdr := []byte{0x80 | op}
	var mbit byte
	if mask {
		mbit = 0x80
	}
	switch n := len(p); {
	case n < 126:
		hdr = append(hdr, mbit|byte(n))
	case n <= 0xffff:
		hdr = binary.BigEndian.AppendUint16(append(hdr, mbit|126), uint16(n))
	default:
		hdr = binary.BigEndian.AppendUint64(append(hdr, mbit|127), uint64(n))
	}
	if mask {
		var m [4]byte
		rand.Read(m[:])
		hdr = append(hdr, m[:]...)
		q := make([]byte, len(p))
		for i := range p {
			q[i] = p[i] ^ m[i%4]
		}
		p = q
	}
	_, err := w.Write(append(hdr, p...))
	return err
}

// readMessage reads frames until a whole text or binary message.
// shortcut: pings are skipped, not answered; Chromium sends none to its
// DevTools clients. Answer them if another endpoint needs it.
func readMessage(r io.Reader) ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, err
		}
		fin, op, n := h[0]&0x80 != 0, h[0]&0x0f, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if n > maxMessage-uint64(len(msg)) {
			return nil, errors.New("DevTools message over 64 MiB")
		}
		var m [4]byte
		if h[1]&0x80 != 0 {
			if _, err := io.ReadFull(r, m[:]); err != nil {
				return nil, err
			}
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(r, p); err != nil {
			return nil, err
		}
		if h[1]&0x80 != 0 {
			for i := range p {
				p[i] ^= m[i%4]
			}
		}
		switch {
		case op == opClose:
			return nil, io.EOF
		case op > opClose: // ping, pong
		case op == opText || op == opBinary || op == opContinue:
			msg = append(msg, p...)
			if fin {
				return msg, nil
			}
		default:
			return nil, fmt.Errorf("DevTools sent frame op %d", op)
		}
	}
}
