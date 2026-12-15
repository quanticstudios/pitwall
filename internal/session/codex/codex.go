// Package codex drives Codex through `codex app-server`: JSON-RPC over
// stdio, one object per line, one server per chat. docs/managed-sessions.md
// (#codex) is the design; method names are from the schema codex-cli
// 0.166.0 writes with `codex app-server generate-json-schema`.
package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/session"
)

// now is the clock behind event times; tests fix it.
var now = time.Now

// startTimeout bounds how long Start waits for initialize + thread open when
// the caller's context has no deadline.
var startTimeout = 30 * time.Second

// waitDelay bounds how long wait waits for stdout EOF after the server exits
// (for example, when a descendant inherited stdout).
const waitDelay = 2 * time.Second

// Restarts within a minute that a crashed server gets before Send refuses.
const maxRestarts = 3

// Provider starts `codex app-server` from PATH, or PITWALL_CODEX_COMMAND.
type Provider struct{}

func (Provider) Start(ctx context.Context, cfg session.Config, from session.Origin, emit func(session.Event)) (session.Driver, error) {
	if from.At != "" && !from.Fork || from.Fork && from.Resume == "" {
		return nil, session.ErrUnsupported // thread/fork cuts a copy; nothing cuts a thread in place
	}
	window, err := launchWindow(cfg.Traits)
	if err != nil {
		return nil, err
	}
	d := &driver{cfg: cfg, contextWindow: window, wasPlan: cfg.Mode == "plan", events: make(chan session.Event, 64), emitted: make(chan struct{}), requests: map[string]request{}}
	go func() {
		defer close(d.emitted)
		for e := range d.events {
			emit(e)
		}
	}()
	d.cmdMu.Lock()
	err = d.start(ctx, from)
	d.cmdMu.Unlock()
	if err != nil {
		d.Close(context.Background())
		return nil, err
	}
	return d, nil
}

// ValidateLaunchSettings checks settings that can be refused before a workspace is created.
func (Provider) ValidateLaunchSettings(_ string, traits *session.Traits) error {
	_, err := launchWindow(traits)
	return err
}

func launchWindow(t *session.Traits) (int64, error) {
	if t == nil {
		return 0, nil
	}
	if t.Thinking != nil || t.Ultracode != nil || t.CyberAccessProgram != nil {
		return 0, fmt.Errorf("Codex thinking, ultracode and cyberAccessProgram traits: %w", session.ErrUnsupported)
	}
	switch t.ContextWindow {
	case "", "default":
		return 0, nil
	case "1m":
		return 1_000_000, nil
	}
	n, err := strconv.ParseInt(t.ContextWindow, 10, 64)
	if err != nil || n <= 0 {
		return 0, &session.ProviderError{Op: "start", Message: "Codex contextWindow must be default, 1m or a positive token count"}
	}
	return n, nil
}

type driver struct {
	cfg           session.Config
	contextWindow int64 // fixed at thread open
	events        chan session.Event
	emitted       chan struct{} // closed when the last event reached emit

	cmdMu    sync.Mutex  // one start, send or close at a time
	restarts []time.Time // under cmdMu

	mu       sync.Mutex
	p        *proc // nil while no server runs
	thread   string
	model    string
	turn     string // the running turn's id
	compact  *compaction
	modelSet bool // Set changed model after thread/start
	modeSet  bool // Set changed permission mode after thread/start
	wasPlan  bool // thread entered plan mode and needs collaborationMode: default on exit
	closing  bool

	// What the stream has shown so far; only the reading goroutine of the
	// running server touches these.
	tools     map[string]*session.ToolCall
	phases    map[string]string
	streamed  map[string]bool
	unknown   map[string]bool
	lastUsage *session.Event // last EventUsage with ContextTokens, without Report

	requests map[string]request // under mu: open server requests by the request id pitwall gave them
}

type compaction struct {
	turn string
	done chan error
}

// proc is one app-server process.
type proc struct {
	cmd      *exec.Cmd
	cancel   context.CancelFunc
	stdin    io.WriteCloser
	stderr   *tail
	wmu      sync.Mutex
	next     int64            // under driver.mu
	calls    map[string]*call // under driver.mu; nil once the process ended
	stopping bool             // under driver.mu: pitwall ended it
	eof      chan struct{}
	done     chan struct{}
}

