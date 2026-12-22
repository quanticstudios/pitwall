package main

import (
	"bytes"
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
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/race"
)

const raceUsage = `usage:
  pitwall race start <name> --check "<command>" (--lower|--higher) [--runs 7]
                     [--from <ref>] [--preset <name>|--as <agent>]
                     -- "<shared brief>" "<direction 1>" "<direction 2>" ["<3>" ["<4>"]]
                          start a worker per direction on branches <name>-1,
                          <name>-2, ..., all from one commit (default: the default
                          branch's). The check's score is the last line of its
                          stdout that is only a number; --lower or --higher says
                          which way is better. Workers start as worktree new --as
                          does, by default as the engineer; --preset picks the
                          engineer's preset by name
  pitwall race score <name> [--runs N] [--timeout 10m] [--json]
                          run the recorded check on the base and every branch in
                          turn, N times each, and say whether a branch won. A
                          win takes 5 runs or more; use 10 for a noisy check
  pitwall race ls [--json]
                          list this repository's races
  No number, no race: use one worker for a task a command can't measure.`

const maxRacers = 4

func runRace(args []string, out, errOut io.Writer) int {
	// SIGPIPE: | head closes the output, and dying there would skip the cleanup.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	defer stop()
	if err := raceCommand(ctx, args, out, errOut); err != nil {
		fmt.Fprintln(errOut, "pitwall:", err)
		return 1
	}
	return 0
}

func raceCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New(raceUsage)
	}
	if slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		_, err := fmt.Fprintln(out, raceUsage)
		return err
	}
	command, args := args[0], args[1:]
	var words []string
	if i := slices.Index(args, "--"); i >= 0 && command == "start" {
		args, words = args[:i], args[i+1:]
	}
	flags := flag.NewFlagSet("race "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var r race.Race
	var higher, jsonOut bool
	var from, preset, as string
	var limit time.Duration
	names := 1
	switch command {
	case "start":
		flags.StringVar(&r.Check, "check", "", "")
		flags.BoolVar(&r.Lower, "lower", false, "")
		flags.BoolVar(&higher, "higher", false, "")
		flags.IntVar(&r.Runs, "runs", 7, "")
		flags.StringVar(&from, "from", "", "")
		flags.StringVar(&preset, "preset", "", "")
		flags.StringVar(&as, "as", "", "")
	case "score":
		flags.IntVar(&r.Runs, "runs", 0, "")
		flags.DurationVar(&limit, "timeout", 10*time.Minute, "")
		flags.BoolVar(&jsonOut, "json", false, "")
	case "ls":
		names = 0
		flags.BoolVar(&jsonOut, "json", false, "")
	default:
		return fmt.Errorf("unknown command %q\n%s", command, raceUsage)
	}
	pos, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, raceUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, raceUsage)
	}
	if len(pos) != names {
		return errors.New(raceUsage)
	}
	if command == "start" {
		switch {
		case strings.TrimSpace(r.Check) == "":
			return errors.New("--check needs the command that prints the score: no number, no race")
		case r.Lower == higher:
			return errors.New("say which way is better with one of --lower or --higher")
		case r.Runs < 1:
			return errors.New("--runs must be 1 or more")
		case preset != "" && as != "":
			return errors.New("use one of --as and --preset")
		case len(words) < 3 || len(words) > maxRacers+1:
			return errors.New("after -- pass the shared brief and two to four directions, each quoted")
		case slices.ContainsFunc(words, func(s string) bool { return strings.TrimSpace(s) == "" }):
			return errors.New("the brief and the directions can't be empty")
		}
	}
	if command == "score" && (r.Runs < 0 || limit <= 0) {
		return errors.New("--runs and --timeout must be more than 0")
	}
	if r.Root, err = control.MainRoot(ctx, "."); err != nil {
		return err
	}
	if command == "ls" {
		return listRaces(out, r.Root, jsonOut)
	}
	if r.Name = gitstat.Slug(pos[0]); r.Name == "" {
		return errors.New("a race's name must contain a letter or digit")
	}
	if command == "start" {
		return startRace(ctx, r, from, preset, cmp.Or(as, "engineer"), words[0], words[1:], out, errOut)
	}
	saved, err := race.Load(config.StateDir(), r.Root, r.Name)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no race %q in this repository (see pitwall race ls)", r.Name)
	}
	if err != nil {
		return err
	}
	saved.Runs = cmp.Or(r.Runs, saved.Runs)
	res, err := scoreRace(ctx, saved, limit, errOut)
	if res == nil {
		return err
	}
	// A result can come with an error: the base's worktree would not go.
	if jsonOut {
		return errors.Join(json.NewEncoder(out).Encode(res), err)
	}
	return errors.Join(printRace(out, res), err)
}

