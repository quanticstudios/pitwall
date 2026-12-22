package daemon

import (
	"context"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
)

// argvRoom is what argvLimit keeps for a worker's program and its flags.
const argvRoom = 1000

// promptWithNotes is build given the fleet notes of the repository at dir,
// "" without any. Callers must not hold d.mu: it runs git and reads files.
func (d *Daemon) promptWithNotes(dir string, build func(notes string) (string, error)) (string, error) {
	notes := ""
	if d.o.CommonDir != nil && dir != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if common := d.o.CommonDir(ctx, dir); common != "" {
			notes = fleet.SharedOf(common).NotesBlock()
		}
	}
	prompt, err := build(notes)
	if err == nil && notes != "" && argvLimit > 0 && windowsArgv([]string{prompt})+argvRoom > argvLimit {
		return build(fleet.NotesPointer)
	}
	return prompt, err
}
