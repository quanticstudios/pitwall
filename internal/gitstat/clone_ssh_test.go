//go:build unix

package gitstat

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshServer is an ssh server on 127.0.0.1 that lets in the key allowed and
// runs the command a session execs, git-upload-pack of a local path. It
// answers its address and its host key.
func sshServer(t *testing.T, allowed ssh.PublicKey) (string, ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(k.Marshal(), allowed.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("not this key")
	}}
	cfg.AddHostKey(host)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSSH(nc, cfg)
		}
	}()
	return ln.Addr().String(), host.PublicKey()
}

func serveSSH(nc net.Conn, cfg *ssh.ServerConfig) {
	defer nc.Close()
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for r := range creqs {
				if r.Type != "exec" {
					r.Reply(r.Type == "env", nil)
					continue
				}
				var p struct{ Cmd string }
				ssh.Unmarshal(r.Payload, &p)
				r.Reply(true, nil)
				cmd := exec.Command("sh", "-c", p.Cmd)
				in, _ := cmd.StdinPipe()
				cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
				status := uint32(1)
				if cmd.Start() == nil {
					go func() { io.Copy(in, ch); in.Close() }()
					if cmd.Wait() == nil {
						status = 0
					}
				}
				ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{status}))
				return
			}
		}()
	}
}

// TestCloneRealSSH: the person's own OpenSSH, with an ssh agent that holds
// the key, against a local ssh server (clone.md's prompt matrix). A host
// key the person's known_hosts lacks fails the clone at once, with no
// prompt; once known_hosts has it, the agent's key gets the clone through.
func TestCloneRealSSH(t *testing.T) {
	for _, tool := range []string{"ssh", "ssh-agent", "ssh-add", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("GITHUB_ACTIONS") == "true" {
				t.Fatalf("CI lacks %s", tool)
			}
			t.Skipf("no %s", tool)
		}
	}
	bare := bareRepo(t)
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	b, _ := os.ReadFile(key + ".pub")
	pub, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		t.Fatal(err)
	}
	addr, hostKey := sshServer(t, pub)
	sock := filepath.Join(dir, "agent")
	agent := exec.Command("ssh-agent", "-D", "-a", sock)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Process.Kill(); agent.Wait() })
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("ssh-agent did not start")
		}
	}
	add := exec.Command("ssh-add", key)
	add.Env = append(os.Environ(), "SSH_AUTH_SOCK="+sock)
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("ssh-add: %v: %s", err, out)
	}
	os.Remove(key) // only the agent holds the private key now
	t.Setenv("SSH_AUTH_SOCK", sock)
	knownHosts := filepath.Join(dir, "known_hosts")
	os.WriteFile(knownHosts, nil, 0o600)
	// why: -F /dev/null and the files named here keep the test off the
	// person's own ~/.ssh, which ssh finds from the password file, not HOME.
	writeFile(t, dir, "gitconfig", "[core]\n\tsshCommand = ssh -F /dev/null -o UserKnownHostsFile="+knownHosts+
		" -o GlobalKnownHostsFile=/dev/null -o StrictHostKeyChecking=ask -o IdentitiesOnly=yes -o IdentityFile="+key+".pub\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "gitconfig"))
	host, port, _ := net.SplitHostPort(addr)
	url := "ssh://git@" + host + ":" + port + bare

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = cloneIn(t, ctx, t.TempDir(), url, "r", func(string, int) {})
	if err == nil || ctx.Err() != nil { // the same key gets through below, so the host key is what failed
		t.Fatalf("an unknown host key: Clone = %v (context %v), want a failure inside the deadline", err, ctx.Err())
	}
	line := "[" + host + "]:" + port + " " + string(ssh.MarshalAuthorizedKey(hostKey))
	if err := os.WriteFile(knownHosts, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := cloneIn(t, ctx, out, url, "r", func(string, int) {}); err != nil {
		t.Fatalf("a known host and the agent's key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "r", "file.txt")); err != nil {
		t.Error(err)
	}
}
