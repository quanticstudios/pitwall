#!/bin/sh
set -eu
pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
demo=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=docs/media/demo/lib.sh
. "$demo/lib.sh"
R=${PWMEDIA_SIDEBAR:-/tmp/pwmedia-sidebar}
demo_check_root "$R"
for d in "$R/local" "$R/box"; do
	demo_stop_pid "$d/daemon.pid" pitwall
done
demo_stop_pid "$R/box/relay.pid" 'python*'
demo_clean_root "$R"
mkdir -p "$R/bin"
cp "$pitwall" "$R/bin/pitwall"
cp "$demo/claude" "$R/bin/claude"
cp "$demo/codex" "$R/bin/codex"
cp "$demo/ssh" "$R/bin/ssh"
chmod +x "$R/bin/claude" "$R/bin/codex" "$R/bin/ssh"

init_side() {
	side=$1
	mkdir -p "$R/home/acme-api" "$R/home/web-app" "$side/run" "$side/config/pitwall" \
		"$side/data" "$side/state/pitwall" "$side/cache" \
		"$side/claude" "$side/codex" "$side/pi" "$side/opencode"
	chmod 700 "$side/run" "$side/claude" "$side/codex" "$side/pi" "$side/opencode"
}

init_side "$R/local"
init_side "$R/box"

cat >"$R/local/config/pitwall/config.toml" <<'EOF'
[dev_proxy]
enabled = false

[sidebar]
machine_load = "off"
sessions = false

[notifications]
approval = false
input = false
done = false
failed = false

[[hosts]]
name = "box"
ssh = "me@box"
window = true
EOF

cat >"$R/box/config/pitwall/config.toml" <<'EOF'
[dev_proxy]
enabled = false

[sidebar]
machine_load = "off"

[notifications]
approval = false
input = false
done = false
failed = false
EOF

delay_ms=${DEMO_SSH_DELAY_MS:-37}

run_side() {
	side=$1
	shift
	env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH \
		HOME="$R/home" XDG_RUNTIME_DIR="$side/run" XDG_CONFIG_HOME="$side/config" \
		XDG_DATA_HOME="$side/data" XDG_STATE_HOME="$side/state" XDG_CACHE_HOME="$side/cache" \
		CLAUDE_CONFIG_DIR="$side/claude" CODEX_HOME="$side/codex" \
		PI_CODING_AGENT_DIR="$side/pi" OPENCODE_CONFIG_DIR="$side/opencode" \
		DEMO_BOX_DIR="$R/box" DEMO_SSH_DELAY_MS="$delay_ms" \
		PATH="$R/bin:/usr/bin:/bin" "$@"
}

start_side() {
	side=$1
	run_side "$side" setsid "$R/bin/pitwall" daemon </dev/null >"$side/daemon.log" 2>&1 &
	echo $! >"$side/daemon.pid"
	i=0
	until run_side "$side" "$R/bin/pitwall" ls >/dev/null 2>&1; do
		i=$((i + 1))
		[ $i -lt 50 ] || { echo "$side daemon did not start; see $side/daemon.log" >&2; exit 1; }
		sleep 0.2
	done
}

# Start box first and populate its acme session.
start_side "$R/box"
run_side "$R/box" "$R/bin/pitwall" new -n "Ship the billing API" "$R/home/acme-api" -- \
	env DEMO_STATE=working DEMO_PROMPT="Ship the billing API" codex >/dev/null
run_side "$R/box" "$R/bin/pitwall" new -n "Add dark mode" "$R/home/web-app" -- \
	env DEMO_STATE=done DEMO_PROMPT="Add dark mode" claude >/dev/null
run_side "$R/box" "$R/bin/pitwall" new -n "npm run dev" "$R/home/web-app" -- \
	sh -c 'printf "  VITE v6.2.0  ready in 380 ms\n"; exec cat' >/dev/null
run_side "$R/box" "$R/bin/pitwall" session rename acme
i=0
box_sid=
while [ -z "$box_sid" ]; do
	box_sid=$(python3 - "$R/box/state/pitwall/state.json" <<'PY' 2>/dev/null || true
import json, sys
try:
    s = json.load(open(sys.argv[1]))["state"]["Sessions"][0]
    if s.get("Name") == "acme" and s.get("ID"):
        print(s["ID"])
except Exception:
    pass
PY
)
	[ -n "$box_sid" ] && break
	i=$((i + 1))
	[ "$i" -lt 50 ] || { echo "box state.json did not record acme session" >&2; exit 1; }
	sleep 0.1
done

# Seed local's acme session already linked to box's acme session as a shared session.
python3 - "$R/local/state/pitwall/state.json" "$box_sid" <<'PY'
import datetime, json, sys
path, box_sid = sys.argv[1:]
now = datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z")
doc = {
    "format_version": 10,
    "state": {
        "Sessions": [{
            "ID": "s-acme-local",
            "Name": "acme",
            "UsedAt": now,
            "Remotes": [{"Host": "box", "Session": box_sid}],
        }],
    },
}
with open(path, "w") as f:
    json.dump(doc, f)
PY

start_side "$R/local"
run_side "$R/local" "$R/bin/pitwall" new -n "Add rate limiting to the public API" "$R/home/acme-api" -- \
	env DEMO_STATE=working DEMO_PROMPT="Add rate limiting to the public API" claude >/dev/null
run_side "$R/local" "$R/bin/pitwall" new -n "Retry failed webhooks" "$R/home/acme-api" -- \
	env DEMO_STATE=approval DEMO_COMMAND="npm run migrate" DEMO_PROMPT="Retry failed webhooks" claude >/dev/null
run_side "$R/local" "$R/bin/pitwall" new -n "Fix the checkout race" "$R/home/web-app" -- \
	env DEMO_STATE=input DEMO_QUESTION="Which lock timeout should checkout use?" DEMO_PROMPT="Fix the checkout race" claude >/dev/null

echo "daemons: local=$(cat "$R/local/daemon.pid") box=$(cat "$R/box/daemon.pid")"
echo "open the window at 900x760, select 'Ship the billing API', and crop 288x700 for sidebar.webp:"
echo "  cd $R/home/acme-api && agent-ws run pwsidebar -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH HOME=$R/home XDG_RUNTIME_DIR=$R/local/run XDG_CONFIG_HOME=$R/local/config XDG_DATA_HOME=$R/local/data XDG_STATE_HOME=$R/local/state XDG_CACHE_HOME=$R/local/cache CLAUDE_CONFIG_DIR=$R/local/claude CODEX_HOME=$R/local/codex PI_CODING_AGENT_DIR=$R/local/pi OPENCODE_CONFIG_DIR=$R/local/opencode DEMO_BOX_DIR=$R/box DEMO_SSH_DELAY_MS=$delay_ms PATH=$R/bin:/usr/bin:/bin PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=900x760 <pitwall.test>"
