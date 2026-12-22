package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/quanticstudios/pitwall/internal/fleet"
)

// fleetOverlaps is the pairs of workers whose branches change the same
// files in the session readFleet answered for, from the daemon's state.
func fleetOverlaps(data map[string]any) ([]fleet.Overlap, error) {
	session, _ := data["session"].(map[string]any)
	id, _ := session["id"].(string)
	if id == "" {
		return []fleet.Overlap{}, nil
	}
	conn, err := dialCLI()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return nil, err
	}
	return fleet.Overlaps(m.State.View(id)), nil
}

// printOverlaps lists overlaps, a []fleet.Overlap or nil, a row per pair.
func printOverlaps(out io.Writer, overlaps any) error {
	pairs, _ := overlaps.([]fleet.Overlap)
	if len(pairs) == 0 {
		return nil
	}
	list := func(files []string) string { return cmp.Or(strings.Join(files, ", "), "-") }
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "Overlaps:")
	fmt.Fprintln(w, "  ORCHESTRATOR\tWORKER\tWORKER\tCONFLICTS\tALSO SHARED")
	for _, o := range pairs {
		fmt.Fprintf(w, "  @%s", o.Owner)
		for _, s := range o.Workers {
			fmt.Fprintf(w, "\t%s @%s", cmp.Or(s.Ticket, s.Name), s.Tab)
		}
		shared := slices.DeleteFunc(slices.Clone(o.Files), func(f string) bool { return slices.Contains(o.Conflicts, f) })
		fmt.Fprintf(w, "\t%s\t%s\n", list(o.Conflicts), list(shared))
	}
	return w.Flush()
}
