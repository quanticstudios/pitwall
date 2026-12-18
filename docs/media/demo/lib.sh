# Shared helpers for docs/media/demo/*.sh scripts (POSIX sh).

demo_check_root() {
	p=${1:-}
	while [ "${p%/}" != "$p" ] && [ "$p" != "/" ]; do
		p=${p%/}
	done
	case "/$p/" in
		*/../*|*/./*)
			printf 'demo: refusing path with dot segments: %s\n' "${1:-}" >&2
			return 1
			;;
	esac
	case "$p" in
		/tmp/pwmedia|/tmp/pwmedia-*|/tmp/pwmedia/*) ;;
		*)
			printf 'demo: refusing path outside /tmp/pwmedia*: %s\n' "${1:-}" >&2
			return 1
			;;
	esac
	rest=${p#/tmp/}
	cur=/tmp
	while [ -n "$rest" ]; do
		seg=${rest%%/*}
		if [ "$seg" = "$rest" ]; then
			rest=
		else
			rest=${rest#*/}
		fi
		[ -n "$seg" ] || continue
		cur="$cur/$seg"
		if [ -L "$cur" ]; then
			printf 'demo: refusing symlink path: %s\n' "${1:-}" >&2
			return 1
		fi
	done
}

demo_clean_root() {
	demo_check_root "${1:-}" || return 1
	rm -rf "$1"
}

demo_proc_comm() {
	if [ -r "/proc/$1/comm" ]; then
		IFS= read -r _comm <"/proc/$1/comm" 2>/dev/null || return 1
		printf '%s\n' "$_comm"
		return 0
	fi
	ps -o comm= -p "$1" 2>/dev/null | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
}

demo_stop_pid() {
	_pidfile=$1
	_want=$2
	if [ ! -f "$_pidfile" ] || [ -L "$_pidfile" ]; then
		return 0
	fi
	IFS= read -r _pid <"$_pidfile" 2>/dev/null || _pid=
	case "$_pid" in
		''|*[!0-9]*)
			rm -f "$_pidfile"
			return 0
			;;
	esac
	_comm=$(demo_proc_comm "$_pid" 2>/dev/null || true)
	# shellcheck disable=SC2254 # pattern matching on comm name (e.g. python*) is intentional
	case "$_comm" in
		$_want)
			kill "$_pid" 2>/dev/null || true
			_i=0
			while kill -0 "$_pid" 2>/dev/null; do
				_i=$((_i + 1))
				[ "$_i" -lt 50 ] || break
				sleep 0.1
			done
			;;
	esac
	rm -f "$_pidfile"
}

demo_init_env() {
	_root=$1
	demo_check_root "$_root" || return 1
	mkdir -p "$_root/home" "$_root/run" "$_root/bin" "$_root/config/pitwall" \
		"$_root/data" "$_root/state/pitwall" "$_root/cache" \
		"$_root/home/.claude" "$_root/home/.codex" "$_root/home/.pi" "$_root/home/.opencode"
	chmod 700 "$_root/run" "$_root/home/.claude" "$_root/home/.codex" "$_root/home/.pi" "$_root/home/.opencode"
	export HOME="$_root/home"
	export XDG_RUNTIME_DIR="$_root/run"
	export XDG_CONFIG_HOME="$_root/config"
	export XDG_DATA_HOME="$_root/data"
	export XDG_STATE_HOME="$_root/state"
	export XDG_CACHE_HOME="$_root/cache"
	export CLAUDE_CONFIG_DIR="$_root/home/.claude"
	export CODEX_HOME="$_root/home/.codex"
	export PI_CODING_AGENT_DIR="$_root/home/.pi"
	export OPENCODE_CONFIG_DIR="$_root/home/.opencode"
	export PATH="$_root/bin:/usr/bin:/bin"
	export GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com
	export GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com
	unset PITWALL_SOCKET PITWALL_PANE PITWALL_ATTACH
}

demo_start_daemon() {
	_root=$1
	setsid "$_root/bin/pitwall" daemon </dev/null >"$_root/daemon.log" 2>&1 &
	echo $! >"$_root/daemon.pid"
	_i=0
	until "$_root/bin/pitwall" ls >/dev/null 2>&1; do
		_i=$((_i + 1))
		[ "$_i" -lt 50 ] || { echo "daemon did not start; see $_root/daemon.log" >&2; return 1; }
		sleep 0.2
	done
}

demo_wait_file() {
	_path=$1
	_tries=${2:-50}
	_i=0
	until [ -s "$_path" ]; do
		_i=$((_i + 1))
		[ "$_i" -lt "$_tries" ] || { printf 'demo: timed out waiting for %s\n' "$_path" >&2; return 1; }
		sleep 0.1
	done
}

demo_wait_tabs() {
	_bin=$1
	_want=$2
	_tries=${3:-50}
	_i=0
	while :; do
		_got=$("$_bin" ls --json 2>/dev/null | python3 -c 'import json,sys
try:
    d = json.load(sys.stdin)
    print(len(d) if isinstance(d, list) else 0)
except Exception:
    print(0)' 2>/dev/null || echo 0)
		[ "$_got" -ge "$_want" ] && return 0
		_i=$((_i + 1))
		[ "$_i" -lt "$_tries" ] || { printf 'demo: timed out waiting for %s tabs (got %s)\n' "$_want" "$_got" >&2; return 1; }
		sleep 0.1
	done
}
