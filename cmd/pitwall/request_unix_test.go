//go:build unix

package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// answering serves a daemon that answers each request with what f returns
// and sends what it asked to got.
func answering(t *testing.T, f func(proto.OpenRequest) proto.RequestAnswer) (got chan proto.OpenRequest) {
	t.Helper()
	sock := sockPath(t, "ask.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("PITWALL_SOCKET", sock)
	t.Setenv("PITWALL_PANE", "chat-1")
	got = make(chan proto.OpenRequest, 9)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer nc.Close()
				c := proto.NewConn(nc)
				for {
					m, err := c.Recv()
					if err != nil {
						return
					}
					switch m := m.(type) {
					case proto.Sync:
						c.Send(proto.StateMsg{Level: proto.Level})
					case proto.OpenRequest:
						got <- m
						a := f(m)
						a.ID = m.Request.ID
						c.Send(a)
					}
				}
			}()
		}
	}()
	return got
}

// TestRequestCommand: a secret reaches its command alone, as a variable or
// as a file that is gone afterwards, and never the output; the exit codes
// are the command's, 125 when it did not run, and the answer's otherwise.
func TestRequestCommand(t *testing.T) {
	const value = "hunter2-value"
	dir := t.TempDir()
	secretFile := filepath.Join(dir, "secret")
	reply := session.AgentAnswer{Answer: "accept", Secret: value}
	got := answering(t, func(m proto.OpenRequest) proto.RequestAnswer {
		if m.Request.Delivery == "file" {
			os.WriteFile(secretFile, []byte(value), 0o600)
			return proto.RequestAnswer{Answer: session.AgentAnswer{Answer: "accept"}, Path: secretFile}
		}
		return proto.RequestAnswer{Answer: reply}
	})
	run := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := requestCommand(args, io.Reader(nil), &out, &errOut)
		if all := out.String() + errOut.String(); strings.Contains(all, value) {
			t.Fatalf("%v printed the value: %s", args, all)
		}
		return code, out.String(), errOut.String()
	}

	copied := filepath.Join(dir, "copy")
	code, out, errOut := run("secret", "KEY", "--title", "Key", "--", "sh", "-c", `printf %s "$KEY" >"$1"; echo "key $KEY"; echo "$KEY" >&2; exit 7`, "sh", copied)
	if b, _ := os.ReadFile(copied); code != 7 || string(b) != value || out != "key [secret]\n" || errOut != "[secret]\n" {
		t.Fatalf("env: %d, the command got %q, printed %q %q", code, b, out, errOut)
	}
	if m := <-got; m.Chat != "chat-1" || m.Request.Name != "KEY" || !strings.HasPrefix(m.Request.Command, "sh -c 'printf") {
		t.Fatalf("asked %+v", m)
	}
	code, out, _ = run("secret", "KEY", "--title", "Key", "--file", "--", "sh", "-c", `cat "$KEY"; echo " from ${KEY##*/}"`)
	if _, err := os.Stat(secretFile); code != 0 || out != "[secret] from secret\n" || !os.IsNotExist(err) {
		t.Fatalf("file: %d %q, still there: %v", code, out, err)
	}
	<-got
	if code, _, _ := run("secret", "KEY", "--title", "Key", "--", "no-such-command-here"); code != notRun || len(got) != 0 {
		t.Fatalf("a missing command: %d, asked %d times", code, len(got))
	}
	reply = session.AgentAnswer{Answer: "decline", Text: "use staging"}
	if code, _, errOut := run("secret", "KEY", "--title", "Key", "--", "true"); code != notRun || !strings.Contains(errOut, "declined use staging") {
		t.Fatalf("declined: %d %q", code, errOut)
	}
	if code, out, _ := run("feedback", "--title", "Draft"); code != 1 || out != `{"answer":"decline","text":"use staging"}`+"\n" {
		t.Fatalf("declined feedback: %d %q", code, out)
	}
	reply = session.AgentAnswer{Answer: "accept", URL: "https://example.com/x"}
	if code, out, _ := run("link", "--title", "Which?"); code != 0 || out != `{"answer":"accept","url":"https://example.com/x"}`+"\n" {
		t.Fatalf("link: %d %q", code, out)
	}
	if code, _, _ := run("link"); code != 2 {
		t.Fatalf("usage: %d", code)
	}
}
