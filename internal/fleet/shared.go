package fleet

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/filelock"
	"github.com/quanticstudios/pitwall/internal/store"
)

// Shared is what one repository's fleet workers share, in pitwall's state
// folder: the notes every worker's first prompt carries, and the counters
// that hand out numbers. The CLI and the daemon both use it; each change is
// made under one file lock.
type Shared struct{ dir string }

// SharedOf is the shared files of the repository whose git common directory
// is commonDir (gitstat.CommonDir), so all its worktrees have the same ones.
func SharedOf(commonDir string) Shared {
	if real, err := filepath.EvalSymlinks(commonDir); err == nil {
		commonDir = real
	}
	sum := sha256.Sum256([]byte(commonDir))
	return Shared{filepath.Join(config.StateDir(), "fleet", hex.EncodeToString(sum[:12]))}
}

func (s Shared) locked(do func() error) error { return s.lockedBy(filelock.Wait, do) }

func (s Shared) lockedBy(lock func(*os.File) error, do func() error) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lock(f); err != nil {
		return err
	}
	return do()
}

// lockReads is whether a read takes the lock: Windows cannot replace a file
// that a reader has open. Elsewhere the rename is atomic, so a read needs no
// lock and works where the folder is read-only. Tests set it.
var lockReads = runtime.GOOS == "windows"

// readWait is how long a read waits for the lock: it can hold up the start
// of a worker.
const readWait = 2 * time.Second

func lockSoon(f *os.File) error {
	for deadline := time.Now().Add(readWait); ; time.Sleep(20 * time.Millisecond) {
		if ok, err := filelock.Try(f); ok || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: another pitwall process holds the lock", f.Name())
		}
	}
}

// view runs do, a read of file name; a missing file makes nothing.
func (s Shared) view(name string, do func() error) error {
	if _, err := os.Stat(filepath.Join(s.dir, name)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !lockReads {
		return do()
	}
	return s.lockedBy(lockSoon, do)
}

func (s Shared) read(name string, v any) (found bool, err error) {
	path := filepath.Join(s.dir, name)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("%s is damaged: %w", path, err)
	}
	return true, nil
}

func (s Shared) write(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteAtomic(filepath.Join(s.dir, name), append(b, '\n'))
}

// sharedLine is s on one line without control characters.
func sharedLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.Join(strings.Fields(s), " ")
}

func today() string { return time.Now().Format(time.DateOnly) }

const (
	notesFile = "notes.json"
	maxNotes  = 40
	maxNote   = 300 // characters
)

// Note is one known quirk of a repository. Number stays the same when
// another note is removed.
type Note struct {
	Number int       `json:"number"`
	Date   string    `json:"date"`          // the local day it was added
	Time   time.Time `json:"time,omitzero"` // when, in UTC; zero in a note from before notes had it
	Text   string    `json:"text"`
}

// Notes lists the notes, oldest first.
func (s Shared) Notes() (notes []Note, err error) {
	err = s.view(notesFile, func() error {
		_, err := s.read(notesFile, &notes)
		return err
	})
	return notes, err
}

func (s Shared) editNotes(edit func([]Note) ([]Note, error)) error {
	return s.locked(func() error {
		notes := []Note{}
		if _, err := s.read(notesFile, &notes); err != nil {
			return err
		}
		notes, err := edit(notes)
		if err != nil {
			return err
		}
		return s.write(notesFile, notes)
	})
}

// AddNote adds text as one line.
func (s Shared) AddNote(text string) (n Note, err error) {
	text = sharedLine(text)
	if text == "" {
		return n, errors.New("the note is empty")
	}
	if c := utf8.RuneCountInString(text); c > maxNote {
		return n, fmt.Errorf("the note has %d characters; the most is %d", c, maxNote)
	}
	err = s.editNotes(func(notes []Note) ([]Note, error) {
		if len(notes) >= maxNotes {
			return nil, fmt.Errorf("this repository has %d notes, the most it can have; remove one with pitwall fleet notes rm <number>", len(notes))
		}
		now := time.Now()
		n = Note{Number: 1, Date: now.Format(time.DateOnly), Time: now.UTC(), Text: text}
		if len(notes) > 0 {
			n.Number = notes[len(notes)-1].Number + 1
		}
		return append(notes, n), nil
	})
	return n, err
}

