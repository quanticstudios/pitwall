package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

const requestUsage = `usage:
  pitwall request secret NAME --title "<what>" [--text why] [--url where] [--file] -- command [args]
  pitwall request link --title "<which link>" [--text why] [--url suggestion]
  pitwall request handoff --title "<what to hand over>" [--text brief] [--agent name]
  pitwall request feedback --title "<on what>" [--text draft] [--url page]`

// notRun is a secret request's exit status when its command never ran.
const notRun = 125

// requestCommand is pitwall request: it shows a card in the calling
// chat's web client and waits for the person. A link, a handoff and
// feedback print the answer as JSON and exit 0, or 1 when declined. A
// secret runs the command with the value and exits with its status; the
// value itself is never printed, and is masked in what the command prints.
func requestCommand(args []string, stdin io.Reader, out, errOut io.Writer) int {
	fail := func(code int, err error) int {
		if len(args) > 0 && args[0] == session.AskSecret {
			code = notRun
		}
		fmt.Fprintln(errOut, "pitwall request:", err)
		return code
	}
	r, command, err := parseRequest(args)
	if err != nil {
		return fail(2, err)
	}
	if len(command) > 0 {
		if _, err := exec.LookPath(command[0]); err != nil { // before the person is asked for nothing
			return fail(2, err)
		}
	}
	conn, a, err := ask(r)
	if err != nil {
		return fail(2, err)
	}
	defer conn.Close() // why: the daemon removes a secret's file once this ends
	if a.Closed {
		return fail(1, errors.New("the chat closed before an answer"))
	}
	if r.Kind != session.AskSecret {
		json.NewEncoder(out).Encode(a.Answer)
		if a.Answer.Answer != "accept" {
			return 1
		}
		return 0
	}
	if a.Answer.Answer != "accept" {
		return fail(1, errors.New(strings.TrimSpace("declined "+a.Answer.Text)))
	}
	value := a.Answer.Secret
	if a.Path != "" {
		defer os.Remove(a.Path)
		b, err := os.ReadFile(a.Path)
		if err != nil {
			return fail(2, err)
		}
		value = string(b)
	}
	code, err := runWith(command, r.Name, value, a.Path, stdin, out, errOut)
	if err != nil {
		return fail(2, err)
	}
	return code
}

