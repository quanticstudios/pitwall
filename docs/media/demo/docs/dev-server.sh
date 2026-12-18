#!/bin/sh
# Capture docs/media/dev-server-names.png (1280x800) using a throwaway pitwall
# daemon with dev_proxy on an unused localhost port and agent-ws.
#
# Usage: sh docs/media/demo/docs/dev-server.sh /path/to/pitwall /path/to/pitwall.test
set -eu

pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
pitwall_test=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
repo_root=$(cd "$(dirname "$0")/../../../.." && pwd)
out=${3:-"$repo_root/docs/media"}
ws=${AGENT_WS_NAME:-pwdocs-dev}

R=$(mktemp -d "${TMPDIR:-/tmp}/pwdocs-dev.XXXXXX")
cleanup() {
	agent-ws down "$ws" >/dev/null 2>&1 || true
	[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null || true
	sleep 0.5
	rm -rf "$R"
}
trap cleanup EXIT

mkdir -p "$R/home/src/web-app" "$R/run" "$R/bin" "$R/config/pitwall" "$R/data" "$R/state" "$R/cache" "$R/home/.claude"
chmod 700 "$R/run"
cp "$pitwall" "$R/bin/pitwall"
chmod +x "$R/bin/pitwall"

# Pick a free high port so we never collide with the user's live daemon on 7778.
proxy_port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')

cat >"$R/config/pitwall/config.toml" <<EOF
[theme]
name = "aide-dark"

[appearance]
follow_system = false
reduce_motion = true

[dev_proxy]
enabled = true
port = $proxy_port

[sidebar]
machine_load = "off"
EOF

cd "$R/home/src/web-app"
git init -q -b main
printf '<h1>web-app</h1>\n' >index.html
GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com \
GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com \
	git add -A && \
GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com \
GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com \
	git commit -qm "Initial commit"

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

pw new -n "main" "$R/home/src/web-app" -- sh -c 'exec sleep 600' >/dev/null
pw worktree new fix-login -- sh -c 'exec python3 -m http.server --bind 127.0.0.1 "$PORT"' >/dev/null
pw session rename demo

# Wait for the HTTP server to bind and pitwall's 3s port probe to detect it.
sleep 4
# Hit the server a couple of times so access logs show in the terminal.
port=$(pw ls --json | python3 -c 'import json,sys; rows=json.load(sys.stdin); print([r for r in rows if r["name"]=="fix-login"][0]["ports"][0])' 2>/dev/null || echo 3010)
curl -s "http://127.0.0.1:$port/" >/dev/null 2>&1 || true
curl -s "http://127.0.0.1:$port/" >/dev/null 2>&1 || true
curl -s "http://127.0.0.1:$port/favicon.ico" >/dev/null 2>&1 || true
sleep 1

agent-ws down "$ws" >/dev/null 2>&1 || true
agent-ws run "$ws" -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
	HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
	XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
	CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
	PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=1280x800 "$pitwall_test" >/dev/null
sleep 2.5

# Focus window, expand the web-app group (y=175), select fix-login (y=225), and hover it twice for Gio hover repaint.
agent-ws click "$ws" 700 400
sleep 0.5
agent-ws click "$ws" 120 175
sleep 0.8
agent-ws click "$ws" 120 225
sleep 0.8
agent-ws move "$ws" 120 225
sleep 0.4
agent-ws move "$ws" 121 225
sleep 2.5
agent-ws shot "$ws" "$R/dev-full.png" >/dev/null

python3 - "$R" "$out" <<'PY'
import os, sys
from PIL import Image

R, out = sys.argv[1], sys.argv[2]
Image.open(os.path.join(R, "dev-full.png")).crop((0, 0, 1280, 800)).convert("RGB").save(
    os.path.join(out, "dev-server-names.png"), format="PNG", optimize=True
)
PY
echo "wrote dev-server-names.png to $out"
