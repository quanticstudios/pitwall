#!/bin/sh
# Checks docs/media/demo/lib.sh path guard, pid comm check, env isolation,
# settings.py timestamps, and ssh relay error handling: sh scripts/demo-lib_test.sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd -P)
demo="$repo/docs/media/demo"
lib="$demo/lib.sh"

outside=$(mktemp -d /tmp/pwoutside-test.XXXXXX)
ok_root=$(mktemp -d /tmp/pwmedia-test.XXXXXX)
sleep_pid=
cleanup() {
	[ -n "${sleep_pid:-}" ] && kill "$sleep_pid" 2>/dev/null || true
	rm -rf "$outside" "$ok_root"
}
trap cleanup EXIT

fail=0
if [ ! -f "$lib" ]; then
	echo "FAIL: missing $lib" >&2
	exit 1
fi
# shellcheck source=docs/media/demo/lib.sh
. "$lib"

# 1. Path guard refuses unsafe roots and leaves outside files untouched.
touch "$outside/keep"
ln -s "$outside" "$ok_root/link"
mkdir -p "$outside/sub"
outside_base=$(basename "$outside")

for bad in "" "/" "/tmp" "pwmedia" "../pwmedia" "$outside" \
	"/tmp/pwmedia/../$outside_base" "$ok_root/../$outside_base" \
	"$ok_root/link" "$ok_root/link/sub"; do
	if ( demo_clean_root "$bad" ) >/dev/null 2>&1; then
		printf 'FAIL: demo_clean_root accepted unsafe path: %s\n' "$bad" >&2
		fail=1
	fi
done
if [ ! -f "$outside/keep" ] || [ ! -d "$outside/sub" ]; then
	echo "FAIL: demo_clean_root touched $outside" >&2
	fail=1
fi

# Valid path under /tmp/pwmedia* is removed.
mkdir -p "$ok_root/victim/nested"
touch "$ok_root/victim/nested/file"
if ! ( demo_clean_root "$ok_root/victim" ) >/dev/null 2>&1 || [ -e "$ok_root/victim" ]; then
	echo "FAIL: demo_clean_root failed to remove valid path $ok_root/victim" >&2
	fail=1
fi

# 2. PID stop verifies comm name before killing and ignores stale files.
demo_stop_pid "$ok_root/missing.pid" pitwall
printf 'not-a-pid\n' >"$ok_root/garbage.pid"
demo_stop_pid "$ok_root/garbage.pid" pitwall
printf '999999\n' >"$ok_root/dead.pid"
demo_stop_pid "$ok_root/dead.pid" pitwall

sleep 30 &
sleep_pid=$!
printf '%s\n' "$sleep_pid" >"$ok_root/wrong.pid"
demo_stop_pid "$ok_root/wrong.pid" pitwall
if ! kill -0 "$sleep_pid" 2>/dev/null; then
	echo "FAIL: demo_stop_pid killed sleep when expecting pitwall" >&2
	fail=1
fi
printf '%s\n' "$sleep_pid" >"$ok_root/right.pid"
demo_stop_pid "$ok_root/right.pid" sleep
if kill -0 "$sleep_pid" 2>/dev/null; then
	echo "FAIL: demo_stop_pid did not stop sleep when expecting sleep" >&2
	fail=1
fi
sleep_pid=

