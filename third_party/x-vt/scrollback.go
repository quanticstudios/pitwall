package vt

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultScrollbackSize is the default maximum number of lines in the scrollback buffer.
const DefaultScrollbackSize = 10000

// Scrollback represents a scrollback buffer that stores lines scrolled off the screen.
type Scrollback struct {
	lines    []uv.Line
	flags    []LineFlags // flags[i] belongs to lines[i]
	maxLines int
	// pitwall: sink, when set, takes each line in place of the buffer.
	sink func(uv.Line, LineFlags)
}

// NewScrollback creates a new scrollback buffer with the given maximum number of lines.
func NewScrollback(maxLines int) *Scrollback {
	if maxLines <= 0 {
		maxLines = DefaultScrollbackSize
	}
	// pitwall: no preallocated lines; with a sink they are never used.
	return &Scrollback{maxLines: maxLines}
}

// pitwall: detach buffered rows before the first callback sees the scrollback.
func (s *Scrollback) setSink(fn func(uv.Line, LineFlags)) {
	if s == nil {
		return
	}
	s.sink = fn
	if fn == nil {
		return
	}
	lines, flags := s.lines, s.flags
	s.lines, s.flags = nil, nil
	for i, line := range lines {
		fn(line, flags[i])
	}
}

// Push adds a line to the scrollback buffer.
// If the buffer is full, the oldest line is removed.
func (s *Scrollback) Push(line uv.Line) {
	s.push(line, 0)
}

// push is Push with the row's flags. A line with LineWrapped keeps its
// trailing blanks: they are text that goes on in the next.
func (s *Scrollback) push(line uv.Line, f LineFlags) {
	if s == nil || s.maxLines <= 0 {
		return
	}

	// Find last non-empty cell to trim trailing empty cells.
	// This helps with wrapping and window resizing.
	lastNonEmpty := -1
	if f&LineWrapped != 0 {
		lastNonEmpty = len(line) - 1
	}
	for i := len(line) - 1; i > lastNonEmpty; i-- {
		c := &line[i]
		if !c.IsZero() && !c.Equal(&uv.EmptyCell) {
			lastNonEmpty = i
			break
		}
	}

	// pitwall: a sink copies what it keeps, so it gets the row itself.
	if s.sink != nil {
		s.sink(line[:lastNonEmpty+1], f)
		return
	}

	// Clone the line content up to and including the last non-empty cell
	cloned := slices.Clone(line[:lastNonEmpty+1])

	if len(s.lines) >= s.maxLines {
		// Remove oldest line and append new one
		s.lines = slices.Delete(s.lines, 0, 1)
		s.flags = slices.Delete(s.flags, 0, 1)
	}
	s.lines = append(s.lines, cloned)
	s.flags = append(s.flags, f)
}

// PushN adds n lines from the buffer starting at line y to the scrollback.
func (s *Scrollback) PushN(buf *uv.RenderBuffer, y, n int) {
	if s == nil || buf == nil || n <= 0 {
		return
	}

	for i := range min(n, buf.Height()-y) {
		if line := buf.Line(y + i); line != nil {
			s.Push(line)
		}
	}
}

// Len returns the number of lines in the scrollback buffer.
func (s *Scrollback) Len() int {
	if s == nil {
		return 0
	}
	return len(s.lines)
}

// MaxLines returns the maximum number of lines the scrollback buffer can hold.
func (s *Scrollback) MaxLines() int {
	if s == nil {
		return 0
	}
	return s.maxLines
}

// SetMaxLines sets the maximum number of lines in the scrollback buffer.
// If the current number of lines exceeds the new maximum, oldest lines are removed.
func (s *Scrollback) SetMaxLines(maxLines int) {
	if s == nil || maxLines <= 0 {
		return
	}

	s.maxLines = maxLines
	if len(s.lines) > maxLines {
		// Remove oldest lines
		s.lines = s.lines[len(s.lines)-maxLines:]
		s.flags = s.flags[len(s.flags)-maxLines:]
	}
}

// Line returns the line at the given index.
// Index 0 is the oldest line, Len()-1 is the most recent.
// Returns nil if index is out of bounds.
func (s *Scrollback) Line(index int) uv.Line {
	if s == nil || index < 0 || index >= len(s.lines) {
		return nil
	}
	return s.lines[index]
}

// Wrapped reports whether the line at index soft-wraps onto the next.
func (s *Scrollback) Wrapped(index int) bool {
	return s != nil && index >= 0 && index < len(s.flags) && s.flags[index]&LineWrapped != 0
}

// Lines returns all lines in the scrollback buffer.
// Index 0 is the oldest line.
func (s *Scrollback) Lines() []uv.Line {
	if s == nil {
		return nil
	}
	return s.lines
}

// Flags returns each line's flags, in the order of Lines.
func (s *Scrollback) Flags() []LineFlags {
	if s == nil {
		return nil
	}
	return s.flags
}

// Clear removes all lines from the scrollback buffer.
func (s *Scrollback) Clear() {
	if s == nil {
		return
	}
	s.lines = s.lines[:0]
	s.flags = s.flags[:0]
}

// CellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest).
// Returns nil if position is out of bounds.
func (s *Scrollback) CellAt(x, y int) *uv.Cell {
	line := s.Line(y)
	if line == nil || x < 0 || x >= len(line) {
		return nil
	}
	return &line[x]
}
