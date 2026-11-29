// Package pane runs one process in a PTY and feeds its output to a vt
// emulator.
package pane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/agentenv"
	"github.com/quanticstudios/pitwall/internal/vt"
)

type Config struct {
	ID         string
	Cmd        []string // empty means $SHELL
	Cwd        string
	Env        []string // added on top of os.Environ(); Start also sets PITWALL_PANE, TERM, COLORTERM
	Cols, Rows int
	NewVT      vt.NewFunc
}

type Pane struct {
	sys // the PTY as tty, and the process

	mu   sync.Mutex // guards vt and cell: the reader writes while clients snapshot and resize
	vt   vt.Emulator
	cell [2]int // a cell's pixel size in the window, 0 until SetCellSize

	dirty     chan struct{}
	exited    chan struct{} // closed once the process exits
	readDone  chan struct{}
	done      chan struct{} // closed once the process exits and its output is read
	exit      int           // written before exited closes
	closeOnce sync.Once

	hold    sync.Mutex    // guards paused and drainAt, and the deadlines they set
	paused  chan struct{} // non-nil while a handoff pauses the pane; Resume closes it
	parked  chan struct{} // the reader stops here for a pause
	drainAt time.Time     // the read deadline drain set; zero for none
}

// Shell is the program Start runs for a Config without Cmd.
func Shell() string {
	sh := os.Getenv("SHELL")
	if runtime.GOOS == "windows" {
		return windowsShell(sh, exec.LookPath)
	}
	if sh != "" {
		return sh
	}
	return "/bin/sh"
}

// windowsShell is $SHELL when it runs (Git Bash sets a POSIX path that does
// not), else the first of pwsh and Windows PowerShell on PATH, else cmd.
func windowsShell(sh string, look func(string) (string, error)) string {
	for _, s := range []string{sh, "pwsh.exe", "powershell.exe"} {
		if _, err := look(s); s != "" && err == nil {
			return s
		}
	}
	return "cmd.exe"
}

func Start(c Config) (*Pane, error) {
	argv := c.Cmd
	if len(argv) == 0 {
		argv = []string{Shell()}
	}
	env := append(environ(), c.Env...)
	env = append(env, "PITWALL_PANE="+c.ID, "TERM=xterm-256color", "COLORTERM=truecolor")

	s, err := spawn(c, argv, env)
	if err != nil {
		return nil, err
	}
	p := prepared(c, s)
	p.Start()
	return p, nil
}

// prepared builds a pane that reads nothing until Start.
func prepared(c Config, s sys) *Pane {
	p := &Pane{
		sys:      s,
		vt:       c.NewVT(c.Cols, c.Rows, s.tty),
		dirty:    make(chan struct{}, 1),
		exited:   make(chan struct{}),
		readDone: make(chan struct{}),
		done:     make(chan struct{}),
		parked:   make(chan struct{}),
	}
	if d, ok := p.vt.(interface{ SetDirtyFunc(func()) }); ok {
		// invariant: the callback holds the channel, not p. A method value
		// would let the emulator keep its own pane alive.
		dirty := p.dirty
		d.SetDirtyFunc(func() { signal(dirty) })
	}
	return p
}

// Start begins reading the PTY and watching the process of a pane from
// Prepare. Call it once.
func (p *Pane) Start() {
	go p.read()
	go p.wait()
}

// environ is os.Environ() without the variables that make nested tools think
// they already run inside tmux or zellij, or inside the agent or terminal
// session that started the daemon (agentenv), and without a worktree tab's
// ports when pitwall itself started from one of its panes.
func environ() []string {
	var out []string
	_, ported := os.LookupEnv("PITWALL_PORTS")
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "TMUX" || k == "TMUX_PANE" || strings.HasPrefix(k, "ZELLIJ") ||
			k == "PITWALL_PORTS" || k == "PITWALL_PORT_BASE" || k == "PITWALL_URL" || ported && k == "PORT" || agentenv.Marker(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// drainTimeout is how long output may still be read once the process is
// reaped. EOF normally comes first; this bounds the wait when a detached
// descendant holds the slave open.
const drainTimeout = 500 * time.Millisecond

func (p *Pane) read() {
	defer close(p.readDone)
	buf := make([]byte, 32*1024)
	for {
		n, err := p.tty.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.vt.Write(buf[:n])
			p.mu.Unlock()
			p.signal()
		}
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) && p.park() {
				continue
			}
			return // EIO once every holder of the slave is gone, or the drain deadline
		}
	}
}

