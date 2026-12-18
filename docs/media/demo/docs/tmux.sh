#!/bin/sh
# Capture docs/media/tmux-dark-large.png (1280x800) using a throwaway pitwall
# daemon running pitwall tmux-shim and agent-ws.
#
# Usage: sh docs/media/demo/docs/tmux.sh /path/to/pitwall /path/to/pitwall.test
set -eu

pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
pitwall_test=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
repo_root=$(cd "$(dirname "$0")/../../../.." && pwd)
out=${3:-"$repo_root/docs/media"}
ws=${AGENT_WS_NAME:-pwdocs-tmux}

R=$(mktemp -d "${TMPDIR:-/tmp}/pwdocs-tmux.XXXXXX")
cleanup() {
	agent-ws down "$ws" >/dev/null 2>&1 || true
	[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null || true
	sleep 0.5
	rm -rf "$R"
}
trap cleanup EXIT

mkdir -p "$R/home/src/team" "$R/run" "$R/bin" "$R/config/pitwall" "$R/data" "$R/state" "$R/cache" "$R/home/.claude"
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
EOF

cd "$R/home/src/team"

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

pw() {
	env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
		"$R/bin/pitwall" "$@"
}

pw new -n "Team lead" "$R/home/src/team" -- pitwall tmux-shim -- sh -c '
mate=$(tmux split-window -h -d -P -F "#{pane_id}" "printf \"Researcher teammate\nNative pane created by tmux split-window.\n\n\"; exec sleep 600")
tmux select-pane -t "$mate" -T researcher
printf "Team lead\nTeammate pane: %s\n\n" "$mate"
tmux list-panes -F "#{pane_id} #{pane_title}"
printf "\nThe lead and teammate share this tab.\n"
exec sleep 600
' >/dev/null
pw session rename snappy-deer
sleep 2

agent-ws down "$ws" >/dev/null 2>&1 || true
agent-ws run "$ws" -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
	HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
	XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
	CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
	PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=1280x800 "$pitwall_test" >/dev/null
sleep 2.5

agent-ws click "$ws" 500 400
sleep 1.5
agent-ws shot "$ws" "$R/tmux-full.png" >/dev/null

python3 - "$R" "$out" <<'PY'
import os, sys
from PIL import Image

R, out = sys.argv[1], sys.argv[2]
Image.open(os.path.join(R, "tmux-full.png")).crop((0, 0, 1280, 800)).convert("RGB").save(
    os.path.join(out, "tmux-dark-large.png"), format="PNG", optimize=True
)
PY
echo "wrote tmux-dark-large.png to $out"
