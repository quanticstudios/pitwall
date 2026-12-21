package codemode

import (
	"encoding/json"
	"io"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

const maxOutput = 65536

type job struct {
	Code  string
	Tools catalog
}
type message struct {
	Server, Tool string
	Args         json.RawMessage
	Text, Error  string
	TooLarge     bool
}

// Worker runs one script. Only JSON crosses the interpreter boundary.
func Worker(in io.Reader, out io.Writer) {
	dec, enc := json.NewDecoder(in), json.NewEncoder(out)
	var j job
	if dec.Decode(&j) != nil {
		return
	}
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
				if enc.Encode(message{Server: server, Tool: tool, Args: args}) != nil || dec.Decode(&reply) != nil {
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
		enc.Encode(message{Error: errorText(err.Error())})
		return
	}
	text := "null"
	if !goja.IsUndefined(v) {
		text = v.String()
	}
	if len(text) > maxOutput {
		enc.Encode(message{TooLarge: true})
		return
	}
	enc.Encode(message{Text: text})
}
