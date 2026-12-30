package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const fleetUsage = `usage:
  pitwall fleet set [--session <name>] [--tab <tab>] [<file>|-]
                          add or update tasks from a fleet map on stdin or in a file;
                          "local": true on a row keeps its workers from pushing
  pitwall fleet ls [--session <name>] [--json]
                          list the session's fleet plans, selected orchestrator
                          and workers whose branches change the same files
  pitwall fleet choose [--session <name>] <tab>|all
                          select an orchestrator, or show all in the session
  pitwall fleet cast [--session <name>] [--tab <tab>] (<agent>=<model>... | --clear)
                          set or clear this cycle's model cast on the fleet plan
  pitwall fleet clear [--session <name>] [--tab <tab>]
                          drop a plan without closing its workers
  pitwall fleet ask [--session <name>] <worker>
                          ask a worker for its status (tab address, @pane or ticket)
  pitwall fleet fix [--session <name>] <worker> --review <file>|- [--rejected <text>]...
                    [--preset <name>] [--force]
                          start a fresh agent on a worker's branch with a review, also
                          after its tab closed; --force replaces one that is mid-turn
  pitwall fleet notes [ls] [--json]
                          list this repository's notes, which every fleet worker's first prompt carries
  pitwall fleet notes add "<text>" | rm <number> | clear
                          change the notes (not from a worker's pane)
  pitwall fleet claim <name> [--from <n>] [--ticket <ID>] [--json]
                          take the next number of a counter this repository's workers share, and print it
  pitwall fleet claim ls [--json]
  pitwall fleet claim release <name> <number>
                          list the claimed numbers, or free one
  pitwall fleet retro [--session <name>] [--tab <tab>] [--since <dur>] [--no-agent] [--preset <name>] [--out <file>] [--json]
                          what the plan's workers did, and what to change before the next run
  Set, cast, clear and retro use the calling tab when --tab is omitted.`

func runFleet(args []string, in io.Reader, out, errOut io.Writer) int {
	if err := fleetCommand(args, in, out); err != nil {
		fmt.Fprintln(errOut, "pitwall:", err)
		return 1
	}
	return 0
}

