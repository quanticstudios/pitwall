#!/bin/sh
set -eu
demo=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=docs/media/demo/lib.sh
. "$demo/lib.sh"
R=${PWMEDIA_SETTINGS:-/tmp/pwmedia-settings}
demo_clean_root "$R"
demo_init_env "$R"
python3 -I "$demo/settings.py" "$R"
echo "seeded $R"
echo "open pwdemo-app from a clean shell (set -size 1280x800 for agent-errors/timing, 1280x992 for usage, 1600x1000 for queue-worktree):"
echo "  agent-ws run pwsettings -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH HOME=$HOME XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR XDG_CONFIG_HOME=$XDG_CONFIG_HOME XDG_DATA_HOME=$XDG_DATA_HOME XDG_STATE_HOME=$XDG_STATE_HOME XDG_CACHE_HOME=$XDG_CACHE_HOME CLAUDE_CONFIG_DIR=$CLAUDE_CONFIG_DIR CODEX_HOME=$CODEX_HOME PI_CODING_AGENT_DIR=$PI_CODING_AGENT_DIR OPENCODE_CONFIG_DIR=$OPENCODE_CONFIG_DIR PATH=/usr/bin:/bin <pwdemo-app> -size 1280x800"