# 3. Environment isolation redirects HOME, XDG_*, CLAUDE_CONFIG_DIR, CODEX_HOME
# and unsets PITWALL_SOCKET/PANE/ATTACH.
(
	export HOME=/real/home XDG_RUNTIME_DIR=/real/run XDG_CONFIG_HOME=/real/cfg
	export XDG_DATA_HOME=/real/data XDG_STATE_HOME=/real/state XDG_CACHE_HOME=/real/cache
	export CLAUDE_CONFIG_DIR=/real/claude CODEX_HOME=/real/codex
	export PI_CODING_AGENT_DIR=/real/pi OPENCODE_CONFIG_DIR=/real/opencode
	export PITWALL_SOCKET=/real/sock PITWALL_PANE=p1 PITWALL_ATTACH=1
	demo_init_env "$ok_root/iso"
	for v in PITWALL_SOCKET PITWALL_PANE PITWALL_ATTACH; do
		eval "val=\${$v:-}"
		if [ -n "$val" ]; then
			printf 'FAIL: %s remained set (%s)\n' "$v" "$val" >&2
			exit 1
		fi
	done
	for v in HOME XDG_RUNTIME_DIR XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME XDG_CACHE_HOME \
		CLAUDE_CONFIG_DIR CODEX_HOME PI_CODING_AGENT_DIR OPENCODE_CONFIG_DIR; do
		eval "val=\$$v"
		case "$val" in
			"$ok_root/iso"/*) ;;
			*) printf 'FAIL: %s=%s outside %s/iso\n' "$v" "$val" "$ok_root" >&2; exit 1 ;;
		esac
	done
) || fail=1

# 4. settings.py event timestamps never land in the future, even right after midnight.
python3 - "$demo" "$ok_root/settings" <<'PY' || fail=1
import datetime, importlib.util, json, os, sys

demo, root = sys.argv[1:]
spec = importlib.util.spec_from_file_location("demo_settings", os.path.join(demo, "settings.py"))
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

def parse_iso(s):
    return datetime.datetime.fromisoformat(s.replace("Z", "+00:00"))

for label, now in [
    ("midnight", datetime.datetime(2026, 12, 18, 0, 5, 0, tzinfo=datetime.timezone.utc)),
    ("morning", datetime.datetime(2026, 12, 18, 8, 0, 0, tzinfo=datetime.timezone.utc)),
    ("evening", datetime.datetime(2026, 12, 18, 23, 55, 0, tzinfo=datetime.timezone.utc)),
]:
    sub = os.path.join(root, label)
    home = os.path.join(sub, "home")
    state = os.path.join(sub, "state", "pitwall")
    os.makedirs(home, exist_ok=True)
    os.makedirs(state, exist_ok=True)
    err_path = os.path.join(state, "errors.jsonl")
    tim_path = os.path.join(state, "timing.jsonl")
    mod.write_errors(err_path, now)
    mod.write_timing(tim_path, now)
    mod.write_usage(home, state, now)

    for line in open(err_path):
        ev = json.loads(line)
        t = parse_iso(ev["t"])
        if t > now:
            raise SystemExit(f"FAIL ({label}): error event in future: {t} > {now}")
    for line in open(tim_path):
        ev = json.loads(line)
        for k in ("t", "start"):
            t = parse_iso(ev[k])
            if t > now:
                raise SystemExit(f"FAIL ({label}): timing {k} in future: {t} > {now}")
    limits = json.load(open(os.path.join(state, "claude-limits.json")))
    if parse_iso(limits["seen"]) > now:
        raise SystemExit(f"FAIL ({label}): claude limits seen in future")
    for base, _, files in os.walk(os.path.join(home, ".claude")):
        for fn in files:
            if not fn.endswith(".jsonl"):
                continue
            for line in open(os.path.join(base, fn)):
                ev = json.loads(line)
                t = parse_iso(ev["timestamp"])
                if t > now:
                    raise SystemExit(f"FAIL ({label}): claude usage in future: {t} > {now}")
    for base, _, files in os.walk(os.path.join(home, ".codex")):
        for fn in files:
            if not fn.endswith(".jsonl"):
                continue
            for line in open(os.path.join(base, fn)):
                ev = json.loads(line)
                t = parse_iso(ev["timestamp"])
                if t > now:
                    raise SystemExit(f"FAIL ({label}): codex usage in future: {t} > {now}")
PY

# 5. ssh relay exits non-zero when it fails to start, ignores non-python pids,
# and isolates remote command environment.
mkdir -p "$ok_root/box/run" "$ok_root/existing-dir"
if DEMO_BOX_DIR="$ok_root/box" "$demo/ssh" -O forward -L "$ok_root/existing-dir:$ok_root/box/run/pitwall.sock" -- me@box >/dev/null 2>&1; then
	echo "FAIL: ssh -O forward exited 0 when bind target was a directory" >&2
	fail=1
fi
sleep 30 &
sleep_pid=$!
printf '%s\n' "$sleep_pid" >"$ok_root/box/relay.pid"
if DEMO_BOX_DIR="$ok_root/box" "$demo/ssh" -O check -- me@box >/dev/null 2>&1; then
	echo "FAIL: ssh -O check treated non-python pid as running relay" >&2
	fail=1
fi
DEMO_BOX_DIR="$ok_root/box" "$demo/ssh" -O cancel -- me@box >/dev/null 2>&1 || true
if ! kill -0 "$sleep_pid" 2>/dev/null; then
	echo "FAIL: ssh -O cancel killed unrelated sleep process" >&2
	fail=1
fi
kill "$sleep_pid" 2>/dev/null || true
sleep_pid=

# Verify ssh isolates env for remote commands.
got_env=$(DEMO_BOX_DIR="$ok_root/box" PITWALL_SOCKET=/real/sock PITWALL_PANE=p1 PITWALL_ATTACH=1 \
	CLAUDE_CONFIG_DIR=/real/claude CODEX_HOME=/real/codex \
	"$demo/ssh" -- me@box 'printf "%s|%s|%s|%s|%s\n" "${PITWALL_SOCKET:-}" "${PITWALL_PANE:-}" "${PITWALL_ATTACH:-}" "$CLAUDE_CONFIG_DIR" "$CODEX_HOME"')
case "$got_env" in
	"|||${ok_root}/box/claude|${ok_root}/box/codex") ;;
	*) printf 'FAIL: ssh remote env not isolated: %s\n' "$got_env" >&2; fail=1 ;;
esac

[ "$fail" = 0 ] && echo 'demo-lib_test.sh: ok'
exit "$fail"
