package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// split, prompt, send and read let one agent open another in a pane of
// its tab, type a prompt into it or queue a message for it, and read its
// reply; review opens one for a second opinion. docs/agent-skill.md
// documents them.

var errOlder = errors.New("the daemon is older than this pitwall; restart it to use prompt, send and read")

const splitUsage = `usage: pitwall split [-s session] [--down] [--wait] [--json] [--timeout 10m] [tab] [-- cmd args...]

Open a pane running cmd (or a shell) right of the tab's last pane (--down:
below it) and print its address (e.g. #3.2).

Flags:
  -s session      session name or id
  --down          split below instead of to the right
  --wait          print the pane address first, wait for cmd to exit, and exit with its code
  --json          print one JSON result object (tab, tab_id, pane, pane_id, and exit details with --wait)
  --timeout 10m   maximum time to wait (requires --wait)
  -h, --help      show this help`

// splitCommand opens a pane running cmd next to the last pane of a tab,
// prints its address, and with --wait waits for cmd to exit and exits with its code.
func splitCommand(args []string, out, errOut io.Writer) int {
	code, err := runSplit(args, out, errOut)
	if err != nil {
		if v, refused := proto.RefusedVersion(proto.Error{Message: err.Error()}); refused {
			err = versionRefusal(v)
		}
		fmt.Fprintln(errOut, "pitwall:", err)
		if code == 0 {
			return 1
		}
		return code
	}
	return code
}

func runSplit(args []string, out, errOut io.Writer) (int, error) {
	var cmd []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, cmd = args[:i], args[i+1:]
		if len(cmd) > 0 {
			if err := absCmd(cmd); err != nil {
				return 1, err
			}
		}
	}
	flags := flag.NewFlagSet("split", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sessionName := flags.String("s", "", "")
	down := flags.Bool("down", false, "")
	wait := flags.Bool("wait", false, "")
	asJSON := flags.Bool("json", false, "")
	timeout := flags.Duration("timeout", 0, "")
	args, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(out, splitUsage)
		return 0, nil
	}
	if err != nil || len(args) > 1 {
		return 1, errors.New(splitUsage)
	}
	if *timeout > 0 && !*wait {
		return 1, errors.New("--timeout requires --wait")
	}
	conn, err := dialCLI()
	if err != nil {
		return 1, err
	}
	defer conn.Close()
	state, err := syncCLI(conn)
	if err != nil {
		return 1, err
	}
	session, err := currentSession(state, *sessionName)
	if err != nil {
		return 1, err
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	w, err := resolveTab(state, session.ID, name)
	if err != nil {
		return 1, err
	}
	open := proto.OpenPane{WorkspaceID: w.ID, TabID: w.ActiveTab, Dir: layout.Horizontal, Cmd: cmd}
	if *down {
		open.Dir = layout.Vertical
	}
	for _, t := range w.Tabs {
		if panes := layout.Panes(t.Layout); t.ID == w.ActiveTab && len(panes) > 0 {
			open.Target = panes[len(panes)-1]
		}
	}
	var watch *watcher
	if *wait {
		watch, err = dialWatch()
		if err != nil {
			return 1, err
		}
		defer watch.Close()
		if _, err := watch.next(); err != nil {
			return 1, err
		}
	}
	after, err := syncCLI(conn, open)
	if err != nil {
		return 1, err
	}
	if !*wait && !*asJSON {
		return 0, printNewPane(out, state, after, w)
	}
	tabIdx, paneIdx, newPane, err := findNewPane(state, after, w)
	if err != nil && watch != nil {
		// why: a quick command can exit and its pane close before the state above; the watch, opened first, saw the pane come.
		tabIdx, paneIdx, newPane, err = watchNewPane(watch, state, w)
	}
	if err != nil {
		return 1, err
	}
	res := runResult{
		Tab:    fmt.Sprintf("#%d", tabIdx),
		TabID:  w.ID,
		Pane:   fmt.Sprintf("#%d.%d", tabIdx, paneIdx),
		PaneID: newPane.ID,
	}
	if !*wait {
		return 0, json.NewEncoder(out).Encode(res)
	}
	if !*asJSON {
		if _, err := fmt.Fprintln(out, res.Pane); err != nil {
			return 1, err
		}
	}
	o, code, err := waitPaneExit(watch, after, newPane.ID, "", *timeout, errOut)
	if err != nil {
		return code, err
	}
	if *asJSON {
		if err := encodeRunResult(out, res, o); err != nil {
			return 1, err
		}
	}
	return code, nil
}

