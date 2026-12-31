package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const councilUsage = `usage: pitwall council [-s session] [tab] [--rounds 1|2] [--diff] [--file path]... [--since dur] "question"
       pitwall council [-s session] [tab] --parliament [--depth auto|quick|standard|deep] [--pin role=seat]... [--role role]... [--follow-up] [--diff] [--file path]... [--since dur] "question"
       pitwall council [-s session] [tab] --stop | --send | --json

Put a question from a tab's agent to the [council] seats: each answers
read only, then rebuts the others once, and the chair's verdict goes to
the tab's agent. --diff gives the seats the branch's changes, --file a
file, --since the agent's chat from that long ago (30m). --stop stops the
council and closes its seats; --send sends a verdict send_verdict held;
--json prints the tab's council: its seats, their panes and turns, and the
verdict.

--parliament gives the seats roles instead: they write separate openings,
one argues against, a Clerk lists the disputes, facts are checked, the open
ones get a short debate, and a Speaker rules. --depth is how thorough it is,
--pin holds a seat to a role (--pin speaker=Opus), --role asks for an opening
role such as researcher, and --follow-up goes on from the tab's last ruling.
It needs enabled = true under [parliament].`

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// councilCommand convenes, stops or sends a tab's council.
func councilCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("council", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sessionName := flags.String("s", "", "")
	rounds := flags.Int("rounds", 0, "")
	diff := flags.Bool("diff", false, "")
	since := flags.Duration("since", 0, "")
	stop := flags.Bool("stop", false, "")
	send := flags.Bool("send", false, "")
	asJSON := flags.Bool("json", false, "")
	parl := flags.Bool("parliament", false, "")
	depth := flags.String("depth", "", "")
	followUp := flags.Bool("follow-up", false, "")
	var files, pins, roles stringList
	flags.Var(&files, "file", "")
	flags.Var(&pins, "pin", "")
	flags.Var(&roles, "role", "")
	args, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, councilUsage)
		return err
	}
	ending := *stop || *send || *asJSON
	if err != nil || btoi(*stop)+btoi(*send)+btoi(*asJSON) > 1 || ending && len(args) > 1 || !ending && (len(args) < 1 || len(args) > 2) {
		return errors.New(councilUsage)
	}
	if !*parl && (*depth != "" || *followUp || len(pins)+len(roles) > 0) {
		return errors.New("--depth, --pin, --role and --follow-up go with --parliament")
	}
	if *parl && (*rounds != 0 || ending) {
		return errors.New("--parliament takes no --rounds, --stop, --send or --json")
	}
	held := map[string]string{}
	for _, p := range pins {
		role, seat, ok := strings.Cut(p, "=")
		if !ok || !slices.Contains(config.PinRoles, role) || seat == "" {
			return fmt.Errorf("--pin is role=seat, with a role of %s, not %q", strings.Join(config.PinRoles, ", "), p)
		}
		held[role] = seat
	}
	tab := ""
	if len(args) == 2 || ending && len(args) == 1 {
		tab = args[0]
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
	if m.Level < proto.CouncilLevel {
		return errors.New("the daemon is older than this pitwall; restart it to use council")
	}
	session, err := currentSession(m.State, *sessionName)
	if err != nil {
		return err
	}
	w, err := resolveTab(m.State, session.ID, tab)
	if err != nil {
		return err
	}
	switch {
	case *asJSON:
		if w.Council == nil {
			return fmt.Errorf("no council on tab %s", tabTitle(w))
		}
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(w.Council)
	case *stop:
		_, err = syncCLI(conn, proto.CouncilStop{WorkspaceID: w.ID})
		return err
	case *send:
		_, err = syncCLI(conn, proto.CouncilSend{WorkspaceID: w.ID})
		return err
	}
	panes := slices.DeleteFunc(tabPanes(m.State, w), func(p model.Pane) bool { return p.Exited || agentOf(p) == "" })
	if len(panes) == 0 {
		return fmt.Errorf("tab %s runs no agent to give the verdict to", tabTitle(w))
	}
	agent := panes[0].ID
	if caller := os.Getenv("PITWALL_PANE"); tab == "" && slices.ContainsFunc(panes, func(p model.Pane) bool { return p.ID == caller && model.IsAgent(p.Provider) }) {
		agent = caller // why: in a split tab the verdict goes to the agent that asked
	}
	start := proto.CouncilStart{Pane: agent, Question: args[len(args)-1], Rounds: *rounds,
		Context: model.CouncilContext{Diff: *diff, Files: files}}
	if *parl {
		if m.Level < proto.ParliamentLevel {
			return errors.New("the daemon is older than this pitwall; restart it to use --parliament")
		}
		start.Mode, start.Depth, start.Pins, start.Roles, start.FollowUp = model.ModeParliament, *depth, held, roles, *followUp
	}
	if *since > 0 {
		start.Context.ChatSince = time.Now().Add(-*since)
	}
	// why: the daemon runs seats with its own PATH, as worktree new --lane does.
	s, _ := config.Load()
	for _, name := range s.Council.Seats {
		if p, ok := s.FindPreset(name); ok && start.Programs[p.Agent] == "" {
			if program := []string{p.Agent}; absCmd(program) == nil {
				if start.Programs == nil {
					start.Programs = map[string]string{}
				}
				start.Programs[p.Agent] = program[0]
			}
		}
	}
	after, err := syncCLI(conn, start)
	if err != nil {
		return err
	}
	return printCouncil(out, after, w)
}

// printCouncil prints the council just convened on tab w.
func printCouncil(out io.Writer, st model.State, w model.Workspace) error {
	ws := st.Workspace(w.ID)
	if ws == nil || ws.Council == nil {
		return errors.New("the daemon started no council")
	}
	c := ws.Council
	if p := c.Run; p != nil {
		lines := []string{"parliament on " + tabTitle(w)}
		var seats []string
		for _, s := range p.Seats {
			seats = append(seats, s.Name)
		}
		lines = append(lines, "seats "+strings.Join(seats, ", "), fmt.Sprintf("at most %d agent turns, until %s", p.CallCap, p.Deadline.Local().Format("15:04")))
		lines = append(lines, p.Limits...)
		_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
		return err
	}
	var seats, sat []string
	for _, s := range c.Seats {
		if s.State == model.SeatSatOut || s.State == model.SeatFailed {
			sat = append(sat, s.Name+" sits out: "+s.Reason)
		} else {
			seats = append(seats, s.Name)
		}
	}
	lines := []string{"council on " + tabTitle(w), "seats " + strings.Join(seats, ", ") + "; " + c.Chair + " chairs"}
	lines = append(lines, sat...)
	lines = append(lines, "round 1 started")
	if c.Phase == model.CouncilFailed {
		lines[len(lines)-1] = "failed: " + strings.Join(c.Errors, "; ")
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
