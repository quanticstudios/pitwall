package codemode_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/codemode"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "codemode":
			if os.Getenv("CODEMODE_TEST_ENV") != "" {
				fmt.Println(`{"Text":"\"leaked\""}`)
				os.Exit(0)
			}
			in := bufio.NewReader(os.Stdin)
			if b, _ := in.Peek(len(wedged)); string(b) == wedged {
				// How Go on Windows ends at the job's commit limit: the fatal error, then an exit that never finishes.
				fmt.Fprintln(os.Stderr, "fatal error: runtime: failed to commit pages")
				time.Sleep(time.Minute)
			}
			for marker, c := range dumps {
				if b, _ := in.Peek(len(`{"Code":"` + marker)); string(b) == `{"Code":"`+marker {
					fmt.Fprint(os.Stderr, c.dump)
					os.Exit(2)
				}
			}
			codemode.Worker(in, os.Stdout)
			os.Exit(0)
		case "stall":
			time.Sleep(time.Minute)
			os.Exit(1)
		case "fake":
			if len(os.Args) > 3 {
				helper := exec.Command(os.Args[0], "stall")
				if helper.Start() != nil || os.WriteFile(os.Args[3], fmt.Append(nil, helper.Process.Pid), 0600) != nil {
					os.Exit(1)
				}
			}
			dec := json.NewDecoder(os.Stdin)
			for {
				var q struct {
					ID     int
					Method string
					Params struct {
						Cursor    string
						Name      string
						Arguments struct{ N int }
					}
				}
				if dec.Decode(&q) != nil {
					os.WriteFile(os.Args[2], nil, 0600)
					os.Exit(0)
				}
				var result any
				switch q.Method {
				case "initialize":
					if _, err := os.Stat(os.Args[2] + ".offline"); err == nil {
						os.Exit(1)
					}
					result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
				case "notifications/initialized":
					continue
				case "tools/list":
					if _, err := os.Stat(os.Args[2] + ".removed"); err == nil {
						result = json.RawMessage(`{"tools":[]}`)
						break
					}
					if q.Params.Cursor == "second" {
						result = json.RawMessage(`{"tools":[{"name":"read-text","inputSchema":{"type":"object","properties":{"line-ids":{"type":"array","items":{"type":"integer"}},"n":{"type":"number"}}}}]}`)
						break
					}
					fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}
{"jsonrpc":"2.0","method":"ping","id":"ping"}
{"jsonrpc":"2.0","method":"roots/list","id":"roots"}`)
					for _, id := range []string{"ping", "roots"} {
						var reply struct {
							ID     string
							Result json.RawMessage
							Error  struct{ Code int }
						}
						if dec.Decode(&reply) != nil || reply.ID != id || (id == "ping" && string(reply.Result) != "{}") || (id == "roots" && reply.Error.Code != -32601) {
							os.Exit(1)
						}
					}
					result = json.RawMessage(`{"nextCursor":"second","tools":[{"name":"numbers","inputSchema":{"type":"object"}},{"name":"double","inputSchema":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}}]}`)
				case "tools/call":
					value := any([]int{1, 2, 3})
					if q.Params.Name == "read-text" {
						result = map[string]any{"structuredContent": nil, "content": []any{map[string]any{"type": "text", "text": "sample"}}, "isError": q.Params.Arguments.N < 0}
						break
					}
					if q.Params.Arguments.N == -3 || q.Params.Arguments.N == -4 {
						suffix := ".offline"
						if q.Params.Arguments.N == -4 {
							suffix = ".removed"
						}
						if os.WriteFile(os.Args[2]+suffix, nil, 0600) != nil {
							os.Exit(1)
						}
						os.Exit(0)
					}
					if q.Params.Arguments.N == -2 {
						q.ID++
					}
					if q.Params.Name == "double" {
						if q.Params.Arguments.N == -1 {
							os.WriteFile(os.Args[2]+".blocked", nil, 0600)
							time.Sleep(time.Minute)
						}
						value = q.Params.Arguments.N * 2
					}
					result = map[string]any{"structuredContent": map[string]any{"value": value}, "content": []any{}}
				}
				json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
			}
		}
	}
	os.Exit(m.Run())
}

func run(t *testing.T, code string, timeout time.Duration) string {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "closed")
	var in, out bytes.Buffer
	in.WriteString(`{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`)
	fmt.Fprintf(&in, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"execute","arguments":{"code":%q}}}`+"\n", code)
	err := codemode.Serve(t.Context(), map[string]codemode.Server{"math": {Command: os.Args[0], Args: []string{"fake", marker}}}, timeout, &in, &out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"id":"a"`) || !strings.Contains(lines[1], "mcp.math.double") || !strings.Contains(lines[1], "n: number") {
		t.Fatal(out.String())
	}
	var list struct {
		Result struct {
			Tools []struct{ Description string }
		}
	}
	if err := json.Unmarshal([]byte(lines[1]), &list); err != nil || len(list.Result.Tools) != 1 || !strings.Contains(list.Result.Tools[0].Description, `mcp.math["read-text"](args: {"line-ids"?: number[], n?: number}): unknown`) {
		t.Fatal(lines[1])
	}
	return lines[2]
}

func TestChain(t *testing.T) {
	got := run(t, `return mcp.math.numbers().value.filter(n=>n>1).map(n=>mcp.math.double({n}).value)`, 5*time.Second)
	if !strings.Contains(got, `"text":"[4,6]"`) {
		t.Fatal(got)
	}
}

func TestLimits(t *testing.T) {
	for _, tc := range []struct {
		name, code, want string
		timeout          time.Duration
	}{
		{"calls", `try { for(let i=0;i<51;i++) mcp.math.numbers() } catch(e) {} return true`, "ToolCallLimitExceeded", 5 * time.Second},
		{"timeout", `while(true){}`, "Timeout", 200 * time.Millisecond},
		{"output", `return "x".repeat(65537)`, "OutputLimitExceeded", 5 * time.Second},
		{"memory", `const a=[]; for(;;) a.push(new Uint8Array(1<<24))`, "MemoryLimitExceeded", 20 * time.Second},
		{"buffer", `return new Uint8Array(768<<20).fill(1).length`, "MemoryLimitExceeded", 20 * time.Second},
		{"repeat", `let s="x".repeat(2**20); return s.repeat(3000).length`, "MemoryLimitExceeded", 20 * time.Second},
		{"native recursion", `let a=[];for(let i=0;i<1e6;i++)a=[a];return String(a).length`, "MemoryLimitExceeded", 20 * time.Second},
		{"stack overflow", `function f(){return [1].map(f)} return f()`, "Maximum call stack size exceeded", 5 * time.Second},
		{"args", `return mcp.math.numbers(null)`, "invalid arguments", 5 * time.Second},
		{"large args", `return mcp.math.numbers({x:"x".repeat(8388608)})`, "token too long", 15 * time.Second},
		{"script", `throw new Error("bad input")`, "ScriptError", 5 * time.Second},
		{"globals", `return [typeof process,typeof require,typeof env,typeof fetch,typeof XMLHttpRequest, typeof readFile].every(x=>x==="undefined")`, `"text":"true"`, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "darwin" && (tc.name == "buffer" || tc.name == "repeat") {
				t.Skip("macOS has no OS memory limit (limit_other.go)")
			}
			got := run(t, tc.code, tc.timeout)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("%.200s", got)
			}
		})
	}
}

const wedged = `{"Code":"/*wedged*/"`

// An interpreter that reported running out of memory gets MemoryLimitExceeded
// even when its exit hangs.
func TestMemoryLimitWithoutExit(t *testing.T) {
	if got := run(t, "/*wedged*/", 5*time.Second); !strings.Contains(got, "MemoryLimitExceeded") {
		t.Fatalf("%.200s", got)
	}
}

// Crash dumps a fake interpreter prints, by the marker that opens its script,
// and the error each one must get.
var dumps = map[string]struct{ dump, want string }{
	// How Go 1.27 on Linux can end at RLIMIT_DATA: newSpanSPMC keeps the nil
	// ring sysAlloc returns and a GC worker writes through it, with no
	// out-of-memory line first.
	"/*gc fault*/": {"SIGSEGV: segmentation violation\nPC=0x43a01c m=4 sigcode=1 addr=0x0\n\ngoroutine 0 gp=0x21e833c292c0 m=4 mp=0x21e833cdf008 [idle]:\nruntime.(*spanQueue).tryDrain(0x21e800000400?, 0x100000081?, 0x0?)\n", "MemoryLimitExceeded"},
	// A nil dereference in Go code, which has nothing to do with memory.
	"/*nil deref*/": {"panic: runtime error: invalid memory address or nil pointer dereference\n[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x79f4e6]\n\ngoroutine 1 [running]:\ngithub.com/dop251/goja.(*Runtime).allocateTypedArray(0x352e90740008, 0x352e90625340, 0x1000000)\n", "InterpreterError"},
	// A fault the runtime takes outside the GC's span queues, which is no sign of the memory limit.
	"/*other fault*/": {"SIGSEGV: segmentation violation\nPC=0x4123ab m=0 sigcode=1 addr=0x8\n\ngoroutine 1 gp=0xc000002380 m=0 mp=0x9a5e40 [running]:\nruntime.memmove()\n", "InterpreterError"},
}

// The runtime's own fault at the memory limit gets MemoryLimitExceeded; a
// panic in Go code or another fault stays an InterpreterError.
func TestRuntimeFaultAtMemoryLimit(t *testing.T) {
	for marker, c := range dumps {
		if got := run(t, marker, 5*time.Second); !strings.Contains(got, c.want) {
			t.Errorf("%s: %.200s", marker, got)
		}
	}
}

func TestTimeoutDuringCall(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "closed")
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"execute","arguments":{"code":"return mcp.math.double({n:-1})"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute","arguments":{"code":"return mcp.math.double({n:21}).value"}}}
`)
	var out bytes.Buffer
	err := codemode.Serve(t.Context(), map[string]codemode.Server{"math": {Command: os.Args[0], Args: []string{"fake", marker}}}, 2*time.Second, in, &out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker + ".blocked"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Timeout") || !strings.Contains(out.String(), `"text":"42"`) {
		t.Fatal(out.String())
	}
}