func findNewPane(before, after model.State, w model.Workspace) (tabIdx, paneIdx int, p model.Pane, err error) {
	tabs := numbered(after, w.SessionID)
	i := slices.IndexFunc(tabs, func(t model.Workspace) bool { return t.ID == w.ID })
	if i < 0 {
		return 0, 0, model.Pane{}, fmt.Errorf("tab %s closed", tabTitle(w))
	}
	panes := tabPanes(after, tabs[i])
	n := slices.IndexFunc(panes, func(p model.Pane) bool {
		return !slices.ContainsFunc(before.Panes, func(old model.Pane) bool { return old.ID == p.ID })
	})
	if n < 0 {
		return 0, 0, model.Pane{}, errors.New("cannot identify the new pane from daemon state")
	}
	return i + 1, n + 1, panes[n], nil
}

// watchNewPane reads watch's states until one has a pane in tab w that
// before had not, for a pane that may have closed again since. The
// daemon sends only its latest state, so a pane that came and went
// between two shows only in its PaneExited: that pane, new since before,
// is the one opened after the last of w's panes.
func watchNewPane(watch *watcher, before model.State, w model.Workspace) (int, int, model.Pane, error) {
	watch.socket.SetReadDeadline(time.Now().Add(newPaneLook))
	defer watch.socket.SetReadDeadline(time.Time{})
	for {
		msg, err := watch.Recv()
		if err != nil {
			return 0, 0, model.Pane{}, errors.New("cannot identify the new pane from daemon state")
		}
		switch m := msg.(type) {
		case proto.Error:
			return 0, 0, model.Pane{}, errors.New(m.Message)
		case proto.StateMsg:
			watch.level = m.Level
			if tabIdx, paneIdx, p, err := findNewPane(before, m.State, w); err == nil {
				return tabIdx, paneIdx, p, nil
			}
		case proto.PaneExited:
			watch.exits[m.Pane] = m.ExitCode
			// shortcut: a pane another client opened and closed meanwhile would pass for ours; the PaneExited carries no tab to tell.
			if slices.ContainsFunc(before.Panes, func(p model.Pane) bool { return p.ID == m.Pane }) {
				continue
			}
			tabs := numbered(before, w.SessionID)
			i := slices.IndexFunc(tabs, func(t model.Workspace) bool { return t.ID == w.ID })
			if i < 0 {
				continue
			}
			return i + 1, len(tabPanes(before, tabs[i])) + 1, model.Pane{ID: m.Pane, Exited: true, ExitCode: m.ExitCode}, nil
		}
	}
}

// newPaneLook is how long watchNewPane reads the watch for a new pane.
const newPaneLook = 5 * time.Second

// printNewPane prints the address of the pane in tab w that after has and
// before had not.
func printNewPane(out io.Writer, before, after model.State, w model.Workspace) error {
	tabIdx, paneIdx, _, err := findNewPane(before, after, w)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "#%d.%d\n", tabIdx, paneIdx)
	return err
}

