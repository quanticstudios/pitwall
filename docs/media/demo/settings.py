#!/usr/bin/env python3
"""Seed 30 days of demo errors, timing, plan limits, and cost files for Settings screenshots."""
import datetime
import json
import math
import os
import sys

USAGE = "usage: python3 -I settings.py <root dir>"


def iso(t):
    return t.astimezone(datetime.timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def write_errors(path, now):
    # 131 errors across 30 days: 105 commands, 21 tool calls, 5 API errors;
    # Claude Code 83, Codex 35, Gemini 6, OpenCode 4, pi 3; ~34.6K tokens.
    # Top cause: zsh: command not found (~38 times, 29%).
    day_counts = [
        3, 2, 0, 1, 0, 1, 0, 0, 2, 2,
        2, 3, 3, 4, 9, 7, 8, 8, 14, 6,
        3, 12, 6, 11, 9, 7, 5, 2, 1, 0,
    ]
    # Sum = 131
    assert sum(day_counts) == 131

    # Allocate kinds per day: 105 command, 21 tool, 5 api
    tool_days = {14: 2, 15: 1, 17: 3, 18: 5, 19: 1, 20: 1, 23: 2, 24: 3, 25: 2, 13: 1}  # sum=21
    api_days = {18: 1, 20: 1, 21: 1, 22: 1, 23: 1}  # sum=5
    assert sum(tool_days.values()) == 21
    assert sum(api_days.values()) == 5

    cmd_templates = [
        ("rg -n deliverWebhook src/", "zsh: command not found: rg", 127, 38),
        ("go test ./internal/webhooks/...", "FAIL\tgithub.com/acme/api/internal/webhooks\t0.412s\n--- FAIL: TestRetryBackoff: expected 30s got 0s", 1, 18),
        ("npm run build", "error TS2345: Argument of type 'string' is not assignable to parameter of type 'number'.", 2, 14),
        ("git push origin webhook-retry", "fatal: The current branch webhook-retry has no upstream branch.", 128, 11),
        ("pytest tests/test_billing.py", "FAILED tests/test_billing.py::test_currency_round - AssertionError: 100 != 99", 1, 9),
        ("docker compose up -d", "permission denied while trying to connect to the Docker daemon socket", 1, 8),
        ("eslint src/", "error: 'nextDelay' is assigned a value but never used", 1, 7),
    ]
    assert sum(n for _, _, _, n in cmd_templates) == 105

    tool_templates = [
        ("Edit", "Error: String to replace not found in file.", 11),
        ("Read", "Error: File does not exist.", 6),
        ("Write", "Error: File has not been read yet. Read it first before writing to it.", 4),
    ]
    assert sum(n for _, _, n in tool_templates) == 21

    api_templates = [
        ("API Error: 529 overloaded_error — Overloaded", 3),
        ("API Error: 429 rate_limit_error — Rate limit exceeded", 2),
    ]
    assert sum(n for _, n in api_templates) == 5

    cmds = [t[:3] for t in cmd_templates for _ in range(t[3])]
    tools = [t[:2] for t in tool_templates for _ in range(t[2])]
    apis = [t[0] for t in api_templates for _ in range(t[1])]
    providers = (
        ["claude"] * 83 + ["codex"] * 35 + ["gemini"] * 6 + ["opencode"] * 4 + ["pi"] * 3
    )

    ci = ti = ai = pi = 0
    events = []
    # Target ~34.6K tokens -> ~138,400 runes total -> ~1056 runes per event.
    start_day = now - datetime.timedelta(days=29)
    for d_idx, total in enumerate(day_counts):
        t_cnt = tool_days.get(d_idx, 0)
        a_cnt = api_days.get(d_idx, 0)
        c_cnt = total - t_cnt - a_cnt
        base_t = (start_day + datetime.timedelta(days=d_idx)).replace(hour=10, minute=0, second=0, microsecond=0)
        slot = 0
        for _ in range(c_cnt):
            cmd, out, ex = cmds[ci]
            ci += 1
            events.append({
                "v": 1, "t": iso(base_t + datetime.timedelta(minutes=slot * 17)),
                "pane": f"p{d_idx}", "tab": f"t{d_idx % 9}", "name": "acme-api", "branch": "main",
                "provider": providers[pi], "kind": "command", "tool": "Bash",
                "command": cmd, "output": out, "exit": ex, "size": 1060,
            })
            pi += 1
            slot += 1
        for _ in range(t_cnt):
            tool, out = tools[ti]
            ti += 1
            events.append({
                "v": 1, "t": iso(base_t + datetime.timedelta(minutes=slot * 17)),
                "pane": f"p{d_idx}", "tab": f"t{d_idx % 9}", "name": "acme-api", "branch": "main",
                "provider": providers[pi], "kind": "tool", "tool": tool,
                "output": out, "size": 1040,
            })
            pi += 1
            slot += 1
        for _ in range(a_cnt):
            out = apis[ai]
            ai += 1
            events.append({
                "v": 1, "t": iso(base_t + datetime.timedelta(minutes=slot * 17)),
                "pane": f"p{d_idx}", "tab": f"t{d_idx % 9}", "name": "acme-api", "branch": "main",
                "provider": providers[pi], "kind": "api",
                "output": out, "size": 1080,
            })
            pi += 1
            slot += 1

    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        for ev in events:
            f.write(json.dumps(ev) + "\n")


def write_timing(path, now):
    # 106 turns in 9 tabs over 30 days (~24.8h total turn time, ~23.3h agent time, ~1.5h waiting):
    # Model 32%, Tests 16%, Builds 8%, CI and gh 9%, Other commands 5%, Read/Edit (Files) 18%, Wait 6% (+6% other/lint -> adjust cleanly).
    # Note: timelog uses model, test, build, ci, shell, read, edit, wait.
    day_turns = [
        0, 0, 2, 4, 5, 0, 2, 1, 6, 3,
        3, 4, 2, 4, 3, 5, 4, 2, 4, 5,
        2, 4, 0, 2, 2, 0, 6, 3, 6, 7,
    ]
    # Add 15 more turns across the middle/end to hit 106 turns
    bump = [0, 0, 0, 1, 1, 0, 0, 0, 1, 0, 1, 1, 0, 1, 1, 1, 1, 0, 1, 1, 0, 1, 0, 0, 0, 0, 1, 1, 1, 0]
    day_turns = [a + b for a, b in zip(day_turns, bump)]
    assert sum(day_turns) == 106

    tabs = [
        ("tab-1", "Retry failed webhooks", "webhook-retry", "claude"),
        ("tab-2", "Add rate limiting", "rate-limit", "claude"),
        ("tab-3", "Failed deliveries page", "failed-page", "claude"),
        ("tab-4", "Multi-currency invoices", "currencies", "codex"),
        ("tab-5", "Invoice PDF queue", "invoice-pdf", "claude"),
        ("tab-6", "Checkout race fix", "fix/checkout-race", "codex"),
        ("tab-7", "Billing migrations", "billing-mig", "claude"),
        ("tab-8", "API pagination", "orders-page", "codex"),
        ("tab-9", "Webhook signing", "signing-keys", "claude"),
    ]

    events = []
    start_day = now - datetime.timedelta(days=29)
    idx = 0
    for d_idx, n in enumerate(day_turns):
        base_t = (start_day + datetime.timedelta(days=d_idx)).replace(hour=9, minute=30, second=0, microsecond=0)
        for j in range(n):
            tid, tname, branch, prov = tabs[idx % len(tabs)]
            # Vary turn length around 14m median (840_000 ms), p90 around 23m
            if idx % 8 == 7:
                ms = 1_380_000  # 23m
            elif idx % 5 == 0:
                ms = 600_000    # 10m
            elif idx % 3 == 0:
                ms = 720_000    # 12m
            else:
                ms = 840_000    # 14m
            model_ms = int(ms * 0.32)
            test_ms = int(ms * 0.16)
            build_ms = int(ms * 0.08)
            ci_ms = int(ms * 0.09)
            shell_ms = int(ms * 0.05)
            read_ms = int(ms * 0.12)
            edit_ms = int(ms * 0.12)
            wait_ms = ms - (model_ms + test_ms + build_ms + ci_ms + shell_ms + read_ms + edit_ms)
            end_t = base_t + datetime.timedelta(minutes=25 * (j + 1))
            start_t = end_t - datetime.timedelta(milliseconds=ms)
            ev = {
                "v": 3, "t": iso(end_t), "kind": "turn",
                "pane": f"p-{tid}", "tab": tid, "project": "acme-api",
                "name": tname, "branch": branch, "provider": prov,
                "start": iso(start_t), "end": "completed",
                "ms": ms, "model": model_ms, "wait": wait_ms,
                "waits": {"pending-approval": wait_ms // 2, "awaiting-input": wait_ms - wait_ms // 2},
                "tools": {
                    "test": test_ms, "build": build_ms, "ci": ci_ms,
                    "shell": shell_ms, "read": read_ms, "edit": edit_ms,
                },
                "reply": 300_000,
                "slow": [
                    {"command": "go test ./...", "kind": "test", "ms": test_ms},
                    {"command": "gh pr checks --watch", "kind": "ci", "ms": ci_ms},
                ],
            }
            events.append(ev)
            idx += 1

    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        for ev in events:
            f.write(json.dumps(ev) + "\n")


def write_usage(home, state_dir, now):
    # 1. Claude limits: 5-hour 72% (resets in 1h 23m -> elapsed 3h37m -> hits 100% before reset),
    #    weekly 48% (resets in 3d 9h). Seen 3m ago.
    claude_seen = now - datetime.timedelta(minutes=3)
    claude_limits = {
        "provider": "claude",
        "seen": iso(claude_seen),
        "windows": [
            {"minutes": 300, "used": 72.0, "resets": iso(now + datetime.timedelta(hours=1, minutes=23))},
            {"minutes": 10080, "used": 48.0, "resets": iso(now + datetime.timedelta(days=3, hours=9))},
        ],
    }
    os.makedirs(state_dir, exist_ok=True)
    with open(os.path.join(state_dir, "claude-limits.json"), "w") as f:
        json.dump(claude_limits, f)

    # 2. 30 days of Claude sessions (90 sessions, ~$677.56 total)
    # claude-opus-5-5 price: input $4/M, output $20/M, cache_read $0.20/M, cache_write $5/M
    # Daily dollar profile matching the wavy chart in usage.webp
    claude_daily = [
        24, 5, 4, 15, 22, 10, 6, 36, 12, 5,
        50, 12, 10, 14, 18, 2, 24, 10, 15, 22,
        32, 20, 26, 32, 48, 8, 22, 59, 44, 33,
    ]
    scale = 677.56 / sum(claude_daily)
    claude_dir = os.path.join(home, ".claude", "projects", "-home-demo-src-api")
    os.makedirs(claude_dir, exist_ok=True)
    start_day = now - datetime.timedelta(days=29)
    sid_n = 0
    for d_idx, dollars in enumerate(claude_daily):
        day_dollars = dollars * scale
        day_t = (start_day + datetime.timedelta(days=d_idx)).replace(hour=14, minute=0, second=0, microsecond=0)
        if day_t > now - datetime.timedelta(minutes=5):
            day_t = now - datetime.timedelta(minutes=10)
        # 3 sessions per day = 90 sessions total
        for s_idx in range(3):
            sid_n += 1
            sid = f"demo-claude-{sid_n:03d}"
            part = day_dollars / 3.0
            # Cost = out*20/1e6 + cr*0.20/1e6 + cw*5/1e6
            # Let out carry 25% of cost, cw 35%, cr 40%
            out_tok = int((part * 0.25) / 20.0 * 1_000_000)
            cw_tok = int((part * 0.35) / 5.0 * 1_000_000)
            cr_tok = int((part * 0.40) / 0.20 * 1_000_000)
            rec = {
                "type": "assistant",
                "timestamp": iso(day_t + datetime.timedelta(minutes=s_idx * 5)),
                "requestId": f"req_{sid}",
                "sessionId": sid,
                "message": {
                    "id": f"msg_{sid}",
                    "model": "claude-opus-5-5",
                    "usage": {
                        "input_tokens": 500,
                        "output_tokens": out_tok,
                        "cache_read_input_tokens": cr_tok,
                        "cache_creation_input_tokens": cw_tok,
                    },
                },
            }
            with open(os.path.join(claude_dir, f"{sid}.jsonl"), "w") as f:
                f.write(json.dumps(rec) + "\n")

    # 3. 30 days of Codex sessions (30 sessions, ~$57.68 total)
    # gpt-6.1-sol price: input $2/M, output $10/M, cache_read $0.10/M
    codex_daily = [
        1.5, 0.5, 1.0, 2.0, 3.0, 1.0, 0.8, 3.5, 1.2, 0.9,
        6.5, 1.8, 1.4, 2.0, 1.5, 0.4, 2.2, 1.1, 1.6, 2.4,
        3.0, 1.8, 2.1, 2.5, 3.8, 0.7, 1.9, 3.2, 2.5, 2.0,
    ]
    cscale = 57.68 / sum(codex_daily)
    codex_seen = now - datetime.timedelta(minutes=43)
    resets_5h = int((now + datetime.timedelta(hours=2, minutes=2)).timestamp())
    resets_7d = int((now + datetime.timedelta(days=2, hours=2)).timestamp())
    for d_idx, dollars in enumerate(codex_daily):
        day_dollars = dollars * cscale
        day_dt = (start_day + datetime.timedelta(days=d_idx)).replace(hour=13, minute=0, second=0, microsecond=0)
        if d_idx == 29:
            day_dt = codex_seen
        sub = os.path.join(home, ".codex", "sessions", day_dt.strftime("%Y/%m/%d"))
        os.makedirs(sub, exist_ok=True)
        out_tok = int((day_dollars * 0.40) / 10.0 * 1_000_000)
        inp_uncached = int((day_dollars * 0.30) / 2.0 * 1_000_000)
        cached_tok = int((day_dollars * 0.30) / 0.10 * 1_000_000)
        payload = {
            "type": "token_count",
            "info": {
                "total_token_usage": {
                    "input_tokens": inp_uncached + cached_tok,
                    "cached_input_tokens": cached_tok,
                    "output_tokens": out_tok,
                },
                "last_token_usage": {
                    "input_tokens": inp_uncached + cached_tok,
                    "cached_input_tokens": cached_tok,
                    "output_tokens": out_tok,
                },
                "model_context_window": 1_050_000,
            },
        }
        if d_idx == 29:
            payload["rate_limits"] = {
                "limit_id": "codex",
                "primary": {"used_percent": 34.0, "window_minutes": 300, "resets_at": resets_5h},
                "secondary": {"used_percent": 61.0, "window_minutes": 10080, "resets_at": resets_7d},
            }
        lines = [
            {"timestamp": iso(day_dt), "type": "turn_context", "payload": {"model": "gpt-6.1-sol"}},
            {"timestamp": iso(day_dt), "type": "event_msg", "payload": payload},
        ]
        with open(os.path.join(sub, f"rollout-demo-{d_idx:02d}.jsonl"), "w") as f:
            for line in lines:
                f.write(json.dumps(line) + "\n")


def main():
    if len(sys.argv) != 2:
        sys.exit(USAGE)
    root = sys.argv[1]
    home = os.path.join(root, "home")
    state_dir = os.path.join(root, "state", "pitwall")
    cfg_dir = os.path.join(root, "config", "pitwall")
    os.makedirs(home, exist_ok=True)
    os.makedirs(state_dir, exist_ok=True)
    os.makedirs(cfg_dir, exist_ok=True)

    now = datetime.datetime.now().astimezone().replace(microsecond=0)
    write_errors(os.path.join(state_dir, "errors.jsonl"), now)
    write_timing(os.path.join(state_dir, "timing.jsonl"), now)
    write_usage(home, state_dir, now)

    cfg = """[dev_proxy]
enabled = false

[usage]
limits_in_sidebar = true

[sidebar]
machine_load = "off"

[notifications]
approval = false
input = false
done = false
failed = false
"""
    with open(os.path.join(cfg_dir, "config.toml"), "w") as f:
        f.write(cfg)


if __name__ == "__main__":
    main()
