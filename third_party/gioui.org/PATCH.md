# Gio patch

This directory contains `gioui.org` at `v0.10.3`, commit
`6cc1cf3ea6cbf63fc4a9d6abc45edd4a25930b91` from
`https://git.sr.ht/~eliasnaur/gio`. The upstream license (Unlicense OR MIT) is
in `LICENSE`. Tests, testdata, `.builds` and the flake files are removed.

## Patch

- `app/filedrop.go`, `app/window.go`, and the Wayland, X11, macOS and Windows
  backends: pitwall's `FileDropEvent` delivers native file drops with their
  content-area position. Wayland reads `text/uri-list` off-thread and finishes
  the offer on the display thread. X11 implements Xdnd v5 with its own
  selection, macOS accepts Finder file URLs, and Windows uses `WM_DROPFILES`.
  Clipboard events stay separate. URI parsing and event delivery have tests,
  run with `go test gioui.org/app` from the pitwall root.

Each change is marked `pitwall` in a comment:

- `gpu/gpu.go`, `drawOps.collectOps`: the OpenGL renderer keys generated
  paths by the geometry hash in the path operation, together with the
  transform, stroke width and outline flag. Identical paths reuse GPU
  buffers across frames and scroll offsets. `gpu/pathcache_test.go` checks
  buffer reuse and invalidation for changed geometry, scale and stroke.
- `gpu/gpu.go`, `drawOps.collectOps`: `PushOpacity` at 1 makes no layer.
  `drawOps.opacityPushed` records per push whether it made one, so the pop
  closes only a layer it opened, and a whole-window fill under opacity 1
  still clears. A fill that clears also drops the closed layers whose ops
  it scraps; upstream left them pointing past the ops.
- `gpu/gpu.go`, `renderer.packLayers`: a layer starts a new page only when
  its parent is on the current one. Upstream compared each layer's depth
  with 0 and so started a page, and a framebuffer, for every nested layer.
  `gpu/opacity_test.go` checks the layers and clears collected for 1,
  nested 0.5, 1, 0.5 and fills, and the pages packed for several nestings.
  `gpu/headless/opacity_test.go` compares rendered pixels and has
  `BenchmarkOpacity`; it needs EGL (`EGL_PLATFORM=surfaceless` on a box
  with no display).
- `gpu/caches.go`, `opCache.frame`: a freed slot no longer deletes the key it
  held when that key lives in another slot by now. Upstream dropped such a
  path from the index on every frame, so it was built and uploaded again on
  every frame, about 40 of them after any screen had changed on the phone.
- `gpu/gpu.go`, `drawOps.collectOps`: a color fill ignores its transform and
  covers its clip. At a fraction of a pixel, or turned, upstream made it a
  path a million pixels wide, uploaded and rasterized on every frame.
  `gpu/pathcache_test.go` checks both.
- `app/os_android.go`, `EditorStateChanged`, and `app/ime.go`, `onlyWider`:
  a snippet that shows more of the same text no longer restarts the input.
  Upstream restarts it whenever a keyboard asks for more text than it had,
  which drops the word it is composing.
  Nor does Backspace or Enter (`atCaret`), which a keyboard sends as keys: a
  restart after each dropped the next tap.
- `app/os_android.go`, `onKeyEvent`: draws a frame after a key press, so the
  editor has taken it before the next letter comes. Upstream put a letter
  typed right after Enter on the line above it.
- `app/window.go`, `updateState`, and `io/input/router.go`, `EditsPending`:
  while a command defers edits to the next frame, the editor's state stays
  what the input method made it. Upstream put back the state before the
  edits, and the next letter landed there. `app/ime_typing_test.go` types
  through both.
- `widget/editor.go`, `replace`: text added at the end of what the input method
  sees is in it at once. Upstream showed it the text without the new line.
- `widget/editor.go`, `TakeEdits`: applies the input method's waiting edits
  before a caller changes the text or takes a key, such as a menu that puts
  a pick in.
- `widget/editor.go`: focus offers the input method the text round the caret
  at once, not an empty field until it asks.