// reviewCommand asks another agent for a second opinion on a tab's
// changes, and prints the reviewer's address. pitwall sends its reply to
// the tab's agent.
func reviewCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("review", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sessionName := flags.String("s", "", "")
	reviewer := flags.String("agent", "", "")
	args, err := parseFlags(flags, args)
	if err != nil || len(args) > 1 {
		return errors.New("usage: pitwall review [-s session] [tab] [--agent claude|codex]")
	}
	conn, err := dialCLI()
	if err != nil {
		return err
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return err
	}
	if m.Level < proto.Since(proto.SecondOpinion{}) {
		return errors.New("the daemon is older than this pitwall; restart it to use review")
	}
	session, err := currentSession(m.State, *sessionName)
	if err != nil {
		return err
	}
	w, err := resolveTab(m.State, session.ID, strings.Join(args, ""))
	if err != nil {
		return err
	}
	panes := slices.DeleteFunc(tabPanes(m.State, w), func(p model.Pane) bool { return p.Exited || agentOf(p) == "" })
	if len(panes) == 0 {
		return fmt.Errorf("tab %s runs no agent to review", tabTitle(w))
	}
	if *reviewer == "" {
		if *reviewer = string(agent.Reviewer(panes[0].Provider)); *reviewer == "" {
			return fmt.Errorf("pick the reviewer of %s's changes with --agent claude or --agent codex", agentOf(panes[0]))
		}
	}
	if *reviewer != "claude" && *reviewer != "codex" {
		return fmt.Errorf("pick claude or codex to review, not %q", *reviewer)
	}
	path, err := exec.LookPath(*reviewer)
	if err != nil {
		return fmt.Errorf("%s is not installed: no %s on PATH", *reviewer, *reviewer)
	}
	if path, err = filepath.Abs(path); err != nil {
		return err
	}
	after, err := syncCLI(conn, proto.SecondOpinion{Pane: panes[0].ID, Agent: path})
	if err != nil {
		return err
	}
	return printNewPane(out, m.State, after, w)
}

const readUsage = `usage: pitwall read [--host name] [-s session] <pane> [--screen | --scrollback [--lines N]] [--format text|ansi|html]

Print the last reply of a pane's agent, its current screen (--screen), or its
scrollback and screen (--scrollback).

Flags:
  --host name      read from [[hosts]] machine name (plain text)
  -s session       session name or id
  --screen         print the visible screen instead of the agent's last reply
  --scrollback     print the pane's scrollback and visible screen
  --lines N        last N lines (requires --scrollback)
  --format fmt     output format: text (default), ansi, or html (requires --screen or --scrollback)
  -h, --help       show this help`

// readCommand prints the last reply of a pane's agent, its screen, or its scrollback.
func readCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("read", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sessionName := flags.String("s", "", "")
	screen := flags.Bool("screen", false, "")
	scrollback := flags.Bool("scrollback", false, "")
	lines := flags.Int("lines", 0, "")
	format := flags.String("format", "", "")
	args, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, readUsage)
		return err
	}
	if err != nil || len(args) != 1 {
		return errors.New(readUsage)
	}
	if *format != "" && !vt.ValidFormat(*format) {
		return fmt.Errorf("invalid --format %q: use text, ansi or html", *format)
	}
	if *screen && *scrollback {
		return errors.New("pick --screen or --scrollback, not both")
	}
	if *lines < 0 {
		return errors.New("--lines must be >= 0")
	}
	if *lines > 0 && !*scrollback {
		return errors.New("--lines requires --scrollback")
	}
	if (*format == "ansi" || *format == "html") && !*screen && !*scrollback {
		return errors.New("--format ansi or html requires --screen or --scrollback")
	}
	if *scrollback || *format == "ansi" || *format == "html" {
		if onHost != "" {
			return errors.New("--format ansi/html and read --scrollback use the local JSON-lines socket; forward the host's socket with PITWALL_SOCKET")
		}
		return readFormattedJSON(args[0], *sessionName, *scrollback, *lines, *format, out)
	}
	conn, err := dialCLI()
	if err != nil {
		return err
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return err
	}
	if m.Level < proto.Since(proto.Read{}) {
		return errOlder
	}
	session, err := currentSession(m.State, *sessionName)
	if err != nil {
		return err
	}
	r := newRemotes(conn, m.State, session)
	defer r.close()
	h, _, p, err := r.pane(args[0])
	if err != nil {
		addr := hostLocal(args[0])
		if name, rest, ok := strings.Cut(strings.TrimPrefix(addr, "#"), ":"); ok && slices.Contains(r.names(), name) {
			h, addr = r.host(name), rest
		}
		id, absolute := strings.CutPrefix(addr, "@")
		if !absolute || *screen || id == "" {
			return err
		}
		// Stable pane ids can address a retained reply after its tab
		// closes, here or on the host whose part had it. A host prefix
		// must still name that part, never another session's reply.
		owner := r.ownerOf(id)
		if h != nil && owner != h {
			return err
		}
		p.ID, h = id, owner
	}
	target := conn
	if h != nil {
		target = h.conn
	}
	text, err := readPane(target, proto.Read{Pane: p.ID, Screen: *screen})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, text)
	return err
}