type call struct {
	method string
	reply  chan reply
}

type reply struct {
	result json.RawMessage
	err    error
}

// message is a JSON-RPC message either way. aide sends no "jsonrpc" field
// and the server does not need one.
type message struct {
	ID     any    `json:"id,omitempty"`
	Method string `json:"method,omitempty"`
	Params any    `json:"params,omitempty"`
	Result any    `json:"result,omitempty"`
	Error  any    `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (d *driver) post(e session.Event) {
	if e.CreatedAt == "" {
		e.CreatedAt = session.Stamp(now())
	}
	d.events <- e
}

// start runs a server and opens the thread: a new one, a resumed one, or a
// fork. The caller holds cmdMu.
func (d *driver) start(ctx context.Context, from session.Origin) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancelStart context.CancelFunc
		ctx, cancelStart = context.WithTimeout(ctx, startTimeout)
		defer cancelStart()
	}
	procCtx, procCancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, cmp.Or(d.cfg.Command, os.Getenv("PITWALL_CODEX_COMMAND"), "codex"), "app-server")
	childproc.Bound(cmd)
	cmd.WaitDelay = waitDelay
	cmd.Dir = d.cfg.Cwd
	cmd.Env = append(os.Environ(), d.cfg.Env...)
	p := &proc{cmd: cmd, cancel: procCancel, stderr: &tail{}, calls: map[string]*call{}, eof: make(chan struct{}), done: make(chan struct{})}
	cmd.Stderr = p.stderr
	var err error
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		procCancel()
		return err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		p.stdin.Close()
		procCancel()
		return err
	}
	cmd.Stdout = pw
	err = ctx.Err()
	if err == nil {
		err = cmd.Start()
	}
	pw.Close()
	if err != nil {
		pr.Close()
		p.stdin.Close()
		procCancel()
		return err
	}
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		p.stdin.Close()
		procCancel()
		cmd.Wait()
		pr.Close()
		return session.ErrClosed
	}
	d.p = p
	d.mu.Unlock()
	d.tools, d.phases, d.streamed, d.unknown, d.lastUsage = map[string]*session.ToolCall{}, map[string]string{}, map[string]bool{}, map[string]bool{}, nil
	d.post(session.Event{Type: session.EventStarted})
	go d.read(p, pr)
	go d.wait(p, pr)

	if err := d.open(ctx, p, from); err != nil {
		kill, cancel := context.WithCancel(context.Background())
		cancel()
		d.stop(kill, p)
		return err
	}
	return nil
}

func (d *driver) open(ctx context.Context, p *proc, from session.Origin) error {
	res, err := d.call(ctx, p, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "pitwall", "title": "pitwall", "version": "0"},
		"capabilities": map[string]bool{"experimentalApi": true},
	})
	if err != nil {
		return err
	}
	var init struct{ UserAgent string }
	json.Unmarshal(res, &init)
	if err := p.write(message{Method: "initialized"}); err != nil {
		return err
	}

	d.mu.Lock()
	mode, model := d.cfg.Mode, d.cfg.Model
	d.mu.Unlock()
	ap, rev, sb, _ := modePolicy(mode)
	params := map[string]any{"approvalPolicy": ap, "sandbox": sb}
	if d.contextWindow > 0 {
		params["config"] = map[string]int64{"model_context_window": d.contextWindow}
	}
	if rev != "" {
		params["approvalsReviewer"] = rev
	}
	if d.cfg.Cwd != "" {
		params["cwd"] = d.cfg.Cwd
	}
	if model != "" {
		params["model"] = model
	}
	method := "thread/start"
	switch {
	case from.Fork:
		// lastTurnId keeps the turns through it; the new thread's id
		// replaces the resume id below.
		method = "thread/fork"
		params["threadId"] = from.Resume
		if from.At != "" {
			params["lastTurnId"] = from.At
		}
	case from.Resume != "":
		method = "thread/resume"
		params["threadId"] = from.Resume
	}
	if res, err = d.call(ctx, p, method, params); err != nil {
		return err
	}
	var r struct {
		Thread struct{ ID string }
		Model  string
	}
	if json.Unmarshal(res, &r); r.Thread.ID == "" {
		return &session.ProviderError{Op: method, Message: "the response has no thread id"}
	}
	d.mu.Lock()
	d.model = r.Model
	d.mu.Unlock()
	d.post(session.Event{Type: session.EventResumeID, ResumeID: r.Thread.ID, Version: version(init.UserAgent)})
	d.skills(ctx, p, false)
	d.post(session.Event{Type: session.EventState, State: session.StateReady})
	return nil
}

// version is the CLI version in an app-server user agent,
// "codex_cli_rs/0.166.0 (Linux; x86_64) ...".
func version(userAgent string) string {
	_, v, _ := strings.Cut(userAgent, "/")
	v, _, _ = strings.Cut(v, " ")
	return v
}

// call sends a request and waits for its response.
func (d *driver) call(ctx context.Context, p *proc, method string, params any) (json.RawMessage, error) {
	d.mu.Lock()
	if p.calls == nil {
		d.mu.Unlock()
		return nil, session.ErrClosed
	}
	p.next++
	id := p.next
	c := &call{method: method, reply: make(chan reply, 1)}
	key := strconv.FormatInt(id, 10)
	p.calls[key] = c
	d.mu.Unlock()
	forget := func() {
		d.mu.Lock()
		delete(p.calls, key)
		d.mu.Unlock()
	}
	if err := p.write(message{ID: id, Method: method, Params: params}); err != nil {
		forget()
		return nil, err
	}
	select {
	case r := <-c.reply:
		return r.result, r.err
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

func (p *proc) write(m message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err = p.stdin.Write(append(b, '\n'))
	return err
}

// stop ends p: stdin closed, then the process group is killed when ctx ends.
func (d *driver) stop(ctx context.Context, p *proc) {
	d.mu.Lock()
	p.stopping = true
	d.mu.Unlock()
	p.stdin.Close()
	select {
	case <-p.done:
	case <-ctx.Done():
		p.cancel()
		<-p.done
	}
}

// read handles p's stdout lines until EOF.
func (d *driver) read(p *proc, stdout io.Reader) {
	defer close(p.eof)
	r := bufio.NewReader(stdout)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			d.handle(p, line)
		}
		if err != nil {
			return
		}
	}
}

// wait reaps p, drains stdout (bounded by waitDelay so a descendant holding
// stdout cannot wedge Close), and reports the exit.
func (d *driver) wait(p *proc, stdout io.Closer) {
	defer p.cancel()
	p.cmd.Wait()
	select {
	case <-p.eof:
	case <-time.After(waitDelay):
		stdout.Close()
		<-p.eof
	}
	stdout.Close()
	code := -1
	if st := p.cmd.ProcessState; st != nil {
		code = st.ExitCode() // -1 on a signal
	}

	d.mu.Lock()
	calls, stopping := p.calls, p.stopping
	p.calls = nil
	d.mu.Unlock()
	msg := fmt.Sprintf("Codex app-server exited (code %d)", code)
	if t := strings.TrimSpace(p.stderr.String()); t != "" {
		msg += ": " + t
	}
	for _, c := range calls {
		c.reply <- reply{err: fmt.Errorf("%w: %s", session.ErrClosed, msg)}
	}
	exited := session.Event{Type: session.EventExited, ExitCode: &code}
	if stopping && code == -1 {
		exited.ExitCode = nil
	}
	if !stopping {
		d.post(session.Event{Type: session.EventError, Message: msg})
	}
	d.post(exited)

	d.mu.Lock()
	d.p, d.turn, d.compact = nil, "", nil
	clear(d.requests) // session.exited resolves them in the snapshot
	d.mu.Unlock()
	close(p.done)
}

func (d *driver) handle(p *proc, line []byte) {
	var m struct {
		ID     json.RawMessage
		Method string
		Params json.RawMessage
		Result json.RawMessage
		Error  *rpcError
	}
	if json.Unmarshal(line, &m) != nil {
		return
	}
	switch {
	case m.Method == "" && m.ID != nil:
		d.mu.Lock()
		c := p.calls[string(m.ID)]
		delete(p.calls, string(m.ID))
		if c != nil && m.Error == nil {
			switch c.method {
			case "turn/start":
				// A second Send sees the active turn before turn/started.
				var r struct{ Turn struct{ ID string } }
				json.Unmarshal(m.Result, &r)
				d.turn = r.Turn.ID
			case "thread/start", "thread/resume", "thread/fork":
				// A goal notification can follow the response before open wakes.
				var r struct{ Thread struct{ ID string } }
				json.Unmarshal(m.Result, &r)
				d.thread = r.Thread.ID
			}
		}
		d.mu.Unlock()
		if c == nil {
			return
		}
		if m.Error != nil {
			if rpcUnsupported(m.Error) {
				c.reply <- reply{err: fmt.Errorf("%s: %s: %w", c.method, m.Error.Message, session.ErrUnsupported)}
				return
			}
			c.reply <- reply{err: &session.ProviderError{Op: c.method, Message: m.Error.Message}}
			return
		}
		c.reply <- reply{result: m.Result}
	case m.ID != nil:
		d.request(p, m.ID, m.Method, m.Params)
	default:
		d.notify(m.Method, m.Params)
	}
}

// tail keeps the last 4 KB written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if n := len(t.buf) - 4096; n > 0 {
		t.buf = t.buf[n:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func (d *driver) Send(ctx context.Context, m session.Message) (string, error) {
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()
	d.mu.Lock()
	p := d.p
	ended := p != nil && p.calls == nil
	d.mu.Unlock()
	if ended {
		<-p.done // its exit is being reported; then no server runs
	}
	d.mu.Lock()
	p, closing, busy := d.p, d.closing, d.turn != "" || d.compact != nil
	d.mu.Unlock()
	switch {
	case closing:
		return "", session.ErrClosed
	case busy:
		return "", session.ErrBusy
	case p == nil:
		if err := d.restart(ctx); err != nil {
			return "", err
		}
		d.mu.Lock()
		p = d.p
		d.mu.Unlock()
	}

	d.mu.Lock()
	thread, model, curModel, effort, mode, serviceTier, modelSet, modeSet, wasPlan := d.thread, d.cfg.Model, d.model, d.cfg.Effort, d.cfg.Mode, d.cfg.ServiceTier, d.modelSet, d.modeSet, d.wasPlan
	d.mu.Unlock()
	in, err := input(m)
	if err != nil {
		return "", err
	}
	params := map[string]any{"threadId": thread, "input": in}
	if m.ID != "" {
		params["clientUserMessageId"] = m.ID
	}
	if modelSet && model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort // thread/start has no effort field
	}
	if serviceTier != "" {
		params["serviceTier"] = serviceTier
	}
	if modeSet {
		ap, rev, _, sp := modePolicy(mode)
		params["approvalPolicy"] = ap
		params["approvalsReviewer"] = cmp.Or(rev, "user")
		params["sandboxPolicy"] = sp
	}
	collab := ""
	switch {
	case mode == "plan":
		collab = "plan"
	case wasPlan:
		collab = "default"
	}
	if collab != "" {
		settings := map[string]any{}
		if m := cmp.Or(model, curModel); m != "" {
			settings["model"] = m
		}
		if effort != "" {
			settings["reasoning_effort"] = effort
		}
		params["collaborationMode"] = map[string]any{"mode": collab, "settings": settings}
	}
	res, err := d.call(ctx, p, "turn/start", params)
	if err != nil {
		return "", err
	}
	if collab != "" {
		d.mu.Lock()
		d.wasPlan = collab == "plan"
		d.mu.Unlock()
	}
	var r struct{ Turn struct{ ID string } }
	json.Unmarshal(res, &r)
	return r.Turn.ID, nil
}

// input is m as turn/start and turn/steer take it: a skill item first, as
// aide's buildCodexTurnInput puts it.
func input(m session.Message) ([]map[string]string, error) {
	var in []map[string]string
	if m.Skill != nil && m.Skill.Path != "" {
		in = append(in, map[string]string{"type": "skill", "name": m.Skill.Name, "path": m.Skill.Path})
	}
	text := m.Text
	for _, doc := range m.Documents {
		extracted, err := extractDocText(doc)
		if err != nil {
			return nil, err
		}
		switch {
		case extracted != "" && doc.Path != "":
			text += fmt.Sprintf("\n[Attached document %s saved at %s]\n%s", doc.Name, doc.Path, extracted)
		case extracted != "":
			text += fmt.Sprintf("\n[Attached document %s]\n%s", doc.Name, extracted)
		case doc.Path != "":
			text += fmt.Sprintf("\n[Attached document %s saved at %s]", doc.Name, doc.Path)
		}
	}
	in = append(in, map[string]string{"type": "text", "text": text})
	for _, im := range m.Images {
		if im.Path != "" {
			in = append(in, map[string]string{"type": "localImage", "path": im.Path})
		} else {
			in = append(in, map[string]string{"type": "image", "url": "data:" + im.MimeType + ";base64," + base64.StdEncoding.EncodeToString(im.Data)})
		}
	}
	return in, nil
}

// restart starts a server for the thread a crashed one had open.
func (d *driver) restart(ctx context.Context) error {
	t := now()
	recent := d.restarts[:0]
	for _, at := range d.restarts {
		if t.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	d.restarts = recent
	if len(recent) >= maxRestarts {
		return &session.ProviderError{Op: "restart", Message: fmt.Sprintf("Codex app-server crashed %d times in the last minute", len(recent))}
	}
	d.restarts = append(d.restarts, t)
	d.mu.Lock()
	thread := d.thread
	d.mu.Unlock()
	return d.start(ctx, session.Origin{Resume: thread})
}

func (d *driver) Steer(ctx context.Context, m session.Message) error {
	if m.Skill != nil {
		return session.ErrUnsupported // aide: provider skills cannot steer an active Codex turn
	}
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()
	return d.steer(ctx, m)
}

// steer adds m to the running turn. The caller holds cmdMu.
func (d *driver) steer(ctx context.Context, m session.Message) error {
	d.mu.Lock()
	p, thread, turn, closing := d.p, d.thread, d.turn, d.closing
	d.mu.Unlock()
	switch {
	case closing:
		return session.ErrClosed
	case p == nil || turn == "":
		return session.ErrIdle
	}
	in, err := input(m)
	if err != nil {
		return err
	}
	params := map[string]any{"threadId": thread, "expectedTurnId": turn, "input": in}
	if m.ID != "" {
		params["clientUserMessageId"] = m.ID
	}
	_, err = d.call(ctx, p, "turn/steer", params)
	return err
}

// Interrupt asks the server to stop the turn; turn/completed with status
// interrupted ends it.
func (d *driver) Interrupt(ctx context.Context) error {
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()
	return d.interrupt(ctx)
}

func rpcUnsupported(e *rpcError) bool {
	return e.Code == -32601 || (e.Code == -32600 && strings.Contains(e.Message, "unknown variant"))
}

// Compact waits for the turn started by thread/compact/start to finish.
// Codex's RPC takes no instructions; non-empty instructions return ErrUnsupported.
func (d *driver) Compact(ctx context.Context, instructions string) error {
	if strings.TrimSpace(instructions) != "" {
		return fmt.Errorf("codex compact instructions: %w", session.ErrUnsupported)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	p, op, err := d.startCompaction(ctx)
	if err != nil {
		return err
	}
	select {
	case err := <-op.done:
		return err
	case <-p.done:
		return session.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *driver) startCompaction(ctx context.Context) (*proc, *compaction, error) {
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()
	d.mu.Lock()
	p, thread := d.p, d.thread
	switch {
	case d.closing || p == nil || thread == "":
		d.mu.Unlock()
		return nil, nil, session.ErrClosed
	case d.turn != "" || d.compact != nil:
		d.mu.Unlock()
		return nil, nil, session.ErrBusy
	}
	op := &compaction{done: make(chan error, 1)}
	d.compact = op
	d.mu.Unlock()
	_, err := d.call(ctx, p, "thread/compact/start", map[string]string{"threadId": thread})
	if err != nil && ctx.Err() == nil {
		d.mu.Lock()
		if d.compact == op {
			d.compact = nil
		}
		d.mu.Unlock()
	}
	return p, op, err
}

// SetGoal updates or clears the thread's structured goal via thread/goal/set
// or thread/goal/clear.
func (d *driver) SetGoal(ctx context.Context, goal string) error {
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()
	d.mu.Lock()
	p, thread, closing := d.p, d.thread, d.closing
	d.mu.Unlock()
	if closing || p == nil || thread == "" {
		return session.ErrClosed
	}
	if goal == "" {
		_, err := d.call(ctx, p, "thread/goal/clear", map[string]any{"threadId": thread, "origin": "user"})
		return err
	}
	_, err := d.call(ctx, p, "thread/goal/set", map[string]any{"threadId": thread, "objective": goal, "origin": "user"})
	return err
}

// interrupt stops the running turn. The caller holds cmdMu.
func (d *driver) interrupt(ctx context.Context) error {
	d.mu.Lock()
	p, thread, turn := d.p, d.thread, d.turn
	d.mu.Unlock()
	if p == nil || turn == "" {
		return nil
	}
	_, err := d.call(ctx, p, "turn/interrupt", map[string]string{"threadId": thread, "turnId": turn})
	return err
}

// modePolicy maps a pitwall permission mode to Codex's approvalPolicy,
// optional approvalsReviewer, thread/start sandbox string, and turn/start
// sandboxPolicy object. Explicit "default" keeps pre-branch on-request +
// workspace-write semantics for older clients.
func modePolicy(mode string) (approvalPolicy, approvalsReviewer, sandbox string, sandboxPolicy map[string]any) {
	switch mode {
	case "", "default", "acceptEdits":
		return "on-request", "", "workspace-write", map[string]any{"type": "workspaceWrite"}
	case "auto":
		return "on-request", "auto_review", "workspace-write", map[string]any{"type": "workspaceWrite"}
	case "readOnly":
		return "untrusted", "user", "read-only", map[string]any{"type": "readOnly"}
	case "bypassPermissions":
		return "never", "", "danger-full-access", map[string]any{"type": "dangerFullAccess"}
	case "plan":
		return "on-request", "", "read-only", map[string]any{"type": "readOnly"}
	default:
		return "on-request", "", "workspace-write", map[string]any{"type": "workspaceWrite"}
	}
}

func hasTraits(t *session.Traits) bool {
	return t != nil && (t.Thinking != nil || t.ContextWindow != "" || t.Ultracode != nil || t.CyberAccessProgram != nil)
}

const maxExtractedDoc = 256 << 10

func extractDocText(doc session.Document) (string, error) {
	var raw string
	switch doc.MimeType {
	case "text/plain":
		raw = string(doc.Data)
	case "application/pdf":
		if len(doc.Data) == 0 {
			return "", nil
		}
		bin, err := exec.LookPath("pdftotext")
		if err != nil {
			return "", fmt.Errorf("PDF attachments on Codex require optional pdftotext on PATH: %w", session.ErrUnsupported)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-", "-")
		cmd.Stdin = bytes.NewReader(doc.Data)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("pdftotext failed for %s: %w", cmp.Or(doc.Name, "document"), err)
		}
		raw = out.String()
	default:
		return "", nil
	}
	raw = strings.TrimSpace(raw)
	if len(raw) > maxExtractedDoc {
		raw = raw[:maxExtractedDoc]
	}
	return raw, nil
}

// Set updates model, effort and permission mode for the next turn (and
// any restart after a crash).
func (d *driver) Set(ctx context.Context, s session.Settings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if hasTraits(s.Traits) {
		return fmt.Errorf("Codex live model traits (contextWindow is start-only): %w", session.ErrUnsupported)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing {
		return session.ErrClosed
	}
	if s.Model != "" {
		d.cfg.Model = s.Model
		d.model = s.Model
		d.modelSet = true
	}
	if s.Effort != "" {
		d.cfg.Effort = s.Effort
	}
	if s.Mode != "" {
		if d.cfg.Mode == "plan" || s.Mode == "plan" {
			d.wasPlan = true
		}
		d.cfg.Mode = s.Mode
		d.modeSet = true
	}
	if s.ServiceTier != "" {
		d.cfg.ServiceTier = s.ServiceTier
	}
	return nil
}

// PID is the provider process's id, for the Servers panel: what it
// started is the chat's.
// The app-server restarts after a crash, so it is read each time; 0
// while none runs.
func (d *driver) PID() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.p == nil || d.p.cmd.Process == nil {
		return 0
	}
	return d.p.cmd.Process.Pid
}

func (d *driver) Close(ctx context.Context) error {
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return nil
	}
	d.closing = true
	p := d.p
	d.mu.Unlock()
	if p != nil {
		d.stop(ctx, p)
	}
	// A command in flight fails once its server is gone; wait it out so no
	// event follows the close of the channel.
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()
	close(d.events)
	<-d.emitted
	return nil
}

func logUnknown(d *driver, method string) {
	if !d.unknown[method] {
		d.unknown[method] = true
		log.Printf("codex: chat %s: unhandled notification %s", d.cfg.ID, method)
	}
}
