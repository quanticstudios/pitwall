# Docs-page screenshot scripts

Scripts that reproduce the 23 static screenshots referenced by `docs/usage.md`
and `docs/config.md`. Nothing here touches your real pitwall daemon,
configuration, or repositories: headless shot tests render offscreen via Gio,
and live-window scripts run throwaway daemons under `/tmp` with isolated `HOME`,
`XDG_*`, `CLAUDE_CONFIG_DIR`, and socket directories inside `agent-ws`.

## Prerequisites

- Go (via `mise exec -- go` or on `PATH`) and Python 3 with Pillow (`PIL`).
- For live-window scripts: `agent-ws`, `less`, `nvim`, `git`, `curl`, and built
  `pitwall` and `pitwall.test` binaries:

```sh
mkdir -p /tmp/pwbin
mise exec -- go build -o /tmp/pwbin/pitwall ./cmd/pitwall
mise exec -- go test -c -o /tmp/pwbin/pitwall.test ./cmd/pitwall
```

## Headless shot-test images (15 files)

`render-shots.sh` runs the `PITWALL_RENDER_DIR` shot tests in
`internal/ui/sidebar`, `internal/ui/settings`, and `internal/ui/app`, then
crops, stitches dark/light pairs, and encodes PNG/WebP outputs directly into
`docs/media/`:

```sh
sh docs/media/demo/docs/render-shots.sh
```

| Script / test | Output files |
| --- | --- |
| `internal/ui/sidebar/shot_test.go` (`TestDocsSidebarShots`) | `approval-wait.png`, `claude-auto-continue.png`, `profiles-sidebar.png`, `fork-dark.png`, `fork-light.png`, `session-dots.webp`, `session-preview.webp`, `tab-hovercards.webp` |
| `internal/ui/settings/dropdown_shot_test.go` (`TestDocsCostShot`) | `cost.webp` |
| `internal/ui/app/council_test.go` (`TestCouncilSittingDocShot`) | `council-sitting-dark.webp` |
| `internal/ui/app/docs_shot_test.go` (`TestDocsAppShots`) | `profiles.png`, `fork-delete-dark.png`, `fork-delete-light.png`, `worktree-teardown-dark.png`, `scrollback-dark-wide.png` |

## Live-daemon scripts via `agent-ws` (8 files)

Run each script with `env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH`
from a clean shell so the throwaway daemon and window never talk to your live
daemon. Each script tears down its `agent-ws` display and stops its throwaway
daemon on exit.

```sh
for s in forms.sh files.sh dev-server.sh scrollback-editor.sh tmux.sh; do
  env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
    sh "docs/media/demo/docs/$s" /tmp/pwbin/pitwall /tmp/pwbin/pitwall.test
done
```

| Script | Output files | What it sets up |
| --- | --- | --- |
| `forms.sh` | `form-dark.webp`, `form-dashboard-light.webp` | `pitwall form` modal over a tab (dark, 1280×800) and `pitwall form --id` dashboard in the top-right corner (light, 900×620), reusing `docs/media/demo/claude`. |
| `files.sh` | `path-picker.webp`, `file-popup-dark.webp`, `file-popup-light.webp` | `Ctrl+Shift+I` path picker listing `-dash.md` and `my file.md`, plus `Shift+Enter` opening each file in a `less` popup (dark and light, 1280×800). |
| `dev-server.sh` | `dev-server-names.png` | Git repo `web-app` with a `fix-login` worktree running `python3 -m http.server "$PORT"` behind `dev_proxy` on an ephemeral localhost port; hovers `fix-login` to show `:3010` and the named `.localhost` URL (1280×800). |
| `scrollback-editor.sh` | `scrollback-editor.png` | 12,000 scrollback rows, ANSI color, wide characters, and a long wrapped line opened in `nvim` in a right split via `edit_scrollback` (1280×800). |
| `tmux.sh` | `tmux-dark-large.png` | `pitwall tmux-shim` running `tmux split-window`, `select-pane -T`, and `list-panes` to open a native teammate split pane beside the lead (1280×800). |
