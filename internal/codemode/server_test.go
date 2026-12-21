package codemode_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/codemode"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "codemode":
			codemode.Worker(os.Stdin, os.Stdout)
			os.Exit(0)
		case "fake":
			dec := json.NewDecoder(os.Stdin)
			for {
				var q struct {
					ID     int
					Method string
					Params struct {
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
					result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
				case "notifications/initialized":
					continue
				case "tools/list":
					result = json.RawMessage(`{"tools":[{"name":"numbers","inputSchema":{"type":"object"}},{"name":"double","inputSchema":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}}]}`)
				case "tools/call":
					value := any([]int{1, 2, 3})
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
	marker := t.TempDir() + "/closed"
	var in, out bytes.Buffer
	in.WriteString(`{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`)
	fmt.Fprintf(&in, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"execute","arguments":{"code":%q}}}`+"\n", code)
	err := codemode.Serve(context.Background(), map[string]codemode.Server{"math": {Command: os.Args[0], Args: []string{"fake", marker}}}, timeout, &in, &out)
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
		{"args", `return mcp.math.numbers(null)`, "invalid arguments", 5 * time.Second},
		{"script", `throw new Error("bad input")`, "ScriptError", 5 * time.Second},
		{"globals", `return [typeof process,typeof require,typeof env,typeof fetch,typeof XMLHttpRequest, typeof readFile].every(x=>x==="undefined")`, `"text":"true"`, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, tc.code, tc.timeout)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("%.200s", got)
			}
		})
	}
}

func TestTimeoutDuringCall(t *testing.T) {
	marker := t.TempDir() + "/closed"
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"execute","arguments":{"code":"return mcp.math.double({n:-1})"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute","arguments":{"code":"return mcp.math.double({n:21}).value"}}}
`)
	var out bytes.Buffer
	err := codemode.Serve(context.Background(), map[string]codemode.Server{"math": {Command: os.Args[0], Args: []string{"fake", marker}}}, 2*time.Second, in, &out)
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