func readFormattedJSON(pane, sessionName string, scrollback bool, lines int, format string, out io.Writer) error {
	sess := callerSessionForJSON(sessionName, pane)
	c, _, err := dialJSON("pitwall-read")
	if err != nil {
		return err
	}
	defer c.Close()
	if format == "" {
		format = "text"
	}
	var req map[string]any
	if scrollback {
		req = map[string]any{
			"type":   "scrollback",
			"pane":   pane,
			"lines":  lines,
			"format": format,
		}
	} else {
		req = map[string]any{
			"type":   "readPane",
			"pane":   pane,
			"screen": true,
			"format": format,
		}
	}
	if sess != "" {
		req["session"] = sess
	}
	data, err := c.call(req, 30*time.Second)
	if err != nil {
		return err
	}
	text, _ := data["text"].(string)
	if scrollback {
		if format == "html" && text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		_, err = io.WriteString(out, text)
		return err
	}
	_, err = fmt.Fprintln(out, text)
	return err
}

// readRefused is the daemon's answer that it has no such text, unlike an
// error of the connection.
type readRefused string

func (e readRefused) Error() string { return string(e) }

// readPane asks the daemon for r and waits for its ReadResult.
func readPane(conn *cliConn, r proto.Read) (string, error) {
	if err := conn.socket.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	if err := conn.Send(r); err != nil {
		return "", err
	}
	for {
		msg, err := conn.Recv()
		if err != nil {
			return "", err
		}
		switch m := msg.(type) {
		case proto.Error:
			return "", errors.New(m.Message)
		case proto.ReadResult:
			if m.Err != "" {
				return "", readRefused(m.Err)
			}
			return m.Text, nil
		}
	}
}

// textArg is the text of a prompt or message: the words of text, or with
// none or "-" all of in.
func textArg(text []string, in io.Reader, what string) (string, error) {
	msg := strings.Join(text, " ")
	if msg == "" || msg == "-" {
		if in == nil {
			return "", fmt.Errorf("no %s: give it as an argument or on stdin", what)
		}
		b, err := io.ReadAll(in)
		if err != nil {
			return "", err
		}
		msg = string(b)
	}
	if strings.TrimSpace(msg) == "" {
		return "", fmt.Errorf("the %s is empty", what)
	}
	return msg, nil
}

// sendUnconfirmed is pitwall send's exit code when the daemon confirmed it
// queued the message and then stopped: it stays queued, so do not resend.
const sendUnconfirmed = 4

var errSendUnconfirmed = errors.New("daemon connection closed after it queued the message")

var errSendLost = errors.New("the connection to the daemon closed before it confirmed the message, so it may not have arrived: check pitwall ls or send it again")

func isConnDrop(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET)
}

const sendUsage = `usage: pitwall send [--host name] [-s session] [--wait[=dur]] [--timeout dur] <pane> [-- text | text | -]

Deliver a message to a pane's agent, or queue it until the agent next sits at
its prompt. Prints on stderr whether the message was delivered or queued and
why.

Exit codes:
  0    delivered (or queued without --wait)
  4    queued, delivery unconfirmed (the daemon queued it, then restarted or the connection closed; do not resend)
  124  --wait timed out (message stays queued or is being typed)
  1    error or dropped before delivery

Flags:
  --host name     send to [[hosts]] machine name
  -s session      session name or id
  --wait[=dur]    block until the message is typed (or dur elapses; exit 124 on timeout)
  --timeout dur   maximum time to wait (requires --wait)
  -h, --help      show this help`

// waitFlag parses --wait (bool true, no timeout), --wait=false, or --wait=30s.
type waitFlag struct {
	set     bool
	wait    bool
	hasDur  bool
	timeout time.Duration
}

func (f *waitFlag) String() string {
	if !f.wait {
		return "false"
	}
	if f.hasDur {
		return f.timeout.String()
	}
	return "true"
}

func (f *waitFlag) IsBoolFlag() bool { return true }

