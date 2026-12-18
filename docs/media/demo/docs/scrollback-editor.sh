#!/bin/sh
# Capture docs/media/scrollback-editor.png (1280x800) using a throwaway pitwall
# daemon with EDITOR=nvim and agent-ws.
#
# Usage: sh docs/media/demo/docs/scrollback-editor.sh /path/to/pitwall /path/to/pitwall.test
set -eu

pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
pitwall_test=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
repo_root=$(cd "$(dirname "$0")/../../../.." && pwd)
out=${3:-"$repo_root/docs/media"}
ws=${AGENT_WS_NAME:-pwdocs-scroll}

R=$(mktemp -d "${TMPDIR:-/tmp}/pwdocs-scroll.XXXXXX")
cleanup() {
	agent-ws down "$ws" >/dev/null 2>&1 || true
	[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null || true
	sleep 0.5
	rm -rf "$R"
}
trap cleanup EXIT

mkdir -p "$R/home/src/demo" "$R/run" "$R/bin" "$R/config/pitwall" "$R/data" "$R/state" "$R/cache" "$R/home/.claude"
chmod 700 "$R/run"
cp "$pitwall" "$R/bin/pitwall"
chmod +x "$R/bin/pitwall"

cat >"$R/config/pitwall/config.toml" <<'EOF'
[theme]
name = "aide-dark"

[appearance]
follow_system = false
reduce_motion = true

[dev_proxy]
enabled = false

[sidebar]
machine_load = "off"

[keys]
edit_scrollback = "F9"
EOF

cd "$R/home/src/demo"
git init -q -b edit-scrollback
printf 'package demo\n' >main.go
GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com \
GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com \
	git add -A && \
GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com \
GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com \
	git commit -qm "Initial commit"

env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
	HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
	XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
	CLAUDE_CONFIG_DIR="$R/home/.claude" EDITOR=nvim VISUAL=nvim \
	PATH="$R/bin:/usr/bin:/bin" \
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

pw() {
	env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		CLAUDE_CONFIG_DIR="$R/home/.claude" EDITOR=nvim VISUAL=nvim \
		PATH="$R/bin:/usr/bin:/bin" \
		"$R/bin/pitwall" "$@"
}

pw new -n "Editor check" "$R/home/src/demo" -- sh -c '
python3 -c '\''
for i in range(1, 12001):
    print(f"Output row {i}")
print("\033[32mBuild complete\033[0m")
print("Wide characters: 漢字 and café")
print("A long logical line: abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
print("Search this scrollback in your editor.")
'\''
printf "sh-5.3$ "
exec sleep 600
' >/dev/null
pw session rename panther
sleep 2

agent-ws down "$ws" >/dev/null 2>&1 || true
agent-ws run "$ws" -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
	HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
	XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
	CLAUDE_CONFIG_DIR="$R/home/.claude" EDITOR=nvim VISUAL=nvim \
	PATH="$R/bin:/usr/bin:/bin" \
	PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=1280x800 "$pitwall_test" >/dev/null
sleep 2.5

# Focus the terminal pane and trigger edit_scrollback (bound to F9 above).
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws key "$ws" F9
sleep 2
# Repaint nvim after split resize so it fills the full pane height.
agent-ws key "$ws" ctrl+l
sleep 2
agent-ws shot "$ws" "$R/scroll-full.png" >/dev/null

python3 - "$R" "$out" <<'PY'
import os, sys
from PIL import Image

R, out = sys.argv[1], sys.argv[2]
Image.open(os.path.join(R, "scroll-full.png")).crop((0, 0, 1280, 800)).convert("RGB").save(
    os.path.join(out, "scrollback-editor.png"), format="PNG", optimize=True
)
PY
echo "wrote scrollback-editor.png to $out"