func fleetCommand(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(fleetUsage)
	}
	if slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		_, err := fmt.Fprintln(out, fleetUsage)
		return err
	}
	command := args[0]
	if command == "notes" || command == "claim" {
		return fleetShared(command, args[1:], out)
	}
	if command == "retro" {
		return fleetRetro(args[1:], out)
	}
	if command == "fix" {
		return fleetFix(args[1:], in, out)
	}
	flags := flag.NewFlagSet("fleet "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	session := flags.String("session", "", "")
	var tab string
	var jsonOut, clearCast bool
	switch command {
	case "set", "clear":
		flags.StringVar(&tab, "tab", "", "")
	case "cast":
		flags.StringVar(&tab, "tab", "", "")
		flags.BoolVar(&clearCast, "clear", false, "")
	case "ls":
		flags.BoolVar(&jsonOut, "json", false, "")
	case "choose", "ask":
	default:
		return fmt.Errorf("unknown command %q\n%s", command, fleetUsage)
	}
	pos, err := parseFlags(flags, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, fleetUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, fleetUsage)
	}
	if command == "cast" {
		if clearCast && len(pos) > 0 || !clearCast && len(pos) == 0 {
			return errors.New(fleetUsage)
		}
	} else if len(pos) > 1 || (command == "ls" || command == "clear") && len(pos) != 0 || (command == "choose" || command == "ask") && len(pos) != 1 {
		return errors.New(fleetUsage)
	}
	if command == "ask" {
		return fleetAsk(*session, pos[0])
	}
	req := map[string]any{}
	var hasStages, hasLocal bool
	switch command {
	case "set":
		if len(pos) == 1 && pos[0] != "-" {
			fd, err := os.Open(pos[0])
			if err != nil {
				return err
			}
			defer fd.Close()
			in = fd
		}
		patch, err := readFleetMap(in)
		if err != nil {
			return fmt.Errorf("fleet map: %w", err)
		}
		hasStages = slices.ContainsFunc(patch.Tasks, func(t model.FleetTask) bool { return len(t.Stages) > 0 })
		hasLocal = slices.ContainsFunc(patch.Tasks, func(t model.FleetTask) bool { return t.Local })
		req["type"], req["patch"] = "fleetSet", patch
	case "clear":
		req["type"] = "fleetClear"
	case "cast":
		req["type"] = "fleetCast"
		if clearCast {
			req["clear"] = true
		} else {
			cast := make(map[string]string, len(pos))
			for _, arg := range pos {
				agentName, modelID, ok := strings.Cut(arg, "=")
				agentName, modelID = strings.TrimSpace(agentName), strings.TrimSpace(modelID)
				if !ok || agentName == "" || modelID == "" {
					return fmt.Errorf("invalid cast %q: use <agent>=<model>", arg)
				}
				cast[agentName] = modelID
			}
			req["cast"] = cast
		}
	case "ls":
		req["type"] = "readFleet"
	case "choose":
		req["type"] = "fleetChoose"
		if pos[0] != "all" {
			tab = pos[0]
		}
	}
	if tab == "" && (command == "set" || command == "clear" || command == "cast") {
		pane := os.Getenv("PITWALL_PANE")
		if pane == "" {
			return errors.New("specify --tab outside a pitwall pane")
		}
		tab = "@" + pane
	}
	if tab != "" {
		req["tab"] = tab
	}
	var sess string
	if hasStages || hasLocal {
		conn, err := dialCLI()
		if err != nil {
			return err
		}
		m, err := syncMsg(conn)
		conn.Close()
		if err != nil {
			return err
		}
		if hasStages && m.Level < proto.StagesLevel {
			return errors.New("this daemon is older than pitwall's stages; restart it to use stages")
		}
		if hasLocal && m.Level < proto.LocalLevel {
			return errors.New("this daemon is older than local-only tasks and would tell their workers to push; restart it to use local")
		}
		if *session != "" {
			sess = *session
		} else if !strings.HasPrefix(tab, "@") && envCaller("").Pane != "" {
			if s, err := currentSession(m.State, ""); err == nil {
				sess = s.ID
			}
		}
	} else {
		sess = callerSessionForJSON(*session, tab)
	}
	if sess != "" {
		req["session"] = sess
	}
	client, _, err := dialJSON("pitwall-fleet")
	if err != nil {
		return err
	}
	defer client.Close()
	data, err := client.call(req, 30*time.Second)
	if err != nil || command != "ls" {
		return err
	}
	if data["overlaps"], err = fleetOverlaps(data); err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(out).Encode(data)
	}
	return printFleet(out, data)
}

func fleetAsk(session, target string) error {
	conn, err := dialCLI()
	if err != nil {
		return err
	}
	defer conn.Close()
	m, err := syncMsg(conn)
	if err != nil {
		return err
	}
	if m.Level < proto.AskStatusLevel {
		return errors.New("this daemon is older than pitwall fleet ask; restart it to ask a worker for its status")
	}
	wsID, paneID, err := control.ResolveFleetWorker(m.State, envCaller(session), target)
	if err != nil {
		return err
	}
	_, err = syncMsg(conn, proto.AskStatus{Workspace: wsID, Pane: paneID})
	return err
}

type fleetMapRow struct {
	Ticket    string            `json:"ticket"`
	Title     string            `json:"title"`
	Stack     string            `json:"stack"`
	Branch    string            `json:"branch"`
	Base      string            `json:"base_branch"`
	Lane      string            `json:"lane"`
	Driver    string            `json:"driver"`
	Stages    []string          `json:"stages"`
	Local     bool              `json:"local"`
	WaitsFor  []json.RawMessage `json:"waits_for"`
	WaitUntil model.WaitUntil   `json:"wait_until"`
}