// raceBranch is the branch of the race's i-th worker, counted from 0.
func raceBranch(name string, i int) string { return fmt.Sprintf("%s-%d", name, i+1) }

// startRace starts a worker per direction with worktree new and records
// the race with the ones that started. A start that fails stops no other.
func startRace(ctx context.Context, r race.Race, from, preset, as, shared string, directions []string, out, errOut io.Writer) error {
	var err error
	if r.Base, err = gitstat.Commit(ctx, r.Root, from); err != nil {
		return err
	}
	for i := range maxRacers {
		// why: an earlier race's record would be lost under its branches.
		if b := raceBranch(r.Name, i); gitstat.Qualify(ctx, r.Root, b) != "" {
			return fmt.Errorf("branch %s exists: pick another race name", b)
		}
	}
	r.Started = time.Now()
	var failed int
	for i, direction := range directions {
		b := raceBranch(r.Name, i)
		args := []string{"new", b, "--from", r.Base, "--as", as, "--local"}
		if preset != "" {
			args = append(args, "--driver", preset, "--reason", "race "+r.Name)
		}
		var tab bytes.Buffer
		err := worktreeCommand(ctx, append(args, "--", raceBrief(r, shared, direction)), nil, &tab, errOut)
		if err != nil {
			fmt.Fprintf(errOut, "pitwall: %s: %v\n", b, err)
		}
		if tab.Len() == 0 { // worktree new prints the tab once it is open, even when its setup failed
			failed++
			continue
		}
		r.Branches = append(r.Branches, race.Branch{Name: b, Direction: direction})
		if err := r.Save(config.StateDir()); err != nil {
			return fmt.Errorf("%s started, but the race can't be recorded: %w", b, err)
		}
		fmt.Fprintf(out, "%s %s: %s\n", strings.TrimSpace(tab.String()), b, direction)
	}
	if len(r.Branches) == 0 {
		return errors.New("no worker started, so there is no race")
	}
	fmt.Fprintf(out, "When they have committed: pitwall race score %s\n", r.Name)
	if failed > 0 {
		var started []string
		for _, b := range r.Branches {
			started = append(started, b.Name)
		}
		return fmt.Errorf("%d of %d workers did not start; started: %s. Nothing was deleted, and the race goes on with those", failed, len(directions), strings.Join(started, ", "))
	}
	return nil
}

// raceBrief is one worker's brief.
//
// why: not DONE as the last line. A named agent's DONE hands its tab to the
// next stage, which has never seen this brief.
func raceBrief(r race.Race, shared, direction string) string {
	return fmt.Sprintf(`%s

Your direction: %s

This is a race. Other workers try other directions on the same problem, each on a branch of its own from the same commit. Stay on your direction, even if another looks better. This check scores your branch, run at the top of your worktree at your last commit:

    %s

Its score is the last line it prints that is only a number, and %s is better. pitwall kept this command when the race started and runs that copy.

- Don't edit the check, the files it runs, or the data and settings it measures with. Improve what it measures. A branch that changes a file the check names is flagged.
- Run the check before and after your change. Other workers load this machine too, so expect your own numbers to vary.
- Commit on your branch. Only commits count, and a worktree with uncommitted files can't be scored.
- Don't push, don't open a pull request and don't merge, whatever your role says.

When you finish, reply with what you changed and the scores you measured. If your direction does not help, say so: that is a result too. Make your last line READY TO SCORE, not DONE, which would hand this tab to a later stage. Use BLOCKED: <why> if you can't go on.`,
		shared, direction, r.Check, r.Better())
}

