#!/bin/sh
# Render the 15 headless-shot docs images from Go UI shot tests and write them
# to docs/media/. Requires Go (via mise or PATH) and python3 with Pillow.
set -eu

repo=$(cd "$(dirname "$0")/../../../.." && pwd)
out=${1:-"$repo/docs/media"}
raw=$(mktemp -d "${TMPDIR:-/tmp}/pw-docs-shots.XXXXXX")
trap 'rm -rf "$raw"' EXIT

run_go() {
	if command -v mise >/dev/null 2>&1; then
		mise exec -- go "$@"
	else
		go "$@"
	fi
}

cd "$repo"
PITWALL_RENDER_DIR="$raw" run_go test -run TestDocsSidebarShots ./internal/ui/sidebar
PITWALL_RENDER_DIR="$raw" run_go test -run TestDocsCostShot ./internal/ui/settings
PITWALL_RENDER_DIR="$raw" run_go test -run 'TestCouncilSittingDocShot|TestDocsAppShots' ./internal/ui/app

python3 - "$raw" "$out" <<'PY'
import os
import sys
from PIL import Image

raw, out = sys.argv[1], sys.argv[2]

def load(name):
    return Image.open(os.path.join(raw, name))

def save_png(im, name):
    im.save(os.path.join(out, name), format="PNG", optimize=True)

def save_webp(im, name, quality=90, lossless=False):
    im.convert("RGB").save(os.path.join(out, name), format="WEBP", quality=quality, lossless=lossless, method=6)

def side_by_side(left, right):
    w = left.width + right.width
    h = max(left.height, right.height)
    canvas = Image.new("RGBA", (w, h))
    canvas.paste(left, (0, 0))
    canvas.paste(right, (left.width, 0))
    return canvas

# Sidebar shots
save_png(load("docs-approval-wait.png").crop((0, 0, 288, 193)), "approval-wait.png")
save_png(load("docs-claude-auto-continue.png").convert("RGB"), "claude-auto-continue.png")
save_png(load("docs-profiles-sidebar.png").convert("RGB"), "profiles-sidebar.png")
save_png(load("docs-fork-dark.png").crop((0, 0, 288, 570)).convert("RGB"), "fork-dark.png")
save_png(load("docs-fork-light.png").crop((0, 0, 288, 570)).convert("RGB"), "fork-light.png")

save_webp(
    side_by_side(
        load("docs-session-dots-dark.png").crop((0, 0, 288, 524)),
        load("docs-session-dots-light.png").crop((0, 0, 288, 524)),
    ),
    "session-dots.webp",
    lossless=True,
)
save_webp(
    side_by_side(
        load("docs-session-preview-dark.png"),
        load("docs-session-preview-light.png"),
    ),
    "session-preview.webp",
    lossless=True,
)
save_webp(
    side_by_side(
        load("docs-tab-hovercards-dark.png").crop((0, 0, 620, 412)),
        load("docs-tab-hovercards-light.png").crop((0, 0, 620, 412)),
    ),
    "tab-hovercards.webp",
    quality=90,
)

# Settings shot
save_webp(load("docs-cost.png"), "cost.webp", quality=90)

# App shots
save_webp(load("docs-council-sitting-dark.png"), "council-sitting-dark.webp", quality=90)
save_png(load("docs-profiles.png").convert("RGB"), "profiles.png")
save_png(load("docs-fork-delete-dark.png").convert("RGB"), "fork-delete-dark.png")
save_png(load("docs-fork-delete-light.png").convert("RGB"), "fork-delete-light.png")
save_png(load("docs-worktree-teardown-dark.png").convert("RGB"), "worktree-teardown-dark.png")
save_png(load("docs-scrollback-dark-wide.png").convert("RGB"), "scrollback-dark-wide.png")
PY

echo "wrote 15 images to $out"