// park holds the reader while a handoff pauses the pane and reports
// whether it did; a deadline without a pause is the drain's.
func (p *Pane) park() bool {
	p.hold.Lock()
	resume := p.paused
	p.hold.Unlock()
	if resume == nil {
		return false
	}
	p.parked <- struct{}{}
	<-resume
	return true
}

// Save is the emulator's handoff snapshot (vt.Save). Pause the pane first,
// or output may land after it.
func (p *Pane) Save() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return vt.Save(p.vt)
}

// wait observes the process exit without waiting for PTY EOF, which a detached
// descendant holding the slave can delay forever.
func (p *Pane) wait() {
	p.exit = p.reap()
	close(p.exited)
	p.drain()
	<-p.readDone
	p.tty.Close()
	// Nothing reads replies once the PTY is gone, so the emulator's reply
	// goroutines stop here instead of whenever the GC frees it.
	if c, ok := p.vt.(io.Closer); ok {
		c.Close()
	}
	close(p.done)
}

func (p *Pane) signal() { signal(p.dirty) }

func signal(dirty chan struct{}) {
	select {
	case dirty <- struct{}{}:
	default:
	}
}

// Write sends input bytes to the process.
func (p *Pane) Write(b []byte) (int, error) { return p.tty.Write(b) }

// Size limits for Resize: a side fits the kernel's uint16 and the cell count
// bounds the emulator's memory.
const (
	maxSide  = 1000
	maxCells = 500_000
)

// Resize sets the kernel and emulator sizes under one lock, so concurrent
// calls cannot leave the two disagreeing. Once the process has exited only
// the emulator resizes: its PTY is closed, and the screen is still shown.
func (p *Pane) Resize(cols, rows int) error {
	if cols < 1 || rows < 1 || cols > maxSide || rows > maxSide || cols*rows > maxCells {
		return fmt.Errorf("pane size %dx%d out of range", cols, rows)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
	default:
		if err := p.setSize(cols, rows); err != nil {
			return err
		}
	}
	p.vt.Resize(cols, rows)
	p.signal() // the snapshot changed size: a program that does not redraw sends no output
	return nil
}

// SetCellSize sets the pixel size of a cell in the window, which the next
// Resize reports to the PTY, and passes it to the emulator for images.
func (p *Pane) SetCellSize(w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cell = [2]int{w, h}
	if s, ok := p.vt.(interface{ SetCellSize(w, h int) }); ok {
		s.SetCellSize(w, h)
	}
}

// SetPalette passes a new terminal palette to the emulator.
func (p *Pane) SetPalette(pal vt.Palette) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.vt.(interface{ SetPalette(vt.Palette) }); ok {
		s.SetPalette(pal)
	}
}

// Image returns an image a frame's placement names; see vt.Image.
func (p *Pane) Image(key uint64) (vt.Image, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.vt.(interface{ Image(uint64) (vt.Image, bool) }); ok {
		return s.Image(key)
	}
	return vt.Image{}, false
}

func (p *Pane) Snapshot() vt.Grid {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.Snapshot()
}

func (p *Pane) SnapshotAt(off int) vt.Grid {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.SnapshotAt(off)
}

func (p *Pane) ScrollbackLen() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.ScrollbackLen()
}

func (p *Pane) ScrollbackPushed() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.ScrollbackPushed()
}

func (p *Pane) Search(query string, limit int) ([]vt.Match, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.Search(query, limit)
}

// SearchContext forwards the emulator's optional cancellable session search.
func (p *Pane) SearchContext(ctx context.Context, query string, limit int) ([]vt.SearchLine, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.vt.(interface {
		SearchContext(context.Context, string, int) ([]vt.SearchLine, bool)
	}); ok {
		return s.SearchContext(ctx, query, limit)
	}
	return nil, false
}

