package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
)

const agentsUsage = `usage:
  pitwall agents ls [--json]
                          list each named agent: source file, pick, reason and skills
  pitwall agents why <agent> [--author <model>]
                          print the model ranking, per-axis scores and exclusions for an agent`

const modelsUsage = `usage:
  pitwall models [--sources]
                          print scores per model and axis (--sources: boards behind each score)`

func runAgents(args []string, out, errOut io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := agentsCommand(ctx, args, out, errOut); err != nil {
		fmt.Fprintln(errOut, "pitwall:", err)
		return 1
	}
	return 0
}

func runModels(args []string, out, errOut io.Writer) int {
	if err := modelsCommand(args, out); err != nil {
		fmt.Fprintln(errOut, "pitwall:", err)
		return 1
	}
	return 0
}

func agentsCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New(agentsUsage)
	}
	if slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		_, err := fmt.Fprintln(out, agentsUsage)
		return err
	}
	command := args[0]
	flags := flag.NewFlagSet("agents "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var jsonOut bool
	var author string
	switch command {
	case "ls":
		flags.BoolVar(&jsonOut, "json", false, "")
	case "why":
		flags.StringVar(&author, "author", "", "")
	default:
		return fmt.Errorf("unknown command %q\n%s", command, agentsUsage)
	}
	pos, err := parseFlags(flags, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, agentsUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, agentsUsage)
	}
	if command == "ls" && len(pos) != 0 || command == "why" && len(pos) != 1 {
		return errors.New(agentsUsage)
	}

	s, agents, env := loadRosterContext(ctx, errOut)
	if command == "ls" {
		return printAgentsLS(out, s, agents, env, jsonOut)
	}
	ag, ok := fleet.FindAgent(agents, pos[0])
	if !ok {
		return fmt.Errorf("unknown agent %q (see pitwall agents ls)", pos[0])
	}
	if author != "" {
		env.Author = author
	}
	return printAgentWhy(out, ag, env)
}

func modelsCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("models", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var showSources bool
	flags.BoolVar(&showSources, "sources", false, "")
	pos, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, modelsUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, modelsUsage)
	}
	if len(pos) != 0 {
		return errors.New(modelsUsage)
	}

	s, _ := config.Load()
	boards := roster.Boards()
	scores := roster.ComputeScores(boards, nil, s.Models.Overrides)
	famOn := fleet.FamiliesOn(s, nil, nil)
	if showSources {
		return printModelsSources(out, boards, scores, famOn)
	}
	return printModelsTable(out, scores, famOn)
}

func loadRosterContext(ctx context.Context, errOut io.Writer) (config.Settings, []roster.Agent, roster.Env) {
	s, _ := config.Load()
	repoRoot, _ := control.MainRoot(ctx, ".")
	agents, loadErrs := fleet.LoadRoster(s, repoRoot)
	for _, err := range loadErrs {
		fmt.Fprintln(errOut, "pitwall: warning:", err)
	}
	scores := roster.ComputeScores(roster.Boards(), nil, s.Models.Overrides)
	now := time.Now()
	home, _ := os.UserHomeDir()
	var scan flow.ProfileScanner
	limits := scan.Read(home, stateDir(), s.Profiles, now, 2)
	env := roster.Env{
		Scores:     scores,
		FamiliesOn: fleet.FamiliesOn(s, nil, nil),
		Cycle:      liveCycleCast(ctx),
		OverQuota:  fleet.OverQuotaFunc(s, fleet.RouteState{Now: now, Limits: limits}),
	}
	return s, agents, env
}

