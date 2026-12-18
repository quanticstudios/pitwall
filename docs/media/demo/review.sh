#!/bin/sh
set -eu
pitwall=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
demo=$(cd "$(dirname "$0")" && pwd)
R=${PWMEDIA_REVIEW:-/tmp/pwmedia-review}
[ -f "$R/daemon.pid" ] && kill "$(cat "$R/daemon.pid")" 2>/dev/null && sleep 1
rm -rf "$R"
mkdir -p "$R/home" "$R/run" "$R/bin" "$R/config" "$R/data" "$R/state" "$R/cache"
chmod 700 "$R/run"
cp "$pitwall" "$R/bin/pitwall"
cp "$demo/claude" "$R/bin/claude"
cp "$demo/codex" "$R/bin/codex"
# Minimal gh stub so "Create pull request" is available in the Review header.
cat >"$R/bin/gh" <<'EOF'
#!/bin/sh
exit 1
EOF
chmod +x "$R/bin/gh"

export HOME="$R/home" XDG_RUNTIME_DIR="$R/run" XDG_CONFIG_HOME="$R/config" XDG_DATA_HOME="$R/data"
export XDG_STATE_HOME="$R/state" XDG_CACHE_HOME="$R/cache" CLAUDE_CONFIG_DIR="$R/home/.claude"
export PATH="$R/bin:/usr/bin:/bin" GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.com
export GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.com
unset PITWALL_SOCKET PITWALL_PANE PITWALL_ATTACH
mkdir -p "$CLAUDE_CONFIG_DIR" "$XDG_CONFIG_HOME/pitwall"
cat >"$XDG_CONFIG_HOME/pitwall/config.toml" <<'EOF'
[dev_proxy]
enabled = false

[notifications]
approval = false
input = false
done = false
failed = false
EOF

repo="$HOME/src/acme-api"
mkdir -p "$repo/src/server" "$repo/src/middleware" "$repo/test"
cd "$repo"
git init -q -b main
git remote add origin https://github.com/acme/api.git
cat >src/server/router.ts <<'EOF'
import { Router } from 'express'

export const router = Router()
EOF
git add -A && git commit -qm "Initial router"
git checkout -qb rate-limit
cat >src/middleware/rateLimit.ts <<'EOF'
type Limits = { perMinute: number }

// A token bucket per API key: perMinute tokens, refilled every second.
export function rateLimit({ perMinute }: Limits) {
  const buckets = new Map<string, { tokens: number; at: number }>()
  const perSecond = perMinute / 60

  return (req, res, next) => {
    const key = req.account?.apiKey ?? req.ip
    const now = Date.now() / 1000
    const b = buckets.get(key) ?? { tokens: perMinute, at: now }
    b.tokens = Math.min(perMinute, b.tokens + (now - b.at) * perSecond)
    b.at = now
    if (b.tokens < 1) {
      res.setHeader('Retry-After', Math.ceil((1 - b.tokens) / perSecond))
      return res.status(429).json({ error: 'rate_limited' })
    }
    b.tokens -= 1
    buckets.set(key, b)
    next()
  }
}
EOF
cat >src/server/router.ts <<'EOF'
import { Router } from 'express'
import { rateLimit } from '../middleware/rateLimit'

export const router = Router()
EOF
git add src/middleware/rateLimit.ts src/server/router.ts && git commit -qm "Add token-bucket rate limiter"
cat >test/rateLimit.test.ts <<'EOF'
import { describe, it, expect } from 'vitest'
import { rateLimit } from '../src/middleware/rateLimit'

describe('rateLimit', () => {
  it('returns 429 once empty', () => { expect(rateLimit).toBeDefined() })
})
EOF

setsid "$R/bin/pitwall" daemon </dev/null >"$R/daemon.log" 2>&1 &
echo $! >"$R/daemon.pid"
i=0
until "$R/bin/pitwall" ls >/dev/null 2>&1; do
	i=$((i + 1))
	[ $i -lt 50 ] || { echo "daemon did not start; see $R/daemon.log" >&2; exit 1; }
	sleep 0.2
done

"$R/bin/pitwall" new -n "Add rate limiting" "$repo" -- env DEMO_STATE=done DEMO_PROMPT="Add rate limiting to the public API" claude >/dev/null
"$R/bin/pitwall" session rename acme
echo "daemon pid $(cat "$R/daemon.pid"); stop it with: kill \$(cat $R/daemon.pid)"
echo "open the window at 1280x780, press Ctrl+Shift+R, comment on lines 5 and 16, and crop x=288..1280 (992x780):"
echo "  cd $repo && agent-ws run pwreview -- env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH HOME=$HOME XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR XDG_CONFIG_HOME=$XDG_CONFIG_HOME XDG_DATA_HOME=$XDG_DATA_HOME XDG_STATE_HOME=$XDG_STATE_HOME XDG_CACHE_HOME=$XDG_CACHE_HOME CLAUDE_CONFIG_DIR=$CLAUDE_CONFIG_DIR PATH=$PATH PITWALL_TEST_MAIN=1 PITWALL_TEST_SIZE=1280x780 <pitwall.test>"
