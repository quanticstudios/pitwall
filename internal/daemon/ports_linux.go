package daemon

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
)

// procListening is the ports with a TCP listener that a dial to 127.0.0.1
// or ::1 would reach, read from /proc/net/tcp and tcp6 in place of two
// dials a port. False when the files cannot be read, so the dials run.
func procListening() (map[int]bool, bool) {
	open := map[int]bool{}
	v4 := []string{procAddr(net.IPv4zero.To4()), procAddr(net.IPv4(127, 0, 0, 1).To4())}
	v6 := []string{procAddr(net.IPv6zero), procAddr(net.IPv6loopback), procAddr(net.IPv4(127, 0, 0, 1).To16())}
	if err := procListeners("/proc/net/tcp", v4, open); err != nil {
		return nil, false
	}
	// No tcp6 is a kernel without IPv6, where ::1 has no listener either.
	if err := procListeners("/proc/net/tcp6", v6, open); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	return open, true
}

// procListeners adds to open the ports of the listening sockets in the
// /proc/net/tcp-style file at path bound to one of the local addresses.
func procListeners(path string, local []string, open map[int]bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // the header
	for sc.Scan() {
		// sl local_address rem_address st ...
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		if fields[3] != "0A" { // 0A: TCP_LISTEN
			// why: the kernel prints the listening table before the
			// established one, so this skips the walk of every connection,
			// the most of the read's cost.
			break
		}
		addr, port, _ := strings.Cut(fields[1], ":")
		if slices.Contains(local, addr) {
			if p, err := strconv.ParseUint(port, 16, 16); err == nil {
				open[int(p)] = true
			}
		}
	}
	return sc.Err()
}

// procAddr is ip as /proc/net/tcp prints it: each 32-bit word in hex, in
// the machine's byte order.
func procAddr(ip net.IP) string {
	var b strings.Builder
	for i := 0; i+4 <= len(ip); i += 4 {
		fmt.Fprintf(&b, "%08X", binary.NativeEndian.Uint32(ip[i:i+4]))
	}
	return b.String()
}