func (f *waitFlag) Set(v string) error {
	f.set = true
	switch v {
	case "", "true":
		f.wait, f.hasDur, f.timeout = true, false, 0
		return nil
	case "false":
		f.wait, f.hasDur, f.timeout = false, false, 0
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("invalid --wait value %q: use a duration such as 30s", v)
	}
	if d <= 0 {
		return errors.New("--wait duration must be > 0")
	}
	f.wait, f.hasDur, f.timeout = true, true, d
	return nil
}

func sendCommand(args []string, in io.Reader, out, errOut io.Writer) int {
	code, err := runSend(args, in, out, errOut)
	if err != nil {
		if v, refused := proto.RefusedVersion(proto.Error{Message: err.Error()}); refused {
			err = versionRefusal(v)
		}
		fmt.Fprintln(errOut, "pitwall:", err)
		if code == 0 {
			return 1
		}
		return code
	}
	return code
}

// runSend queues or delivers a message for a pane's agent and prints on stderr
// whether it was delivered immediately or queued (with the hold reason). With
// --wait[=dur] it blocks until the message is typed or times out (exit 124).
func runSend(args []string, in io.Reader, out, errOut io.Writer) (int, error) {
	var text []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, text = args[:i], args[i+1:]
	}
	flags := flag.NewFlagSet("send", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sessionName := flags.String("s", "", "")
	var waitOpt waitFlag
	flags.Var(&waitOpt, "wait", "")
	timeout := flags.Duration("timeout", 0, "")
	timeoutSet := false
	args, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(out, sendUsage)
		return 0, nil
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSet = true
		}
	})
	if len(args) == 2 && text == nil {
		args, text = args[:1], args[1:]
	}
	if err != nil || len(args) != 1 {
		return 1, errors.New(sendUsage)
	}
	if timeoutSet {
		if !waitOpt.wait {
			return 1, errors.New("--timeout requires --wait")
		}
		if waitOpt.hasDur {
			return 1, errors.New("pass a duration to --wait=<dur> or --timeout <dur>, not both")
		}
		if *timeout <= 0 {
			return 1, errors.New("--timeout must be > 0")
		}
		waitOpt.timeout = *timeout
		waitOpt.hasDur = true
	}
	msg, err := textArg(text, in, "message")
	if err != nil {
		return 1, err
	}
	conn, err := dialCLI()
	if err != nil {
		return 1, err
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return 1, err
	}
	session, err := currentSession(m.State, *sessionName)
	if err != nil {
		return 1, err
	}
	r := newRemotes(conn, m.State, session)
	defer r.close()
	h, w, p, err := r.pane(args[0])
	if err != nil {
		return 1, err
	}
	target, targetLevel, targetState, targetSess := conn, m.Level, m.State, session
	targetHost := onHost
	if h != nil {
		target, targetLevel, targetState, targetHost = h.conn, h.level, h.state, h.name
		if s := h.state.Session(h.part); s != nil {
			targetSess = *s
		}
	}
	if targetLevel < proto.Since(proto.Send{}) {
		if h != nil {
			return 1, fmt.Errorf("%s: %w", h.name, errOlder)
		}
		return 1, errOlder
	}
	if waitOpt.wait && targetLevel < proto.SendResultLevel {
		if h != nil {
			return 1, fmt.Errorf("%s: the daemon is older than this pitwall; restart or update it to use send --wait", h.name)
		}
		return 1, errors.New("the daemon is older than this pitwall; restart or update it to use send --wait")
	}
	from := envCaller("").Pane
	if !slices.ContainsFunc(m.State.Panes, func(sp model.Pane) bool { return sp.ID == from }) {
		from = "" // a script, or a pane of another daemon
	}
	if h == nil && p.ID == from {
		return 1, errors.New("that is this pane: send to another agent's pane")
	}
	label := sendTargetLabel(targetState, targetSess, targetHost, w, p, args[0], *sessionName != "", from != "" && h == nil)
	req := proto.Send{Pane: p.ID, From: from, Text: msg, Wait: waitOpt.wait, Timeout: waitOpt.timeout}
	res, gotResult, afterState, err := sendPaneMsg(target, req)
	if errors.Is(err, errSendUnconfirmed) {
		fmt.Fprintf(errOut, "pitwall: queued for %s (the daemon queued it, then the connection closed; delivery unconfirmed, do not resend)\n", label)
		return sendUnconfirmed, nil
	}
	if err != nil {
		return 1, err
	}
	switch {
	case !gotResult:
		if afterState.Queued[p.ID] > 0 {
			fmt.Fprintf(errOut, "pitwall: queued for %s (older daemon; delivery not confirmed)\n", label)
		} else {
			fmt.Fprintf(errOut, "pitwall: sent to %s (older daemon; delivery not confirmed)\n", label)
		}
		return 0, nil
	case res.TimedOut && !res.Queued:
		fmt.Fprintf(errOut, "pitwall: timed out after %s waiting for %s; message is being typed\n", waitOpt.timeout, label)
		return waitTimeout, nil
	case res.TimedOut:
		why := res.Reason
		if why == "" {
			why = "agent not ready"
		}
		fmt.Fprintf(errOut, "pitwall: timed out after %s waiting for %s (%s); message is still queued\n", waitOpt.timeout, label, why)
		return waitTimeout, nil
	case res.Delivered:
		fmt.Fprintf(errOut, "pitwall: delivered to %s\n", label)
		return 0, nil
	case !res.Queued && res.Reason == "being typed":
		fmt.Fprintf(errOut, "pitwall: sending to %s; message is being typed\n", label)
		return 0, nil
	case waitOpt.wait:
		why := res.Reason
		if why == "" {
			why = "daemon restarting; message stays queued"
		}
		fmt.Fprintf(errOut, "pitwall: queued for %s (%s); delivery unconfirmed, do not resend\n", label, why)
		return sendUnconfirmed, nil
	default:
		why := res.Reason
		if why == "" {
			why = "agent not ready"
		}
		fmt.Fprintf(errOut, "pitwall: queued for %s (%s); it will be typed when that ends\n", label, why)
		return 0, nil
	}
}

