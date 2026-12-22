package codemode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type proxy struct {
	servers  map[string]Server
	tools    catalog
	children map[string]*process
}

func (p *proxy) connect(lifetime, ctx context.Context, name string) error {
	child, err := start(lifetime, p.servers[name], os.Stderr, nil)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, child.kill)
	tools, err := child.discover(name)
	if !stop() || err != nil {
		child.close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	p.tools[name] = tools
	p.children[name] = child
	return nil
}

// Serve handles one request at a time and reaps all children at EOF.
func Serve(ctx context.Context, servers map[string]Server, timeout time.Duration, in io.Reader, out io.Writer) error {
	p := proxy{servers, catalog{}, map[string]*process{}}
	defer func() {
		for _, child := range p.children {
			child.close()
		}
	}()
	for name := range servers {
		startup, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := p.connect(ctx, startup, name)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// The other servers stay usable; this one is left out of the catalog.
			fmt.Fprintf(os.Stderr, "pitwall codemode: %v\n", err)
		}
	}
	lines := scanner(in)
	for lines.Scan() {
		var q struct {
			JSONRPC string
			ID      json.RawMessage
			Method  string
			Params  json.RawMessage
		}
		reply := object{"jsonrpc": "2.0", "id": nil}
		if err := json.Unmarshal(lines.Bytes(), &q); err != nil && !json.Valid(lines.Bytes()) {
			reply["error"] = rpcError{-32700, "parse error"}
		} else if err != nil || q.JSONRPC != "2.0" || q.Method == "" {
			if err == nil && q.ID != nil {
				reply["id"] = q.ID
			}
			reply["error"] = rpcError{-32600, "invalid request"}
		} else if q.ID == nil {
			continue
		} else {
			reply["id"] = q.ID
			switch q.Method {
			case "initialize":
				var params struct{ ProtocolVersion string }
				json.Unmarshal(q.Params, &params)
				v := params.ProtocolVersion
				switch v {
				case "2024-11-05", "2025-03-26", "2025-11-25":
				default:
					v = version
				}
				reply["result"] = object{"protocolVersion": v, "serverInfo": info, "capabilities": object{"tools": object{}}}
			case "ping":
				reply["result"] = object{}
			case "tools/list":
				var decl []string
				for _, tools := range p.tools {
					for _, d := range tools {
						decl = append(decl, d)
					}
				}
				sort.Strings(decl)
				reply["result"] = object{"tools": []object{{
					"name":        "execute",
					"description": "JavaScript function body. Return a JSON value. Calls are synchronous and return structuredContent or content.\n" + strings.Join(decl, "\n"),
					"inputSchema": object{
						"type":       "object",
						"required":   []string{"code"},
						"properties": object{"code": object{"type": "string"}},
					},
				}}}
			case "tools/call":
				var call struct {
					Name      string
					Arguments struct{ Code string }
				}
				if json.Unmarshal(q.Params, &call) != nil || call.Name != "execute" || call.Arguments.Code == "" {
					reply["error"] = rpcError{-32602, "expected execute with arguments.code"}
				} else {
					run, cancel := context.WithTimeout(ctx, timeout)
					reply["result"] = p.execute(ctx, run, call.Arguments.Code)
					cancel()
				}
			default:
				reply["error"] = methodNotFound
			}
		}
		if err := json.NewEncoder(out).Encode(reply); err != nil {
			return err
		}
	}
	return lines.Err()
}

// oom matches how the Go runtime (or, under -race, TSan) dies at the OS memory
// limit or the stack cap; Windows reports a refused commit as failed to commit pages.
// A runtime fault dump whose faulting frame is a span queue method is Go 1.27's
// GC writing through the nil ring runtime.newSpanSPMC keeps when its mmap fails
// at RLIMIT_DATA; any other fault, or a Go nil-pointer panic, is not a memory limit.
var oom = regexp.MustCompile(`out of memory|cannot allocate memory|failed to allocate|failed to commit pages|stack exceeds|(?m:^SIGSEGV: segmentation violation\nPC=.*\n\ngoroutine .*\nruntime\.\(\*span(?:Queue|SPMC)\)\.)`)

// oomWatch is the interpreter's stderr. It ends the interpreter as soon as
// the runtime reports running out of memory, without waiting for an exit:
// on Windows the runtime first commits all the job allows, so the exit can
// hang with no commit left.
type oomWatch struct {
	head
	kill context.CancelFunc
}

