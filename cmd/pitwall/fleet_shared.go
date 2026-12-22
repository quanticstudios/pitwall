package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"text/tabwriter"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
)

// fleetShared runs pitwall fleet notes and pitwall fleet claim on the
// repository of the current folder. They work on files, without a daemon.
func fleetShared(command string, args []string, out io.Writer) error {
	sub := map[string]string{"notes": "ls", "claim": "take"}[command]
	if len(args) > 0 && (command == "notes" && slices.Contains([]string{"ls", "add", "rm", "clear"}, args[0]) ||
		command == "claim" && slices.Contains([]string{"ls", "release"}, args[0])) {
		sub, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("fleet "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var jsonOut bool
	var from int
	var ticket string
	if sub == "ls" || sub == "take" {
		flags.BoolVar(&jsonOut, "json", false, "")
	}
	if sub == "take" {
		flags.IntVar(&from, "from", 0, "")
		flags.StringVar(&ticket, "ticket", "", "")
	}
	pos, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, fleetUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, fleetUsage)
	}
	if len(pos) != map[string]int{"add": 1, "rm": 1, "take": 1, "release": 2}[sub] {
		return errors.New(fleetUsage)
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "from" && from == 0 {
			from = -1 // 0 means no --from
		}
	})
	common := gitstat.CommonDir(context.Background(), ".")
	if common == "" {
		return errors.New("not in a git repository: fleet notes and claims belong to one")
	}
	shared := fleet.SharedOf(common)
	switch command + " " + sub {
	case "notes ls":
		notes, err := shared.Notes()
		if err != nil {
			return err
		}
		if jsonOut {
			return json.NewEncoder(out).Encode(append([]fleet.Note{}, notes...))
		}
		if len(notes) == 0 {
			_, err := fmt.Fprintln(out, "No fleet notes.")
			return err
		}
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		for _, n := range notes {
			fmt.Fprintf(w, "%d\t%s\t%s\n", n.Number, n.Date, n.Text)
		}
		return w.Flush()
	case "notes add":
		if err := mayWriteNotes(); err != nil {
			return err
		}
		n, err := shared.AddNote(pos[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Added note %d.\n", n.Number)
		return err
	case "notes rm":
		number, err := strconv.Atoi(pos[0])
		if err != nil {
			return fmt.Errorf("%q is not a note number; see pitwall fleet notes ls", pos[0])
		}
		if err := mayWriteNotes(); err != nil {
			return err
		}
		return shared.RemoveNote(number)
	case "notes clear":
		if err := mayWriteNotes(); err != nil {
			return err
		}
		return shared.ClearNotes()
	case "claim take":
		claim, err := shared.Claim(pos[0], ticket, from)
		if err != nil {
			return err
		}
		if jsonOut {
			return json.NewEncoder(out).Encode(claim)
		}
		_, err = fmt.Fprintln(out, claim.Number)
		return err
	case "claim ls":
		claims, err := shared.Claims()
		if err != nil {
			return err
		}
		if jsonOut {
			return json.NewEncoder(out).Encode(append([]fleet.Claim{}, claims...))
		}
		if len(claims) == 0 {
			_, err := fmt.Fprintln(out, "No claimed numbers.")
			return err
		}
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tNUMBER\tDATE\tTICKET")
		for _, c := range claims {
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", c.Name, c.Number, c.Date, c.Ticket)
		}
		return w.Flush()
	}
	number, err := strconv.Atoi(pos[1])
	if err != nil {
		return fmt.Errorf("%q is not a number", pos[1])
	}
	return shared.Release(pos[0], number)
}

// mayWriteNotes refuses a fleet worker, so the notes have one writer. It
// stops accidents; a worker that unsets PITWALL_PANE gets past it.
func mayWriteNotes() error {
	pane := os.Getenv("PITWALL_PANE")
	if pane == "" {
		return nil
	}
	conn, err := dialCLI()
	if err != nil {
		return fmt.Errorf("cannot tell whether this pane is a fleet worker's: %w", err)
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return err
	}
	tab := ""
	if i := slices.IndexFunc(m.State.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 {
		tab = m.State.Panes[i].WorkspaceID
	}
	if slices.ContainsFunc(m.State.Workspaces, func(w model.Workspace) bool {
		return w.Parent != "" && (w.ID == tab || w.Chat == pane)
	}) {
		return errors.New("a fleet worker does not write fleet notes: report it in your final message; the orchestrator adds it")
	}
	return nil
}