// sendPaneMsg sends req to target and reads its SendResult (when supported) or
// StateMsg (for older daemons and tests that do not send SendResult).
func sendPaneMsg(target *cliConn, req proto.Send) (res proto.SendResult, gotResult bool, after model.State, err error) {
	if req.Wait {
		var deadline time.Time
		if req.Timeout > 0 {
			deadline = time.Now().Add(req.Timeout + 10*time.Second)
		}
		if err := target.socket.SetDeadline(deadline); err != nil {
			return proto.SendResult{}, false, model.State{}, err
		}
		if err := target.Send(req); err != nil {
			return proto.SendResult{}, false, model.State{}, err
		}
		accepted := false
		for {
			msg, err := target.Recv()
			if err != nil {
				if isConnDrop(err) && accepted {
					return proto.SendResult{}, false, model.State{}, errSendUnconfirmed
				}
				if isConnDrop(err) {
					return proto.SendResult{}, false, model.State{}, errSendLost
				}
				return proto.SendResult{}, false, model.State{}, err
			}
			switch m := msg.(type) {
			case proto.Error:
				return proto.SendResult{}, false, model.State{}, errors.New(m.Message)
			case proto.SendResult:
				if m.Err != "" {
					return proto.SendResult{}, false, model.State{}, errors.New(m.Err)
				}
				if m.Accepted {
					accepted = true
					continue
				}
				return m, true, model.State{}, nil
			}
		}
	}
	if err := target.socket.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return proto.SendResult{}, false, model.State{}, err
	}
	if err := target.Send(req); err != nil {
		return proto.SendResult{}, false, model.State{}, err
	}
	syncErr := target.Send(proto.Sync{})
	var daemonErr error
	for {
		msg, err := target.Recv()
		if err != nil {
			if daemonErr != nil {
				return proto.SendResult{}, false, model.State{}, daemonErr
			}
			if gotResult {
				return res, true, model.State{}, nil
			}
			if isConnDrop(err) {
				return proto.SendResult{}, false, model.State{}, errSendLost
			}
			if syncErr != nil {
				return proto.SendResult{}, false, model.State{}, syncErr
			}
			return proto.SendResult{}, false, model.State{}, err
		}
		switch m := msg.(type) {
		case proto.Error:
			daemonErr = errors.Join(daemonErr, errors.New(m.Message))
		case proto.SendResult:
			if m.Err != "" {
				daemonErr = errors.Join(daemonErr, errors.New(m.Err))
			} else {
				res, gotResult = m, true
			}
		case proto.StateMsg:
			target.level = m.Level
			return res, gotResult, m.State, daemonErr
		}
	}
}

