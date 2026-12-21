package codemode

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

const (
	maxOutput = 65536
	maxMemory = 256 << 20
	maxStack  = 64 << 20
	// maxMapped bounds what the OS lets the interpreter map past its start,
	// for a single native allocation the 10 ms heap sampler would miss.
	maxMapped = 512 << 20
)

type job struct {
	Code    string
	Tools   catalog
	Timeout time.Duration
}
type message struct {
	Server, Tool string
	Args         json.RawMessage
	Text, Error  string
	TooLarge     bool
	MemoryLimit  bool
}

// watchMemory ends the interpreter once the script's heap passes maxMemory.
func watchMemory(send func(message) error) {
	// The GC keeps garbage under the limit, so only live data passes it.
	debug.SetMemoryLimit(maxMemory)
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for range time.Tick(10 * time.Millisecond) {
		metrics.Read(sample)
		if sample[0].Value.Uint64() > maxMemory {
			send(message{MemoryLimit: true})
			os.Exit(1)
		}
	}
}

// Worker runs one script. Only JSON crosses the interpreter boundary.
func Worker(in io.Reader, out io.Writer) {
	dec, enc := json.NewDecoder(in), json.NewEncoder(out)
	var mu sync.Mutex
	send := func(m message) error {
		mu.Lock()
		defer mu.Unlock()
		return enc.Encode(m)
	}
	var j job
	if dec.Decode(&j) != nil {
		return
	}
	// The proxy kills a script at its deadline; this covers a proxy that died first.
	if j.Timeout > 0 {
		time.AfterFunc(j.Timeout, func() { os.Exit(1) })
	}
	if err := limitMemory(); err != nil {
		fmt.Fprintf(os.Stderr, "pitwall codemode: no OS memory limit: %v\n", err)
	}
	// Native recursion (String, JSON.stringify) grows the Go stack, not JS frames.
	debug.SetMaxStack(maxStack)
	go watchMemory(send)
	vm := goja.New()
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetMaxCallStackSize(1024)
	parse, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	stringify, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	root := vm.CreateObject(nil)
	for server, tools := range j.Tools {
		ns := vm.CreateObject(nil)
		root.Set(server, ns)
		for tool := range tools {
			ns.Set(tool, func(call goja.FunctionCall) goja.Value {
				args := json.RawMessage("{}")
				if !goja.IsUndefined(call.Argument(0)) {
					value, err := stringify(goja.Undefined(), call.Argument(0))
					if err != nil {
						panic(vm.NewTypeError("invalid arguments"))
					}
					args = json.RawMessage(value.String())
					if len(args) == 0 || args[0] != '{' {
						panic(vm.NewTypeError("invalid arguments"))
					}
				}
				var reply message
				if send(message{Server: server, Tool: tool, Args: args}) != nil || dec.Decode(&reply) != nil {
					panic(vm.NewTypeError("proxy disconnected"))
				}
				if reply.Error != "" {
					panic(vm.NewTypeError("%s", reply.Error))
				}
				v, err := parse(goja.Undefined(), vm.ToValue(reply.Text))
				if err != nil {
					panic(vm.NewTypeError("invalid tool response"))
				}
				return v
			})
		}
	}
	vm.Set("mcp", root)
	v, err := vm.RunString("(function(){'use strict';\n" + j.Code + "\n})()")
	if err == nil {
		v, err = stringify(goja.Undefined(), v)
	}
	if err != nil {
		msg := err.Error()
		if _, ok := errors.AsType[*goja.StackOverflowError](err); ok {
			msg = "RangeError: Maximum call stack size exceeded" + msg
		}
		send(message{Error: errorText(msg)})
		return
	}
	text := "null"
	if !goja.IsUndefined(v) {
		text = v.String()
	}
	if len(text) > maxOutput {
		send(message{TooLarge: true})
		return
	}
	send(message{Text: text})
}
