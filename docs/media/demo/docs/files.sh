#!/bin/sh
# Capture docs/media/path-picker.webp, docs/media/file-popup-dark.webp, and
# docs/media/file-popup-light.webp (all 1280x800) using a throwaway pitwall
# daemon and agent-ws.
#
# Usage: sh docs/media/demo/docs/files.sh /path/to/pitwall /path/to/pitwall.test
set -eu

pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
pitwall_test=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
repo=$(cd "$(dirname "$0")/../../../.." && pwd)
out=${3:-"$repo/docs/media"}
ws=${AGENT_WS_NAME:-pwdocs-files}

R=$(mktemp -d "${TMPDIR:-/tmp}/pwdocs-files.XXXXXX")
cleanup() {
	agent-ws down "$ws" >/dev/null 2>&1 || true
	[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null || true
	sleep 0.5
	rm -rf "$R"
}
trap cleanup EXIT

mkdir -p "$R/home/files" "$R/run" "$R/bin" "$R/config/pitwall" "$R/data" "$R/state" "$R/cache" "$R/home/.claude"
chmod 700 "$R/run"
cp "$pitwall" "$R/bin/pitwall"
chmod +x "$R/bin/pitwall"

cat >"$R/home/files/my file.md" <<'EOF'
# File popup

This file has spaces in its name.

Shift+Enter opens this file in a popup.
EOF

cat >"$R/home/files/-dash.md" <<'EOF'
# A leading dash stays part of the path.
EOF

cd "$R/home/files"

start_daemon() {
	theme=$1
	agent-ws down "$ws" >/dev/null 2>&1 || true
	if [ -f "$R/daemon.pid" ]; then
		pid=$(cat "$R/daemon.pid")
		kill "$pid" 2>/dev/null || true
		i=0
		while kill -0 "$pid" 2>/dev/null && [ $i -lt 30 ]; do
			i=$((i + 1))
			sleep 0.1
		done
	fi
	rm -rf "$R/run"/* "$R/data"/* "$R/state"/* "$R/cache"/*
	cat >"$R/config/pitwall/config.toml" <<EOF
[theme]
name = "$theme"

[appearance]
follow_system = false
reduce_motion = true

[terminal]
open_path = ["less", "-c"]

[dev_proxy]
enabled = false

[sidebar]
machine_load = "off"
EOF
	env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
		setsid "$R/bin/pitwall" daemon </dev/null >"$R/daemon.log" 2>&1 &
	echo $! >"$R/daemon.pid"
	i=0
	until [ -S "$R/run/pitwall/pitwall.sock" ] && env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		"$R/bin/pitwall" ls >/dev/null 2>&1; do
		i=$((i + 1))
		[ $i -lt 50 ] || { echo "daemon did not start; see $R/daemon.log" >&2; exit 1; }
		sleep 0.2
	done
}

pw() {
	env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
		"$R/bin/pitwall" "$@"
}

open_window() {
	agent-ws down "$ws" >/dev/null 2>&1 || true
	agent-ws run "$ws" -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
		PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=1280x800 "$pitwall_test" >/dev/null
	sleep 2.5
}

# --- 1. path-picker.webp and file-popup-dark.webp (dark theme) ---
start_daemon "aide-dark"
pw new -n "files" "$R/home/files" -- sh -c 'printf "\033[36m~/files\033[0m\n\033[32m>\033[0m "; exec sleep 600' >/dev/null
pw session rename popup
sleep 1

open_window
# Focus window + terminal pane, then open path picker (Ctrl+Shift+I).
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws key "$ws" ctrl+shift+i
sleep 1.5
agent-ws move "$ws" 700 400
sleep 2
agent-ws shot "$ws" "$R/path-picker-full.png" >/dev/null

# Move down to "my file.md" and press Shift+Enter to open it in a less popup.
agent-ws key "$ws" Down
sleep 0.8
agent-ws key "$ws" shift+Return
sleep 2
# Repaint less after popup resize so text starts at the top row.
agent-ws key "$ws" R
sleep 1.5
agent-ws shot "$ws" "$R/file-popup-dark-full.png" >/dev/null

# --- 2. file-popup-light.webp (light theme, -dash.md) ---
start_daemon "aide-light"
cat >"$R/light-prompt.sh" <<'SH'
#!/bin/sh
printf '\033[36m~/files\033[0m\n\033[32m>\033[0m printf '\''See ./-dash.md:3\\n'\''\nSee ./-dash.md:3\n\n\033[36m~/files\033[0m\n\033[32m>\033[0m '
exec sleep 600
SH
chmod +x "$R/light-prompt.sh"
pw new -n "files" "$R/home/files" -- "$R/light-prompt.sh" >/dev/null
pw session rename popup
sleep 1

open_window
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws key "$ws" ctrl+shift+i
sleep 1.5
agent-ws move "$ws" 700 400
sleep 2
# "-dash.md" is first in the picker; Shift+Enter opens it in a less popup.
agent-ws key "$ws" shift+Return
sleep 2
agent-ws key "$ws" R
sleep 1.5
agent-ws shot "$ws" "$R/file-popup-light-full.png" >/dev/null

python3 - "$R" "$out" <<'PY'
import os, sys
from PIL import Image

R, out = sys.argv[1], sys.argv[2]
for src, dst in [
    ("path-picker-full.png", "path-picker.webp"),
    ("file-popup-dark-full.png", "file-popup-dark.webp"),
    ("file-popup-light-full.png", "file-popup-light.webp"),
]:
    Image.open(os.path.join(R, src)).crop((0, 0, 1280, 800)).convert("RGB").save(
        os.path.join(out, dst), format="WEBP", quality=90, method=6
    )
PY
echo "wrote path-picker.webp, file-popup-dark.webp, file-popup-light.webp to $out"
