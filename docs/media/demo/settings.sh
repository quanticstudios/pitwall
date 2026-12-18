#!/bin/sh
set -eu
demo=$(cd "$(dirname "$0")" && pwd)
R=${PWMEDIA_SETTINGS:-/tmp/pwmedia-settings}
rm -rf "$R"
mkdir -p "$R/home" "$R/run" "$R/config" "$R/data" "$R/state" "$R/cache"
chmod 700 "$R/run"
python3 -I "$demo/settings.py" "$R"
echo "seeded $R"
echo "open pwdemo-app from a clean shell (set -size 1280x800 for agent-errors/timing, 1280x992 for usage, 1600x1000 for queue-worktree):"
echo "  agent-ws run pwsettings -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH HOME=$R/home XDG_RUNTIME_DIR=$R/run XDG_CONFIG_HOME=$R/config XDG_DATA_HOME=$R/data XDG_STATE_HOME=$R/state XDG_CACHE_HOME=$R/cache PATH=/usr/bin:/bin <pwdemo-app> -size 1280x800"