- `app/GioView.java`, `GioInputConnection`: reports the selection and the
  composing word after each edit, or after a batch of them, as Android asks
  of an editor. `getSurroundingText` is Android's own, built from the text
  before and after the cursor: upstream's gave the cursor's place in the whole
  field where its place in the returned text belongs. Deletes go round the
  composing word, and a delete after the cursor counts forward.
- `app/window.go`, `Window.FrameSubmitted`: an optional benchmark callback
  runs after ops processing and before frame acknowledgement and presentation.
  It excludes a hidden X11 surface's vsync wait from frame work. Its order has
  a test in `app/frametime_test.go`.
- `app/os_wayland.go`, `window.present` (new): runs the swap with a frame
  callback on the commit it makes, and marks the frame in flight until the
  compositor calls back. A failed swap drops the request, so the window
  never waits on a callback that may not come.
- `app/os_wayland.go`, `window.draw`: while a frame is in flight it draws
  nothing; a sync draw (a configure, an output change) waits for the
  callback, then draws. The callback is no longer requested here.
- `window.present` also skips the swap when a frame is already in flight
  (one queued before the last presented); that frame is drawn again on the
  callback.
- `app/egl_wayland.go`, `Present`: goes through `window.present`.
- `app/internal/xkb/xkb_unix.go`, `convertKeysym`: Insert and keypad Insert
  arrive as `key.Name("Insert")`; upstream drops them, so Shift+Insert and
  Ctrl+Insert, the terminal paste and copy keys, never reached the program.
- `app/internal/xkb/xkb_unix.go`, `convertKeysym`, and `app/os_windows.go`,
  `convertKeyCode`: the Menu key (`XKB_KEY_Menu`, `VK_APPS`) arrives as
  `key.Name("Menu")`; upstream drops it. It opens the sidebar row's menu.
- `app/os_wayland.go`, `gio_onKeyboardModifiers`: the compositor's group is
  the effective layout and goes to `xkb_state_update_mask` as the locked
  layout only, as GTK and weston pass it. Upstream passed it as the
  depressed, latched and locked layout at once, which xkb adds up: with
  three layouts, layout 1 became 3, wrapped to 0, and the pane typed the
  first layout's letters. GNOME appends the locale's layout to every keymap
  it builds, so us and ru on en_US is `us,ru,us` and hit this.
- `app/os_wayland.go`, `window.ReadClipboard`, and `app/os_x11.go`, the
  `SelectionNotify` case: a clipboard with no text, such as one holding an
  image, reads as empty text, as it already does on macOS and Windows.
  Upstream sent no event, so a pane could not tell an image from a slow
  read. On Wayland it also left `readClipClose` set, and every later read
  in the window returned before reading. A failed read clears it too.
- `app/GioView.java`, `onCreateInputConnection` and `commitContent`: on
  Android 12 and later, a view with an `OnReceiveContentListener` offers the
  keyboard its MIME types, and a keyboard's image (from its clipboard, a
  sticker or a GIF) goes to that listener as `TextView` sends it, after the
  read grant. Upstream refused every `commitContent`. The payload's extras
  carry the `InputContentInfo` under `pitwall.inputContentInfo`, and the
  listener releases its grant when its read on another thread ends; a
  payload the listener does not take has its grant released at once. The
  phone app's `PhotoPick.java` sets the listener.
- `widget/editor.go`, `Editor.processKey` filters and `Editor.command`:
  Ctrl+Backspace and Ctrl+Delete (Alt on macOS) delete a word, and Alt with
  either does too. Upstream handled them after the `ModShortcut` block,
  which returns first wherever `ModShortcut` and `ModShortcutAlt` are both
  Ctrl, so off macOS they did nothing. The composer's test
  `TestComposerWordKeys` covers it.
- `widget/editor.go`, `Editor.processKey` and `Editor.Composing` (new):
  a key event while an input method composes (its composition range is
  set and not empty) is the input method's, so Enter commits the
  candidate instead of sending a `SubmitEvent` with the unfinished text,
  and no key moves or edits it. `Composing` lets callers that take Enter,
  Tab or the arrows themselves, as pitwall's composer does, leave them
  alone too. `widget/editor_ime_test.go` and the composer's
  `TestIMEKeepsKeys` cover it.
