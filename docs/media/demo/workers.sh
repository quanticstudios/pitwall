#!/bin/sh
set -eu
pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
demo=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=docs/media/demo/lib.sh
. "$demo/lib.sh"
R=${PWMEDIA_WORKERS:-/tmp/pwmedia-workers}
demo_check_root "$R"
demo_stop_pid "$R/daemon.pid" pitwall
demo_clean_root "$R"
demo_init_env "$R"
cp "$pitwall" "$R/bin/pitwall"
cp "$demo/claude" "$R/bin/claude"
cp "$demo/codex" "$R/bin/codex"
chmod +x "$R/bin/claude" "$R/bin/codex"
cat >"$XDG_CONFIG_HOME/pitwall/config.toml" <<'EOF'
[dev_proxy]
enabled = false

[sidebar]
workers = "separate"
machine_load = "off"

[notifications]
approval = false
input = false
done = false
failed = false
EOF

make_repo() {
	dir=$1
	mkdir -p "$dir/src"
	cd "$dir"
	git init -q -b main
	printf '.demo-env\n' >>.git/info/exclude
	printf 'export const version = 1\n' >src/index.ts
	git add -A && git commit -qm "Initial commit"
}

add_lines() {
	dir=$1 file=$2 n=$3
	python3 -c 'import sys; open(sys.argv[1], "w").write("".join(f"export const line_{i} = {i}\n" for i in range(int(sys.argv[2]))))' "$dir/$file" "$n"
	(cd "$dir" && git add "$file" && git commit -qm "Work on $file")
}

api="$HOME/src/acme-api"
web="$HOME/src/web-app"
make_repo "$api"
make_repo "$web"

cd "$api"
for b in billing-epic invoice-pdf webhook-retry rate-limit-api refund-flow plan-change api-rate-limit; do
	git worktree add -q "$api/.worktrees/$b" -b "$b"
done
add_lines "$api/.worktrees/billing-epic" src/epic.ts 12
add_lines "$api/.worktrees/invoice-pdf" src/pdf.ts 120
add_lines "$api/.worktrees/webhook-retry" src/retry.ts 30
add_lines "$api/.worktrees/rate-limit-api" src/limit.ts 44
add_lines "$api/.worktrees/plan-change" src/prorate.ts 18
add_lines "$api/.worktrees/api-rate-limit" src/publicLimit.ts 412

cat >"$api/.worktrees/billing-epic/.demo-env" <<'EOF'
DEMO_STATE=working
DEMO_PROMPT="Coordinate the billing epic"
EOF
cat >"$api/.worktrees/invoice-pdf/.demo-env" <<'EOF'
DEMO_STATE=done
DEMO_PROMPT="Render invoice PDFs"
EOF
cat >"$api/.worktrees/webhook-retry/.demo-env" <<'EOF'
DEMO_STATE=input
DEMO_PROMPT="Retry failed webhooks"
DEMO_QUESTION="Which queue should retries use?"
EOF
cat >"$api/.worktrees/rate-limit-api/.demo-env" <<'EOF'
DEMO_STATE=working
DEMO_PROMPT="Rate limit the API"
EOF
cat >"$api/.worktrees/refund-flow/.demo-env" <<'EOF'
DEMO_STATE=approval
DEMO_ALWAYS=1
DEMO_COMMAND="npm run migrate"
DEMO_PROMPT="Add refund flow"
EOF
cat >"$api/.worktrees/plan-change/.demo-env" <<'EOF'
DEMO_STATE=error
DEMO_ERROR="Tests failed in billing/prorate.test.ts"
DEMO_PROMPT="Handle mid-cycle plan change"
EOF
cat >"$api/.worktrees/api-rate-limit/.demo-env" <<'EOF'
DEMO_STATE=working
DEMO_PROMPT="Add rate limiting to the public API"
EOF
cat >"$web/.demo-env" <<'EOF'
DEMO_STATE=done
DEMO_PROMPT="Add dark mode"
EOF

demo_start_daemon "$R"