// raceScore is the base's or a branch's part of a result.
type raceScore struct {
	race.Branch
	Commit        string       `json:"commit"`
	Scores        []float64    `json:"scores"`
	Median        *float64     `json:"median,omitempty"`
	Spread        *float64     `json:"spread,omitempty"`         // interquartile range
	Change        *float64     `json:"change,omitempty"`         // median less the base's
	ChangePercent *float64     `json:"change_percent,omitempty"` // absent when the base's median is 0
	Verdict       race.Verdict `json:"verdict,omitempty"`
	Why           string       `json:"why,omitempty"` // it is disqualified
	ChangedCheck  []string     `json:"changed_check_files,omitempty"`

	dir string
}

type raceResult struct {
	Name     string       `json:"name"`
	Check    string       `json:"check"`
	Better   string       `json:"better"` // lower or higher
	Runs     int          `json:"runs"`
	Base     raceScore    `json:"base"`
	Branches []*raceScore `json:"branches"`
	Winner   string       `json:"winner"`         // a branch, "" for none
	Look     string       `json:"look,omitempty"` // the command that shows the winner's change
}

// scoreRace runs r's check r.Runs times on the base and each branch, one
// run at a time and the base first in every round, so a machine that slows
// down slows them all.
func scoreRace(ctx context.Context, r race.Race, limit time.Duration, progress io.Writer) (res *raceResult, err error) {
	lock, err := os.OpenFile(filepath.Join(config.StateDir(), "races", "score.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if ok, err := tryLock(lock); err != nil {
		return nil, err
	} else if !ok {
		return nil, errors.New("another race is being scored on this machine, and the two would disturb each other: try again when it ends")
	}
	res = &raceResult{Name: r.Name, Check: r.Check, Better: r.Better(), Runs: r.Runs}
	if err := findRacers(ctx, r, res); err != nil {
		return nil, err
	}
	dir, remove, err := baseTree(ctx, r.Root, r.Base)
	defer func() { err = errors.Join(err, remove()) }()
	if err != nil {
		return nil, err
	}
	res.Base = raceScore{Branch: race.Branch{Name: "base"}, Commit: r.Base, dir: dir}
	for n := range r.Runs {
		for _, s := range slices.Concat([]*raceScore{&res.Base}, res.Branches) {
			if s.Why != "" {
				continue
			}
			score, err := race.Run(ctx, s.dir, r.Check, limit)
			if ctx.Err() != nil {
				return nil, errors.New("interrupted: no result")
			}
			if err != nil && s == &res.Base {
				return nil, fmt.Errorf("the base failed the check, so there is no result: %w", err)
			}
			if err != nil {
				s.Why = err.Error()
				fmt.Fprintf(progress, "run %d of %d, %s: %v\n", n+1, r.Runs, s.Name, err)
				continue
			}
			s.Scores = append(s.Scores, score)
			fmt.Fprintf(progress, "run %d of %d, %s: %s\n", n+1, r.Runs, s.Name, num(score))
		}
	}
	made, err := gitstat.Status(ctx, dir) // files the check itself writes
	if err != nil {
		return nil, err
	}
	for _, s := range res.Branches {
		if s.Why != "" {
			continue
		}
		head, err := gitstat.Head(ctx, s.dir)
		if err != nil {
			return nil, err
		}
		files, err := gitstat.Status(ctx, s.dir)
		if err != nil {
			return nil, err
		}
		files = slices.DeleteFunc(files, func(f string) bool { return slices.Contains(made, f) })
		if head != s.Commit {
			s.Why = "it got a new commit while it was scored: score it again"
		} else if len(files) > 0 {
			s.Why = fmt.Sprintf("%s changed while it was scored: commit and score it again", strings.Join(files[:min(len(files), 5)], ", "))
		}
	}
	judge(r, res)
	return res, nil
}

// findRacers fills res.Branches with each branch's worktree and commit,
// and refuses when one has uncommitted changes.
func findRacers(ctx context.Context, r race.Race, res *raceResult) error {
	trees, err := gitstat.ListWorktrees(ctx, r.Root)
	if err != nil {
		return err
	}
	var dirty []string
	for _, b := range r.Branches {
		s := &raceScore{Branch: b, Scores: []float64{}}
		res.Branches = append(res.Branches, s)
		i := slices.IndexFunc(trees, func(t gitstat.Worktree) bool { return t.Branch == b.Name })
		if i < 0 {
			s.Why = "no worktree has this branch checked out"
			continue
		}
		s.dir, s.Commit = trees[i].Path, trees[i].Head
		if _, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) { // git lists it until a prune
			s.Why = "its worktree folder is gone"
			continue
		}
		files, err := gitstat.Status(ctx, s.dir)
		if err != nil {
			return err
		}
		if len(files) > 0 {
			dirty = append(dirty, fmt.Sprintf("%s (%s)", b.Name, strings.Join(files[:min(len(files), 5)], ", ")))
			continue
		}
		changed, err := gitstat.Command(ctx, r.Root, "diff", "--name-only", "--no-renames", "-z", r.Base, s.Commit).Output()
		if err != nil {
			return fmt.Errorf("list the files %s changed: %w", b.Name, err)
		}
		for _, f := range strings.Split(strings.Trim(string(changed), "\x00"), "\x00") {
			if f != "" && race.Names(r.Check, f) {
				s.ChangedCheck = append(s.ChangedCheck, f)
			}
		}
	}
	if len(dirty) > 0 {
		return fmt.Errorf("uncommitted files in %s: a race scores commits, so commit or remove them first. If no worker did, the check itself may have written them: have it clean up, or let git ignore them", strings.Join(dirty, "; "))
	}
	return nil
}

