package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/codemode"
)

func runCodeMode(args []string) error {
	if len(args) == 1 && args[0] == "--worker" {
		codemode.Worker(os.Stdin, os.Stdout)
		return nil
	}
	fs := flag.NewFlagSet("codemode", flag.ContinueOnError)
	path := fs.String("config", "", "JSON file containing mcpServers")
	timeout := fs.Duration("timeout", 30*time.Second, "deadline per script")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" || *timeout <= 0 || fs.NArg() != 0 {
		return fmt.Errorf("usage: pitwall codemode --config FILE [--timeout 30s]")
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
	context.AfterFunc(ctx, func() { os.Stdin.Close() })
	return codemode.Serve(ctx, cfg.MCPServers, *timeout, os.Stdin, os.Stdout)
}
