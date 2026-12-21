package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/codemode"
)

func runCodeMode(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && args[0] == "--interpreter" {
		codemode.Worker(in, out)
		return nil
	}
	fs := flag.NewFlagSet("codemode", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	const usage = "usage: pitwall codemode --config FILE [--timeout 30s]"
	path := fs.String("config", "", "JSON file containing mcpServers")
	timeout := fs.Duration("timeout", 30*time.Second, "deadline per script")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(out, usage)
			return nil
		}
		return err
	}
	if *path == "" || *timeout <= 0 || fs.NArg() != 0 {
		return errors.New(usage)
	}
	b, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	var cfg struct{ MCPServers map[string]codemode.Server }
	if err = json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	if len(cfg.MCPServers) == 0 {
		return fmt.Errorf("expected mcpServers in %s", *path)
	}
	for name, s := range cfg.MCPServers {
		if name == "" || s.Command == "" {
			return fmt.Errorf("expected a name and command for server %q", name)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal ends the proxy even if a reply write blocks; children end on the first.
	context.AfterFunc(ctx, stop)
	// Closing inherited stdin may leave a pipe read blocked until process exit.
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		_, err := io.Copy(writer, in)
		writer.CloseWithError(err)
	}()
	stopRead := context.AfterFunc(ctx, func() { reader.Close() })
	defer stopRead()
	err = codemode.Serve(ctx, cfg.MCPServers, *timeout, reader, out)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