// baseTree checks commit out in a temporary worktree beside the branches'
// own, so all are on one disk. remove deletes it, after a failure or once
// ctx ended too, and is never nil.
func baseTree(ctx context.Context, root, commit string) (dir string, remove func() error, err error) {
	trees := filepath.Join(root, ".worktrees")
	if err = os.MkdirAll(trees, 0o755); err == nil {
		dir, err = os.MkdirTemp(trees, "race-base-*")
	}
	if err != nil {
		return "", func() error { return nil }, err
	}
	// why: WithoutCancel, because a killed git leaves the worktree locked.
	msg, err := gitstat.Command(context.WithoutCancel(ctx), root, "worktree", "add", "--detach", dir, commit).CombinedOutput()
	added := err == nil
	if err != nil {
		err = fmt.Errorf("check out the base: %w: %s", err, bytes.TrimSpace(msg))
	}
	// why: tree, not the result dir. A return that set dir to "" would have
	// remove name the repository's own worktree.
	tree := dir
	return dir, func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err := gitstat.RemoveWorktree(ctx, root, tree, false, true)
		if !added {
			err = nil // git may never have known the folder
		}
		if err = errors.Join(err, os.RemoveAll(tree)); err != nil {
			return fmt.Errorf("remove the base's worktree %s: %w", tree, err)
		}
		return nil
	}, err
}