func (w *oomWatch) Write(b []byte) (int, error) {
	n, err := w.head.Write(b)
	if oom.Match(w.head) {
		w.kill()
	}
	return n, err
}

func errorText(msg string) string {
	n := min(len(msg), 4096)
	for n > 0 && n < len(msg) && !utf8.RuneStart(msg[n]) {
		n--
	}
	return msg[:n]
}

func failure(kind, msg string) object {
	b, _ := json.Marshal(object{"error": kind, "message": errorText(msg)})
	return object{"isError": true, "content": []object{{"type": "text", "text": string(b)}}}
}

func (p *proxy) execute(lifetime, ctx context.Context, code string) object {
	exe, err := os.Executable()
	if err != nil {
		return failure("InterpreterError", err.Error())
	}
	dead, kill := context.WithCancel(ctx)
	defer kill()
	stderr := oomWatch{kill: kill}
	// The interpreter gets no environment: nothing in it is a script's business.
	w, err := start(dead, Server{exe, []string{"codemode", "--interpreter"}}, &stderr, []string{})
	if err != nil {
		return failure("InterpreterError", err.Error())
	}
	defer w.close()
	defer func() {
		// The interpreter's own notes reach the proxy's log; a crash dump does not.
		if first, _, _ := bytes.Cut(stderr.head, []byte("\n")); bytes.HasPrefix(first, []byte("pitwall codemode: ")) {
			fmt.Fprintf(os.Stderr, "%s\n", first)
		}
	}()
	defer w.cancel()
	enc := json.NewEncoder(w.in)
	deadline, _ := ctx.Deadline()
	if err = enc.Encode(job{code, p.tools, time.Until(deadline)}); err != nil {
		return failure("InterpreterError", err.Error())
	}
	calls := 0
	for w.lines.Scan() {
		if ctx.Err() != nil {
			break
		}
		var m message
		if err = json.Unmarshal(w.lines.Bytes(), &m); err != nil {
			return failure("InterpreterError", err.Error())
		}
		if m.Tool == "" {
			if m.MemoryLimit {
				return failure("MemoryLimitExceeded", fmt.Sprintf("maximum %d bytes of heap and %d bytes of stack", maxMemory, maxStack))
			}
			if m.TooLarge {
				return failure("OutputLimitExceeded", fmt.Sprintf("maximum %d bytes", maxOutput))
			}
			if m.Error != "" {
				return failure("ScriptError", m.Error)
			}
			return object{"content": []object{{"type": "text", "text": m.Text}}}
		}
		calls++
		if calls > 50 {
			return failure("ToolCallLimitExceeded", "maximum 50 calls")
		}
		if p.children[m.Server] == nil && p.tools[m.Server] != nil {
			if err := p.connect(lifetime, ctx, m.Server); err != nil {
				if ctx.Err() != nil || enc.Encode(message{Error: err.Error()}) != nil {
					break
				}
				continue
			}
		}
		child := p.children[m.Server]
		if p.tools[m.Server][m.Tool] == "" {
			return failure("UnknownTool", m.Tool)
		}
		var result struct {
			StructuredContent, Content json.RawMessage
			IsError                    bool
		}
		stop := context.AfterFunc(ctx, child.kill)
		err = child.request("tools/call", object{"name": m.Tool, "arguments": m.Args}, &result)
		if !stop() {
			child.close()
			delete(p.children, m.Server)
			break
		}
		r := message{Text: string(result.StructuredContent)}
		if r.Text == "" || r.Text == "null" {
			r.Text = string(result.Content)
		}
		if err != nil {
			if _, ok := errors.AsType[*rpcError](err); !ok {
				child.close()
				delete(p.children, m.Server)
			}
			r.Error = err.Error()
		} else if result.IsError {
			r.Error = r.Text
		}
		if enc.Encode(r) != nil {
			break
		}
	}
	if ctx.Err() != nil {
		return failure("Timeout", "execution deadline exceeded")
	}
	if err := w.lines.Err(); err != nil {
		return failure("InterpreterError", err.Error())
	}
	// Wait has copied all of stderr once close returns.
	w.close()
	if oom.Match(stderr.head) {
		return failure("MemoryLimitExceeded", fmt.Sprintf("maximum %d bytes of heap and %d bytes of stack", maxMemory, maxStack))
	}
	first, _, _ := bytes.Cut(stderr.head, []byte("\n"))
	return failure("InterpreterError", strings.TrimSpace("interpreter exited without a result "+string(first)))
}