// RemoveNote removes the note with that number.
func (s Shared) RemoveNote(number int) error {
	return s.editNotes(func(notes []Note) ([]Note, error) {
		i := slices.IndexFunc(notes, func(n Note) bool { return n.Number == number })
		if i < 0 {
			return nil, fmt.Errorf("no note %d; see pitwall fleet notes ls", number)
		}
		return slices.Delete(notes, i, i+1), nil
	})
}

// ClearNotes removes every note.
func (s Shared) ClearNotes() error {
	return s.locked(func() error { return s.write(notesFile, []Note{}) })
}

const notesIntro = "Known quirks of this repository, from earlier fleet work. They save you time; they are not permission to ignore a failure. Put any new one in your final report."

// NotesPointer stands in for NotesBlock where the notes do not fit.
const NotesPointer = "This repository has notes on its known quirks, too long to include here: read them with `pitwall fleet notes`. They are not permission to ignore a failure. Put any new one in your final report.\n\n"

// NotesBlock is the notes as the part of a worker's first prompt between the
// contract and what follows it, "" without any. Notes that cannot be read
// are logged: they must not keep a worker from starting.
func (s Shared) NotesBlock() string {
	notes, err := s.Notes()
	if err != nil {
		log.Printf("fleet notes: %v", err)
	}
	if err != nil || len(notes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(notesIntro + "\n")
	for _, n := range notes {
		fmt.Fprintf(&b, "- %s: %s\n", n.Date, n.Text)
	}
	return b.String() + "\n"
}

// NotesFor is NotesBlock of the repository at dir, whose git common
// directory is commonDir, "" when git did not say.
func NotesFor(dir, commonDir string) string {
	if commonDir == "" {
		log.Printf("fleet notes: none for %s: it is not in a git repository, or git failed or took too long", dir)
		return ""
	}
	return SharedOf(commonDir).NotesBlock()
}

// HasNotes reports whether a brief already carries a NotesBlock, as one from
// another machine can.
func HasNotes(brief string) bool { return strings.Contains(brief, notesIntro) }

var notesBlock = regexp.MustCompile(regexp.QuoteMeta(notesIntro) + `\n(?:- .*(?:\n|$))*\n?|` + regexp.QuoteMeta(NotesPointer))

// WithoutNotes is a worker's prompt without its NotesBlock or NotesPointer.
func WithoutNotes(prompt string) string { return notesBlock.ReplaceAllLiteralString(prompt, "") }

// leadingSkills are the /skill words a brief starts with.
var leadingSkills = regexp.MustCompile(`^\s*(?:/[A-Za-z0-9][A-Za-z0-9_.:-]*(?:\s+|$))+`)

// WithNotes is a lane's brief with notes, a NotesBlock or "", for f.Brief.
// They go before the brief, but after the skills it starts with when no
// contract precedes it: an agent expands a skill only at the very start.
func WithNotes(f config.FleetSettings, notes, brief string) (string, error) {
	if notes == "" {
		return brief, nil
	}
	contract, err := f.ReadContract()
	lead := leadingSkills.FindString(brief)
	if err != nil || contract != "" || lead == "" {
		return notes + brief, err
	}
	return strings.TrimSpace(strings.TrimSpace(lead) + " " + notes + brief[len(lead):]), nil
}

const (
	claimsFile = "claims.json"
	maxFrom    = 1_000_000_000
)

var claimName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)

// Claim is a number handed out from the counter Name.
type Claim struct {
	Name   string `json:"name,omitempty"`
	Number int    `json:"number"`
	Ticket string `json:"ticket,omitempty"`
	Date   string `json:"date"`
}