// liveCycleCast reads the calling tab's (or session fleet owner's) cycle cast
// when the daemon is reachable. Offline commands proceed with an empty cast.
func liveCycleCast(ctx context.Context) map[string]string {
	conn, err := dialCLI()
	if err != nil {
		return nil
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	m, err := syncMsg(conn)
	if err != nil {
		return nil
	}
	st := m.State
	if tab, err := resolveTab(st, "", ""); err == nil {
		if plan := st.Fleet[tab.ID]; len(plan.Cast) > 0 {
			return plan.Cast
		}
		if tab.Parent != "" {
			if plan := st.Fleet[tab.Parent]; len(plan.Cast) > 0 {
				return plan.Cast
			}
		}
	}
	if sess, err := currentSession(st, ""); err == nil && sess.FleetOwner != "" {
		if plan := st.Fleet[sess.FleetOwner]; len(plan.Cast) > 0 {
			return plan.Cast
		}
	}
	return nil
}

type agentLSRow struct {
	Name        string   `json:"name"`
	Title       string   `json:"title,omitempty"`
	Source      string   `json:"source"`
	Model       string   `json:"model"`
	ModelLabel  string   `json:"model_label,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	Reason      string   `json:"reason"`
	Skills      []string `json:"skills"`
	Lane        string   `json:"lane,omitempty"`
	Thinks      bool     `json:"thinks,omitempty"`
	OtherFamily bool     `json:"other_family,omitempty"`
}

func printAgentsLS(out io.Writer, s config.Settings, agents []roster.Agent, env roster.Env, jsonOut bool) error {
	rows := make([]agentLSRow, 0, len(agents))
	for _, a := range agents {
		pick := roster.Cast(a, env)
		label := ""
		if m, ok := roster.ModelByID(pick.Model); ok {
			label = m.Label
		}
		sk := fleet.EffectiveSkills(s, a)
		if sk == nil {
			sk = []string{}
		}
		rows = append(rows, agentLSRow{
			Name:        a.Name,
			Title:       a.Title,
			Source:      a.Source,
			Model:       pick.Model,
			ModelLabel:  label,
			Effort:      a.Effort,
			Reason:      pick.Reason,
			Skills:      sk,
			Lane:        a.Lane,
			Thinks:      a.Thinks,
			OtherFamily: a.OtherFamily,
		})
	}
	if jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "AGENT\tPICK\tEFFORT\tREASON\tSKILLS\tSOURCE")
	for _, r := range rows {
		pick := cmp.Or(r.Model, "-")
		effort := cmp.Or(r.Effort, "-")
		reason := cmp.Or(r.Reason, "none")
		skillsCol := "-"
		if len(r.Skills) > 0 {
			skillsCol = strings.Join(r.Skills, ", ")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, pick, effort, reason, skillsCol, shortSource(r.Source))
	}
	return w.Flush()
}

func printAgentWhy(out io.Writer, a roster.Agent, env roster.Env) error {
	pick := roster.Cast(a, env)
	title := a.Name
	if a.Title != "" && !strings.EqualFold(a.Title, a.Name) {
		title += " (" + a.Title + ")"
	}
	fmt.Fprintf(out, "Agent: %s\n", title)
	fmt.Fprintf(out, "Source: %s\n", shortSource(a.Source))
	if pick.Model != "" {
		label := pick.Model
		if m, ok := roster.ModelByID(pick.Model); ok {
			label = fmt.Sprintf("%s (%s)", m.ID, m.Label)
		}
		effort := ""
		if a.Effort != "" {
			effort = ", effort " + a.Effort
		}
		fmt.Fprintf(out, "Pick: %s%s [%s]\n", label, effort, pick.Reason)
	} else {
		fmt.Fprintln(out, "Pick: none (no eligible model)")
	}
	if a.Model != "" {
		fmt.Fprintf(out, "Pin: %s\n", a.Model)
	}
	if a.Thinks {
		fmt.Fprintln(out, "Rule: thinkers only")
	}
	if a.OtherFamily {
		if env.Author != "" {
			fmt.Fprintf(out, "Rule: other family than author (%s)\n", env.Author)
		} else {
			fmt.Fprintln(out, "Rule: other family than author")
		}
	}
	if len(a.Prefer) > 0 {
		fmt.Fprintf(out, "Prefer: %s\n", strings.Join(a.Prefer, ", "))
	}

	var axes []roster.Axis
	for _, ax := range roster.Axes {
		if a.RanksBy[ax] > 0 {
			axes = append(axes, ax)
		}
	}
	if len(axes) == 0 {
		axes = roster.Axes
	}

	var eligible, leftOut []roster.Ranked
	for _, r := range pick.Ranked {
		if r.Out == "" {
			eligible = append(eligible, r)
		} else {
			leftOut = append(leftOut, r)
		}
	}

	writeAxisHeader := func(w *tabwriter.Writer, tail string) {
		fmt.Fprint(w, "MODEL\tLABEL")
		for _, ax := range axes {
			fmt.Fprintf(w, "\t%s (x%d)", strings.ToUpper(string(ax)), a.RanksBy[ax])
		}
		fmt.Fprintf(w, "\tTOTAL\t%s\n", tail)
	}
	writeRow := func(w *tabwriter.Writer, r roster.Ranked, tail string) {
		label := r.Model
		if m, ok := roster.ModelByID(r.Model); ok {
			label = m.Label
		}
		fmt.Fprintf(w, "%s\t%s", r.Model, label)
		for _, ax := range axes {
			sc := env.Scores[r.Model][ax].Value
			wt := a.RanksBy[ax]
			part := r.Parts[ax]
			fmt.Fprintf(w, "\t%sx%d=%s", fmtScore(sc), wt, fmtScore(part))
		}
		fmt.Fprintf(w, "\t%s\t%s\n", fmtScore(r.Total), tail)
	}

	fmt.Fprintln(out)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	writeAxisHeader(w, "STATUS")
	for _, r := range eligible {
		status := ""
		if r.Model == pick.Model {
			status = "pick (" + pick.Reason + ")"
		}
		writeRow(w, r, status)
	}
	if err := w.Flush(); err != nil {
		return err
	}

	if len(leftOut) > 0 {
		fmt.Fprintln(out, "\nLeft out:")
		lw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		writeAxisHeader(lw, "WHY")
		for _, r := range leftOut {
			why := r.Out
			if r.Model == pick.Model {
				why += " (picked: " + pick.Reason + ")"
			}
			writeRow(lw, r, why)
		}
		if err := lw.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func printModelsTable(out io.Writer, scores roster.Scores, famOn map[string]bool) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MODEL\tLABEL\tFAMILY\tROLE\tINTEL\tUI_TASTE\tWRITING\tCOST")
	anyOverride := false
	for _, m := range roster.Models() {
		fam := m.Family
		if famOn != nil && !famOn[m.Family] {
			fam += " (off)"
		}
		role := "doer"
		if m.Thinker {
			role = "thinker"
		}
		cells := make([]string, len(roster.Axes))
		for i, ax := range roster.Axes {
			sc := scores[m.ID][ax]
			s := fmtScore(sc.Value)
			if sc.Overridden {
				s += "*"
				anyOverride = true
			} else if sc.NoBoard {
				s += " (no board)"
			}
			cells[i] = s
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			m.ID, m.Label, fam, role, cells[0], cells[1], cells[2], cells[3])
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if anyOverride {
		_, err := fmt.Fprintln(out, "* user override from config.toml")
		return err
	}
	return nil
}

func printModelsSources(out io.Writer, boards []roster.Board, scores roster.Scores, famOn map[string]bool) error {
	byID := make(map[string]roster.Board, len(boards))
	for _, b := range boards {
		byID[b.ID] = b
	}
	for i, m := range roster.Models() {
		if i > 0 {
			fmt.Fprintln(out)
		}
		role := "doer"
		if m.Thinker {
			role = "thinker"
		}
		fam := m.Family
		if famOn != nil && !famOn[m.Family] {
			fam += " off"
		}
		fmt.Fprintf(out, "%s  %s  (%s, %s)\n", m.ID, m.Label, fam, role)
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		for _, ax := range roster.Axes {
			sc := scores[m.ID][ax]
			val := fmtScore(sc.Value)
			if sc.Overridden {
				val += fmt.Sprintf(" (override; board default %s)", fmtScore(sc.Default))
			} else if sc.NoBoard {
				val += " (no board)"
			}
			var parts []string
			for _, id := range sc.Sources {
				b := byID[id]
				raw := b.Values[m.ID]
				norm, _ := roster.BoardScore(b, m.ID)
				rawStr := fmtRaw(raw, b.Unit)
				name := cmp.Or(b.Short, b.Name, b.ID)
				parts = append(parts, fmt.Sprintf("%s [%s]: %s -> %s", name, b.ID, rawStr, fmtScore(math.Round(norm*10)/10)))
			}
			src := "none"
			if len(parts) > 0 {
				src = strings.Join(parts, "; ")
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\n", ax, val, src)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func fmtScore(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func fmtRaw(v float64, unit string) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	switch {
	case unit == "":
		return s
	case strings.HasPrefix(unit, "$"):
		return "$" + s + strings.TrimPrefix(unit, "$")
	case unit == "%" || unit == "x" || strings.HasPrefix(unit, " "):
		return s + unit
	default:
		return s + " " + unit
	}
}

func shortSource(src string) string {
	if strings.HasPrefix(src, "builtin:") {
		return src
	}
	return model.ShortPath(src)
}