"$R/bin/pitwall" new -n "Billing epic" "$api/.worktrees/billing-epic" -- \
	env DEMO_STATE=working DEMO_PROMPT="Coordinate the billing epic" claude >/dev/null
parent_pane=$("$R/bin/pitwall" ls --json | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d[0]["pane_list"][0]["id"])')

PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Render invoice PDFs" "$api/.worktrees/invoice-pdf" -- \
	env DEMO_STATE=done DEMO_PROMPT="Render invoice PDFs" claude >/dev/null
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Retry failed webhooks" "$api/.worktrees/webhook-retry" -- \
	env DEMO_STATE=input DEMO_PROMPT="Retry failed webhooks" DEMO_QUESTION="Which queue should retries use?" codex >/dev/null
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Rate limit the API" "$api/.worktrees/rate-limit-api" -- \
	env DEMO_STATE=working DEMO_PROMPT="Rate limit the API" claude >/dev/null
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Refund flow" "$api/.worktrees/refund-flow" -- \
	env DEMO_STATE=approval DEMO_ALWAYS=1 DEMO_COMMAND="npm run migrate" DEMO_PROMPT="Add refund flow" claude >/dev/null
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Mid-cycle plan change" "$api/.worktrees/plan-change" -- \
	env DEMO_STATE=error DEMO_ERROR="Tests failed in billing/prorate.test.ts" DEMO_PROMPT="Handle mid-cycle plan change" codex >/dev/null
"$R/bin/pitwall" new -n "Add rate limiting to the public API" "$api/.worktrees/api-rate-limit" -- \
	env DEMO_STATE=working DEMO_PROMPT="Add rate limiting to the public API" claude >/dev/null
"$R/bin/pitwall" new -n "Add dark mode" "$web" -- \
	env DEMO_STATE=done DEMO_PROMPT="Add dark mode" claude >/dev/null
"$R/bin/pitwall" session rename acme
demo_wait_tabs "$R/bin/pitwall" 8

# Stop daemon cleanly, put tabs into acme-api and web-app groups in state.json, and restart.
demo_stop_pid "$R/daemon.pid" pitwall
demo_wait_file "$XDG_STATE_HOME/pitwall/state.json"
python3 - "$XDG_STATE_HOME/pitwall/state.json" "$api" "$web" <<'PY'
import json, sys
path, api, web = sys.argv[1:]
with open(path) as f:
    doc = json.load(f)
st = doc["state"]
sid = st["Sessions"][0]["ID"]
st["Projects"] = [
    {"ID": "p-api", "SessionID": sid, "Name": "acme-api", "Root": api, "Kind": "git"},
    {"ID": "p-web", "SessionID": sid, "Name": "web-app", "Root": web, "Kind": "git"},
]
for w in st["Workspaces"]:
    w["ProjectID"] = "p-web" if w["Path"].startswith(web) else "p-api"
st["Sessions"][0]["Order"] = ["p-api", "p-web"]
with open(path, "w") as f:
    json.dump(doc, f)
PY

demo_start_daemon "$R"
echo "daemon pid $(cat "$R/daemon.pid"); stop it with: kill \$(cat $R/daemon.pid)"
echo "open the window at 900x800: crop 288x340 for fleet-folded.webp, then click the chevron left of Billing epic's worker bar to unfold all five workers and crop 288x800 for workers.webp:"
echo "  cd $api && agent-ws run pwworkers -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH HOME=$HOME XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR XDG_CONFIG_HOME=$XDG_CONFIG_HOME XDG_DATA_HOME=$XDG_DATA_HOME XDG_STATE_HOME=$XDG_STATE_HOME XDG_CACHE_HOME=$XDG_CACHE_HOME CLAUDE_CONFIG_DIR=$CLAUDE_CONFIG_DIR CODEX_HOME=$CODEX_HOME PI_CODING_AGENT_DIR=$PI_CODING_AGENT_DIR OPENCODE_CONFIG_DIR=$OPENCODE_CONFIG_DIR PATH=$PATH PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=900x800 <pitwall.test>"