func (p *Pane) Text(sel vt.Selection) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.Text(sel)
}

// PromptOffset is the emulator's PromptOffset; off for an emulator
// without prompt marks.
func (p *Pane) PromptOffset(off, n int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m, ok := p.vt.(interface{ PromptOffset(off, n int) int }); ok {
		return m.PromptOffset(off, n)
	}
	return off
}

func (p *Pane) Modes() vt.Modes {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.Modes()
}

// Dirty has capacity 1 and is signalled after output lands in the emulator
// and after a resize.
func (p *Pane) Dirty() <-chan struct{} { return p.dirty }
func (p *Pane) Done() <-chan struct{}  { return p.done }

// ExitCode is the process's exit status once Done is closed, and -1 before
// that, when a signal killed it, or when an adopted process's status is unavailable.
func (p *Pane) ExitCode() int {
	select {
	case <-p.done:
		return p.exit
	default:
		return -1
	}
}

// Scrollback returns the pane's history and screen as plain text.
func (p *Pane) Scrollback() string {
	p.mu.Lock()
	build := vt.CaptureScrollback(p.vt)
	p.mu.Unlock()
	return build()
}

// ScrollbackFormatted returns the pane's history and screen in format
// ("text", "ansi" or "html"), keeping the last lines logical lines when
// lines > 0.
func (p *Pane) ScrollbackFormatted(format string, lines int, pal vt.Palette) (string, error) {
	p.mu.Lock()
	build, err := vt.CaptureScrollbackFormat(p.vt, format, lines, pal)
	p.mu.Unlock()
	if err != nil {
		return "", err
	}
	return build(), nil
}

// Commands returns the emulator's OSC 133 command blocks.
func (p *Pane) Commands() ([]vt.CommandBlock, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.vt.(interface {
		Commands() ([]vt.CommandBlock, bool)
	}); ok {
		return e.Commands()
	}
	return nil, false
}

// HasPromptMarks reports whether shell integration marks remain in history.
func (p *Pane) HasPromptMarks() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.vt.(interface{ HasPromptMarks() bool }); ok {
		return e.HasPromptMarks()
	}
	return false
}

// CaptureFrame captures the grid at off, modes, scrollback bounds, and prompt
// mark presence under a single lock.
func (p *Pane) CaptureFrame(off int) vt.Frame {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.vt.(interface{ CaptureFrame(int) vt.Frame }); ok {
		return c.CaptureFrame(off)
	}
	var pushed uint64
	if s, ok := p.vt.(interface{ ScrollbackPushed() uint64 }); ok {
		pushed = s.ScrollbackPushed()
	} else {
		pushed = uint64(p.vt.ScrollbackLen())
	}
	marked := false
	if m, ok := p.vt.(interface{ HasPromptMarks() bool }); ok {
		marked = m.HasPromptMarks()
	}
	return vt.Frame{
		Grid:         p.vt.SnapshotAt(off),
		Modes:        p.vt.Modes(),
		ScrollMax:    p.vt.ScrollbackLen(),
		ScrollPushed: pushed,
		PromptMarks:  marked,
	}
}

// WriteSeq returns the emulator's monotonic write/resize sequence number, or 0
// if the emulator does not expose one.
func (p *Pane) WriteSeq() uint64 {
	if s, ok := p.vt.(interface{ WriteSeq() uint64 }); ok {
		return s.WriteSeq()
	}
	return 0
}

// Title returns the terminal title without copying the grid when supported.
func (p *Pane) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.vt.(interface{ Title() string }); ok {
		return t.Title()
	}
	return p.vt.Snapshot().Title
}

// HistoryText captures the main screen and recent scrollback under the reader's lock.
func (p *Pane) HistoryText(limit int) (int, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return vt.HistoryText(p.vt, limit)
}

// Clear clears the pane's screen and scrollback while keeping the current
// prompt line. It does nothing and reports false on the alternate screen.
func (p *Pane) Clear() bool {
	p.mu.Lock()
	c, ok := p.vt.(interface{ Clear() bool })
	cleared := ok && c.Clear()
	p.mu.Unlock()
	if cleared {
		p.signal()
	}
	return cleared
}
