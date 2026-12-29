package race

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/gitenv"
	"github.com/quanticstudios/pitwall/internal/nowindow"
)

// Run runs check with sh in dir and returns its score: the last line of
// its stdout that is a number and nothing else. A nonzero exit, limit
// passing, a process that still holds the output open or no such line is
// an error that says so; once ctx ends the error is ctx's. Whatever check
// left running is stopped before Run returns.
func Run(ctx context.Context, dir, check string, limit time.Duration) (float64, error) {
	var score *float64
	stdout := &lines{each: func(s string) {
		if n, ok := number(s); ok && len(s) < maxLine { // a cut line may go on
			score = &n
		}
	}}
	err := Exec(ctx, dir, check, nil, limit, stdout)
	stdout.end()
	switch {
	case err != nil:
		return 0, err
	case score == nil:
		return 0, errors.New("no number: no line of its output is only a number")
	}
	return *score, nil
}

// Exec is Run without the score: stdout gets what check prints. vars are
// NAME=value pairs that replace those of pitwall's own environment.
func Exec(ctx context.Context, dir, check string, vars []string, limit time.Duration, stdout io.Writer) error {
	timed, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(timed, "sh", "-c", check)
	cmd.Dir, cmd.Env = dir, append(gitenv.Clean(os.Environ()), vars...)
	nowindow.Set(cmd)
	childproc.Bound(cmd)
	var said string // the last line on stderr
	stderr := &lines{each: func(s string) { said = cmp.Or(strings.TrimSpace(s), said) }}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	release, err := childproc.Start(cmd)
	if err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err = <-ended:
	case <-timed.Done():
		// why: once sh has exited, the context no longer stops what it left
		// running, and Wait still reads that output.
		childproc.StopRest(cmd)
		err = <-ended
	}
	late := timed.Err() != nil // before StopRest, which takes time of its own
	childproc.StopRest(cmd)    // or it would run beside the next measurement
	release()
	stderr.end()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case late:
		return fmt.Errorf("timed out after %s", limit)
	case errors.As(err, &exit):
		msg := fmt.Sprintf("exit %d", exit.ExitCode())
		if exit.ExitCode() < 0 {
			msg = exit.String() // a signal
		}
		if said != "" {
			msg += ": " + said
		}
		return errors.New(msg)
	case errors.Is(err, exec.ErrWaitDelay):
		// why: it was stopped, and might have printed the score.
		return errors.New("a process it started was still running and held its output open")
	}
	return err
}

// number is the finite decimal number s holds.
func number(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, "xX_") { // Go's own spellings
		return 0, false
	}
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// lines calls each with every line written to it, cut at maxLine bytes.
type lines struct {
	each func(string)
	buf  []byte
}

const maxLine = 4096

func (l *lines) Write(p []byte) (int, error) {
	for _, b := range p {
		if b == '\n' {
			l.end()
		} else if len(l.buf) < maxLine {
			l.buf = append(l.buf, b)
		}
	}
	return len(p), nil
}

// end ends the line being written, as the output's end does.
func (l *lines) end() {
	l.each(string(l.buf))
	l.buf = l.buf[:0]
}

var (
	slashes = regexp.MustCompile(`/(\.?/)+`)
	// before is what may stand before a file in a check: the start of a
	// word, or a folder only the shell knows, as in "$PWD"/, ${DIR}/ and
	// $(pwd)/, then any ./ and ../.
	before = `(^|[^\w./-]|(\$\w+|[)}` + "`" + `])["']?/)(\.\.?/)*`
)

// Names reports whether check names file, a path from the repository's
// top with forward slashes: the path itself, or its end after a cd or a
// folder only the shell knows.
//
// shortcut: files that make, npm or a script reads are not seen; run the
// check once under a file tracer when that matters.
func Names(check, file string) bool {
	check = slashes.ReplaceAllString(check, "/")
	for ok := true; ok; _, file, ok = strings.Cut(file, "/") {
		if regexp.MustCompile(before + regexp.QuoteMeta(file) + `($|[^\w./-])`).MatchString(check) {
			return true
		}
	}
	return false
}
