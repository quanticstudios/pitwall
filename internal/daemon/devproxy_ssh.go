package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/nowindow"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// DialRemoteSSH opens a stream to loopback port on a remote host over the
// existing ssh connection (ControlMaster on Unix, BatchMode everywhere) using
// ssh -W. No listener is opened on the remote host's network or on local ports.
func DialRemoteSSH(ctx context.Context, host, sshDest string, port int) (net.Conn, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid remote port %d", port)
	}
	dest := strings.TrimSpace(sshDest)
	if dest == "" {
		s, _ := config.Load()
		dest = hostDestination(host, s.Hosts)
	}
	if dest == "" || strings.HasPrefix(dest, "-") {
		return nil, fmt.Errorf("%q is not an ssh destination", dest)
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return nil, fmt.Errorf("dev proxy remote forward needs ssh: %w", err)
	}
	sock, err := proto.SocketPath()
	if err != nil {
		return nil, err
	}
	args := sshForwardArgs(filepath.Dir(sock), dest, port)
	return startSSHStdio(ctx, sshBin, args, host, port)
}

func hostDestination(name string, hosts []config.Host) string {
	dest := name
	for _, h := range hosts {
		if h.Name == name && h.SSH != "" {
			dest = h.SSH
		}
	}
	return dest
}

// sshForwardArgs builds the ssh -W invocation that shares ControlMaster with
// cmd/pitwall's host connections and never prompts interactively.
func sshForwardArgs(runtimeDir, dest string, port int) []string {
	var args []string
	if runtime.GOOS != "windows" {
		args = append(args,
			"-o", "ControlMaster=auto",
			"-o", "ControlPath="+filepath.Join(runtimeDir, "ssh-%C"),
			"-o", "ControlPersist=10m",
			"-o", "StreamLocalBindUnlink=yes",
		)
	}
	args = append(args,
		"-o", "ServerAliveInterval=15",
		"-o", "ConnectTimeout=10",
		"-o", "BatchMode=yes",
		"-W", net.JoinHostPort("localhost", strconv.Itoa(port)),
		"--", dest,
	)
	return args
}

func startSSHStdio(ctx context.Context, sshBin string, args []string, host string, port int) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	// Do not tie the subprocess to dial ctx: http.Transport cancels dial ctx
	// after dialing while reusing the returned net.Conn for keep-alive requests.
	cmd := exec.Command(sshBin, args...)
	nowindow.Set(cmd)
	cmd.Stdin = inR
	cmd.Stdout = outW
	var stderr capBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, fmt.Errorf("run ssh forward to %s:%d: %w", host, port, err)
	}
	inR.Close()
	outW.Close()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	c := &stdioConn{
		in:     inW,
		out:    outR,
		cmd:    cmd,
		done:   done,
		remote: sshAddr{host: host, port: port},
	}
	if err := ctx.Err(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// stdioConn wraps an ssh -W subprocess's stdin/stdout pipes as a net.Conn.
type stdioConn struct {
	in     *os.File
	out    *os.File
	cmd    *exec.Cmd
	done   chan struct{}
	remote sshAddr
	once   sync.Once
}

func (c *stdioConn) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *stdioConn) Write(p []byte) (int, error) { return c.in.Write(p) }

func (c *stdioConn) Close() error {
	var err error
	c.once.Do(func() {
		err = errors.Join(c.in.Close(), c.out.Close())
		select {
		case <-c.done:
		default:
			go func() {
				select {
				case <-c.done:
				case <-time.After(200 * time.Millisecond):
					if c.cmd.Process != nil {
						_ = c.cmd.Process.Kill()
					}
					<-c.done
				}
			}()
		}
	})
	return err
}

func (c *stdioConn) LocalAddr() net.Addr  { return sshAddr{host: "127.0.0.1"} }
func (c *stdioConn) RemoteAddr() net.Addr { return c.remote }

func (c *stdioConn) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}

func (c *stdioConn) SetReadDeadline(t time.Time) error {
	if err := c.out.SetReadDeadline(t); err != nil && !errors.Is(err, os.ErrNoDeadline) {
		return err
	}
	return nil
}

func (c *stdioConn) SetWriteDeadline(t time.Time) error {
	if err := c.in.SetWriteDeadline(t); err != nil && !errors.Is(err, os.ErrNoDeadline) {
		return err
	}
	return nil
}

type sshAddr struct {
	host string
	port int
}

func (a sshAddr) Network() string { return "ssh" }
func (a sshAddr) String() string {
	if a.port > 0 {
		return net.JoinHostPort(a.host, strconv.Itoa(a.port))
	}
	return a.host
}

// capBuffer keeps up to 4 KiB of stderr without blocking the child process.
type capBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	if rem := 4096 - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	b.mu.Unlock()
	return len(p), nil
}
