package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func automationsCommand(args []string, out, errOut io.Writer) error {
	list := len(args) == 1 && args[0] == "ls"
	dry := len(args) == 3 && args[2] == "--dry-run"
	if !list && ((len(args) != 2 && !dry) || args[0] != "trigger") {
		return errors.New("usage: pitwall automations ls | trigger <name> [--dry-run]")
	}
	if list || dry {
		s, problems := config.Load()
		for _, p := range problems {
			// A problem without a key path is a syntax error that dropped the whole file.
			path, _, ok := strings.Cut(p.Msg, ": ")
			if !ok || strings.Contains(path, " ") || strings.HasPrefix(path, "automations") {
				return fmt.Errorf("check config: %v", p)
			}
			fmt.Fprintf(errOut, "warning: %v\n", p) // another section's problem
		}
		for _, a := range s.Automations {
			if list || a.Name == args[1] {
				fmt.Fprintf(out, "%s\tenabled=%t\t%s\t%s\t%s\tguarded=%t\n", a.Name, a.Enabled, cmp.Or(a.Event, a.Cron, a.Webhook), a.Repo, cmp.Or(a.Preset, a.Agent), a.Guarded)
				if dry {
					return nil
				}
			}
		}
		if dry {
			return fmt.Errorf("unknown automation %q", args[1])
		}
		return nil
	}
	conn, err := dialCLI()
	if err != nil {
		return err
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return err
	}
	if m.Level < proto.AutomationLevel {
		return errors.New("automations need a newer daemon; restart pitwall")
	}
	_, err = syncCLI(conn, proto.TriggerAutomation{Name: args[1]})
	return err
}