// readFleetMap accepts the fleet skill's rows as a list, a single ticket,
// or an object keyed by ticket ID.
func readFleetMap(in io.Reader) (model.FleetPatch, error) {
	raw, err := io.ReadAll(io.LimitReader(in, maxJSONLine+1))
	if err != nil {
		return model.FleetPatch{}, err
	}
	if len(raw) > maxJSONLine {
		return model.FleetPatch{}, errors.New("input exceeds 16 MiB")
	}
	raw = bytes.TrimSpace(raw)
	var rows []fleetMapRow
	if len(raw) > 0 && raw[0] == '{' {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return model.FleetPatch{}, err
		}
		if fields["ticket"] != nil {
			rows = make([]fleetMapRow, 1)
			err = json.Unmarshal(raw, &rows[0])
		} else {
			for _, id := range slices.Sorted(maps.Keys(fields)) {
				row := fleetMapRow{Ticket: id}
				if err := json.Unmarshal(fields[id], &row); err != nil {
					return model.FleetPatch{}, err
				}
				if row.Ticket != id || bytes.Equal(fields[id], []byte("null")) {
					return model.FleetPatch{}, fmt.Errorf("invalid ticket row %q", id)
				}
				rows = append(rows, row)
			}
		}
	} else {
		err = json.Unmarshal(raw, &rows)
	}
	if err != nil {
		return model.FleetPatch{}, err
	}
	if len(rows) == 0 {
		return model.FleetPatch{}, errors.New("input has no tickets")
	}
	var patch model.FleetPatch
	stacks := make(map[string]bool)
	for _, row := range rows {
		if strings.TrimSpace(row.Ticket) == "" {
			return model.FleetPatch{}, errors.New("ticket is required")
		}
		t := model.FleetTask{ID: row.Ticket, Ticket: row.Ticket, Title: row.Title, Stack: row.Stack, Branch: row.Branch, Onto: row.Base, Lane: row.Lane, Driver: row.Driver, Stages: row.Stages, Local: row.Local}
		for _, raw := range row.WaitsFor {
			wait := model.FleetWait{Until: row.WaitUntil}
			if raw[0] == '"' {
				err = json.Unmarshal(raw, &wait.Task)
			} else {
				err = json.Unmarshal(raw, &wait)
			}
			if err != nil || wait.Task == "" {
				return model.FleetPatch{}, fmt.Errorf("%s: invalid waits_for entry %s", row.Ticket, raw)
			}
			t.WaitsFor = append(t.WaitsFor, wait)
		}
		patch.Tasks = append(patch.Tasks, t)
		if row.Stack != "" && !stacks[row.Stack] {
			stacks[row.Stack] = true
			patch.Stacks = append(patch.Stacks, model.FleetStack{Name: row.Stack, Branch: row.Stack})
		}
	}
	return patch, patch.Validate()
}

func printFleet(out io.Writer, data map[string]any) error {
	raw, err := json.Marshal(data["plans"])
	if err != nil {
		return err
	}
	var plans map[string]model.FleetPlan
	if err := json.Unmarshal(raw, &plans); err != nil {
		return err
	}
	owner, _ := data["owner"].(string)
	if owner == "" {
		owner = "all"
	} else {
		owner = "@" + owner
	}
	if _, err := fmt.Fprintln(out, "Scope:", owner); err != nil {
		return err
	}
	if len(plans) == 0 {
		if _, err := fmt.Fprintln(out, "No fleet plans."); err != nil {
			return err
		}
		return printOverlaps(out, data["overlaps"])
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	for _, id := range slices.Sorted(maps.Keys(plans)) {
		p := plans[id]
		fmt.Fprintf(w, "@%s\n", id)
		if len(p.Cast) > 0 {
			var pairs []string
			for _, ag := range slices.Sorted(maps.Keys(p.Cast)) {
				pairs = append(pairs, ag+"="+p.Cast[ag])
			}
			fmt.Fprintf(w, "  Cast: %s\n", strings.Join(pairs, ", "))
		}
		for _, s := range p.Stacks {
			fmt.Fprintf(w, "  Stack %s\t%s\t%s", s.Name, s.Branch, s.Base)
			if s.PR > 0 {
				fmt.Fprintf(w, "\tPR #%d", s.PR)
			}
			fmt.Fprintln(w)
		}
		if len(p.Tasks) == 0 {
			continue
		}
		fmt.Fprintln(w, "  TASK\tSTACK\tBRANCH\tBASE\tLANE\tDRIVER\tLOCAL\tTAB\tWAITS FOR\tTITLE")
		for _, t := range p.Tasks {
			var waits []string
			for _, wait := range t.WaitsFor {
				until := wait.Until
				if until == "" {
					until = model.WaitMerged
				}
				waits = append(waits, wait.Task+" ("+string(until)+")")
			}
			tab := "queued"
			if t.Workspace != "" {
				tab = "@" + t.Workspace
			} else if !t.Queued() {
				tab = "landed"
			}
			local := ""
			if t.Local {
				local = "yes"
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Stack, t.Branch, t.Onto, t.Lane, t.Driver, local, tab, strings.Join(waits, ", "), t.Title)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return printOverlaps(out, data["overlaps"])
}
