#!/bin/sh
# Capture docs/media/form-dark.webp (1280x800) and
# docs/media/form-dashboard-light.webp (900x620) using a throwaway pitwall daemon
# and agent-ws.
#
# Usage: sh docs/media/demo/docs/forms.sh /path/to/pitwall /path/to/pitwall.test
set -eu

pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
pitwall_test=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
repo=$(cd "$(dirname "$0")/../../../.." && pwd)
demo="$repo/docs/media/demo"
out=${3:-"$repo/docs/media"}
ws=${AGENT_WS_NAME:-pwdocs-forms}

R=$(mktemp -d "${TMPDIR:-/tmp}/pwdocs-forms.XXXXXX")
cleanup() {
	agent-ws down "$ws" >/dev/null 2>&1 || true
	[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null || true
	sleep 0.5
	rm -rf "$R"
}
trap cleanup EXIT

mkdir -p "$R/home" "$R/run" "$R/bin" "$R/config/pitwall" "$R/data" "$R/state" "$R/cache" "$R/home/.claude"
chmod 700 "$R/run"
cp "$pitwall" "$R/bin/pitwall"
cp "$demo/claude" "$R/bin/claude"
chmod +x "$R/bin/pitwall" "$R/bin/claude"
cd "$R/home"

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
	size=$1
	agent-ws down "$ws" >/dev/null 2>&1 || true
	agent-ws run "$ws" -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" \
		XDG_DATA_HOME="$R/data" XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" \
		CLAUDE_CONFIG_DIR="$R/home/.claude" PATH="$R/bin:/usr/bin:/bin" \
		PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE="$size" "$pitwall_test" >/dev/null
	sleep 2.5
}

# --- 1. form-dark.webp (1280x800) ---
start_daemon "aide-dark"
pw new -n "~" "$R/home" -- sh -c 'exec sleep 600' >/dev/null
pw new -n "deploy" "$R/home" -- sh -c 'pitwall form <<'\''EOF'\''
<form title="Deploy the release?">
  <text>Tests passed on 4 of 4 runners. Pick where it goes.</text>
  <choice id="env" label="Environment">
    <option selected>staging</option>
    <option>production</option>
  </choice>
  <choice id="notify" label="Tell" multi>
    <option selected>#releases</option>
    <option>on-call</option>
  </choice>
  <input id="note" label="Release note" lines="3" value="Ships the inbox."/>
  <button>Deploy</button>
  <button cancel>Not now</button>
</form>
EOF
exec sleep 600' >/dev/null
pw new -n "release" "$R/home" -- sh -c 'exec sleep 600' >/dev/null
pw new -n "agent" "$R/home" -- env DEMO_STATE=done DEMO_PROMPT="Review release checklist" claude >/dev/null
pw session rename salmon
sleep 1.5

open_window "1280x800"
# Focus window and select the "deploy" tab (tab 2).
agent-ws click "$ws" 120 195
sleep 0.5
agent-ws click "$ws" 120 195
sleep 0.5
agent-ws move "$ws" 640 20
sleep 2
agent-ws shot "$ws" "$R/form-dark-full.png" >/dev/null

# --- 2. form-dashboard-light.webp (900x620) ---
start_daemon "aide-light"
pw new -n "~" "$R/home" -- sh -c 'exec sleep 600' >/dev/null
pw new -n "release" "$R/home" -- sh -c 'pitwall form --id rel <<'\''EOF'\'' >/dev/null &
<form title="Release 1.4">
  <progress label="Tests" value="28" max="40">28 of 40</progress>
  <progress label="Build" value="100" max="100">100%</progress>
  <status label="Lint" state="ok">passed</status>
  <status label="Integration" state="run">running on 3 runners</status>
  <status label="Docs" state="warn">2 broken links</status>
  <status label="Deploy" state="idle">waits for tests</status>
</form>
EOF
printf "release %% "
exec sleep 600' >/dev/null
pw new -n "cache-agent" "$R/home" -- sh -c 'exec sleep 600' >/dev/null
pw session rename camel
sleep 1.5

open_window "900x620"
# Focus window and select the "release" tab (tab 2).
agent-ws click "$ws" 120 195
sleep 0.5
agent-ws click "$ws" 120 195
sleep 0.5
agent-ws move "$ws" 450 20
sleep 2
agent-ws shot "$ws" "$R/form-dash-full.png" >/dev/null

python3 - "$R" "$out" <<'PY'
import os, sys
from PIL import Image

R, out = sys.argv[1], sys.argv[2]
Image.open(os.path.join(R, "form-dark-full.png")).crop((0, 0, 1280, 800)).convert("RGB").save(
    os.path.join(out, "form-dark.webp"), format="WEBP", quality=90, method=6
)
Image.open(os.path.join(R, "form-dash-full.png")).crop((0, 0, 900, 620)).convert("RGB").save(
    os.path.join(out, "form-dashboard-light.webp"), format="WEBP", quality=90, method=6
)
PY
echo "wrote form-dark.webp and form-dashboard-light.webp to $out"