func TestProtocol(t *testing.T) {
	in := strings.NewReader(`{
[]
{"jsonrpc":"1.0","method":"ping","id":1}
{"jsonrpc":"2.0","method":"other","id":2}
{"jsonrpc":"2.0","method":"tools/call","id":3,"params":{"name":"execute"}}
{"jsonrpc":"2.0","method":"ping","id":4}
{"jsonrpc":"2.0","method":"initialize","id":5,"params":{"protocolVersion":"future"}}
`)
	var out bytes.Buffer
	if err := codemode.Serve(t.Context(), nil, time.Second, in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	want := []string{`"code":-32700`, `"code":-32600`, `"id":1,`, `"code":-32601`, `"code":-32602`, `"result":{}`, `"protocolVersion":"2025-06-18"`}
	if len(lines) != len(want) {
		t.Fatal(out.String())
	}
	for i, w := range want {
		if !strings.Contains(lines[i], w) {
			t.Errorf("want %s in %s", w, lines[i])
		}
	}
}

func TestToolResponses(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{`return mcp.math["read-text"]({}).map(x=>x.text).join("")`, "sample"},
		{`try { mcp.math["read-text"]({n:-1}) } catch(e) { return e.message.includes("sample") }`, `"text":"true"`},
		{`return mcp.math.double({n:-2})`, "unexpected response id"},
	} {
		got := run(t, tc.code, 5*time.Second)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s", tc.code, got)
		}
	}
}

func TestReconnectAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{{-3, `"text":"\"caught\""`}, {-4, "UnknownTool"}} {
		marker := filepath.Join(t.TempDir(), "closed")
		in := strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"execute","arguments":{"code":"return mcp.math.double({n:%d})"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute","arguments":{"code":"try { return mcp.math.double({n:21}) } catch(e) { return 'caught' }"}}}
`, tc.n))
		var out bytes.Buffer
		if err := codemode.Serve(t.Context(), map[string]codemode.Server{"math": {Command: os.Args[0], Args: []string{"fake", marker}}}, 5*time.Second, in, &out); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 2 || !strings.Contains(lines[1], tc.want) {
			t.Error(out.String())
		}
	}
}

func TestStartupDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	servers := map[string]codemode.Server{"slow": {Command: os.Args[0], Args: []string{"stall"}}}
	err := codemode.Serve(ctx, servers, time.Second, strings.NewReader(""), io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected startup deadline, got %v", err)
	}
}

func TestLongScriptError(t *testing.T) {
	got := run(t, `throw new Error("x"+"€".repeat(2000))`, 5*time.Second)
	if !strings.Contains(got, "ScriptError") || strings.Contains(got, "�") || strings.Contains(got, `\ufffd`) {
		t.Fatal("expected a script error ending on a rune boundary")
	}
}

// An interpreter whose proxy died without killing it stops at its own deadline.
func TestOrphanInterpreterStops(t *testing.T) {
	cmd := exec.Command(os.Args[0], "codemode")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(stdin, `{"Code":"for(;;){}","Timeout":%d}`+"\n", 200*time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("interpreter outlived its deadline")
	}
}

// A server down at startup stays out of the catalog; the others serve.
func TestServeSkipsDeadUpstream(t *testing.T) {
	dir := t.TempDir()
	dead := filepath.Join(dir, "dead")
	if err := os.WriteFile(dead+".offline", nil, 0600); err != nil {
		t.Fatal(err)
	}
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute","arguments":{"code":"return [typeof mcp.dead, mcp.math.double({n:21}).value]"}}}
`)
	var out bytes.Buffer
	servers := map[string]codemode.Server{
		"dead": {Command: os.Args[0], Args: []string{"fake", dead}},
		"math": {Command: os.Args[0], Args: []string{"fake", filepath.Join(dir, "closed")}},
	}
	if err := codemode.Serve(t.Context(), servers, 5*time.Second, in, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "mcp.dead") || !strings.Contains(got, "mcp.math.double") || !strings.Contains(got, `[\"undefined\",42]`) {
		t.Fatal(got)
	}
}

// The interpreter starts with an empty environment.
func TestInterpreterEnv(t *testing.T) {
	t.Setenv("CODEMODE_TEST_ENV", "1")
	if got := run(t, `return "clean"`, 5*time.Second); !strings.Contains(got, "clean") {
		t.Fatal(got)
	}
}