// sendTargetLabel formats the resolved target pane for pitwall send's stderr
// line, naming its address, tab title, stable @id, and session when resolved
// outside a pitwall pane without -s or @id.
func sendTargetLabel(st model.State, sess model.Session, host string, w model.Workspace, p model.Pane, rawAddr string, explicitSess, callerInSession bool) string {
	tabs := st.Numbered(w.SessionID)
	addr := "@" + p.ID
	if ti := slices.IndexFunc(tabs, func(t model.Workspace) bool { return t.ID == w.ID }); ti >= 0 {
		addr = hostAddr(host, ti+1)
		panes := tabPanes(st, tabs[ti])
		if len(panes) > 1 {
			if pi := slices.IndexFunc(panes, func(x model.Pane) bool { return x.ID == p.ID }); pi >= 0 {
				addr = fmt.Sprintf("%s.%d", addr, pi+1)
			}
		}
	}
	title := tabTitle(w)
	out := addr
	if title != "" {
		out += fmt.Sprintf(" %q", title)
	}
	if addr != "@"+p.ID {
		out += " (@" + p.ID + ")"
	}
	byID := strings.HasPrefix(hostLocal(rawAddr), "@")
	if !byID && !explicitSess && !callerInSession && sess.Name != "" {
		live := 0
		for _, s := range st.Sessions {
			if !s.Killing {
				live++
			}
		}
		out += " in session " + sess.Name
		if live > 1 {
			out += fmt.Sprintf(" (%d sessions open; use -s or @id to target another)", live)
		}
	}
	return out
}

func promptCommand(args []string, in io.Reader, out, errOut io.Writer) int {
	code, err := promptPane(args, in, out)
	if err != nil {
		fmt.Fprintln(errOut, "pitwall:", err)
	}
	return code
}

// startWait is how long prompt --wait waits for the agent to start the
// turn it typed; tests shorten it.
var startWait = 30 * time.Second

