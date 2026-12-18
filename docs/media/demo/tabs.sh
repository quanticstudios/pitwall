#!/bin/sh
set -eu
mode="tabs"
if [ "${1:-}" = "--conflict" ]; then
	mode="conflict"
	shift
fi
pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
demo=$(cd "$(dirname "$0")" && pwd)
R=${PWMEDIA_TABS:-/tmp/pwmedia-tabs}
[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null && sleep 1
rm -rf "$R"
mkdir -p "$R/home" "$R/run" "$R/bin" "$R/config" "$R/data" "$R/state" "$R/cache"
chmod 700 "$R/run"
cp "$pitwall" "$R/bin/pitwall"
cp "$demo/claude" "$R/bin/claude"
cp "$demo/codex" "$R/bin/codex"
cp "$demo/gh" "$R/bin/gh"
chmod +x "$R/bin/claude" "$R/bin/codex" "$R/bin/gh"

export HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" XDG_DATA_HOME="$R/data"
export XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" CLAUDE_CONFIG_DIR="$R/home/.claude"
export DEMO_GH_FIXTURES="$R/gh-fixtures.json"
export PATH="$R/bin:/usr/bin:/bin" GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com
export GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com
unset PITWALL_SOCKET PITWALL_PANE PITWALL_ATTACH
mkdir -p "$CLAUDE_CONFIG_DIR" "$XDG_CONFIG_HOME/pitwall"
cat >"$XDG_CONFIG_HOME/pitwall/config.toml" <<'EOF'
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

api="$HOME/src/acme-api"
web="$HOME/src/web-app"
mkdir -p "$api/src/server" "$web/src"
cd "$api"
git init -q -b main
printf '.demo-env\n' >>.git/info/exclude
git remote add origin https://github.com/acme/api.git
cat >src/server/router.ts <<'EOF'
import { Router } from 'express'

export const router = Router()

router.get('/health', (_req, res) => res.json({ ok: true }))
router.post('/webhooks', (_req, res) => res.status(202).end())
EOF
git add -A && git commit -qm "Initial router"
api_main=$(git rev-parse HEAD)

# Two worktrees that touch the SAME lines of src/server/router.ts so pitwall's conflict radar flags a real conflict!
git worktree add -q "$api/.worktrees/rate-limit" -b rate-limit
cat >"$api/.worktrees/rate-limit/src/server/router.ts" <<'EOF'
import { Router } from 'express'
import { rateLimit } from '../middleware/rateLimit'

export const router = Router()

router.use(rateLimit({ perMinute: 120 }))
router.get('/health', (_req, res) => res.json({ ok: true }))
router.post('/webhooks', rateLimit({ perMinute: 30 }), (_req, res) => res.status(202).end())
EOF
python3 -c 'import sys; open(sys.argv[1], "w").write("".join(f"export const limit_{i} = {i}\n" for i in range(25)))' "$api/.worktrees/rate-limit/src/server/limits.ts"
(cd "$api/.worktrees/rate-limit" && git add -A && git commit -qm "Add rate limiting")
sha214=$(git -C "$api/.worktrees/rate-limit" rev-parse HEAD)

git worktree add -q "$api/.worktrees/retry-webhooks" -b retry-webhooks
cat >"$api/.worktrees/retry-webhooks/src/server/router.ts" <<'EOF'
import { Router } from 'express'
import { retryQueue } from '../webhooks/retry'

export const router = Router()

router.use(retryQueue.middleware())
router.get('/health', (_req, res) => res.json({ ok: true }))
router.post('/webhooks', retryQueue.enqueue, (_req, res) => res.status(202).end())
EOF
python3 -c 'import sys; open(sys.argv[1], "w").write("".join(f"export const retry_{i} = {i}\n" for i in range(32)))' "$api/.worktrees/retry-webhooks/src/server/retry.ts"
(cd "$api/.worktrees/retry-webhooks" && git add -A && git commit -qm "Retry failed webhooks")
sha217=$(git -C "$api/.worktrees/retry-webhooks" rev-parse HEAD)

git worktree add -q "$api/.worktrees/billing-api" -b billing-api
git worktree add -q "$api/.worktrees/billing-mig" -b billing-mig
git worktree add -q "$api/.worktrees/billing-rev" -b billing-rev
git worktree add -q "$api/.worktrees/billing-docs" -b billing-docs

cd "$web"
git init -q -b main
printf '.demo-env\n' >>.git/info/exclude
git remote add origin https://github.com/acme/web.git
printf 'export const theme = "light"\n' >src/theme.ts
git add -A && git commit -qm "Initial web app"
web_main=$(git rev-parse HEAD)
git worktree add -q "$web/.worktrees/dark-mode" -b dark-mode
printf 'export const theme = "dark"\nexport const accent = "#2997ff"\nexport const surface = "#14161b"\nexport const border = "#252932"\n' >"$web/.worktrees/dark-mode/src/theme.ts"
(cd "$web/.worktrees/dark-mode" && git add -A && git commit -qm "Add dark mode")
sha88=$(git -C "$web/.worktrees/dark-mode" rev-parse HEAD)
git worktree add -q "$web/.worktrees/checkout-race" -b checkout-race
printf 'export const lock = true\n' >"$web/.worktrees/checkout-race/src/checkout.ts"
(cd "$web/.worktrees/checkout-race" && git add -A && git commit -qm "Fix checkout race")

# Write fake gh REST/GraphQL fixtures.
python3 - "$DEMO_GH_FIXTURES" "$api_main" "$web_main" "$sha214" "$sha217" "$sha88" <<'PY'
import json, sys
out, api_main, web_main, sha214, sha217, sha88 = sys.argv[1:]
pr214 = {
    "number": 214, "state": "open", "draft": False,
    "html_url": "https://github.com/acme/api/pull/214",
    "updated_at": "2026-12-18T12:00:00Z", "merged_at": None,
    "mergeable": True, "mergeable_state": "clean",
    "head": {"ref": "rate-limit", "sha": sha214, "repo": {"full_name": "acme/api"}},
    "base": {"ref": "main"},
}
pr217 = {
    "number": 217, "state": "open", "draft": False,
    "html_url": "https://github.com/acme/api/pull/217",
    "updated_at": "2026-12-18T12:05:00Z", "merged_at": None,
    "mergeable": True, "mergeable_state": "blocked",
    "head": {"ref": "retry-webhooks", "sha": sha217, "repo": {"full_name": "acme/api"}},
    "base": {"ref": "main"},
}
pr88 = {
    "number": 88, "state": "closed", "draft": False,
    "html_url": "https://github.com/acme/web/pull/88",
    "updated_at": "2026-12-18T11:00:00Z", "merged_at": "2026-12-18T11:00:00Z",
    "mergeable": True, "mergeable_state": "clean",
    "head": {"ref": "dark-mode", "sha": sha88, "repo": {"full_name": "acme/web"}},
    "base": {"ref": "main"},
}
doc = {
    "main_sha": api_main,
    "decisions": {"214": "APPROVED", "217": "REVIEW_REQUIRED", "88": "APPROVED"},
    "rest": {
        "repos/acme/api/pulls?state=open&per_page=100": [pr214, pr217],
        "repos/acme/api/pulls/214": pr214,
        "repos/acme/api/pulls/217": pr217,
        "repos/acme/api/pulls/214/reviews?per_page=100": [
            {"id": 1, "node_id": "R1", "user": {"login": "alice"}, "state": "APPROVED", "submitted_at": "2026-12-18T12:01:00Z"}
        ],
        "repos/acme/api/pulls/217/reviews?per_page=100": [],
        f"repos/acme/api/commits/{sha214}/check-runs?per_page=100": {
            "check_runs": [
                {"name": "build", "status": "completed", "conclusion": "success"},
                {"name": "test", "status": "completed", "conclusion": "success"},
            ]
        },
        f"repos/acme/api/commits/{sha217}/check-runs?per_page=100": {
            "check_runs": [
                {"name": "build", "status": "completed", "conclusion": "success"},
                {"name": "test", "status": "in_progress", "conclusion": ""},
            ]
        },
        "repos/acme/api/git/ref/heads/main": {"object": {"sha": api_main}},
        "repos/acme/web/pulls?state=open&per_page=100": [],
        "repos/acme/web/pulls?state=all&head=acme%3Adark-mode*": [pr88],
        "repos/acme/web/pulls/88": pr88,
        "repos/acme/web/git/ref/heads/main": {"object": {"sha": web_main}},
    },
}
with open(out, "w") as f:
    json.dump(doc, f)
PY

cat >"$api/.worktrees/rate-limit/.demo-env" <<'EOF'
DEMO_STATE=working
DEMO_PROMPT="Add rate limiting to the public API"
EOF
cat >"$api/.worktrees/retry-webhooks/.demo-env" <<'EOF'
DEMO_STATE=approval
DEMO_ALWAYS=1
DEMO_COMMAND="npm test -- webhooks"
DEMO_DESC="Run the webhook tests"
DEMO_PROMPT="Retry failed webhooks"
EOF
cat >"$api/.worktrees/billing-api/.demo-env" <<'EOF'
DEMO_STATE=working
DEMO_PROMPT="Ship the billing API"
EOF
cat >"$api/.worktrees/billing-mig/.demo-env" <<'EOF'
DEMO_STATE=working
DEMO_PROMPT="Write the migration"
EOF
cat >"$api/.worktrees/billing-rev/.demo-env" <<'EOF'
DEMO_STATE=approval
DEMO_ALWAYS=1
DEMO_COMMAND="go test ./internal/billing/..."
DEMO_PROMPT="Review the invoice handlers"
EOF
cat >"$api/.worktrees/billing-docs/.demo-env" <<'EOF'
DEMO_STATE=done
DEMO_PROMPT="Update the API docs"
EOF
cat >"$web/.worktrees/dark-mode/.demo-env" <<'EOF'
DEMO_STATE=done
DEMO_PROMPT="Add dark mode"
EOF
cat >"$web/.worktrees/checkout-race/.demo-env" <<'EOF'
DEMO_STATE=input
DEMO_MENU=1
DEMO_QUESTION="Which steps should the lock cover?"
DEMO_PROMPT="Fix the checkout race"
EOF

start_daemon() {
	setsid "$R/bin/pitwall" daemon </dev/null >"$R/daemon.log" 2>&1 &
	echo $! >"$R/daemon.pid"
	i=0
	until "$R/bin/pitwall" ls >/dev/null 2>&1; do
		i=$((i + 1))
		[ $i -lt 50 ] || { echo "daemon did not start; see $R/daemon.log" >&2; exit 1; }
		sleep 0.2
	done
}

start_daemon

"$R/bin/pitwall" new -n "Add rate limiting to the public API" "$api/.worktrees/rate-limit" -- claude >/dev/null
"$R/bin/pitwall" new -n "Retry failed webhooks" "$api/.worktrees/retry-webhooks" -- claude >/dev/null
"$R/bin/pitwall" new -n "Ship the billing API" "$api/.worktrees/billing-api" -- codex >/dev/null
parent_pane=$("$R/bin/pitwall" ls --json | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d[2]["pane_list"][0]["id"])')
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Write the migration" "$api/.worktrees/billing-mig" -- claude >/dev/null
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Review the invoice handlers" "$api/.worktrees/billing-rev" -- codex >/dev/null
PITWALL_PANE="$parent_pane" "$R/bin/pitwall" new -n "Update the API docs" "$api/.worktrees/billing-docs" -- claude >/dev/null
"$R/bin/pitwall" new -n "Add dark mode" "$web/.worktrees/dark-mode" -- claude >/dev/null
"$R/bin/pitwall" new -n "Fix the checkout race" "$web/.worktrees/checkout-race" -- claude >/dev/null
"$R/bin/pitwall" new -n "npm run dev" "$web" -- sh -c 'pitwall status working --app npm; printf "  VITE v6.2.0  ready in 380 ms\n"; exec cat' >/dev/null
"$R/bin/pitwall" session rename acme
sleep 2

kill "$(cat "$R/daemon.pid")"
sleep 1
python3 - "$XDG_STATE_HOME/pitwall/state.json" "$api" "$web" "$mode" <<'PY'
import json, sys
path, api, web, mode = sys.argv[1:]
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
    if w["Name"] == "Add rate limiting to the public API":
        w["WorktreeRoot"], w["Ports"] = api, {"First": 3010, "Last": 3019}
        if mode == "tabs":
            w["Pinned"], w["Color"] = True, "sky"
    elif w["Name"] == "Retry failed webhooks":
        w["WorktreeRoot"], w["Ports"] = api, {"First": 3020, "Last": 3029}
        if mode == "tabs":
            w["Color"] = "red"
    elif w["Name"] == "Add dark mode" and mode == "tabs":
        w["Pinned"], w["Color"] = True, "green"
    elif w["Name"] == "Fix the checkout race" and mode == "tabs":
        w["Color"] = "violet"
st["Sessions"][0]["Order"] = ["p-api", "p-web"]
with open(path, "w") as f:
    json.dump(doc, f)
PY

start_daemon
echo "daemon pid $(cat "$R/daemon.pid"); stop it with: kill \$(cat $R/daemon.pid)"
echo "open the window at 900x700; wait ~5s for PR polling + conflict radar:"
echo "  cd $api && agent-ws run pwtabs -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH HOME=$HOME XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR XDG_CONFIG_HOME=$XDG_CONFIG_HOME XDG_DATA_HOME=$XDG_DATA_HOME XDG_STATE_HOME=$XDG_STATE_HOME XDG_CACHE_HOME=$XDG_CACHE_HOME CLAUDE_CONFIG_DIR=$CLAUDE_CONFIG_DIR DEMO_GH_FIXTURES=$DEMO_GH_FIXTURES PATH=$PATH PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=900x700 <pitwall.test>"
