# Third-party notices

pitwall is built on other people's open source work. This file lists the code
and assets pitwall copied or adapted, then the license of every Go module
linked into the `pitwall` binary. `scripts/notices.sh` regenerates it.

## Code and data adapted into pitwall

### tuios

<https://github.com/Gaurav-Gosain/tuios>, MIT License, Copyright (c) 2025
Gaurav Gosain. Read at commit `e1af811a824e706a915385ed6de118704a877096`.

pitwall started by studying tuios, a terminal window manager with agent
awareness, and took the parts a slim multiplexer needs. Each adapted block
carries a `// Adapted from tuios (MIT): <path>` comment:

| pitwall file | tuios source |
| --- | --- |
| `internal/tmuxshim/args.go`, `internal/tmuxshim/keys.go`, `internal/tmuxshim/format.go` | `internal/tmuxcompat/args.go`, `keys.go`, `format.go` (argument parsing, key bytes and format aliases) |
| `cmd/pitwall/tmux_test.go`, `internal/tmuxshim/tmux_test.go` | `internal/tmuxcompat/shim_test.go`, `args_test.go` (recorded teammate calls and parsing cases) |
| `internal/pane/pane.go` | `internal/ptyspawn/spawn.go` (PTY spawn retry on EPERM) |
| `internal/store/history.go`, `internal/daemon/history.go` | `internal/session/scrollback_persist.go` (gzip storage and restore divider), at commit `6c31c3c101fc110b2773d3dc0dc446a2326f0d11` |
| `internal/store/store.go` | `internal/session/agent_resume.go` (agent resume commands) |
| `internal/daemon/detect.go` | `internal/session/agent_detect_linux.go` (finding an agent in a pane's process group) |
| `internal/agent/patterns.go`, `internal/agent/screen_patterns.json` | `internal/harness/manifests/claude-code.toml` (Claude Code screen patterns) |
| `internal/agent/testdata/tuios-*.txt` | `internal/session/testdata/` (screen fixtures; tuios derived some of them from [herdr](https://github.com/herdrdev/herdr)) |
| `internal/config/omarchy.go` | `swatch/omarchy/colors.go` (the port of Omarchy's `omarchy-theme-color`) and `internal/overlay/contrast.go` (lifting a color until it reads), at commit `6c31c3c101fc110b2773d3dc0dc446a2326f0d11` |
| `internal/gitstat/guard.go`, `internal/gitstat/guard_test.go` | `internal/childproc/git.go`, `git_test.go` (the environment that keeps a repository's config from naming programs, GHSA-qcx6-vr32-xr8q, PR #1164), at commit `6c31c3c101fc110b2773d3dc0dc446a2326f0d11` |
| `internal/progstatus/progstatus.go`, `internal/progstatus/progstatus_test.go` | `progstatus/progstatus.go`, `progstatus/progstatus_test.go` (the OSC 7501 parser, record store and summary) |

```text
MIT License

Copyright (c) 2025 Gaurav Gosain

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Omarchy

<https://github.com/basecamp/omarchy>, MIT License, Copyright (c) David
Heinemeier Hansson. `internal/config/testdata/omarchy/` holds the
`colors.toml` of three themes Omarchy ships (Tokyo Night, Flexoki Light,
Hackerman), as tuios's `swatch/omarchy/testdata` has them, with Omarchy's
license in `LICENSE.omarchy` beside them.

### forge

<https://github.com/Gustavobelfort/forge>, MIT License, Copyright (c) 2026
Gustavo Belfort. Read at commit `29478e6345f5a31150712f0d6d2c73206c67893e`.

forge runs agent pipelines. pitwall took its deny list for commands that are
the human's and the hook that applies it. Each adapted block carries a
`// Adapted from forge (MIT): <path>` comment. pitwall's own `internal/forge`
package, for the git host, is unrelated.

| pitwall file | forge source |
| --- | --- |
| `internal/guard/guard.go` | `internal/pipeline/permissions.go` (the deny list), `internal/pipeline/guard.go` (pattern match, splitting a command) |
| `cmd/pitwall/guard.go` | `cmd/forge/guard.go` (the PreToolUse deny) |

```text
MIT License

Copyright (c) 2026 Gustavo Belfort

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### skillshare

<https://github.com/runkids/skillshare>, MIT License, Copyright (c) 2025
runkids. Read at commit `1f0077d2db6896dff2931a4485e1a7e557591e82`.

skillshare syncs skills, agents, MCP servers, plugins and hooks to each
agent's folders, and ships a panel for the herdr terminal. pitwall's
skillshare popup took that panel's state model and its operations. Each
adapted block carries a `// Adapted from skillshare (MIT): <path>` comment.

| pitwall file | skillshare source |
| --- | --- |
| `internal/skillshare/model.go`, `internal/skillshare/parse.go` | `herdr/skillshare/mods/skillshare/model.js` (rows from the reads, the overview answer, MCP settings, frontmatter, clone URLs, dry run and audit results) |
| `internal/skillshare/ops.go` | `herdr/skillshare/mods/skillshare/operations.js` (sync, update, enable, disable, uninstall) |
| `internal/skillshare/run.go` | `herdr/skillshare/mods/skillshare/loader.js` (the preview) |
| `internal/ui/app/skillshare.go` | `herdr/skillshare/mods/skillshare/main.js` (the install steps) |

```text
MIT License

Copyright (c) 2025 runkids

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### charmbracelet/x/vt (vendored and patched)

<https://github.com/charmbracelet/x>, MIT License, Copyright (c) Charmbracelet,
Inc. pitwall's terminal emulator is x/vt. A copy lives in `third_party/x-vt`
with one line changed to turn off alternate-screen scrollback; its license is
in `third_party/x-vt/LICENSE` and the change in `third_party/x-vt/PATCH.md`.

### gioui.org/x (vendored and patched)

<https://git.sr.ht/~eliasnaur/gio-x>, Unlicense OR MIT, Copyright (c) 2019
The gio authors. The markdown reader, on the desktop and in the Android
app's files and chat replies, draws inline text with its `richtext` and
`styledtext` packages. A copy of those two at v0.10.3 lives in
`third_party/gioui.org-x`, changed so a line's spans share its baseline; its
license is in `third_party/gioui.org-x/LICENSE` and the change in
`third_party/gioui.org-x/PATCH.md`. The reader parses markdown with goldmark
(MIT) and its GFM extension, whose license is under the Go modules below.

### T3 Code

<https://github.com/pingdotgg/t3code>, MIT License, Copyright (c) 2026 T3
Tools Inc. Read at commit `a6ec88f7a716fc421bd22c2484881c44110f9375`.

Settings, Usage follows T3 Code's usage page. pitwall took its rules, each
marked `// Adapted from t3code (MIT): <path>`:

| pitwall file | T3 Code source |
| --- | --- |
| `internal/flow/scan.go` | `apps/server/src/usage/usageTranscripts.ts` (Claude's `message.id:requestId` dedupe, skipping a forked Codex rollout's copied history) |
| `internal/ui/settings/usage.go` | `apps/web/src/components/usage/UsageProviderChart.tsx` (the chart's 1-2-5 scale and monotone curve) |

```text
MIT License

Copyright (c) 2026 T3 Tools Inc.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Simple Icons

<https://simpleicons.org>, CC0 1.0 Universal. `internal/ui/sidebar/agent.go`
embeds the Claude and OpenAI path data from simple-icons 16.33.0. The logos
are trademarks of Anthropic and OpenAI; pitwall uses them only to show which
agent runs in a tab.

### pi logo

<https://github.com/earendil-works/pi>, MIT License, Copyright (c) 2025 Mario
Zechner. `internal/ui/sidebar/agent.go` embeds pi's logo, the three-block mark
in `packages/ai/src/utils/oauth-page.ts` (also at <https://pi.dev/logo-auto.svg>),
cropped to its blocks and scaled to a 24x24 box. pitwall uses it only to show which agent runs in a tab.

```text
MIT License

Copyright (c) 2025 Mario Zechner

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Lucide icons

<https://lucide.dev>, ISC License, Copyright (c) 2026 Lucide Icons and
Contributors; some icons derive from Feather, MIT License, Copyright (c)
2013-2023 Cole Bemis. `internal/ui/sidebar/icons.go` embeds the SVG path data
of the icons aide uses, from lucide-react 1.23.0.

```text
ISC License

Copyright (c) 2026 Lucide Icons and Contributors

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
```

```text
The MIT License (MIT) (for portions derived from Feather)

Copyright (c) 2013-2023 Cole Bemis

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Geist font

<https://github.com/vercel/geist-font>, SIL Open Font License 1.1, Copyright
2026 The Geist Project Authors. `internal/ui/theme/fonts/Geist.ttf` is the
variable TTF (`Geist/variable/Geist[wght].ttf`) from the Geist v1.9.2
release asset `geist-font-v1.9.2.zip`, not the repository tag; the full
license is in `internal/ui/theme/fonts/OFL.txt`.

### Noto Sans Symbols 2

<https://github.com/notofonts/symbols>, SIL Open Font License 1.1, Copyright
2022 The Noto Project Authors. `internal/ui/theme/fonts/Symbols.ttf` is a
subset of `NotoSansSymbols2-Regular.ttf` from `NotoSansSymbols2-v2.008`
covering UI symbols absent from Geist (`■ □ ▴ ▸ ▾ ◂ ✓ ✗ ❮ ❯`); the full
license is in `internal/ui/theme/fonts/OFL-NotoSansSymbols2.txt`.

### Theme palettes

The built-in themes in `internal/config/themes.go` copy color values from
[Tokyo Night](https://github.com/folke/tokyonight.nvim) (MIT, Folke Lemaitre),
[Catppuccin](https://github.com/catppuccin/palette) (MIT, Catppuccin),
[Dracula](https://github.com/dracula/dracula-theme) (MIT, Dracula Theme) and,
for aide-light's state and ANSI colors, GitHub's
[Primer](https://github.com/primer/primitives) light palette (MIT, GitHub Inc.).
Each theme's muted color is nudged from the source to reach 4.5:1.

### Ideas and behavior, no code copied

- **aide** (Quantic Studios): the sidebar design, colors, agent states and
  navigation are ported from it.
- **[zj-radar](https://github.com/marktoda/zj-radar)** (MIT, Mark Toda): its
  hook adapters informed how Claude Code and Codex hook events map to states.
- **[zellij](https://zellij.dev)** (MIT): the Ctrl+T tab mode and the
  generated adjective-animal session names follow its lead.
- **[tmux](https://github.com/tmux/tmux)** (ISC): sessions, detach and attach.
- **[Ghostty](https://ghostty.org)** (MIT): rendering quality was checked
  against it, and the conventional keymap follows its defaults.

### Used at run time, not bundled

JetBrains Mono / JetBrainsMono Nerd Font (OFL 1.1) and Noto Color Emoji and
Noto CJK (OFL 1.1) are read from the system font directories when installed.
