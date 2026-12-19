package pinned

import (
	"bytes"
	"errors"
	"os/exec"

	"github.com/quanticstudios/pitwall/internal/childproc"
)

// Cmd is an exec.Cmd that Command started in a held folder. Use its Start,
// Wait, Run, Output and CombinedOutput, not the embedded exec.Cmd's: they
// release what Command holds for the child (the Windows path chain, Git's
// folder handle) once Wait returns, and run Git's check after the run. A
// Cmd that is never started must be closed.
type Cmd struct {
	*exec.Cmd
	release []func()
	after   func(error) error
}

// Start starts c as exec.Cmd.Start does, under childproc's bounds: a
// process group on Unix, a job object on Windows.
func (c *Cmd) Start() error {
	release, err := childproc.Start(c.Cmd)
	if err != nil {
		c.done()
		return err
	}
	c.release = append(c.release, release)
	return nil
}

// Wait waits as exec.Cmd.Wait does, then runs Git's check and releases
// what c holds.
func (c *Cmd) Wait() error {
	err := c.Cmd.Wait()
	if c.after != nil {
		err = c.after(err)
	}
	c.done()
	return err
}

// Run starts c and waits for it.
func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}

// Output runs c and returns its standard output.
func (c *Cmd) Output() ([]byte, error) {
	if c.Stdout != nil {
		c.done()
		return nil, errors.New("pinned: Stdout already set")
	}
	var out bytes.Buffer
	c.Stdout = &out
	err := c.Run()
	return out.Bytes(), err
}

// CombinedOutput runs c and returns its standard output and error.
func (c *Cmd) CombinedOutput() ([]byte, error) {
	if c.Stdout != nil || c.Stderr != nil {
		c.done()
		return nil, errors.New("pinned: Stdout or Stderr already set")
	}
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return out.Bytes(), err
}

// Close releases what c holds without running it. It does nothing once
// Wait returned, or for a Cmd whose Start failed.
func (c *Cmd) Close() { c.done() }

func (c *Cmd) done() {
	for i := len(c.release) - 1; i >= 0; i-- {
		c.release[i]()
	}
	c.release = nil
}

// AfterWait runs f on Wait's error once the checks before it ran, and
// answers what f returns.
func (c *Cmd) AfterWait(f func(error) error) {
	prev := c.after
	c.after = func(err error) error {
		if prev != nil {
			err = prev(err)
		}
		return f(err)
	}
}

// failed is a Cmd whose Start answers err.
func failed(err error) *Cmd {
	return &Cmd{Cmd: &exec.Cmd{Err: err}}
}
