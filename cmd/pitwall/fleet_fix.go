package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// maxReviewInput is the most fleet fix reads of a review; the daemon cuts
// it further for the prompt, with a mark.
const maxReviewInput = 1 << 20

// fleetFix starts a fresh agent for a review round on a worker, whose tab
// may have closed, and prints the tab's address.
func fleetFix(args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("fleet fix", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	session := flags.String("session", "", "")
	review := flags.String("review", "", "")
	preset := flags.String("preset", "", "")
	force := flags.Bool("force", false, "")
	rejected := []string{}
	flags.Func("rejected", "", func(s string) error {
		if strings.TrimSpace(s) == "" {
			return errors.New("empty approach")
		}
		rejected = append(rejected, s)
		return nil
	})
	pos, err := parseFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(out, fleetUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, fleetUsage)
	}
	if len(pos) != 1 {
		return errors.New(fleetUsage)
	}
	if *review == "" {
		return errors.New("fleet fix needs --review <file>, or --review - for stdin")
	}
	if *review != "-" {
		fd, err := os.Open(*review)
		if err != nil {
			return err
		}
		defer fd.Close()
		in = fd
	}
	text, err := io.ReadAll(io.LimitReader(in, maxReviewInput+1))
	if err != nil {
		return fmt.Errorf("read the review: %w", err)
	}
	if len(text) > maxReviewInput {
		return errors.New("the review is over 1 MiB")
	}
	if strings.TrimSpace(string(text)) == "" {
		return errors.New("the review is empty")
	}
	req := map[string]any{"type": "fleetFix", "tab": pos[0], "review": string(text), "rejected": rejected, "force": *force}
	for k, v := range map[string]string{"preset": *preset, "fromPane": os.Getenv("PITWALL_PANE"), "session": *session} {
		if v != "" {
			req[k] = v
		}
	}
	client, welcome, err := dialJSON("pitwall-fleet")
	if err != nil {
		return err
	}
	defer client.Close()
	if caps, _ := welcome["capabilities"].([]any); !slices.Contains(caps, any("fleetFix")) {
		return errors.New("this daemon is older than pitwall fleet fix; update it to run a fix round")
	}
	data, err := client.call(req, 2*time.Minute) // the diff stat and the agent's start
	if err != nil {
		return err
	}
	tab, _ := data["tab"].(string)
	addr := "@" + tab
	if conn, err := dialCLI(); err == nil {
		defer conn.Close()
		if st, err := syncCLI(conn); err == nil {
			if w := st.Workspace(tab); w != nil {
				if n := tabNumber("", st.Numbered(w.SessionID), tab); n != "" {
					addr = "#" + n
				}
			}
		}
	}
	_, err = fmt.Fprintln(out, addr)
	return err
}