- `widget/editor.go`, `Editor.processKey` filters and `Editor.command`:
  Ctrl+Y redoes off macOS, as Ctrl+Shift+Z does; upstream had only the
  latter. The composer's `TestRedoCtrlY` covers it.

- `text/shaper.go` and `text/gotext.go`, `Parameters.Styles` (new): rune
  ranges of one text shape in their own font and size, so a selectable
  paragraph can hold semibold, italic and inline code. `shaperImpl.split`
  splits the segmenter's runs where styles start and end and resolves each
  range's faces with its own query. A range that asks for italic in a
  family with no italic face, such as Geist, moves to a slanted copy of
  the face (`obliqueOf`), which `Shape` skews about 12 degrees. The layout
  cache key carries the styles. `text/styles_test.go` checks sizes across
  paragraphs, a real italic face and a slanted copy.
- `text/shaper.go`, `Shaper.stylesIn`: builds a paragraph's styles and its
  binary cache key in scratch space on the `Shaper`, and `layoutParagraph`
  looks the key up in place, copying it only to store a new layout. A
  styled paragraph found in the cache allocates nothing; upstream of this
  it formatted the key with `fmt` on every frame. `TestStylesCacheKey`
  checks that other styles miss the cache; `BenchmarkStyledLayout` measures it.
- `widget/label.go`, `widget/text.go`, `widget/selectable.go`: `Label.Styles`,
  `Selectable.Styles` and `Selectable.Colors` pass the ranges through, and
  the glyph painter starts a new path where a `TextColor` range starts or
  ends, so a link or a diff line paints in its own color.

- `io/input/router.go`, `Source.Transform` (new): the transform from a
  tag's pointer area to the window, as the last frame drew it. pitwall's
  chat selects text across many selectables: a drag hit-tests each block's
  text with it, the way the router hit-tests areas.
- `widget/selectable.go`, `Selectable.RuneAt` (new): the rune nearest a
  point in the selectable's own space, so the chat can place a
  selection's end in a block the drag is over without the block taking
  the pointer. `internal/ui/panel`'s `TestSelectAcrossMessages` covers
  both.

- `text/shaper.go`, `WithTabularFigures` (new): a shaper option that shapes
  every run with the OpenType `tnum` feature, so durations, counts and
  table columns keep their width. pitwall's theme turns it on.

- `text/gotext.go`, `shaperImpl.spaces` (new): spaces inside a run of a
  fallback face shape in the query's first face. go-text keeps a space in
  the run before it, and Noto Color Emoji's space is 1.25 em, so a space
  after an emoji left a gap. `internal/ui/theme`'s `TestSpaceAfterEmoji`
  checks it.

The Vulkan path (`app/vulkan_wayland.go`) is upstream's. pitwall always builds
with `-tags=novulkan`, and skipping a Vulkan present after rendering would
leave its present semaphore signalled, so the patch does not touch it.

So a window presents at most one frame per frame callback. A frame that
skips Present (a surface that is out of date) asks for no callback, so it
leaves nothing in flight.

Upstream, a configure draws at once even while the window is hidden. A
compositor may send a hidden window no frame callbacks and may keep its
buffers; Hyprland does both. With swap interval 0, Mesa's eglSwapBuffers waits for a
free buffer, so after a few presents to a hidden window it blocks. The
window's thread then stops answering the compositor's pings, and Hyprland
shows "Application Not Responding". pitwall's stall dumps showed the main
goroutine in `eglSwapBuffers` every time, seconds after the window lost
focus.

## Why a copy

v0.10.3 is the latest Gio release (2026-10-05). It binds `xdg_wm_base` at
version 1, so it never learns that a window is suspended, and it gives the
program no say over when a sync draw presents.

## Updating

Copy the new release over this directory, remove the same files, apply the
changes again, and keep the `replace` in pitwall's `go.mod`.

## Verification

No test drives a Wayland compositor. On Hyprland: open pitwall, start an agent
or `yes`, move to another workspace for a minute, resize or refocus windows
there, come back. The window must not hang, and `pitwall logs` must show no
"window event stalled" line.
