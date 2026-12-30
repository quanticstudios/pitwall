package gitstat

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// leadTickets are the tickets a commit's subject starts with, as "ENG-1: …",
// "[ENG-1] …" and "ENG-1, ENG-2: …".
var leadTickets = regexp.MustCompile(`^\W*[A-Z][A-Z0-9]+-[0-9]+\b(?:(?:\s*[,/&+]\s*|\s+and\s+|\s+)[A-Z][A-Z0-9]+-[0-9]+\b)*`)

var ticketID = regexp.MustCompile(`[A-Z][A-Z0-9]+-[0-9]+`)

// LandedTickets is when each ticket last had a commit made after since on
// dir's default branch. Only tickets a subject starts with count: one named
// further on, or in a revert, may be about work still to do.
func LandedTickets(ctx context.Context, dir string, since time.Time) (map[string]time.Time, error) {
	base, err := defaultRef(ctx, dir)
	if err != nil || base == "" {
		return nil, err
	}
	// why: with no main or master defaultRef is the checked-out branch, where nothing has landed.
	if name := BranchName(base); strings.HasPrefix(base, "refs/heads/") && name != "main" && name != "master" {
		return nil, nil
	}
	out, err := git(ctx, dir, "log", "--since=@"+strconv.FormatInt(since.Unix(), 10), "--format=%ct %s", base, "--")
	if err != nil {
		return nil, err
	}
	landed := map[string]time.Time{}
	for line := range strings.Lines(out) {
		at, subject, _ := strings.Cut(strings.TrimSpace(line), " ")
		sec, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			continue
		}
		for _, id := range ticketID.FindAllString(leadTickets.FindString(subject), -1) {
			if t := time.Unix(sec, 0); t.After(landed[id]) {
				landed[id] = t
			}
		}
	}
	return landed, nil
}