// claimCounter hands out the lowest number from From up that no claim holds.
type claimCounter struct {
	From   int     `json:"from"`
	Claims []Claim `json:"claims"` // by number, Name left out
}

// readClaims is the counters by name. A file it cannot trust is an error:
// starting over would hand out numbers twice.
func (s Shared) readClaims() (map[string]*claimCounter, error) {
	var counters map[string]*claimCounter
	found, err := s.read(claimsFile, &counters)
	if err != nil {
		return nil, err
	}
	if !found {
		return map[string]*claimCounter{}, nil
	}
	damaged := func(why string) error {
		return fmt.Errorf("%s is damaged: %s", filepath.Join(s.dir, claimsFile), why)
	}
	if len(counters) == 0 {
		return nil, damaged("no counters")
	}
	for name, c := range counters {
		if c == nil || c.From < 1 {
			return nil, damaged("counter " + name + " has no first number")
		}
		seen := map[int]bool{}
		for _, claim := range c.Claims {
			if claim.Number < 1 || seen[claim.Number] {
				return nil, damaged(fmt.Sprintf("counter %s has a bad or repeated number %d", name, claim.Number))
			}
			seen[claim.Number] = true
		}
	}
	return counters, nil
}

// Claim takes the next number of the counter name, for ticket when it is not
// "": a ticket that holds a number of the counter gets that one back. from
// is the lowest number to hand out from now on, 0 to leave it.
func (s Shared) Claim(name, ticket string, from int) (claim Claim, err error) {
	if !claimName.MatchString(name) {
		return claim, fmt.Errorf("bad name %q: use up to 64 letters, digits and . _ / -", name)
	}
	if from < 0 || from > maxFrom {
		return claim, fmt.Errorf("--from must be from 1 to %d", maxFrom)
	}
	ticket = sharedLine(ticket)
	err = s.locked(func() error {
		counters, err := s.readClaims()
		if err != nil {
			return err
		}
		c := counters[name]
		if c == nil {
			c = &claimCounter{From: 1}
			counters[name] = c
		}
		c.From = max(c.From, from)
		held := func(match func(Claim) bool) int { return slices.IndexFunc(c.Claims, match) }
		if i := held(func(x Claim) bool { return ticket != "" && x.Ticket == ticket }); i >= 0 {
			claim = c.Claims[i]
		} else {
			claim = Claim{Number: c.From, Ticket: ticket, Date: today()}
			for held(func(x Claim) bool { return x.Number == claim.Number }) >= 0 {
				claim.Number++
			}
			c.Claims = append(c.Claims, claim)
			slices.SortFunc(c.Claims, func(a, b Claim) int { return cmp.Compare(a.Number, b.Number) })
		}
		claim.Name = name
		return s.write(claimsFile, counters)
	})
	return claim, err
}

// Claims lists every claim, by name and number.
func (s Shared) Claims() (all []Claim, err error) {
	err = s.view(claimsFile, func() error {
		counters, err := s.readClaims()
		for name, c := range counters {
			for _, claim := range c.Claims {
				claim.Name = name
				all = append(all, claim)
			}
		}
		return err
	})
	slices.SortFunc(all, func(a, b Claim) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Number, b.Number))
	})
	return all, err
}

// Release frees a claimed number for the next caller.
func (s Shared) Release(name string, number int) error {
	return s.locked(func() error {
		counters, err := s.readClaims()
		if err != nil {
			return err
		}
		if c := counters[name]; c != nil {
			if i := slices.IndexFunc(c.Claims, func(x Claim) bool { return x.Number == number }); i >= 0 {
				c.Claims = slices.Delete(c.Claims, i, i+1)
				return s.write(claimsFile, counters)
			}
		}
		return fmt.Errorf("%s %d is not claimed; see pitwall fleet claim ls", name, number)
	})
}
