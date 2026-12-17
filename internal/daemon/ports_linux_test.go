package daemon

import (
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

// TestProcListeners: only listening sockets on the addresses a dial to
// 127.0.0.1 or ::1 reaches count, and the read stops at the first socket
// not listening, where the kernel's listening table ends.
func TestProcListeners(t *testing.T) {
	lo, any4, lo2, lan := procAddr(net.IPv4(127, 0, 0, 1).To4()), procAddr(net.IPv4zero.To4()),
		procAddr(net.IPv4(127, 0, 0, 2).To4()), procAddr(net.IPv4(10, 0, 0, 5).To4())
	line := func(addr string, port int, st string) string {
		return fmt.Sprintf("   0: %s:%04X 00000000:0000 %s 00000000:00000000 00:00000000 00000000  1000        0 1 1 0 100 0 0 10 0\n", addr, port, st)
	}
	body := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		line(lo, 3000, "0A") + line(any4, 3001, "0A") + line(lan, 3002, "0A") + line(lo2, 3003, "0A") +
		line(lo, 3004, "01") + line(lo, 3005, "0A")
	path := filepath.Join(t.TempDir(), "tcp")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	open := map[int]bool{}
	if err := procListeners(path, []string{any4, lo}, open); err != nil {
		t.Fatal(err)
	}
	if want := map[int]bool{3000: true, 3001: true}; !maps.Equal(open, want) {
		t.Fatalf("open = %v, want %v", open, want)
	}
}

// TestProcListeningMatchesDial: for listeners on loopback, wildcard and
// other addresses, IPv4 and IPv6, and for a closed port, /proc/net/tcp
// finds a port exactly when the dial probe does.
func TestProcListeningMatchesDial(t *testing.T) {
	addrs := []string{"127.0.0.1:0", "[::1]:0", "0.0.0.0:0", "[::]:0", "127.0.0.2:0"}
	if as, err := net.InterfaceAddrs(); err == nil {
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				addrs = append(addrs, net.JoinHostPort(n.IP.String(), "0"))
			}
		}
	}
	var ports []int
	for _, a := range addrs {
		ln, err := net.Listen("tcp", a)
		if err != nil {
			t.Logf("%s: %v", a, err) // no IPv6, or no such address here
			continue
		}
		t.Cleanup(func() { ln.Close() })
		ports = append(ports, ln.Addr().(*net.TCPAddr).Port)
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ports = append(ports, closed.Addr().(*net.TCPAddr).Port)
	closed.Close()

	open, ok := procListening()
	if !ok {
		t.Fatal("procListening could not read /proc/net/tcp")
	}
	found := 0
	for i, p := range ports {
		dial := len(listening(model.PortBlock{First: p, Last: p})) > 0
		if open[p] != dial {
			t.Errorf("port %d (%s): /proc says %v, the dial %v", p, append(addrs, "closed")[i], open[p], dial)
		}
		if dial {
			found++
		}
	}
	if found < 2 {
		t.Fatalf("only %d listeners reachable; the test proves nothing", found)
	}
}
