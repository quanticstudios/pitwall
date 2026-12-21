// Package codemode serves a single MCP execute tool over stdio.
package codemode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/nowindow"
)

// Server describes a trusted stdio MCP command.
type Server struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type process struct {
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	release func()
	in      io.WriteCloser
	out     io.ReadCloser
	lines   *bufio.Scanner
	id      int
	closed  bool
}

// start runs s with stderr going to stderr; a nil env inherits the proxy's.
func start(ctx context.Context, s Server, stderr io.Writer, env []string) (*process, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, s.Command, s.Args...)
	childproc.Bound(cmd)
	nowindow.Set(cmd)
	cmd.Stderr = stderr
	cmd.Env = env
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		cmd.Stdin.(io.Closer).Close()
		cancel()
		return nil, err
	}
	release, err := childproc.Start(cmd)
	if err != nil {
		// Windows can fail to create the job before cmd.Start owns the pipes.
		in.Close()
		out.Close()
		cmd.Stdin.(io.Closer).Close()
		cmd.Stdout.(io.Closer).Close()
		cancel()
		return nil, err
	}
	return &process{cmd: cmd, cancel: cancel, release: release, in: in, out: out, lines: scanner(out)}, nil
}

// head keeps the first 4 KiB written to it, where Go prints a fatal error's cause.
type head []byte

func (h *head) Write(b []byte) (int, error) {
	*h = append(*h, b[:min(len(b), 4096-len(*h))]...)
	return len(b), nil
}

func scanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(nil, 8<<20)
	return s
}

func (p *process) kill() {
	p.cancel()
	// A grandchild may still hold the other end of a pipe.
	p.out.Close()
	p.in.Close()
}

func (p *process) close() {
	if p.closed {
		return
	}
	p.closed = true
	p.in.Close()
	// The command gets 2 seconds to exit on EOF. Its tree ends before Wait reaps it,
	// so the process group (Unix) or job (Windows) still reaches what it left running.
	eof := make(chan struct{})
	go func() {
		io.Copy(io.Discard, p.out)
		close(eof)
	}()
	select {
	case <-eof:
	case <-time.After(2 * time.Second):
	}
	p.cmd.Cancel()
	p.cmd.Wait()
	p.cancel()
	p.release()
}

type object = map[string]any
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

var methodNotFound = rpcError{-32601, "method not found"}

func (p *process) request(method string, params object, result any) error {
	p.id++
	if err := json.NewEncoder(p.in).Encode(object{"jsonrpc": "2.0", "id": p.id, "method": method, "params": params}); err != nil {
		return err
	}
	for p.lines.Scan() {
		var r struct {
			ID     json.RawMessage
			Result json.RawMessage
			Error  *rpcError
			Method string
		}
		if err := json.Unmarshal(p.lines.Bytes(), &r); err != nil {
			return err
		}
		if r.ID == nil {
			continue
		}
		if r.Method != "" {
			reply := object{"jsonrpc": "2.0", "id": r.ID, "result": object{}}
			if r.Method != "ping" {
				delete(reply, "result")
				reply["error"] = methodNotFound
			}
			if err := json.NewEncoder(p.in).Encode(reply); err != nil {
				return err
			}
			continue
		}
		if string(r.ID) != fmt.Sprint(p.id) {
			return fmt.Errorf("unexpected response id")
		}
		if r.Error != nil {
			return fmt.Errorf("%s: %w", method, r.Error)
		}
		return json.Unmarshal(r.Result, result)
	}
	if err := p.lines.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

const version = "2025-06-18"

var info = object{"name": "pitwall-codemode", "version": "1"}

type schema struct {
	Type       any
	Required   []string
	Properties map[string]schema
	Items      *schema
}

func (s schema) ts() string {
	switch s.Type {
	case "integer", "number":
		return "number"
	case "boolean", "string", "null":
		return fmt.Sprint(s.Type)
	case "array":
		if s.Items != nil {
			return s.Items.ts() + "[]"
		}
		return "unknown[]"
	case "object":
		var fields []string
		for k, v := range s.Properties {
			label := key(k)
			if !slices.Contains(s.Required, k) {
				label += "?"
			}
			fields = append(fields, label+": "+v.ts())
		}
		sort.Strings(fields)
		return "{" + strings.Join(fields, ", ") + "}"
	}
	return "unknown"
}

var ident = regexp.MustCompile(`^[a-zA-Z_$][a-zA-Z_$0-9]*$`)

func key(k string) string {
	if ident.MatchString(k) {
		return k
	}
	b, _ := json.Marshal(k)
	return string(b)
}

func access(k string) string {
	if ident.MatchString(k) {
		return "." + k
	}
	return "[" + key(k) + "]"
}

type catalog map[string]map[string]string

func (p *process) discover(name string) (map[string]string, error) {
	var init struct{ ProtocolVersion string }
	if err := p.request("initialize", object{"protocolVersion": version, "clientInfo": info, "capabilities": object{}}, &init); err != nil {
		return nil, err
	}
	if err := json.NewEncoder(p.in).Encode(object{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return nil, err
	}
	tools := map[string]string{}
	params := object{}
	for {
		var page struct {
			Tools []struct {
				Name        string
				InputSchema schema
			}
			NextCursor string
		}
		if err := p.request("tools/list", params, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Tools {
			tools[t.Name] = "mcp" + access(name) + access(t.Name) + "(args: " + t.InputSchema.ts() + "): unknown"
		}
		if page.NextCursor == "" {
			return tools, nil
		}
		params["cursor"] = page.NextCursor
	}
}