// judge fills in the medians and verdicts from the scores.
func judge(r race.Race, res *raceResult) {
	runs := make([][]float64, len(res.Branches))
	for i, s := range res.Branches {
		if s.Why == "" {
			runs[i] = s.Scores
		}
	}
	for i, v := range race.Decide(r.Lower, res.Base.Scores, runs) {
		res.Branches[i].Verdict = v
	}
	base := race.Median(res.Base.Scores)
	for _, s := range slices.Concat([]*raceScore{&res.Base}, res.Branches) {
		if s.Why != "" {
			continue
		}
		median, spread := race.Median(s.Scores), race.Spread(s.Scores)
		s.Median, s.Spread = &median, &spread
		if s == &res.Base {
			continue
		}
		change := median - base
		s.Change = &change
		if base != 0 {
			percent := 100 * change / math.Abs(base)
			s.ChangePercent = &percent
		}
		if s.Verdict == race.Winner {
			res.Winner = s.Name
			res.Look = fmt.Sprintf("git diff %.12s %s", r.Base, s.Name)
		}
	}
}

func printRace(out io.Writer, res *raceResult) error {
	fmt.Fprintf(out, "%s: %s, %s is better, %s each\n\n", res.Name, res.Check, res.Better, plural(res.Runs, "run"))
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "BRANCH\tMEDIAN\tSPREAD\tCHANGE\tVERDICT\tDIRECTION")
	fmt.Fprintf(w, "base\t%s\t%s\t\t\t\n", num(*res.Base.Median), num(*res.Base.Spread))
	var notes, tied []string
	for _, s := range res.Branches {
		median, spread, change := "-", "-", "-"
		if s.Median != nil {
			median, spread, change = num(*s.Median), num(*s.Spread), fmt.Sprintf("%+.4g", *s.Change)
			if s.ChangePercent != nil {
				change = fmt.Sprintf("%+.1f%%", *s.ChangePercent)
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, median, spread, change, s.Verdict, raceLine(s.Direction))
		if s.Why != "" {
			notes = append(notes, s.Name+": "+s.Why)
		}
		if s.Commit == res.Base.Commit {
			notes = append(notes, s.Name+" has no commits yet, so it ran the base's code")
		}
		if len(s.ChangedCheck) > 0 {
			notes = append(notes, fmt.Sprintf("%s changed %s, which the check names: read that change before you trust its score", s.Name, strings.Join(s.ChangedCheck, ", ")))
		}
		if s.Verdict == race.Tie {
			tied = append(tied, s.Name)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out)
	for _, n := range notes {
		fmt.Fprintln(out, n)
	}
	var err error
	switch {
	case res.Winner != "":
		_, err = fmt.Fprintf(out, "Winner: %s. Look at it with: %s\nIts worker was told not to push, so push the branch and open the pull request yourself.\n", res.Winner, res.Look)
	case len(tied) > 0:
		_, err = fmt.Fprintf(out, "No winner: %s beat the base, but not each other.\n", strings.Join(tied, " and "))
	case res.Runs < race.MinRuns:
		_, err = fmt.Fprintf(out, "No winner: it takes %d runs or more to call one.\n", race.MinRuns)
	default:
		_, err = fmt.Fprintln(out, "No winner: no branch clearly beats the base.")
	}
	return err
}

func listRaces(out io.Writer, root string, jsonOut bool) error {
	races, err := race.List(config.StateDir(), root)
	if err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(out).Encode(races)
	}
	if len(races) == 0 {
		_, err := fmt.Fprintln(out, "No races in this repository.")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tBETTER\tRUNS\tBASE\tBRANCHES\tSTARTED\tCHECK")
	for _, r := range races {
		var names []string
		for _, b := range r.Branches {
			names = append(names, b.Name)
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%.12s\t%s\t%s\t%s\n", r.Name, r.Better(), r.Runs, r.Base, strings.Join(names, " "), ago(time.Since(r.Started)), raceLine(r.Check))
	}
	return w.Flush()
}

// num prints a score with four digits, or all of a large one's whole part.
func num(n float64) string {
	if math.Abs(n) >= 1000 {
		return fmt.Sprintf("%.0f", n)
	}
	return fmt.Sprintf("%.4g", n)
}

// raceLine is s on one line of a table, cut when long.
func raceLine(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 60 {
		r = append(r[:59], '…')
	}
	return string(r)
}
