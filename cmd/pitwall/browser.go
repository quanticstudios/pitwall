package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/devshot"
)

const browserUsage = "usage: pitwall browser status [dir] | open [dir] [url] | import --from chrome|chromium|brave|edge|firefox [dir] | reset [dir]"

func runBrowser(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", browserUsage)
	}
	op, args := args[0], args[1:]
	var source string
	if op == "import" {
		if len(args) < 2 || args[0] != "--from" {
			return fmt.Errorf("%s", browserUsage)
		}
		source, args = args[1], args[2:]
	}
	project, page := ".", "about:blank"
	if op == "open" && (len(args) == 2 || len(args) == 1 && strings.Contains(args[0], "://")) {
		page, args = args[len(args)-1], args[:len(args)-1]
	}
	if len(args) > 1 {
		return fmt.Errorf("%s", browserUsage)
	}
	if len(args) == 1 {
		project = args[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch op {
	case "open":
		ws, err := devshot.Open(ctx, project, page)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, ws)
		return err
	case "status":
		dir, size, ws, err := devshot.Status(ctx, project)
		if err != nil {
			return err
		}
		if ws == "" {
			ws = "stopped"
		} else {
			ws = "running " + ws
		}
		_, err = fmt.Fprintf(out, "Profile: %s\nSize: %d bytes\nCDP: %s\n", dir, size, ws)
		return err
	case "import":
		return devshot.Import(ctx, project, source)
	case "reset":
		return devshot.Reset(ctx, project)
	default:
		return fmt.Errorf("%s", browserUsage)
	}
}
