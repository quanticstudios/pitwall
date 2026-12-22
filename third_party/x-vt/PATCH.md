# x/vt patch

This directory contains `github.com/charmbracelet/x/vt` at
`v0.0.0-20261001101533-953920dd3285`, commit
[`953920dd32852646690911d603874c7057482653`](https://github.com/charmbracelet/x/commit/953920dd32852646690911d603874c7057482653).
The upstream MIT license is in `LICENSE`.

## Patch

`NewEmulator` in `emulator.go` calls `t.scrs[1].SetScrollback(nil)` after
creating the alternate screen. A nil buffer disables history for scrolling
and screen erasure. Resize and reset preserve the nil buffer. The main screen
keeps its upstream behavior and public APIs remain unchanged.

Pitwall never displays alternate-screen history. Keeping full cells for its
10,000 invisible history lines retains about 134 MiB per pane at 120 columns.
Disabling that buffer retains zero history lines.

## Patch: line flags, soft wraps for reflow

`lineflags.go` adds `LineFlags`, one byte of metadata per row, with
`Emulator.LineFlags` and `Emulator.SetLineFlags` on the active screen.
`Screen` keeps a `flags` slice beside its buffer: `InsertLine` and
`DeleteLine` shift it with the rows when the scroll region spans every
column, `Clear` and `Reset` zero it, and `Resize` adds or drops rows at the
bottom as the buffer does. Lines that `DeleteLine` and
`ClearWithScrollback` push to the scrollback take their flags along;
`Scrollback.Flags` returns them in the order of `Lines`. `Push` and `PushN`
push flag 0.

pitwall rewraps the main screen and its history when a pane changes width,
which needs to know which rows ended at the right margin rather than at a
line break. Upstream does not record that.

- `LineWrapped` marks such a row. `handleGrapheme` in `utf8.go` sets it when
  autowrap moves to the next row. Erasing or filling a row through its last
  column clears it, and so does a resize to another width.
  `Screen.Wrapped`, `Scrollback.Wrapped` and `Screen.Line` read it.
- A wrapped line in the scrollback keeps its trailing blanks, which are text
  that goes on in the next line.
- A wide character that does not fit before the right margin wraps whole and
  leaves a zero cell behind, as in xterm. One that ends in the last column
  leaves the cursor there waiting to wrap. Upstream wrote a cut-off blank in
  the first case and let the next character overwrite the wide character's
  right half in the second.
- `Emulator.MainLines` returns the main screen's rows, flags and cursors,
  `Emulator.SetMainLines` replaces them in place without resizing, and
  `Emulator.ResizeMain` resizes with the main screen's rows replaced. The
  rewrapping itself lives in pitwall's `internal/vt/reflow.go`.

pitwall also records OSC 133 shell integration marks in the flags
(`LinePrompt`, `LineInput`, `LineOutput`, `LineEnd`) and moves them into its
own history with each line. Other per-row metadata belongs in the same byte.

`TestSoftWrapFlags` in `wrap_test.go` and `TestLineFlags` in
`lineflags_test.go` cover the flags (`go -C third_party/x-vt test ./...`).
`internal/vt/reflow_test.go` covers the reflow, and `TestPromptMarks` in
`internal/vt` follows OSC 133 marks into pitwall's history.

## Patch: scrolling moves rows, not cells

`Screen.DeleteLine` and `Screen.InsertLine` rotate the row slices in
`uv.Buffer.Lines` when the scroll region spans every column, instead of
copying the region cell by cell as `uv.Buffer.DeleteLineArea` and
`InsertLineArea` do. The rows that come round are filled with
`uv.EmptyCell`, or the pen's blank cell when it has a background, as the
cell copy would fill them, and `n` is clamped to the rows left in the region.
Lines bound for the scrollback are cloned into it before their rows are
reused. Narrower regions keep the cell copy.

pitwall feeds every byte of agent output through `Emulator.Write`, and the
cell copy on each new line was about half of its CPU time.

`TestLineMovesMatchCellCopy` in `hotpath_test.go` checks IL, DL, SU and SD
against the cell copy with and without margins and a colored pen, and that
no two rows share cells.

## Patch: scrollback sink, cached autowrap, fewer allocations

`Emulator.SetScrollbackSink` gives the main screen's `Scrollback` a sink:
each line that `DeleteLine` or `ClearWithScrollback` would have cloned into
the buffer goes to the sink instead, trimmed the same way, as the screen's
own row and with its flags. The buffer stays empty. Only `e.scrs[0]` gets the
sink; the alternate screen has no scrollback. Lines already buffered go to
the sink when it is set, and a nil sink goes back to buffering.
`NewScrollback` no longer preallocates 1,000 line headers.

pitwall packs every scrolled line into its own history anyway, so the clone
was pure garbage: on 20,000 scrolling lines it was 12% of CPU and nearly all
of the 295 MB allocated.

`Emulator.autoWrap` mirrors `modes[ModeAutoWrap]` for `handleGrapheme`,
which looked the mode up in an interface-keyed map for every character
(8% of CPU on agent output). `setMode`, `resetModes` and `UnmarshalBinary`,
the three writers of `modes`, update it.

`setMode` builds its log line only when a logger is set (boxing the three
arguments was a quarter of all allocations), and the ASCII fast path in
`handlePrint` converts a one-byte slice instead of a byte, which Go does
without allocating.

`TestScrollbackSink` and `TestAutoWrapMode` in `hotpath_test.go` cover the
sink against a buffering emulator, the alternate screen, and DECAWM through
CSI, reset and a snapshot round trip. `BenchmarkWrite` and
`BenchmarkWriteScroll` in `internal/vt` measure it.

## Patch: interned graphemes, unboxed modes, no touch record

Measured on `BenchmarkWrite` (recorded Claude and Codex output), these and a
title cache in `internal/vt` cut allocations from 106,188 to 11,227 per run
and CPU time by about 16%.

`flushGrapheme` converts each cluster through `graphemeString`, which keeps
the last string seen in each of 256 slots picked by a hash of the bytes and
returns it when the bytes match. `string(cluster)` was 42% of allocations: a
TUI repaints the same box-drawing and spinner characters every frame. Cells
share the strings, which never change.

`handleMode` and `handleRequestMode` get their `ansi.Mode` from `decMode`,
which returns the package constant for each DEC mode numbered 256 or more
that x/ansi names (and 1007). Converting a number of 256 or more to the
interface allocated, and programs toggle synchronized output (2026) twice a
frame: 24% of allocations. Other numbers still convert as before.

`handleCsi`, `handleEsc` and `handleDcs` build their "unhandled sequence"
log line only when a logger is set, as `setMode` already did.

`Screen.FillArea` with a one-column cell (every erase) goes through
`fillNarrow`: the first and last column of each row go through `Line.Set`,
which blanks a wide character cut at either edge, and the columns between
are assigned. Upstream ran `Line.Set` on every cell (13% of CPU). This relies on no
cell being more than two columns wide, which holds for every cell the
emulator writes. Wide fill cells keep the upstream path.

`Emulator.DisableTouched` stops both screens recording touched lines:
`Screen.SetCell` writes through the plain `Buffer`, skipping the compare and
the record, and `touchArea` returns at once. `Touched` returns nil, and
`Draw` then redraws every row. pitwall calls it in `internal/vt.New`; it
never reads `Touched` and never calls `Draw`. This was about 5% of CPU.

`hotpath_test.go` covers these: `TestWriteHotPathAllocs` (zero allocations
for non-ASCII text, high DEC modes and unhandled CSI and ESC),
`TestGraphemeCacheCollisions`, `TestDecMode`, `TestFillAreaMatchesCellByCell`
(against upstream's cell-by-cell fill at every span over wide characters)
and `TestDisableTouched` (same cells as a tracking emulator, and `Draw`).

## Why option 3

On 2026-10-02, `go list -m -versions github.com/charmbracelet/x/vt` returns
no tagged versions. `go list -m github.com/charmbracelet/x/vt@latest` resolves
to the version above. The [latest commit API](https://api.github.com/repos/charmbracelet/x/commits?per_page=1)
returns the same commit. The [latest commit for vt](https://api.github.com/repos/charmbracelet/x/commits?path=vt&per_page=1)
is `a5dee49b28632257cd9a475e8ca36e98a62ff155`.

`Emulator.Scrollback`, `SetScrollbackSize`, and `ClearScrollback` only access
the main screen. `Screen.SetScrollback(nil)` can disable history, but
`Emulator` exposes neither screen through an accessor or callback. Its
`AltScreen` callback receives only a bool. Injecting ED 3 clears visible
cells, and `Scrollback.Clear` retains references in the backing array.
Options 1 and 2 cannot disable or safely drain alternate-screen history.

## Verification

From the pitwall root, run `mise exec -- go test ./internal/vt`.
`TestAltScreenMemory` writes 50,000 full-width scrolling lines on the alternate
screen and requires retained heap growth below 2 MiB after garbage collection.
The baseline excludes construction of the emulator, as in `TestHistoryMemory`.

## Patch: terminal handoff snapshots

`snapshot.go` adds binary save/restore for both screen buffers, full current
and saved cursors and pens, scroll regions, line flags, modes, tab stops,
character sets and shifts, pending wrap, repeat character, title and colors.
It retains handlers, callbacks and reply pipes from the receiving emulator.
Scrollback must be drained by the embedding emulator before saving, so it
cannot silently disappear. Pitwall serializes its compact history separately.

`Emulator.Write` retains only the unfinished ANSI/UTF-8 sequence, capped at
4 MiB. Restore feeds those bytes into a parser with handlers muted, then
reattaches the receiving emulator's handlers. This reconstructs partial parser
state without repeating control-byte effects, callbacks or replies. An
unfinished sequence beyond the cap refuses handoff until it completes.
Completed output is never retained or replayed. Each Write already flushes
completed graphemes before returning.

The backend encoding has its own version. `internal/vt` adds the public handoff
version header and owns compatibility across changes to either encoding.
Only the parser's color types and standard-library color structs are registered
with gob. An unsupported custom color implementation fails encoding.

`go -C third_party/x-vt test ./...` covers state equivalence, continued parsing,
palette and default overrides, saved cursors, tab stops, partial sequences,
sequence limits, undrained history and invalid snapshots. Root-module handoff
tests exercise the integrated emulator with recorded PTY output.

## Patch: REP after a multibyte character

`handleGrapheme` recorded `lastChar` for one-byte content only, so REP after `─`
repeated an older ASCII character. It now records the first rune of every
cluster that takes a cell. `TestRepeatMultibyte` covers it.