// promptPane types a prompt into a pane's agent once it is idle or done,
// and with --wait waits for that turn to end and prints its reply. Its
// exit codes are wait's.
func promptPane(args []string, in io.Reader, out io.Writer) (int, error) {
	var text []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, text = args[:i], args[i+1:]
	}
	flags := flag.NewFlagSet("prompt", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sessionName := flags.String("s", "", "")
	wait := flags.Bool("wait", false, "")
	timeout := flags.Duration("timeout", 0, "")
	args, err := parseFlags(flags, args)
	if len(args) == 2 && text == nil {
		args, text = args[:1], args[1:]
	}
	if err != nil || len(args) != 1 {
		return waitError, errors.New("usage: pitwall prompt [--host name] [-s session] <pane> [--wait] [--timeout 10m] [-- text | text | -]")
	}
	msg, err := textArg(text, in, "prompt")
	if err != nil {
		return waitError, err
	}

	watch, err := dialWatch()
	if err != nil {
		return waitError, err
	}
	defer watch.Close()
	var timedOut, noStart atomic.Bool
	var cur atomic.Pointer[watcher] // the watch the timers close
	cur.Store(watch)
	if *timeout > 0 {
		t := time.AfterFunc(*timeout, func() { timedOut.Store(true); cur.Load().Close() })
		defer t.Stop()
	}
	// fail is what a failed read of the watch means.
	fail := func(err error) (int, error) {
		switch {
		case timedOut.Load():
			return waitTimeout, fmt.Errorf("timed out after %s", *timeout)
		case noStart.Load():
			return waitError, errors.New("the agent did not start a turn")
		}
		return waitError, err
	}
	state, err := watch.next()
	if err != nil {
		return fail(err)
	}
	session, err := currentSession(state, *sessionName)
	if err != nil {
		return waitError, err
	}
	r := newRemotes(nil, state, session)
	defer r.close()
	h, w, p, err := r.pane(args[0])
	if err != nil {
		return waitError, err
	}
	// dial reaches the machine the pane runs on: here, or its host.
	dial := dialCLI
	if h != nil {
		var dropForward func()
		defer func() {
			if dropForward != nil {
				dropForward()
			}
		}()
		dial = func() (*cliConn, error) {
			c, done, err := dialHost(h.name, "cli")
			dropForward = done
			return c, err
		}
		hc, done, err := dialHost(h.name, "watch")
		if err != nil {
			return waitError, err
		}
		defer done()
		if err := hc.socket.SetDeadline(time.Time{}); err != nil {
			return waitError, err
		}
		watch = &watcher{cliConn: hc, exits: map[string]int{}}
		if cur.Store(watch); timedOut.Load() {
			watch.Close()
		}
		if state, err = watch.next(); err != nil {
			return fail(err)
		}
	}
	if watch.level < proto.Since(proto.Prompt{}) {
		return waitError, errOlder
	}
	pane := p.ID
	if h == nil && pane == envCaller("").Pane {
		return waitError, errors.New("that is this pane: prompt another agent's pane")
	}
	find := func(state model.State) int {
		return slices.IndexFunc(state.Panes, func(sp model.Pane) bool { return sp.ID == pane })
	}
	// gone reports the pane closed or exited, with what to return then.
	gone := func(state model.State) (bool, int, error) {
		if i := find(state); i >= 0 && !state.Panes[i].Exited {
			return false, 0, nil
		}
		code, ok := watch.exitOf(state, pane)
		if timedOut.Load() {
			code, err := fail(nil)
			return true, code, err
		}
		if !ok {
			return true, waitError, fmt.Errorf("the pane of tab %s closed", tabTitle(w))
		}
		fmt.Fprintf(out, "exit %d\n", code)
		return true, waitExited, nil
	}

	// The agent may still be on its last turn: type only once it is done.
	for {
		if ok, code, err := gone(state); ok {
			return code, err
		}
		pNow := state.Panes[find(state)]
		agent, st, question := paneState(state, pNow)
		if st == "blocked" {
			fmt.Fprintf(out, "blocked: %s\n", question)
			return waitBlocked, nil
		}
		if agent == "" {
			return waitError, errors.New("the pane runs no agent")
		}
		if control.PromptReady(state, pNow) {
			break // the daemon resumes a parked agent and types the prompt once it is back
		}
		if state, err = watch.next(); err != nil {
			return fail(err)
		}
	}
	conn, err := dial()
	if err != nil {
		return waitError, err
	}
	defer conn.Close()
	sent := time.Now()
	if _, err := syncCLI(conn, proto.Prompt{Pane: pane, Text: msg, From: os.Getenv("PITWALL_PANE")}); err != nil {
		return waitError, err
	}
	if !*wait {
		return waitReached, nil
	}

	// This turn: an activity newer than the prompt, through to done, or
	// to idle once it ended without a reply. Snapshots coalesce, so
	// working may never show.
	var started atomic.Bool
	t := time.AfterFunc(startWait, func() {
		if !started.Load() {
			noStart.Store(true)
			watch.Close()
		}
	})
	defer t.Stop()
	for {
		if state, err = watch.next(); err != nil {
			return fail(err)
		}
		if ok, code, err := gone(state); ok {
			return code, err
		}
		if i := slices.IndexFunc(state.Activities, func(a model.Activity) bool { return a.PaneID == pane }); i >= 0 && state.Activities[i].UpdatedAt.After(sent) {
			started.Store(true)
		}
		if !started.Load() {
			continue
		}
		pNow := state.Panes[find(state)]
		_, st, question := paneState(state, pNow)
		switch {
		case st == "blocked":
			fmt.Fprintf(out, "blocked: %s\n", question)
			return waitBlocked, nil
		case control.PromptReady(state, pNow) && st != "parked":
			reply, err := readPane(conn, proto.Read{Pane: pane})
			if err != nil {
				return waitError, fmt.Errorf("the turn ended, but: %w", err)
			}
			fmt.Fprintln(out, reply)
			return waitReached, nil
		}
	}
}