func parseRequest(args []string) (r session.AgentRequest, command []string, err error) {
	usage := errors.New(requestUsage)
	if len(args) == 0 {
		return r, nil, usage
	}
	r.ID, r.Kind, args = "request-"+strings.TrimPrefix(newFormID(), "form-"), args[0], args[1:]
	if i := slices.Index(args, "--"); i >= 0 {
		args, command = args[:i], args[i+1:]
	}
	flags := flag.NewFlagSet("request", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&r.Title, "title", "", "")
	flags.StringVar(&r.Text, "text", "", "")
	flags.StringVar(&r.URL, "url", "", "")
	flags.StringVar(&r.Agent, "agent", "", "")
	file := flags.Bool("file", false, "")
	pos, err := parseFlags(flags, args)
	secret := r.Kind == session.AskSecret
	if err != nil || secret != (len(pos) == 1) || secret != (len(command) > 0) || *file && !secret || len(pos) > 1 {
		return r, nil, usage
	}
	if secret {
		r.Name, r.Delivery = pos[0], "env"
		if *file {
			r.Delivery = "file"
		}
		quoted := make([]string, len(command))
		for i, a := range command {
			quoted[i] = a
			if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`;&|<>()*?[]{}~#!") {
				quoted[i] = shellQuote(a)
			}
		}
		r.Command = strings.Join(quoted, " ")
	}
	return r, command, r.Check()
}

// ask opens r and waits for its answer. The caller closes conn when it no
// longer needs a secret's file.
func ask(r session.AgentRequest) (*cliConn, proto.RequestAnswer, error) {
	var none proto.RequestAnswer
	chat := os.Getenv("PITWALL_PANE")
	if chat == "" {
		return nil, none, errors.New("this must run inside a pitwall chat (PITWALL_PANE is not set)")
	}
	conn, err := dialCLI()
	if err != nil {
		return nil, none, err
	}
	a, err := func() (proto.RequestAnswer, error) {
		m, err := syncMsg(conn)
		if err != nil {
			return none, err
		}
		if m.Level < proto.AgentRequestLevel {
			return none, errors.New("the daemon is older than this pitwall; restart it to use request")
		}
		if err := conn.Send(proto.OpenRequest{Chat: chat, Request: r}); err != nil {
			return none, err
		}
		if err := conn.socket.SetDeadline(time.Time{}); err != nil { // the person takes as long as they take
			return none, err
		}
		for {
			msg, err := conn.Recv()
			if err != nil {
				return none, fmt.Errorf("the daemon went away before an answer: %w", err)
			}
			switch m := msg.(type) {
			case proto.Error:
				return none, errors.New(m.Message)
			case proto.RequestAnswer:
				if m.ID == r.ID {
					return m, nil
				}
			}
		}
	}()
	if err != nil {
		conn.Close()
		return nil, none, err
	}
	return conn, a, nil
}

// runWith runs command with name set to value, or to path when the secret
// is a file, and masks value in its output.
func runWith(command []string, name, value, path string, stdin io.Reader, out, errOut io.Writer) (int, error) {
	cmd := exec.Command(command[0], command[1:]...)
	set := value
	if path != "" {
		set = path
	}
	cmd.Env = append(os.Environ(), name+"="+set)
	cmd.Stdin = stdin
	mo, me := newMask(out, value), newMask(errOut, value)
	cmd.Stdout, cmd.Stderr = mo, me
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	// Outlive an interrupt, so that a secret's file goes after the command.
	sigs, done := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		for {
			select {
			case s := <-sigs:
				cmd.Process.Signal(s)
			case <-done:
				return
			}
		}
	}()
	err := cmd.Wait()
	signal.Stop(sigs)
	close(done)
	mo.flush()
	me.flush()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() < 0 { // a signal ended it
			return 1, nil
		}
		return exit.ExitCode(), nil
	}
	return 0, err
}

// mask writes to w with every secret in needles replaced. It holds back
// only an end that could be the start of one. It stops a command that
// prints the value by accident, not one that encodes it first.
type mask struct {
	mu      sync.Mutex
	w       io.Writer
	needles [256][][]byte // by first byte, longest first
	held    []byte
}

const masked = "[secret]"

// minMaskLine is the shortest line of a longer secret masked on its own.
const minMaskLine = 8

func newMask(w io.Writer, value string) *mask {
	m := &mask{w: w}
	all := []string{value, strings.TrimSpace(value)}
	for l := range strings.Lines(value) {
		if l = strings.TrimSpace(l); len(l) >= minMaskLine {
			all = append(all, l)
		}
	}
	slices.SortFunc(all, func(a, b string) int { return len(b) - len(a) })
	for _, n := range all {
		if n != "" {
			m.needles[n[0]] = append(m.needles[n[0]], []byte(n))
		}
	}
	return m
}

func (m *mask) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.held = append(m.held, p...)
	return len(p), m.emit(false)
}

func (m *mask) flush() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.emit(true)
}

func (m *mask) emit(end bool) error {
	var out []byte
	b := m.held
scan:
	for len(b) > 0 {
		for _, n := range m.needles[b[0]] {
			if bytes.HasPrefix(b, n) {
				out, b = append(out, masked...), b[len(n):]
				continue scan
			}
			if !end && len(b) < len(n) && bytes.HasPrefix(n, b) {
				break scan
			}
		}
		out, b = append(out, b[0]), b[1:]
	}
	m.held = slices.Clone(b)
	if len(out) == 0 {
		return nil
	}
	_, err := m.w.Write(out)
	return err
}
