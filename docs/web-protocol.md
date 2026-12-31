# Web protocol

Spec for [ENG-2693](https://linear.app/quantic/issue/ENG-2693). It is how
aide, and later the phone, talk to pitwall's daemon about
[managed sessions](managed-sessions.md) (chats): JSON over one WebSocket,
with snapshots and the delta stream of aide's ENG-2655 schema. It holds to
the [web protocol constraints](managed-sessions.md#web) of the managed
sessions design, so the socket and the web never disagree.

[`web-protocol.schema.json`](web-protocol.schema.json) is the JSON Schema
for every frame. `internal/web/schema_test.go` checks it against aide's
delta fixtures (`internal/session/testdata/session-deltas/`) and against
every `json` example in this file.
`sdk/ts` generates its TypeScript types from the schema: run `npm run
generate` there after changing it, or CI fails.

Who builds it: ENG-2694 the listener, the token file and the handshake;
ENG-2695 subscriptions, resync and backpressure; ENG-2696 the commands;
ENG-2698 conformance fixtures; ENG-2700 aide's WebSocket transport;
ENG-2708 pull requests.

## Contents

- [Connection](#connection)
- [Frames](#frames)
- [Session list](#list)
- [One session's deltas](#deltas)
- [Resync](#resync)
- [Backpressure](#backpressure)
- [Commands](#commands)
- [Pull requests](#pull-requests)
- [Control](#control)
- [Git](#git)
- [Worktrees, setup and handoff](#worktrees)
- [Workspace files](#workspace-files)
- [Sidebar state](#sidebar-state)
- [Diagnostics and config](#diagnostics)
- [Results and errors](#results)
- [aide's SessionTransport](#transport)
- [Versioning](#versioning)
- [Left open](#open)

<a id="connection"></a>
## Connection

### Discovery and auth

The daemon listens on loopback only: `127.0.0.1`, on a port it picks, never
on another interface. When the listener starts, the daemon writes
`web.json` to pitwall's state folder (`~/.local/state/pitwall/` on Linux
and macOS, `%LOCALAPPDATA%\pitwall` on Windows, see [state.md](state.md))
with mode 0600:

| Key | Value |
| --- | --- |
| `url` | the WebSocket URL, `ws://127.0.0.1:<port>/ws` |
| `token` | 64 hex digits, 32 bytes from `crypto/rand` |
| `pid` | the daemon's process id, so a client can tell a stale file |
| `gitWriteToken` | only after `pitwall web token --grant git.write`: a second token that may also commit, push and open pull requests ([Git](#git)) |
| `fleetActToken` | only after `pitwall web token --grant fleet.act`: a token that may also answer workers, change the queue and respawn workers ([Acting on the fleet](#fleet-act)) |
| `scopeTokens` | an object, only after `pitwall web token --grant <scope>` for a scope other than `git.write` and `fleet.act`: the scope's name and its own 64 hex digits ([Other scopes](#scopes)) |

The token stays the same across daemon restarts. `pitwall web token
--rotate` writes a new one; the daemon checks every `hello` against the
file, so the old token stops working at once, and connections already
open stay. Deleting `web.json` and restarting the daemon makes a new one
too. Only a process that can read the user's files can connect, which is
the same trust the Unix socket has. On Windows the mode bits do nothing,
and the file is as private as `%LOCALAPPDATA%`, which only the user, the
system and administrators can read.

The listener is off until `[web] enabled = true` in `config.toml`, so a
plain install serves nothing new. `[web] port` fixes the port; without it
the system picks a free one each time the daemon starts, and `web.json`
has it. The daemon rereads the setting every 2 seconds, as it does
`[remote]`, so turning it on or off needs no restart.

The HTTP upgrade request is refused with 403 before any frame when:

- `Host` is not `127.0.0.1:<port>` or `localhost:<port>`, which stops DNS
  rebinding.
- `Origin` is set and is not the listener's own origin (`http://127.0.0.1:<port>`
  or `http://localhost:<port>`, for the bundle ENG-2697 serves). Electron's
  main process and Node send no `Origin`. A web page on another site never
  gets as far as the token check.

The token goes in `hello`, not in the URL (URLs land in logs and history)
and not in a header (a browser's `WebSocket` cannot set one). The server
compares it in constant time. `hello` also takes the token of a browser
session for the bundle the daemon serves ([Web client](remote.md#web-client)).

### Handshake

The client's first frame is `hello`:

```json
{"type": "hello", "protocol": 1, "token": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", "client": {"name": "aide", "version": "0.42.0"}, "capabilities": ["sidebarState"]}
```

`client.name` is what [approvals](managed-sessions.md#approvals) record as
the answerer (`web:aide`), and what `daemon.log` names. `client.version` is
for logs only. `hello` also accepts an optional `capabilities` list of
strings; the server ignores a name it does not know. Include
`"allProviders"` to receive and operate on chats for Gemini CLI,
OpenCode, and configured ACP providers. Clients that omit it receive
`claude`, `codex`, and `antigravity` sessions, preserving the server's
previous Antigravity behavior. Session lists use saved provider history
to filter chats without loading transcripts. Opening an older chat fills
in missing history metadata, and reads and streams still check provider
references before sending transcript data. Include `"richChecks"` to get
each check's detail in the session list ([prChecks](#prchecks)).

`"scopeTokens": ["<64 hex>"]` adds the scopes of more tokens to the
connection ([Other scopes](#scopes)).

The server answers with `welcome`:

```json
{"type": "welcome", "protocol": 1, "server": {"name": "pitwall", "version": "0.31.0"}, "deltaVersion": 1, "capabilities": ["subscribeSessions", "unsubscribeSessions", "listSessions", "listProviders", "subscribe", "unsubscribe", "read", "start", "send", "interrupt", "resolveApproval", "resolveInput", "set", "fork", "rewind", "archive", "unarchive", "rename", "pin", "import", "listProjects", "listWorktrees", "checkpoints", "checkpointDiff", "rewindPreview", "setJev", "reviewThreads", "prPrompt", "hostCheck", "richChecks", "gitFiles", "gitDiff", "gitCommits", "gitFileContents", "listRefs", "gitStatus", "prChecks", "refreshPR", "queryWorktree", "listOrphanWorktrees", "worktreeConfig", "setWorktreeConfig", "listTranscripts", "importTranscript", "moveWorkspace", "setInbox", "moveSession", "moveGroup", "markRead", "listSettled", "dismissNotice", "machineLoad"]}
```

`capabilities` lists the command types and optional features this
server accepts, and `git.write`, `fleet.act` and each [other scope](#scopes) the
connection has. A command
whose ticket has not landed (say `fork` before ENG-2691) is left out, and a
client hides what the list lacks. `deltaVersion` is the `version` every
delta carries (aide's `SESSION_DELTA_VERSION`).

A client using the current schema can send `"extendedChatFrames": true` in
`hello`. This enables `readOnly`, `permission-approval`, `mcp-elicitation`,
GIFs, documents and uploaded attachments in snapshots and deltas. For
v0.5.0 clients the server sends `default` for `readOnly` and `unknown` for
the two approval types, and omits the newer attachment kinds. The chat
keeps its permission policy and attachments.

Anything else ends the connection with a WebSocket close code and a reason
a person can read:

| Code | When | Reason, for example |
| --- | --- | --- |
| 4000 | the first frame is not a `hello`, or not JSON | `expected hello` |
| 4001 | the token is wrong or missing | `bad token: read web.json again` |
| 4002 | the server does not speak `protocol` | `pitwall speaks protocol 1, client sent 2: update aide or pitwall` |
| 4003 | no `hello` within 10 s | `no hello within 10s` |
| 1009 | a frame over 16 MiB | `frame over 16 MiB` |
| 1001 | the daemon exits | `daemon exiting` |

A client that gets 4002 does not retry with the same version. A client
that gets 1001 or loses the connection reconnects with backoff and
[resyncs](#resync).

<a id="local-socket"></a>
### The local socket

The daemon's own Unix socket, `$PITWALL_SOCKET` in every pane, speaks this
protocol too, as JSON lines, on Linux, macOS and Windows. The daemon peeks at
the first byte of each connection without consuming it for gob clients: `{`
starts a JSON client, and anything else is one of pitwall's own clients, as
before.

- Each frame is one JSON object on one line, ended by `\n`, both ways.
  The server never puts a line break inside a frame. Blank lines are
  skipped. A line over 16 MiB ends the connection with 1009.
- `hello` needs no `token`, and one sent is ignored. Whoever can open the
  socket is trusted, as pitwall's own commands are: the socket's folder
  belongs to the user with mode 0700, and the daemon refuses a folder that
  other users can open.
- The first byte must come within 10 s, and `hello` within 10 s after it.
- Where WebSocket sends a close frame, the socket sends a `close` line
  with the same code and reason, then closes:

```json
{"type": "close", "code": 4002, "reason": "pitwall speaks protocol 1, client sent 2: update aide or pitwall"}
```

- The socket serves [control](#control), [fleet](#fleet),
  [usage](#readusage) and the [diagnostics](#diagnostics). `welcome` lists the commands it accepts.
  Neither TCP listener serves the control commands, except `hostCheck` and,
  with [`fleet.act`](#fleet-act), `queueList` and `queueDrop`.
- A daemon from before the JSON socket closes the connection on the first
  line, so a client that reads EOF right after its `hello` has an older
  pitwall.

A minimal session, with `socat`:

```sh
printf '%s\n' '{"type":"hello","protocol":1,"client":{"name":"script"}}' |
  socat - UNIX-CONNECT:"$PITWALL_SOCKET"
```

To reach another machine's daemon, forward its socket to a socket in a
folder only you can open, never to a TCP port, which any local user could
connect to. `pitwall remote-start` on that machine prints the socket's
path there as the last field of its line:

```sh
mkdir -m 700 -p ~/.pitwall-hosts
ssh -fN -L ~/.pitwall-hosts/box.sock:/run/user/1000/pitwall/pitwall.sock box
```

OpenSSH creates the local socket with mode 0600 (`StreamLocalBindMask`
0177).

<a id="frames"></a>
## Frames

- One WebSocket text frame holds one JSON object. Every object has `type`.
- The client sends `hello` and then [commands](#commands). Every command
  has an `id`, a string the client picks and does not reuse on that
  connection. The server answers each command with exactly one `result`
  that carries the same `id`.
- The server sends `welcome`, `result`, `error`, and the pushed messages
  `sessions`, `sessionsChanged`, `deltas`, `removed`, `tabs` and `event`.
- The server handles one connection's commands in the order they arrive,
  but results can come back in another order, since commands to different
  chats run on different chat loops. Pushed messages for one chat keep
  their order.
- Both sides ignore keys they do not know. A client ignores a server
  message `type` it does not know.

<a id="list"></a>
## Session list

The list is the live chats, each a `model.Chat` as JSON. Its keys are the
Go fields in camelCase; ENG-2684 gives `model.Chat` these JSON tags.

| Key | Meaning |
| --- | --- |
| `id` | the chat id, a UUID; the `sessionId` of its snapshot and deltas |
| `workspaceId` | the tab it owns |
| `provider` | `claude`, `codex`, or `antigravity`, or any id from `listProviders` when `hello.capabilities` includes `"allProviders"` |
| `model`, `effort` | `""` for the provider's default |
| `mode` | the permission mode: `default`, `acceptEdits`, `plan`, `bypassPermissions` |
| `title` | the tab's title: the first prompt until someone [renames](#rename) the chat or its tab |
| `pinned` | `true` when the chat is [pinned](#rename) in aide's task history; left out otherwise |
| `state` | aide's `sessionState`: `connecting`, `ready`, `running`, `waiting`, `stopped`, `error` |
| `pending` | approvals and input requests waiting |
| `recentPrompt` | optional first-prompt excerpt, at most 500 Unicode code points; also available after restart or archive |
| `queued` | messages waiting for the running turn to end |
| `turns` | turns so far |
| `seq` | the seq of the chat's latest delta |
| `updatedAt` | RFC 3339 |
| `pr` | the [pull request](#pull-requests) of the tab's branch; left out when it has none |

`subscribeSessions` gets the whole list at once, then changes:

```json
{"type": "subscribeSessions", "id": "1"}
```

```json
{"type": "result", "id": "1", "ok": true}
```

```json
{"type": "sessions", "chats": [{"id": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "workspaceId": "a1b2c3d4e5f60718", "provider": "claude", "model": "", "effort": "", "mode": "default", "title": "Fix the flaky resize test", "state": "running", "pending": 0, "queued": 1, "turns": 3, "seq": 412, "updatedAt": "2026-10-30T09:12:44.123Z"}]}
```

```json
{"type": "sessionsChanged", "changed": [{"id": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "workspaceId": "a1b2c3d4e5f60718", "provider": "claude", "model": "", "effort": "", "mode": "default", "title": "Fix the flaky resize test", "state": "waiting", "pending": 1, "queued": 1, "turns": 3, "seq": 415, "updatedAt": "2026-10-30T09:12:51.002Z"}], "removed": []}
```

`changed` holds whole entries, added or updated. `removed` holds the ids
of chats that were archived or deleted. The server sends `sessionsChanged`
when a field of `model.Chat` changes, which never happens per streamed
token ([placement](managed-sessions.md#placement)). `unsubscribeSessions`
stops them:

```json
{"type": "unsubscribeSessions", "id": "19"}
```

`listSessions` is the one-shot form, and the only way to see archived
chats. An archived chat's entry comes from its `config.json` alone: the
title and time it had when it was archived or [imported](#import), state
`ready`, and 0 for the counts.

```json
{"type": "listSessions", "id": "2", "archived": true}
```

```json
{"type": "result", "id": "2", "ok": true, "data": {"chats": []}}
```

<a id="deltas"></a>
## One session's deltas

A chat's contents are a snapshot and the deltas after it, in aide's shapes
([Delta](managed-sessions.md#events), aide's
`fixtures/session-deltas/README.md`). The web carries them as `ChatDeltas`
does on the socket:

```json
{"type": "subscribe", "id": "3", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "after": 0}
```

```json
{"type": "result", "id": "3", "ok": true}
```

```json
{"type": "deltas", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "seq": 412, "snapshot": {"sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "paneId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "workspaceId": "a1b2c3d4e5f60718", "provider": "claude", "content": [], "turns": [], "pendingApprovals": [], "pendingUserInputs": [], "planApproval": null, "sessionState": "running", "running": true, "detail": null, "lastCompletedAt": null, "lastError": null, "lastErrorAt": null, "model": null, "effort": null, "serviceTier": null, "permissionMode": "default", "interactionMode": "build", "selectionNotice": null, "runtimeGeneration": 1, "revision": 230, "updatedAt": "2026-10-30T09:12:44.123Z"}, "deltas": []}
```

```json
{"type": "deltas", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "deltas": [{"version": 1, "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "seq": 413, "revision": 231, "updatedAt": "2026-10-30T09:12:45.001Z", "type": "item.text.append", "itemId": "msg_01", "text": "Reading the test", "itemUpdatedAt": "2026-10-30T09:12:45.001Z"}]}
```

- With `snapshot`, `seq` is the snapshot's seq: the client replaces what it
  holds with `{seq, snapshot}`, then applies `deltas`.
- Without `snapshot`, `deltas` starts at the seq after the client's last
  one. The client applies them with aide's `applyDelta`.
- `deltas` can itself hold a `snapshot` delta (a rewind writes one), which
  replaces everything as aide's README says.
- The server sends `deltas` as the chat loop numbers them, already
  coalesced ([Delta](managed-sessions.md#events)), so `seq` steps by one.
- A tool call's optional `images` holds image attachments returned by the tool.

`unsubscribe` stops them:

```json
{"type": "unsubscribe", "id": "20", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

Subscribing to a chat already subscribed on that
connection is a [resync](#resync), not a second stream.

A `sessionId` that names no chat but a pane running Claude Code, Codex or
Antigravity subscribes to that pane's chat, the one the desktop window
shows. Its text passes through the daemon's secret redaction on the way
out, snapshot and deltas alike. The daemon reads the pane's transcript
again when its hooks, its screen or a file in the transcript's folder
change, and pushes what changed. When the pane starts a new session, as
after `/clear`, the next push is a `deltas` frame with no deltas and a
later `seq`; the server answers it as a gap, with a snapshot.

When a subscribed chat is archived or deleted, the server sends `removed`
and the subscription ends. This is aide's `removed` event:

```json
{"type": "removed", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

`read` is the one-shot form. It takes the same `after` and answers with
the same payload in `data`. On an archived chat it returns the saved
snapshot.

```json
{"type": "read", "id": "4", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "after": 415}
```

```json
{"type": "result", "id": "4", "ok": true, "data": {"seq": 415, "deltas": []}}
```

<a id="resync"></a>
## Resync

The client sends its last seq as `after` in `subscribe`. The chat loop
keeps the last 1,024 deltas of each chat in memory:

| `after` | The server sends |
| --- | --- |
| 0 | a snapshot |
| the latest seq | nothing until the next delta |
| within the last 1,024 | the deltas after it |
| older, or above the latest | a snapshot |

The log on disk is never read for resync. A client resyncs when:

- it reconnects: `subscribe` with the seq it held;
- aide's `applyDelta` throws `SessionDeltaResyncError` (`seq-gap`, `item`,
  `session`, `no-base`): `subscribe` with `after: 0`;
- a delta's `version` is not `welcome.deltaVersion`: the client cannot read
  this server, and says so instead of looping.

The session list has no seq. After a reconnect, `subscribeSessions` gets
the whole list again.

<a id="backpressure"></a>
## Backpressure

Each connection has one outgoing queue. When it passes 256 messages or
4 MiB:

1. The server drops every queued `deltas`, `sessions` and
   `sessionsChanged` message.
2. For each chat the connection subscribes to, it queues one `deltas`
   with a fresh snapshot, and for the list subscription one `sessions`.
   It builds each when the writer reaches it, so a slow client holds at
   most one snapshot per chat.
3. Deltas numbered after that snapshot follow as usual.

`result`, `error` and `removed` messages are kept while the connection is
open. At 64 queued frames or 8 MiB the server stops reading commands
until fewer than half are left. Before queuing a reply it also waits for
space for that reply, so the next result cannot push the queue past the
limit. Asynchronous chat removals cannot wait on the daemon; if one
cannot fit, the connection closes with 1008 and the client resyncs.

On the [local socket](#local-socket) a single result over 4 MiB is sent
as `tooLarge` instead. If the request ID makes even that error result
exceed 4 MiB, the connection closes with 1009. WebSocket keeps its large
chat replies: one reply may exceed 8 MiB when no other result, error or
removal is queued. Further replies wait for it to leave the queue.
The server does not merge deltas per client; that
would break the rule that `seq` steps by one.

A client whose writes block for 30 s is closed with 1008 (`client too
slow`), and resyncs on reconnect.

<a id="commands"></a>
## Commands

Every command maps to the chat-loop operation of the
[socket message](managed-sessions.md#socket) named in the table, with the
same checks and the same [result codes](#results). `sessionId` is a chat
id; the socket's other ways to name a chat (id prefix, `#N`) are for the
CLI only.

| Command | Socket message | Data on success |
| --- | --- | --- |
| `subscribeSessions`, `unsubscribeSessions` | `Hello` at `ChatLevel` and `State` | none |
| `listSessions` | `ChatList` | `chats` |
| `listProviders` | `ChatProviders` | `providers` |
| `subscribe`, `unsubscribe` | `ChatSubscribe`, `ChatUnsubscribe` | none |
| `read` | `ChatRead` | `seq`, `snapshot`, `deltas` |
| `start` | `ChatNew` | `sessionId`, `workspaceId` |
| `send` | `ChatSend` | `turnId` when it started a turn |
| `interrupt` | `ChatInterrupt` | none |
| `updateQueue` | `ChatQueue` | `turnId` if steering starts a turn |
| `resolveApproval` | `ChatApprove` | none |
| `resolveInput` | `ChatAnswer` | none |
| `answerRequest`, with `agent.requests` | none: answers an [agent request](#agent-requests) | none |
| `set` | `ChatSet` | none |
| `fork` | `ChatFork` | `sessionId`, `workspaceId` of the new chat |
| `rewind` | `ChatRewind` | none |
| `archive` | `ChatArchive` | none |
| `unarchive` | `ChatUnarchive` | `workspaceId` |
| `rename` | `ChatRename` | none |
| `pin` | `ChatPin` | none |
| `import` | none: it writes an archived chat's folder | `imported` |
| `listProjects` | the daemon's `State` | `projects` |
| `listWorktrees` | `gitstat.ListWorktrees` | `worktrees` |
| `setJev` | none: deprecated, stores nothing | none |
| `checkpoints` | the chat's turns and `gitstat.Checkpoints` | `checkpoints` |
| `checkpointDiff` | `gitstat.CheckpointDiff` | `patch`, `files` |
| `rewindPreview` | `gitstat.CheckpointDiff`, twice | `patch`, `files`, `turnPatch`, `turnFiles` |
| `gitFiles`, `gitDiff`, `gitCommits`, `gitFileContents` | [Git reads](#git-reads) | A data object named for the command |
| `readUsage` | `internal/flow`, as Settings, Usage reads it | `usage` |
| `reviewThreads` | the window's Send review comments, without the send | `threads`, `changeRequests` |
| `prPrompt` | Send failures or Send review comments, without the send | `text` |
| `mergePR` | the merge dialog's `gh pr merge`; with `deleteBranch`, a push with a lease that deletes the branch | none; with `deleteBranch`, `merged`, `alreadyMerged`, and one of `branchDeleted`, `branchKept`, `branchUnknown` |
| `approveWorkflows` | `gh api` on the head's runs that wait for approval | `approved` |
| `findInChat`, `searchChats` | the window's chat find (`session.Find`), over the text `read` serves | `hits`, `results`, `truncated` |
| `queryWorktree` | `gitstat.ReadTreeState` on the chat's worktree | `worktree` |
| `listOrphanWorktrees` | `gitstat.Orphans`, without the prune | `orphans`, `issues` |
| `removeWorktree` | none: moves the worktree into `.worktrees/.trash` (Linux, `git.write`) | `confirm`, then `removal` |
| `deleteChat`, with `git.write` | the chat's archive, through `eventlog.Trash` | `confirm` for a preview; none once confirmed |
| `worktreeSetup` | none: answers `unsupported` | none |
| `cancelWorktreeSetup` | none: answers `unsupported` | none |
| `worktreeConfig` | `config.LoadWorktrees` | `worktreeConfig` |
| `setWorktreeConfig` | none: edits `.pitwall/worktree.toml` | `worktreeConfig` |
| `listTranscripts` | none: reads the providers' transcript folders | `transcripts` |
| `importTranscript` | the provider's transcript reader, then `import` | `sessionId`, `imported` |
| `exportHandoff` | `gitstat.ExportHandoff` on the chat's trusted repo; with `git.write`, on Linux | `handoff` |
| `applyHandoff` | none: answers `unsupported` | none |
| `moveWorkspace` | none: the chat restarts in `dir` | none |
| `hostCheck` | provider PATH and sign-in check (`provider` only over WebSocket) | `problems` |
| `listRefs`, `gitStatus`, `prChecks`, `refreshPR`; with `git.write`, `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush`, `gitPull`, `gitInit`, `createPR`, `editPR` | `internal/gitstat` and `gh`, see [Git](#git) | `refs`, `gitStatus`, `prChecks`, `head`, `url` |
| `fsListDir`, `fsReadFile`, `fsSearchContent`, `listIgnoredFiles`; with `git.write`, `fsWriteFile` (Linux only) | `internal/workfs` in the chat's trusted repo top, see [Workspace files](#workspace-files) | `entries`, `text`, `matches`, `truncated`, `truncatedBy`, `skipped`, `untrackedSearched`, `ignoredFiles` |
| `gitClone`, with `git.write`, on Linux | `internal/clone`, see [gitClone](#gitclone) | `path` |
| `readWorkerQuestion`, `answerWorker`, `queueList`, `queueStart`, `queueMove`, `queueDrop`, `respawnAs`, all with `fleet.act` | the window's crew answers, Queued rows and Respawn as, see [Acting on the fleet](#fleet-act) | `workerQuestion`, `session`, `tasks` |
| `setInbox` | live tab inbox and idle-settle preferences | none |
| `moveSession` | `MoveSession` | none |
| `moveGroup` | `MoveGroup` | none |
| `markRead` | `SeePane` for the supplied chat activity | none |
| `listSettled` | settled live chats ordered by settle time | `chats`, optional `nextCursor` |
| `dismissNotice` | `DismissNotice` for the supplied notice key | none |
| `machineLoad` | the daemon's latest host sample | `load` |
| `doctor`, `errlog`, `timelog`, `keepAwake`, `getConfig`, `validateConfig` | `pitwall doctor`, `errors.jsonl`, `timing.jsonl`, `[agents] keep_awake`, `config.toml`; see [Diagnostics and config](#diagnostics) | `checks`, `failed`, `errors`, `timing`, `truncated`, `keepAwake`, `config`, `path`, `configCheck` |

### start

```json
{"type": "start", "id": "5", "dir": "/home/me/src/pitwall", "provider": "claude", "model": "claude-opus-5-5", "effort": "high", "permissionMode": "acceptEdits", "worktree": "fix-resize", "base": "main", "name": "resize", "prompt": "Fix the flaky resize test", "attachments": [{"kind": "workspace-file", "id": "att-1", "path": "internal/pane/pane_test.go"}]}
```

```json
{"type": "result", "id": "5", "ok": true, "data": {"sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "workspaceId": "a1b2c3d4e5f60718"}}
```

`dir` and `provider` are required. `provider` is any provider id from
`listProviders` (`claude`, `codex`, or `antigravity` by default). For other
providers, include `"allProviders"` in `hello.capabilities`. `dir` is the folder, or the repo a
worktree is made from. `worktree`, `base` and `branch` are as
`model.Task`. `fetchBase: true`, with `worktree` and no `branch`, first
fetches `base` (a branch, or origin's default branch when left out) from
origin and makes the worktree from `origin/<base>` as origin has it now;
it touches no local branch and never prompts for a password. `pr` makes
the worktree from that pull request of origin, which must be on GitHub,
on a branch `pr-<number>`, with the worktree named `pr-<number>` unless
`worktree` names it; it takes no `branch`, `base` or `fetchBase`. A
combination that cannot mean anything answers `invalid`, and a fetch
that fails, or takes more than 2 minutes, answers `conflict`. Neither
fetch prompts for a password or updates a branch `remote.origin.fetch`
maps it to. `name` is the tab's name. The daemon picks the chat id and
puts the tab in the pitwall session the user used last.
When a permission check refuses the start, Pitwall removes the new worktree
if Git can remove it safely. If the worktree has changes, the response names
the path and the cleanup error. Branches supplied with `branch` are preserved.
If the provider fails to launch after the chat is created, the error result
includes `data.sessionId` so the client can show the chat and its error.

`profile` names a `[profiles.<name>]` account in the daemon's
`config.toml`, as `pitwall new --profile` does: the chat's provider gets
that profile's `CLAUDE_CONFIG_DIR` and `CODEX_HOME`, and the tab shows its
mark. A `fork` runs under the folders its chat saved, even after
`config.toml` points the profile elsewhere or drops it, or an archive
closes the chat's tab; a chat with no folders whose profile config lacks
does not fork. The chat keeps the folders it
started with through a daemon restart and an `unarchive`, even after
`config.toml` changes, so it never resumes under the default account. A
chat saved before pitwall kept those folders takes its tab's profile as
`config.toml` has it now, on a restart or an unarchive alike, and keeps
those folders in its own config. If config does not have that profile,
the chat keeps its name and does not start, in the chat, the terminal
view, a side question or a suggestion, and says which profile to add
back; the next start after it is back runs under it, with no restart. A
chat saved with neither a profile nor its folders comes from a pitwall
whose chat tabs had no profile, so it ran under the default account; it
resumes under its tab's profile, which for an unarchived chat is that
default account. A
name config does not have
answers `invalid`. The command takes only the name: a client cannot set
an account's folders, a provider's binary, its arguments or its
environment over this protocol. People edit those in `config.toml` on the
machine.

```json
{"type": "start", "id": "5b", "dir": "/home/me/src/pitwall", "provider": "codex", "profile": "work"}
```

`attachments` (here and in `send`) are aide's `ManagedSessionAttachment`:
an `image` with base64 `data`, a `document` (`application/pdf` or
`text/plain`) with base64 `data`, an `uploaded` reference carrying an
`uploadId` from `POST /_pitwall/upload`, a `workspace-file` with a `path`
under `dir`, or `pasted-text` with a `name` and `text`. They show on the
`user-prompt` item and on a queued message. The provider gets each image
as an image (Claude's stream-json `image` block, Codex's `image` or
`localImage` input), each document as a Claude `document` block or Codex
extracted text (plain text inlined; PDF text extracted via optional
`pdftotext` on PATH, returning `unsupported` when `pdftotext` is missing)
with its saved path, and pasted text and workspace files quoted
after the prompt as aide's context preparation quotes them; a workspace
file that is a PNG, JPEG, WebP or GIF goes as an image. The server reads
workspace files when the turn starts.

It refuses, with `invalid`: more than 20 attachments, two with one `id`,
an image that is not the PNG, JPEG, WebP or GIF its `mimeType` says, an
image over 10 MiB, a document that is not a valid `application/pdf` or
UTF-8 `text/plain` or is over 20 MiB, an `uploaded` attachment whose
`uploadId` is invalid or missing, combined media attachments (`image`,
`document`, `uploaded`, and image `workspace-file`) over 25 MiB in all,
inline quoted pasted text over 256 KiB or token-folded pasted text over
8 MiB in all, a workspace file that is a link, outside `dir`, over 256 KiB
or neither UTF-8 text nor a PNG, JPEG, WebP or GIF image, and inline
quoted pasted text and workspace files over 1 MiB in all.

`skill` (here and in `send`) is a provider skill aide resolved for the
message: `provider`, aide's `id`, `name` (the native name) and, for
Codex, the skill's `path`. Claude gets `/name` on a line ahead of the
text, unless the text starts with it. Codex gets a `skill` input item for
`path` ahead of the text, and cannot steer with one, so the send queues.
The fake providers answer `Handled with <provider> skill <id>: <text>`.
It refuses, with `invalid`, a skill with no `id` or `name`, and one whose
`provider` is not the chat's, or the provider a held switch (`set`) moves
the chat to. A skill for a held switch's provider queues for that switch
instead of steering the running turn. A queued message keeps its skill.

```json
{"type": "send", "id": "5a", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "text": "prepare the release", "skill": {"provider": "codex", "id": "codex:skill:eafb4a4ea8096486", "name": "release", "path": "/home/me/.codex/skills/release/SKILL.md"}}
```

### send

```json
{"type": "send", "id": "6", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "text": "Also check the Windows path"}
```

```json
{"type": "result", "id": "6", "ok": true, "data": {"turnId": "turn-4"}}
```

Steer and queue are ways to send, not commands of their own, as in aide.
`how` omitted starts a turn when the chat is idle and queues behind the
running turn otherwise. `how: "steer"` steers the running turn, and is
queued instead (with a `message` saying so) when the provider cannot.
`how: "now"` steers too, and when the provider cannot steer, interrupts the
running turn and sends the message first, alone.
`how: "queue"` always queues. A queued send has no `turnId`.
Pitwall answers `ok` for a queued message once it is on disk. When it cannot
write the chat, on a full disk for example, it answers `busy` with the reason
and queues nothing, so the client keeps the text and can send it again.

```json
{"type": "send", "id": "7", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "text": "Stop editing the fixtures", "how": "steer"}
```

```json
{"type": "result", "id": "7", "ok": true, "message": "Claude cannot steer yet; queued for the next turn"}
```

### updateQueue

Queue actions run atomically on the chat loop. `messageId` identifies a
`queuedInputs` entry. `edit` updates `text` and optional `attachments` (at
least one of nonblank `text` or non-empty `attachments` must remain); `move` needs a zero-based
`index` within the current queue; `remove` drops the entry. Unknown message
ids and invalid indices answer
`invalid` without changing the queue. `steer` promotes the message to the
running turn, or sends it when idle; a provider that cannot steer queues it.
`now` steers or interrupts-then-sends first when the provider cannot steer.
`separate` marks a queued entry `alone: true` so it runs as its own turn
instead of joining with adjacent queued messages; `together` clears `alone`.
`resume` needs no message id and releases a queue paused by interrupt.

```json
{"type":"updateQueue","id":"queue-edit","sessionId":"c1","action":"edit","messageId":"m1","text":"revised prompt"}
```

```json
{"type":"updateQueue","id":"queue-move","sessionId":"c1","action":"move","messageId":"m1","index":0}
```

```json
{"type":"updateQueue","id":"queue-remove","sessionId":"c1","action":"remove","messageId":"m1"}
```

```json
{"type":"updateQueue","id":"queue-steer","sessionId":"c1","action":"steer","messageId":"m1"}
```

```json
{"type":"updateQueue","id":"queue-resume","sessionId":"c1","action":"resume"}
```

The snapshot carries `queuedInputs` in queue order, with `id`, `text`,
`createdAt`, `attachments`, `recipients`, and optional `error` and `alone`,
plus `queuePaused`, `queueReason`, `queueTurn`, `commands`, and `managed`.
Attachments support up to 20 entries per message: `image` (`image/png`,
`image/jpeg`, `image/webp`, `image/gif`, up to 10 MiB each), `document`
(`application/pdf`, `text/plain`, up to 20 MiB each), `workspace-file`,
`pasted-text`, and `uploaded` (referencing an `uploadId`). Inline and uploaded
media attachments count together toward the 25 MiB combined limit.
Changes use `session.patch`, including an empty array when the last message
leaves.
A change pitwall cannot write to disk answers `busy` with the reason, and the
queue stays as it was, in the snapshot and on disk.
When the write reached the file but the disk did not confirm it, the change
counts, because a restart loads it, and the chat says it is not saved.
The chat gets a `system` item that says it is not saved, also when a turn
runs while the disk is full. Pitwall tries again every 2 seconds and adds
another `system` item once the chat is saved. Queued messages wait until then.
The config remains the durable queue; loading an older config-only queue
publishes it into the snapshot before a read.

### uploadAttachments

When `welcome.capabilities` includes `uploadAttachments`, the WebSocket's
HTTP listener also serves `POST /_pitwall/upload?sessionId=<id>&name=<name>`.
Send the file as the request body and use the returned `uploadId` in an
`uploaded` attachment for that chat's tab. The response also includes
`kind`, `name`, `mimeType` and `sizeBytes`.

On loopback, send the WebSocket's token as `Authorization: Bearer <token>`.
The paired phone listener accepts a paired-device bearer token or the
full client's bootstrap bearer token with its matching session cookie.
Browser requests must be same-origin.

Uploads are capped at 20 MiB per request, with a 10 MiB limit for images.
Each tab can store up to 64 MiB or 256 distinct uploads for 24 hours.
Repeated uploads of the same bytes reuse the ID and expiration. Bodies over
20 MiB and uploads that exceed the tab quota return HTTP 413. When four
uploads are in flight across the web listeners, the next request returns
HTTP 429.

### limitResume

```json
{"type": "limitResume", "id": "11i", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "action": "snooze", "snoozeSeconds": 300}
```

A rejected provider limit sets `usageLimit` on the snapshot with `provider`,
`limitId`, a display `label`, `resetsAt` as an ISO timestamp or null, and
optional `continuesAt` when an auto-resume is scheduled.
A `limit` delta carries this object in `limit`, or null to clear it.
It survives the failed turn and clears on the next `turn.started`.
Non-rejected quota observations do not replace it.

Controls per-chat post-usage-limit auto-resume. `schedule` arms a continue
at a future `at` timestamp or, when omitted, uses the reset time plus the
daemon's resume delay. `snooze` adds `snoozeSeconds` (required, 1 to 604800)
to a pending resume. `cancel` drops a pending resume.

`schedule` and `snooze` return `conflict` when `resume_after_limit` is off or
the chat has no active usage limit. `snooze` also requires a pending
resume. A past `at` or out-of-range `snoozeSeconds` returns `invalid`.
Scheduling and snoozing return `data.continuesAt` and publish it on
`snapshot.usageLimit` via a `limit` delta. Pitwall clears the scheduled time
when it reloads a managed chat after a daemon restart.

A pane chat's snapshot also carries `live`: items its agent's terminal
shows before the transcript has them, drawn after `content`. They are the
prompt the chat sent, the reply as it streams, and Antigravity's thought
and running command. A `live` delta carries the whole list each time it
changes, and an empty one once the transcript's own items replace it. A
client that does not draw them can ignore both.

For tests with `PITWALL_FAKE_PROVIDERS=1`, `start` may carry
`fakeStartFailure: "missing-cli"` to fail that start with a missing-executable
message. Any other nonempty value requests a generic start failure. Real
providers ignore it. It is never persisted or applied to another chat.

### interrupt

```json
{"type": "interrupt", "id": "8", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

The turn ends `interrupted` and the queue is held until the next `send`
([lifecycle](managed-sessions.md#lifecycle)). With no turn running the
result is still `ok`: nothing runs, which is what the client asked for.

### forceStop, resume and stopBackgroundTask

```json
{"type": "forceStop", "id": "8b", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "resume", "id": "8c", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "stopBackgroundTask", "id": "8d", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "taskId": "toolu_01"}
```

`forceStop` closes and kills the chat's provider process without archiving
the chat, holds the queue, interrupts any running turn, and clears open
approvals and input prompts. `resume` restarts a stopped provider when a
held queue is waiting and drains it, or sends a continue turn on a stopped
or idle chat; it answers `conflict` if a turn is already running.
`stopBackgroundTask` stops a running background shell or subagent call
(`taskId` accepts a tool call id or provider task id and may be omitted
when only one is running). Provider support: supported on Claude
(`stop_task`, waiting for Claude's `control_response` before updating the
snapshot); returns `unsupported` on Codex and ACP.

### resolveApproval and resolveInput

```json
{"type": "resolveApproval", "id": "9", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "requestId": "toolu_01", "decision": "deny", "reason": "Not on main"}
```

```json
{"type": "resolveInput", "id": "10", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "requestId": "question-1", "answers": {"branch": ["main"]}}
```

`decision` is `allow`, `allow-session`, `allow-always`, `deny`, or `cancel`.
Support for `allow-always` and `cancel` in managed chats depends on the provider.

| Provider | `allow-always` | `cancel` |
| --- | --- | --- |
| Claude | Applies `addRules` suggestions scoped to the project's `localSettings`. | Denies and interrupts a tool request's turn, or cancels an MCP elicitation. |
| Codex | `unsupported` | Denies and interrupts the turn, including `permission-approval`, or cancels an MCP elicitation. |
| ACP | `unsupported` | `unsupported` |
| OpenCode | `unsupported` | `unsupported` |

An unsupported answer leaves the approval open. Terminal-backed prompts
expose the answers available in the provider's UI. `allow-session` returns
`unsupported` if a prompt has `noSession`.

A pending approval may carry `options`, every choice its prompt offers in
order: `{"id": "3", "label": "Yes, and always allow access to 'example.com' (Persist to settings.json)", "kind": "allow-always"}`.
`kind` is `allow` or `deny`, with `-session` or `-always` when the choice
outlasts this call. Terminal-backed Antigravity, Claude and Codex prompts
list them, with the option's number as `id`; ACP lists its `optionId`s.
Send `optionId` with `resolveApproval` to pick one; it wins over
`decision`, so send the option's `allow` or `deny` there for older
daemons. An `optionId` the approval no longer offers returns `invalid`
(managed chats) or an error (terminal prompts that moved on). Clients
that ignore `options` answer with `decision` as before.

Allowing a `plan-approval` (surfaced on Claude via
`ExitPlanMode` and on Codex when a `plan` item completes) leaves `plan`
mode and restores the permission mode active before entering it (`default`
if the chat started in `plan` mode). Pending approvals may carry
`fullAccessOverride`, `appName` (for `mcp-elicitation` or
`permission-approval`), and `pushHooks`; parent chat snapshots surface
pending approvals from child worker chats in `childApprovals`.
`resolveApproval` accepts `content`, a JSON object of MCP form values, with
`allow` on a Claude or Codex `mcp-elicitation`. The approval's tool input
carries the provider's requested schema when available. ACP form responses
use `resolveInput`. Sending `content` to a terminal-backed chat returns
`unsupported`.

In managed Claude chats, Pitwall's `PreToolUse` callback blocks recognized
recursive `rm` commands targeting root, home or a parent directory, including
with `bypassPermissions`. This check matches command text. Codex-managed
chats lack an app-server callback for a command that the provider auto-approves.
Pitwall's installed guard hook still applies when enabled with
`PITWALL_GUARD=1`. `fullAccessOverride` describes provider approval requests.
`answers` maps a question id to the chosen labels or
typed text, always as a list. A non-empty `attachments` array returns
`unsupported` on Claude, Codex, ACP and OpenCode, whose input protocols
accept text answers. The prompt stays pending. Each
`pendingUserInputs` entry may carry `dismissible`, and each question may
carry `allowCustomAnswer` and `initialAnswer`. The first answer from any
client wins; a later one gets `conflict`
([who answers approvals](managed-sessions.md#approvals)).

```json
{"type": "result", "id": "9", "ok": false, "code": "conflict", "message": "toolu_01 was answered from cli"}
```

<a id="agent-requests"></a>
### answerRequest

A managed chat's agent can ask the person for a secret, a link, a handoff
to another agent, or feedback: it runs
[`pitwall request`](chat.md#what-an-agent-can-ask-you-for), which waits.
The chat's snapshot then has the card in `agentRequests`, set and unset by
`session.patch`, and a running turn shows as `awaiting-input`:

```json
{"type": "deltas", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "deltas": [{"version": 1, "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "seq": 42, "revision": 40, "updatedAt": "2026-12-31T10:00:00.000Z", "type": "session.patch", "set": {"agentRequests": [{"id": "5f0c1e7a9b3d2468", "kind": "secret", "title": "The staging deploy key", "text": "The deploy script needs it.", "name": "DEPLOY_KEY", "delivery": "env", "command": "./deploy.sh staging", "createdAt": "2026-12-31T10:00:00.000Z"}]}}]}
```

The card's `id` is the daemon's: random, new for each request and never the
ID the agent sent. Send it back as `requestId`. When the agent closes a card
and opens another, an answer to the first gets `not-found` and never reaches
the second.

A connection with the [`agent.requests` scope](#scopes) answers it:

```json
{"type": "answerRequest", "id": "11", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "requestId": "5f0c1e7a9b3d2468", "answer": "accept", "secret": "example-only"}
```

| `kind` | With `accept` |
| --- | --- |
| `secret` | `secret`, 1 byte to 64 KiB with no NUL, and nothing else |
| `link` | `url`, `text`, or both |
| `handoff` | `agent`, who takes over, and `text` if there is more to say. Pitwall starts nobody: the client does, with `start` or `set` |
| `feedback` | `text`, or nothing for "fine as it is" |

`decline` takes a `text` with the reason for any kind. A chat has at most
8 cards open. A card goes when it is answered, when the agent's command
stops, when the chat closes and when the daemon restarts. The agent cannot
ask until the scope is granted, and `pitwall request` says how to grant it.

| Code | When |
| --- | --- |
| `refused` | the connection lacks `agent.requests` |
| `not-found` | someone answered first, or the agent no longer waits |
| `invalid` | the answer does not fit the kind; the message never quotes it |
| `provider` | the secret's file could not be written; the agent still waits |

The secret goes from this frame to the connection of the one `pitwall
request` that asked, or with `delivery` `file` into a mode 0600 file in the
chat's [secrets folder](chat.md#secrets), deleted when that command ends.
It is in no result, delta, snapshot, event log, log line or prompt, and
`pitwall request` masks it in what the command prints.

That protects against accidents, not against a hostile agent. The command
runs as the user, and the agent chose it: it can encode the value and print
it, send it away, or write it down. The card's text is the agent's own
claim, so `command` may name a script the agent wrote a minute ago. An
agent can also read another process's environment and the user's files,
`web.json` with its tokens included, and so answer its own card. Show
`command` before the person types, and give out keys that can be revoked.

### set

```json
{"type": "set", "id": "11", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "model": "claude-sonnet-5-5", "permissionMode": "plan"}
```

`model`, `effort` and `permissionMode` are each optional; a key left out
stays as it is. The snapshot gets a `session.patch` delta. `permissionMode`
accepts `default`, `acceptEdits`, `auto`, `plan`, `bypassPermissions`, and
`dontAsk`, plus `readOnly` on Codex. On Codex, `default` keeps `on-request` and
`workspace-write` for older clients, `acceptEdits` uses `on-request` and
`workspace-write`, `readOnly` uses `untrusted`, human review and a read-only
sandbox, and `auto` adds `approvalsReviewer: "auto_review"`.
`bypassPermissions` uses `never` and `danger-full-access`, and `plan` uses
`on-request`, `read-only`, and `collaborationMode: "plan"`. On Claude,
modes disabled by user or folder settings (`disableBypassPermissionsMode`,
`disableAutoMode`) are rejected with `invalid` on `start` and `set`.
`start` and `set` also accept `serviceTier` (or boolean `fastMode`, which
maps to `fast`/`standard`) and optional provider traits `thinking`,
`contextWindow`, `ultracode`, and `cyberAccessProgram`; `serviceTier` is reflected in `snapshot.serviceTier` and preserved across
provider switches where the target supports it (Claude and Codex; cleared
when switching to ACP without an explicit tier).
Claude accepts `serviceTier` and traits via flag settings. Codex accepts
`serviceTier` and a `contextWindow` on `start`. The window can be `default`,
`1m`, or a positive token count encoded as a string. Codex returns
`unsupported` for a live `contextWindow` change and for `thinking`,
`ultracode`, and `cyberAccessProgram`. Use the advertised Codex `effort`
values to choose a reasoning level. ACP returns `unsupported` for
`serviceTier` and traits.

### permissionModes

```json
{"type": "permissionModes", "id": "11b", "dir": "/home/user/repo"}
```

```json
{"type": "result", "id": "11b", "ok": true, "data": {"providers": {"codex": {"supported": ["default", "readOnly", "acceptEdits", "auto", "plan", "bypassPermissions"], "disabled": {}}}}}
```

Returns each provider's `supported` permission modes and a `disabled` map of
mode names to reasons from project, user, or managed settings. For Claude,
this includes the system's managed settings file and its
`disableBypassPermissionsMode` and `disableAutoMode` policies. Pass `sessionId`,
an absolute `dir`, or neither; optional `provider` filters the result to one
provider.

### listModels

```json
{"type": "listModels", "id": "11c", "provider": "codex"}
```

```json
{"type": "result", "id": "11c", "ok": true, "data": {"providers": {"codex": [{"id": "gpt-6.2-sol", "name": "GPT-6.2 Sol", "efforts": ["low", "high"], "defaultEffort": "high"}]}}}
```

Returns available models grouped by provider under `data.providers`, each with
`id`, `name`, `efforts`, `defaultEffort`, and `capabilities` (`fastMode`,
`thinking`, `contextWindow`, `custom`). Claude uses the live catalog from
an initialized Claude session's `initialize` response (falling back to
built-in aliases before initialization) merged with custom models from
Claude settings (`model`, `availableModels`, `ANTHROPIC_MODEL`). Codex
reads `models_cache.json`. Optional `provider` filters to one provider, and
optional `sessionId` reads live models from that Claude or ACP session. ACP
reports optional model descriptions and the selected model's `efforts` and
`currentEffort` if the agent advertises a `thought_level` selector. ACP does
not provide default effort or per-model capabilities for unselected models.

### listFiles

```json
{"type": "listFiles", "id": "11d", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "query": "main", "limit": 50}
```

```json
{"type": "result", "id": "11d", "ok": true, "data": {"files": ["cmd/pitwall/main.go"]}}
```

Lists and ranks git tracked and untracked (non-ignored) files and folders
inside the chat's folder for `@` mentions, returning `data.files`. Every path
is verified to stay inside the chat's folder after symlinks resolve. `query`
and `limit` (1 to 500, default 50) are optional. Outside a git worktree
the scan skips dot-prefixed files and folders. When the file scan pool is
full, the request returns `busy`.

### suggest

```json
{"type": "suggest", "id": "11e", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "turnId": "turn-4"}
```

Runs the daemon's cached headless `ChatSuggest` predictor for `sessionId`
after `turnId`, returning `data.text` and `data.turnId`. Returns error codes
`off`, `guarded`, `busy`, `stale`, `not-found`, `unsupported`, or `provider`
when a suggestion cannot be generated.

### findInChat and searchChats

```json
{"type": "findInChat", "id": "11i", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "query": "flaky", "limit": 200}
```

```json
{"type": "result", "id": "11i", "ok": true, "data": {"hits": [{"itemId": "it-41", "matches": 2, "excerpt": "The resize test is flaky: it sleeps, and a slow runner is flaky.", "excerptAt": 19}], "truncated": false}}
```

`findInChat` finds `query` in one chat, live or archived, back to its
start: a chat tab's every item, and a pane chat's transcript, the pages
`read` has not served yet included. It matches without case, in the text a
chat's find in the window looks in (prompts, replies, reasoning, command
output, a tool call's command and edit, a proposed plan). It searches the
text `read` serves that chat, so a pane chat's is redacted as a phone or
browser reads it, and a find cannot tell a client a secret `read` hides.

`hits` are the items with a match, oldest first. `itemId` is the item's
`id` in the chat's snapshot `content`; `excerpt` is the line around the
item's first match, at most 60 characters before it and 140 from its
start, and `excerptAt` that match's offset in `excerpt`, in Unicode code
points. `limit` (1 to 5000, default 200) bounds the matches counted, the
newest kept; `truncated` is true when it left older ones out.

```json
{"type": "searchChats", "id": "11j", "query": "flaky", "limit": 20}
```

```json
{"type": "result", "id": "11j", "ok": true, "data": {"results": [{"sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "title": "Fix the flaky resize test", "archived": true, "updatedAt": "2026-10-30T09:31:02.418Z", "matches": 4, "more": false, "hits": [{"itemId": "it-41", "matches": 2, "excerpt": "The resize test is flaky: it sleeps, and a slow runner is flaky.", "excerptAt": 19}]}], "truncated": false}}
```

`searchChats` runs that find in every chat `listSessions` lists the
connection, live and then archived, and answers the `limit` (1 to 100,
default 20) chats with the most matches, then the most recently updated.
It counts at most 100 matches a chat (`more` is true past them) and shows
each chat's newest 3 hits. `truncated` is true when chats were left out,
by `limit` or because 30 seconds ran out before every chat was read. Two
searches run at once at most; a third answers `busy`.

Both need what `read` needs: any token, and `allProviders` in
`hello.capabilities` for a chat outside claude and codex. Without it,
`findInChat` on such a chat answers `unsupported` and `searchChats` leaves
those chats out. A `query` that is empty once trimmed or longer than 256
characters, a `limit` out of range, and a `findInChat` with no
`sessionId` answer `invalid`; a chat that is not live or archived answers
`not-found`. The commands are in `welcome`'s `capabilities` when the
server can search; an older pitwall leaves them out and answers
`unsupported`.

### aside, compact and setGoal

```json
{"type": "aside", "id": "11f", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "question": "Which file defines Server?"}
```

```json
{"type": "compact", "id": "11g", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "instructions": "keep test failures"}
```

```json
{"type": "setGoal", "id": "11h", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "goal": "Ship PG-10 with green tests"}
```

`aside` runs `ChatAside` (`/btw`) against a Claude chat without interrupting
the running turn and returns `data.answer`. `compact` sends `/compact` (with
optional `instructions`) on Claude. On Codex it calls `thread/compact/start`
and waits for the compaction turn to complete
(returning `unsupported` when `instructions` are given or when the installed
Codex lacks the RPC). `compact` returns `unsupported` on ACP and OpenCode.
`send` accepts `"compact": true` to compact before queuing the message,
including when `how` is `steer` or `now`. A failed or interrupted Codex
compaction returns an error and leaves the accompanying message unsent.

`setGoal` updates or clears (`goal: ""`) Codex's goal and `snapshot.goal` using
`thread/goal/set` and `thread/goal/clear`. It returns `unsupported` on Claude,
ACP and OpenCode, and on Codex versions without those RPCs. Goal changes from
Codex also update `snapshot.goal`. Skill entries in
`snapshot.commands` carry `path` when known so clients can populate
`send.skill.path`.

`provider` other than the chat's switches the chat to it, as aide's
`switchSessionProvider` does. `model` and `effort` are then the new
provider's, and one left out is its default. The process ends, the new
provider starts a session of its own, the snapshot's `provider`, `model`,
`effort` and `runtimeGeneration` change, and the transcript gets a system
line "Switched to Codex". The next message carries the conversation so far
the way aide's `prepareInput` quotes it: the user and assistant texts, the
last 24,000 characters, as JSON after the message. A switch while a
turn runs or waits on an answer is held, as aide holds it: the snapshot's
`pendingProviderSelection` gets `mode`, `model` and `effort`, a later `set`
with `provider` replaces or drops it, and it runs once the turn ends or
with the next message. A provider that does not start answers `provider`
and leaves the chat on the one it had; a held switch that does not start
leaves an error in the snapshot.

```json
{"type": "set", "id": "14", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "provider": "codex", "model": "gpt-6.1-sol", "effort": "high"}
```

### fork and rewind

```json
{"type": "fork", "id": "12", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "turnId": "turn-2", "worktree": "resize-alt"}
```

```json
{"type": "rewind", "id": "13", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "turnId": "turn-3"}
```

```json
{"type": "rewind", "id": "13", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "turnId": "turn-3", "keepFiles": true}
```

`fork` makes a new chat holding everything up to the end of `turnId`, in a
new worktree when `worktree` is set. `rewind` restores files to the
checkpoint of `turnId` and drops the turns from it on
([fork and rewind](managed-sessions.md#fork-rewind)). With `keepFiles` it
drops the turns and leaves the files as they are, and a turn without a
checkpoint can be rewound too. A rewind of the files is refused while
another agent works in the same repository, and while files changed
after the agent's last turn; `"stash": true` keeps those changes in the
backup commit the rewind takes first, which its `system` item names.

<a id="checkpoints"></a>
### checkpoints, checkpointDiff and rewindPreview

pitwall takes a checkpoint of the tab's files when a turn starts, and the
turn's summary in the snapshot names it as `checkpointId`. A tab keeps its
last 20 by default. Set `[git] keep_turns` to change the limit or set it to
`0` to retain every checkpoint until the tab closes.

```json
{"type": "checkpoints", "id": "15", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "15", "ok": true, "data": {"checkpoints": [{"turnId": "turn-2", "checkpointId": "4f1c9a0d2b7e6f8a1c3d5e7f9a0b2c4d6e8f0a1b", "capturedAt": "2026-10-30T09:10:02.511Z"}]}}
```

`checkpoints` lists the turns whose checkpoint the tab still has, oldest
first. A chat outside a git repository has none.

```json
{"type": "checkpointDiff", "id": "16", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "turnId": "turn-2"}
```

```json
{"type": "result", "id": "16", "ok": true, "data": {"patch": "diff --git a/README.md b/README.md\nindex 2a9e0f1..7d3b4c8 100644\n--- a/README.md\n+++ b/README.md\n@@ -1 +1 @@\n-before\n+after\n", "files": [{"path": "README.md", "status": "modified"}]}}
```

`checkpointDiff` compares the files at a turn's start and end. Saved turn
ends exclude edits and Git imports made after the turn. When a turn has no
saved end, pitwall uses the next retained checkpoint or the files now.
`patch` is a unified Git patch with `a/` and `b/` prefixes. The
`contextLines` option defaults to 3 and accepts 0 through 10,000.
`files` lists each changed file by `path` and `status`. Renames and copies
include the original path in `from`. Unignored untracked files count.

Use `fromTurnId` and `toTurnId` in place of `turnId` for a range. Both
endpoints are inclusive. The patch compares the first turn's start with the
last turn's end and includes changes between those endpoints. Set
`includeNumstat` for a separate `numstat` list with `add` and `del` for each
file. Set `ignoreWhitespace` to use Git's `-w`.

```json
{"type": "checkpointDiff", "id": "16-range", "sessionId": "s1", "fromTurnId": "turn-1", "toTurnId": "turn-3", "ignoreWhitespace": true, "includeNumstat": true}
```

```json
{"type": "result", "id": "16-range", "ok": true, "data": {"patch": "@@ -1 +1 @@\n-before\n+after\n", "files": [{"path": "README.md", "status": "modified"}], "numstat": [{"path": "README.md", "status": "modified", "add": 1, "del": 1}]}}
```

```json
{"type": "rewindPreview", "id": "17", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "turnId": "turn-2"}
```

```json
{"type": "result", "id": "17", "ok": true, "data": {"patch": "diff --git a/README.md b/README.md\nindex 7d3b4c8..2a9e0f1 100644\n--- a/README.md\n+++ b/README.md\n@@ -1 +1 @@\n-after\n+before\n", "files": [{"path": "README.md", "status": "modified"}], "turnPatch": "", "turnFiles": []}}
```

`rewindPreview` is what `rewind` would do to the files now: `patch` and
`files` go from the files now to the turn's checkpoint, and `turnPatch`
and `turnFiles` are the turn's own change, as `checkpointDiff` answers.
`rewindPreview` applies `ignoreWhitespace` to `turnPatch` and
`turnFiles`. The restore patch and file list still include whitespace-only
changes. `contextLines` applies to both patches.
It leaves the worktree and index as they were. A running turn answers
`busy`. A turn with no file checkpoint answers `unsupported`.
A pruned checkpoint answers `not-found`.

### archive and unarchive

```json
{"type": "archive", "id": "14", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "archive", "id": "15", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "delete": true}
```

```json
{"type": "unarchive", "id": "16", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

`delete: true` archives, as plain `archive` does, as it did in v0.5.0,
whose docs said it deleted: archiving an archived chat answers `not-found`
either way. Only [`deleteChat`](#deletechat), with a preview and the
`git.write` scope, deletes a chat for good. Archive is refused with
`conflict` for a pinned tab.

`unarchive` brings an archived chat back as a live chat, as aide's Restore
does and as aide does when it reopens a closed Agent pane. Its folder moves
back from `chats/archive/` and a new tab opens in the chat's folder; the
answer carries the chat's `sessionId`, unchanged, and that tab's
`workspaceId`. The chat keeps its transcript and its provider session id,
so the next message that needs the provider resumes the session it had, as
after a daemon restart. An [imported](#import) chat unarchives too and is
pitwall's from then on: a later `import` with its id leaves it alone. A
live chat stays where it is and answers with its tab, so two clients that
both reopen a chat agree. An id with no archived chat answers `not-found`,
and a daemon that keeps no chats on disk `unsupported`. A chat archived a
moment ago may still be closing; `unarchive` waits for it.

<a id="rename"></a>
### rename and pin

```json
{"type": "rename", "id": "18", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "title": "Daily review"}
```

```json
{"type": "pin", "id": "19", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "pinned": true}
```

`rename` names the chat's tab, as Rename tab does, and the chat's `title`
follows it. An empty `title` goes back to the first prompt. A name another
tab of the same session has answers `conflict`.

`pin` marks the chat in aide's task history; `pinned: false` unmarks it.
It is the chat's own flag, kept in its `config.json`, and is not the tab's
pin: a pinned chat still archives, and the archived list keeps `pinned`
and the title. Both answer `not-found` for an archived chat. Each changes
the chat's entry in `sessionsChanged`.

<a id="import"></a>
### import

aide moves the sessions of its own store into pitwall with `import`
([ENG-2707](https://linear.app/quantic/issue/ENG-2707)). Each one becomes
an archived chat: `chats/archive/<sessionId>/` with `config.json` and the
snapshot at seq 1 ([storage](managed-sessions.md#storage)). The chat
keeps aide's session id, so aide finds it under the id it already has.

```json
{"type": "import", "id": "21", "sessionId": "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d", "dir": "/home/me/src/app", "provider": "claude", "model": "claude-opus-5-5", "title": "Fix the login form", "pinned": true, "createdAt": "2026-08-30T09:00:00.000Z", "updatedAt": "2026-09-01T10:00:00.000Z", "snapshot": {"sessionId": "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d", "paneId": "pane-1", "workspaceId": "aide-ws-1", "provider": "claude", "content": [{"id": "u1", "kind": "user-prompt", "text": "Fix the login form", "provider": "claude", "turnId": "t1", "updatedAt": "2026-09-01T10:00:00.000Z"}], "turns": [], "pendingApprovals": [], "pendingUserInputs": [], "planApproval": null, "sessionState": "stopped", "running": false, "detail": null, "lastCompletedAt": null, "lastError": null, "lastErrorAt": null, "model": null, "effort": null, "serviceTier": null, "permissionMode": "default", "interactionMode": "build", "selectionNotice": null, "runtimeGeneration": 1, "revision": 7, "updatedAt": "2026-09-01T10:00:00.000Z"}}
```

```json
{"type": "result", "id": "21", "ok": true, "data": {"imported": true}}
```

- `sessionId`, `dir`, `provider` and `snapshot` are required, and the
  snapshot's `sessionId` must be `sessionId`; otherwise `invalid`.
- `pinned` keeps aide's pin, since [`pin`](#rename) takes only a
  live chat.
- Import is idempotent. Sending a session again replaces the copy an
  earlier import made while that chat stays archived, so aide's newer copy
  wins. A live chat with the id, or one pitwall archived itself, stays as
  it is, and the answer is `imported: false`.
- The folder is written beside the archive and renamed into place, so a
  crash leaves the earlier copy or none, never half of one.
- The chat is archived: `read` returns it, `listSessions` with
  `archived: true` lists it, and [`unarchive`](#archive-and-unarchive)
  makes it live. A daemon that keeps no chats on disk answers
  `unsupported`.

### listProviders

Returns the managed chat providers configured on the daemon, sorted by
`id`. Clients without `"allProviders"` in `hello.capabilities` receive
`claude`, `codex`, and `antigravity` entries. For built-in CLIs
(`claude`, `codex`, `antigravity`, `gemini`,
`opencode`), the daemon probes only each CLI's own version and status
command. Gemini CLI has no standalone status command, so its sign-in state
is `unknown`. The daemon does not read credential files, start a session or
login, or return raw probe output. `listProviders` and WebSocket `hostCheck`
share a 30-second cache for each built-in CLI. After expiry, the daemon returns
the previous result immediately and refreshes it in the background. Custom
`acp:*` providers are listed without running their command or exposing launch
configuration. Older clients ignore the optional `path`, `version`,
`signed_in` and `fix` fields.

```json
{"type": "listProviders", "id": "16"}
```

```json
{"type": "result", "id": "16", "ok": true, "data": {"providers": [{"id": "antigravity", "name": "antigravity", "path": "/usr/bin/agy", "version": "1.5.26", "signed_in": "yes"}, {"id": "claude", "name": "claude", "path": "/usr/bin/claude", "version": "2.1.339", "signed_in": "yes"}, {"id": "codex", "name": "codex", "path": "/usr/bin/codex", "version": "0.174.0", "signed_in": "no", "fix": "Run `codex login`"}, {"id": "gemini", "name": "gemini", "path": "/usr/bin/gemini", "version": "0.72.1", "signed_in": "unknown"}, {"id": "opencode", "name": "opencode", "path": "/usr/bin/opencode", "version": "2.4.6", "signed_in": "yes"}]}}
```

| Field | Value |
| --- | --- |
| `id` | provider id to pass to `start.provider` |
| `name` | display name (`id` without any `acp:` prefix) |
| `path` | resolved CLI path on the daemon's `PATH`; omitted when missing or not probed |
| `version` | version string from the CLI; omitted when unavailable |
| `signed_in` | `"yes"`, `"no"`, or `"unknown"` for built-in CLIs. `"unknown"` means the daemon could not determine sign-in. |
| `fix` | short install or login hint when the CLI is missing or signed out |

<a id="accounts"></a>
### Accounts

One machine can hold several accounts of a provider, such as a work and a
personal one. Each is a [`[profiles.<name>]`](config.md#account-profiles)
entry with a sign-in folder of its own, which the provider's CLI gets as
`CLAUDE_CONFIG_DIR` or `CODEX_HOME`. `profile` in `start` picks one by its
name.

```json
{"type": "listAccounts", "id": "70"}
```

```json
{"type": "result", "id": "70", "ok": true, "data": {"accounts": [{"name": "work", "provider": "codex", "label": "Work", "color": "#60a5fa", "dir": "/home/me/.local/state/pitwall/accounts/work/codex", "signedIn": "no", "managed": true}]}}
```

`signedIn` says whether the provider's sign-in file is in the folder.
pitwall looks for the file and does not open it, so `yes` does not say that
the sign-in still works. It is `unknown` for Claude on macOS, which keeps
its sign-in in the Keychain. The default account is not in the list;
`listProviders` has its state.

With the [`accounts.write` scope](#scopes) a client can add and remove
accounts; else both answer `refused`.

```json
{"type": "addAccount", "id": "71", "name": "work", "provider": "codex", "label": "Work", "color": "#60a5fa"}
```

`provider` is `claude` or `codex`. A name is up to 64 letters, digits, `-`
and `_`. pitwall makes an empty folder with mode 0700 under its state
folder, writes it to `config.toml` and answers `data.account`. A name can
have one account of each provider: add the second without `label` and
`color`, which the first has set. An account that is there already answers
`conflict`.

The person then signs in on that machine with the provider's own command:

```sh
pitwall new --profile work -- codex login
```

pitwall does not sign in, and never reads, copies or sends what is in the
folder. The file commands refuse these folders too. An agent in a tab of
the new account shows its state once
[pitwall's hooks](config.md#account-profiles) are in the folder; a chat
does not need them.

```json
{"type": "removeAccount", "id": "72", "name": "work", "provider": "codex"}
```

`removeAccount` takes the account out of `config.toml` and leaves its
folder with the sign-in in it. Adding the same name again brings the
sign-in back; to end it, sign out with the provider's command or delete the
folder. Chats and tabs that run under the account keep it. An account
someone wrote into `config.toml` by hand has `managed` false and answers
`refused`.

### listAcpRegistry

The agents of the public
[ACP registry](https://agentclientprotocol.com), for a person to read:

```json
{"type": "listAcpRegistry", "id": "73"}
```

```json
{"type": "result", "id": "73", "ok": true, "data": {"acpAgents": [{"id": "amp-acp", "name": "Amp", "version": "0.15.0", "description": "ACP wrapper for Amp", "license": "Apache-2.0", "repository": "https://github.com/tao12345666333/amp-acp", "installs": [{"kind": "binary"}]}], "fetchedAt": "2026-12-31T09:12:00Z"}}
```

The daemon fetches the list from `cdn.agentclientprotocol.com` when a
client asks and keeps it for 5 minutes. It asks for nothing else there and
sends nothing about the machine. An answer over 1 MiB, a redirect or a
failure is the error `provider`. The names and descriptions are the
publishers' words: show them as text and give them to no agent as
instructions.

`installs` says how a publisher offers the agent. pitwall runs none of it.
To use an agent, install it yourself and add it under
[`[[agents.acp]]`](acp.md); `listProviders` then has it.

### listProjects and listWorktrees

A project here is a repo, as aide means it: the tabs that share a
`RepoRoot`. It is not `model.Project`, which is a sidebar group.

```json
{"type": "listProjects", "id": "17"}
```

```json
{"type": "result", "id": "17", "ok": true, "data": {"projects": [{"root": "/home/me/src/pitwall", "name": "pitwall", "workspaces": [{"id": "a1b2c3d4e5f60718", "label": "Fix the flaky resize test", "branch": "fix-resize", "path": "/home/me/src/pitwall/.worktrees/fix-resize", "worktree": true, "pinned": false, "chat": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}]}]}}
```

`chat` is the chat id of a chat tab, `""` for a tab of panes. `worktree`
is true when pitwall made the tab's folder as a worktree.

With `details: true` each project that is a repo also gets `remote`, its
`origin` as an https URL with no user, password or `.git`, the same for
an ssh and an https clone, and `icon`, the repo's favicon or logo as
pitwall's sidebar finds it: `name`, `mimeType` (`image/svg+xml`,
`image/png` or `image/x-icon`) and base64 `data`. An icon is at most
64 KiB, and all icons of one answer at most 1 MiB; a repo whose icon does
not fit has none. Show an SVG in an `<img>`, never inline: it is the
repo's file. Without `details` the answer is as before, so clients that
do not send it see no new keys.

```json
{"type": "listProjects", "id": "17a", "details": true}
```

```json
{"type": "result", "id": "17a", "ok": true, "data": {"projects": [{"root": "/home/me/src/pitwall", "name": "pitwall", "remote": "https://github.com/quanticstudios/pitwall", "icon": {"name": "favicon.svg", "mimeType": "image/svg+xml", "data": "PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciLz4="}, "workspaces": [{"id": "a1b2c3d4e5f60718", "label": "Fix the flaky resize test", "branch": "fix-resize", "path": "/home/me/src/pitwall/.worktrees/fix-resize", "worktree": true, "pinned": false, "chat": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}]}]}}
```

```json
{"type": "listWorktrees", "id": "18", "root": "/home/me/src/pitwall"}
```

```json
{"type": "result", "id": "18", "ok": true, "data": {"worktrees": [{"path": "/home/me/src/pitwall", "branch": "main", "head": "05cf8bd1c0de"}, {"path": "/home/me/src/pitwall/.worktrees/fix-resize", "branch": "fix-resize", "head": "eb7213d2f00d"}]}}
```

### setJev

Deprecated. It stays so that aide versions that call it keep working, and it
does nothing: the server ignores the key, consent list and gate settings, keeps
none of them, and answers `ok`. Chats start and approvals reach the user the
same with or without it. Any client may send it.

```json
{"type": "setJev", "id": "14", "apiKey": "ts_live_0123456789abcdef", "disabledRoots": ["/home/me/src/private"], "gates": {"global": {"toolGate": {"enabled": true}}, "workspaces": {"/home/me/src/pitwall": {"toolGate": {"denyAbove": 0.8}}}}}
```

```json
{"type": "result", "id": "14", "ok": true}
```

### readUsage

What Settings, Usage shows: each plan limit as its agent last reported it,
and the tokens and cost of every agent's session files on this machine,
by day and by session, over `days` days ending today (1 to 90, 30 when
left out). The limits come from pitwall statusline's files, 8 days of
Codex rollouts, and `agy usage --json`. A limit can include a `description`
from the provider, such as the list of models that share its quota.
Session files come from `flow.Sources`. Reading them can take seconds, so
the result may come after later commands'.

```json
{"type": "readUsage", "id": "19", "days": 2}
```

```json
{"type": "result", "id": "19", "ok": true, "data": {"usage": {"showCost": false, "pricesAsOf": "2026-10-22", "limits": [{"provider": "claude", "profile": "", "profileLabel": "", "name": "", "seen": "2026-10-31T09:12:00Z", "windows": [{"minutes": 300, "used": 42, "resets": "2026-10-31T12:00:00Z"}, {"minutes": 10080, "used": 18.5}]}], "days": [{"date": "2026-10-30", "tokens": 1200000, "cost": 3.1}, {"date": "2026-10-31", "tokens": 450000, "cost": 0.9}], "sessions": [{"provider": "claude", "sessionId": "5f0e9c2a-1b7d-4e63-a0c8-9d2f4b6e1a37", "last": "2026-10-31T09:10:00Z", "tokens": 900000, "cost": 2.4}], "total": {"sessions": 3, "tokens": 1650000, "cost": 4.0, "unpriced": 0}}}}
```

`used` is a percent as the agent reported it, so a window whose `resets`
has passed is unused now; `resets` is left out when unknown. `sessions`
are the 10 with the most tokens, by the agent's own session id. Costs are
at the API's list prices of `pricesAsOf`, count priced models only, and
are sent either way: `showCost` is `[usage] show_cost`, and a client shows
them only when it is on. A server without the scan leaves `readUsage` out
of `capabilities`.

## Fleet

`readFleet` reads one pitwall session's fleet plans and graph. Pass `session` as an
ID, name or unique name prefix. The default is the most recently used
session. With no open session, the default read returns a null session,
an empty plan map and a graph whose two lists are `null`.

```json
{"type": "readFleet", "id": "f1", "session": "work"}
```

The examples in this section are frames the daemon builds for a session
with one orchestrator, `w1`, and one queued task.

```json
{"type": "result", "id": "f1", "ok": true, "data": {"session": {"id": "s1", "name": "work"}, "owner": "", "plans": {"w1": {"Tasks": [{"ID": "DEMO-1", "Ticket": "DEMO-1", "Title": "Fix login", "Lane": "normal", "Branch": "demo-1"}]}}, "graph": {"Orchestrators": [{"ID": "w1", "Name": "lead", "Provider": "", "Workers": 0, "Queued": 1}], "Repos": [{"Root": "3cb8c763ca500a39/shop", "Base": "main", "Groups": [{"Name": "On their own", "Ring": null, "Lanes": [{"ID": "w1/DEMO-1", "Workspace": "", "Owner": "w1", "Task": "DEMO-1", "Ticket": "DEMO-1", "Title": "Fix login", "Branch": "", "Onto": "", "Queued": true, "WaitsFor": null, "Stage": 0, "Attention": 0, "State": "", "Driver": {"Provider": "", "Preset": "", "Model": "", "Effort": "", "PrevPreset": "", "PrevModel": "", "PrevEffort": "", "Reason": ""}, "Lane": "normal", "Start": "0001-01-01T00:00:00Z", "Timebox": 0, "Elapsed": 0, "Additions": 0, "Deletions": 0, "Crew": null, "Escalated": false, "Land": 2, "Ring": {"Branch": "", "Base": "", "PR": 0, "State": "", "CI": "", "Group": false, "Under": null}}]}]}]}}}
```

`plans` maps orchestrator tab IDs to their plans, including retained plans
for closed tabs of the session. A task with no `Workspace` is queued.
`owner` is the orchestrator `pitwall fleet choose` saved for the session,
or empty when none is saved or its tab has closed. Empty means all
orchestrators. A nonempty `owner` does not narrow the frame. `plans` and
`graph` still cover the whole session, and a client that shows one
orchestrator filters lanes by their `Owner`. The desktop's Scope dropdown
follows `owner` whenever it changes, and the phone lists every lane.

`graph` has `Orchestrators` and `Repos`. Repositories contain stack groups
and lanes. A repository's `Root` is an opaque ID followed by its display
name, and its `Base` is the default branch or `unknown`. Each lane carries
these values:

| Field | Values |
| --- | --- |
| `ID` | The worker tab ID, or the owner ID, a slash and the task ID while queued |
| `Stage` | 0 Queued, 1 Claimed, 2 Working, 3 Pushed, 4 PR, 5 CI, 6 Merged |
| `Attention` | 0 none, 1 needs you, 2 failed |
| `Land` | 0 the repository's base branch, 1 its group's pull request, 2 its own pull request |
| `Start` | RFC 3339 time; `0001-01-01T00:00:00Z` while queued or for a worker with no recorded start |
| `Timebox`, `Elapsed` | Durations in nanoseconds; 0 means none. A snapshot has no current time, so `Elapsed` is 0 for a running lane |
| `Ring` | `null` for a lane on the base rail, else the pull request it lands in: `PR` is 0 while planned, `State` is `open`, `merged`, `closed` or empty, `CI` rolls the checks up to `fail`, `pending`, `pass` or empty, and `Under` is the ring it is stacked on |

Clients track a running lane's elapsed time from its `Start`. Empty
lists encode as `null`. The graph has no messages; read a worker's with
[`readFleetMessages`](#readfleetmessages).

A worker's lane also has these, and leaves out the ones that are empty:

| Field | Values |
| --- | --- |
| `CISent` | How often pitwall sent the worker its failed checks (`[git] auto_send_failures`), over all its attempts |
| `CISentAt` | When it last did, RFC 3339 |
| `History` | Its newest 50 state changes, oldest first, each `{"State", "At"}`. `State` has the values of the lane's `State` |
| `HistoryCut` | `true` when it had more |
| `SignOff` | The design that waits for the user, until it is answered |

`SignOff` has:

| Field | Values |
| --- | --- |
| `Next` | The stage that builds the design |
| `Summary` | The designer's report, up to 1,000 characters; `SummaryCut` is `true` when it was longer |
| `Spec` | The design document's path in the worktree |
| `Files` | Up to 8 image paths in the worktree; `FilesCut` is `true` when there may be more |
| `Error` | Why the last hand-off to `Next` failed |
| `OpenedAt` | RFC 3339 time that names this design in [`fleetSignOff`](#fleetsignoff) |

`Summary`, `Spec`, `Files` and `Error` are redacted as logs are. The files'
contents are not sent.

`subscribeFleet` acknowledges the request, then sends a `fleet` snapshot
for that session. It sends a replacement when the data changes.
An unread snapshot may be replaced by a newer one. One subscription per
connection is active. `unsubscribeFleet` ends it. Unlike `readFleet`,
`subscribeFleet` fails with `not-found` when no session is open.

```json
{"type": "subscribeFleet", "id": "f2", "session": "work"}
```

```json
{"type": "fleet", "session": {"id": "s1", "name": "work"}, "owner": "w1", "plans": {"w1": {"Tasks": [{"ID": "DEMO-1", "Ticket": "DEMO-1", "Title": "Fix login", "Lane": "normal", "Branch": "demo-1"}]}}, "graph": {"Orchestrators": [{"ID": "w1", "Name": "lead", "Provider": "", "Workers": 0, "Queued": 1}], "Repos": [{"Root": "3cb8c763ca500a39/shop", "Base": "main", "Groups": [{"Name": "On their own", "Ring": null, "Lanes": [{"ID": "w1/DEMO-1", "Workspace": "", "Owner": "w1", "Task": "DEMO-1", "Ticket": "DEMO-1", "Title": "Fix login", "Branch": "", "Onto": "", "Queued": true, "WaitsFor": null, "Stage": 0, "Attention": 0, "State": "", "Driver": {"Provider": "", "Preset": "", "Model": "", "Effort": "", "PrevPreset": "", "PrevModel": "", "PrevEffort": "", "Reason": ""}, "Lane": "normal", "Start": "0001-01-01T00:00:00Z", "Timebox": 0, "Elapsed": 0, "Additions": 0, "Deletions": 0, "Crew": null, "Escalated": false, "Land": 2, "Ring": {"Branch": "", "Base": "", "PR": 0, "State": "", "CI": "", "Group": false, "Under": null}}]}]}]}}
```

When the subscribed session is deleted, the subscription sends one last
frame with a null `session`, empty `plans` and `null` graph lists, then
stays quiet. Unsubscribe and subscribe to another session.

```json
{"type": "fleet", "session": null, "owner": "", "plans": {}, "graph": {"Orchestrators": null, "Repos": null}}
```

```json
{"type": "unsubscribeFleet", "id": "f3"}
```

### readFleetMessages

`readFleetMessages` reads the newest messages from or to one worker's `tab`:
those with its orchestrator and other workers, the user's, and pitwall's own,
such as failed checks. `limit` is 1 to 200, or 50 when omitted. The messages
come oldest first, and `more` is `true` when the tab has older ones. `tab` may
have closed when it is `@` and an id. The `fleet` frame never has messages, so
read them again when a view that shows them opens or the frame changes.

```json
{"type": "readFleetMessages", "id": "f8", "tab": "@w2", "limit": 20}
```

```json
{"type": "result", "id": "f8", "ok": true, "data": {"messages": [{"id": "5f0c", "at": "2026-12-31T09:12:00Z", "seq": 41, "from": {"kind": "pitwall"}, "to": {"kind": "pane", "workspace": "w2", "pane": "p7", "orchestrator": "w1"}, "kind": "ci", "state": "delivered", "excerpt": "These checks failed on pull request #7: test"}], "more": false}}
```

`excerpt` is redacted and has up to 240 characters. pitwall keeps the
messages in a log of limited size, so the oldest go.

Reads and subscriptions are available on WebSocket and on the local socket.

### fleetSignOff

`fleetSignOff` answers the design a lane's `SignOff` shows, as the form over
the worker's tab does. `decision` is `build`, which starts the next stage, or
`send-back`, which asks the designer for changes. `note` is a comment of up
to 8 KiB: the designer gets it as a message, and the next stage in its first
prompt. Without one, a design sent back gets "Please revise the design."

```json
{"type": "fleetSignOff", "id": "f9", "tab": "@w2", "openedAt": "2026-12-31T09:30:00.123456789Z", "decision": "send-back", "note": "Use 24px padding in the header."}
```

`openedAt` is the `OpenedAt` of the design the user saw, sent back as it
came. An answer to a design that changed since, was answered, or is gone gets
`conflict`. `ok` means that pitwall took the answer. The next stage starts
after that, and if it cannot, `SignOff` is back with `Error` and the same
`OpenedAt`.

The command needs the `fleet.act` scope, else `refused`. A connection with it
finds `fleet.act` and `fleetSignOff` in `welcome`'s `capabilities`. The plain
token, the `gitWriteToken`, a browser session and a paired phone never have
it, and neither does the local socket, where an agent could answer for the
user.

The following commands are available on the local socket.

### fleetSet, fleetChoose and fleetClear

`fleetSet` applies one atomic patch to the plan of `tab`. It upserts
stacks by `Name` and tasks by `ID`, and applies `RemoveStacks` and
`RemoveTasks` if supplied. An existing task keeps its worker when the
patch omits `Workspace`. A wait's `Until` is `pr`, `ci` or `merged`.
Omitting `Until` means `merged`.
When supplied, a task's `Driver` names a configured preset and `Lane`
names an enabled fleet lane. An unavailable preset or lane returns `invalid`.
The patched plan must be valid, so a patch that removes a task others wait
for must change those waits too, or it returns `conflict`.

A task bound to a closed worker tab refuses a new start from
`pitwall worktree new`. So does a task bound to a missing tab with no
recorded start: the start fails when it names no tab ID or that same ID.
Only the binary local protocol can name a different tab ID; that start goes
on to validation, and if a live tab with that ID belongs to the same parent
and session and is bound to no other task, the start replays onto it and
binds it. JSON `worktreeNew` takes no tab ID for a task start. To start
such a task from the CLI or JSON, remove it with `RemoveTasks` and add it
again. To send its closed worker's branch back for fixes, use
[`fleetFix`](#fleetfix) instead.

```json
{"type": "fleetSet", "id": "f4", "tab": "@w1", "patch": {"Stacks": [{"Name": "fleet/cli", "Branch": "fleet/cli", "Base": "main"}], "Tasks": [{"ID": "DEMO-1", "Ticket": "DEMO-1", "Stack": "fleet/cli", "Branch": "demo-1", "Onto": "main"}, {"ID": "DEMO-2", "Ticket": "DEMO-2", "Branch": "demo-2", "Onto": "demo-1", "WaitsFor": [{"Task": "DEMO-1", "Until": "ci"}]}]}}
```

`fleetChoose` sets the session's selected orchestrator. Omit `tab` or send
an empty string to show all orchestrators for that session.

```json
{"type": "fleetChoose", "id": "f5", "session": "work", "tab": "@w1"}
```

`fleetCast` sets this cycle's per-agent model overrides (`cast`, mapping agent
name to model ID) in `tab`'s fleet plan, or empties them with `"clear": true`.
A new plan starts with an empty cast.

```json
{"type": "fleetCast", "id": "f5b", "tab": "@w1", "cast": {"designer": "neon", "engineer": "opus"}}
```

`fleetClear` drops `tab`'s plan and leaves its workers running.
`fleetSet`, `fleetCast` and `fleetClear` accept the `@id` of a closed tab or a
retained plan.
Each mutation replies with an ordinary `result`.

```json
{"type": "fleetClear", "id": "f6", "tab": "@w1"}
```

`pitwall fleet set` takes one ticket object, a list of ticket objects, or
an object keyed by ticket ID. It reads stdin by default, or a file when
named. Each row supplies `ticket`, `title`, `stack` (the landing branch),
`branch`, `base_branch`, `lane`, `driver` and `waits_for` as applicable.
`"local": true` makes the task local-only, as `--local` does for a worker.
`waits_for` takes ticket IDs or objects with `task` and `until`. For ticket
IDs, `wait_until` sets the condition for that row.

### fleetFix

`fleetFix` runs one fix round, as `pitwall fleet fix` does: a fresh agent
takes the place of the worker in `tab`, on its worktree, branch, role,
preset and guard, with `review` and the `rejected` approaches in its first
prompt. `tab` is a tab address, `@` and a tab or pane id, or a ticket, and
its tab may have closed. `preset` names another preset. `force` replaces an
agent that is mid-turn.

`fromPane` is the pane that asks, the value of `$PITWALL_PANE`. Only the tab
that owns the worker, or the user's own shell, may run a round. The daemon
cannot tell which pane a script runs in, so a request without `fromPane`
counts as the user's own shell.

```json
{"type": "fleetFix", "id": "f7a", "tab": "DEMO-1", "fromPane": "p7c1", "review": "1. The login redirect drops the query string.", "rejected": ["Keep the target in a cookie"]}
```

The result's data has the worker's `tab` and its new agent's `pane`. The
codes are `invalid` for an empty review, `refused` for a caller that does
not own the worker, `busy` for a worker that is mid-turn, waits on the user
or is between stages, and `conflict` for the rest, such as a worktree that
is gone, a closed worker's worktree that is on another branch now, a closed
tab that has left pitwall's history, or an agent that could not start. After
an error the old agent still runs, or its tab is still closed.

A task's `Outcome` counts its rounds in `Fixes` and keeps their `Rejected`
approaches and its first prompt, `Task`. `Landed` is when the default branch
got a commit for the ticket of a task no tab ran; such a task has no lane.

<a id="fleet-act"></a>
### Acting on the fleet

These commands do what the window's crew panel, Queued rows and Respawn as
do. The WebSocket serves them to a connection with the `fleet.act` scope:

| Command | Plain token, `gitWriteToken`, browser session, paired phone | `fleetActToken` |
| --- | --- | --- |
| every command in this section | `refused` | yes |

`pitwall web token --grant fleet.act` adds the `fleetActToken` to
`web.json`. It also does everything the plain `token` does, but has no
`git.write`: a client that needs both sends one as `token` and the other in
`hello`'s [`scopeTokens`](#scopes).
`--revoke fleet.act` takes it away, `--rotate` replaces it along with the
others, and connections already open keep what they had until they close. A
connection with the scope finds `fleet.act` and these commands in
`welcome`'s `capabilities`. The [local socket](#local-socket) has its own
[`queueList` and `queueDrop`](#control) and serves none of the others.

`readWorkerQuestion` reads what the worker in `tab` asks now. `tab` is a tab
id from [`readFleet`](#fleet), with or without `@`.

```json
{"type": "readWorkerQuestion", "id": "w1", "tab": "5d0e8a2c9b1f7a34"}
```

```json
{"type": "result", "id": "w1", "ok": true, "data": {"workerQuestion": {"id": "9c1be2a4470d3f58a6e01b7c2d94f3e8", "tab": "5d0e8a2c9b1f7a34", "pane": "p9a3", "kind": "question", "prompt": "Which color?", "options": [{"label": "Red", "description": "A warm color"}, {"label": "Blue", "description": "A cool color"}], "multi": false, "text": true, "submit": false, "back": false, "next": false}}}
```

`workerQuestion` is `null` when it asks nothing. That includes a worker
whose turn ended, with `BLOCKED` or without. `kind` is `approval` for a
permission prompt, with the command it would run in `command`, `form` for a
[`pitwall form`](cli.md) over the tab, and `question` for the rest. The text
is an agent's: secrets are redacted, and a client treats it as data. An
option with `disabled` true, and a question with no options and `text`
false, can only be answered in the tab, and `note` says why. A form with
fields is one of those, the designer sign-off included. For an agent that asks
several questions at once, `total` is how many and `index` which one this is,
from 1. `index` is left out when the screen does not say, as on Claude Code's
pages for several questions.

`answerWorker` answers it. `question` is the `id` of the question the user
saw, with one of:

- `option`, an index into its `options`, from 0. In a `multi` question it
  ticks or clears that option.
- `text`, a typed answer, when the question's `text` is true.
- `action`, `submit`, `back` or `next`, when the field of that name is true.

```json
{"type": "answerWorker", "id": "w2", "tab": "5d0e8a2c9b1f7a34", "question": "9c1be2a4470d3f58a6e01b7c2d94f3e8", "option": 1}
```

The `id` changes with anything about the question: its text, its options, a
ticked box, the step, or the time the agent asked. An `id` that changed never
comes back, also when a box ticked and cleared again leaves the question as it
was, so a retry of an earlier answer is `stale`. pitwall reads the
question again before it types, and answers `stale` when the `id` is not the
current one or was answered already. Read the question again then, and after
each answer to a question of several steps. `conflict` means the tab did not
take the answer, for example because the user has a draft there, or that the
question stayed on screen after it was sent. pitwall never sends a second
answer to the same `id`, whose keys could reach the agent's next question:
the question then reads with every option `disabled`. A worker
that is a [chat](#commands) answers `unsupported`: use `resolveApproval` and
`resolveInput`. A tab that is no worker answers `conflict`, and a worker on
another host `not-found`.

`queueList` and `queueDrop` are the [control](#control) commands of the same
name, with secrets in a `title` redacted. `queueStart` is the window's Start
now: it starts the task whatever `[agents] max_running` says, and answers
once its tab is open. As in the window, a task that fails to start has left
the queue. `queueMove` puts `task` ahead of `before`, a task of the same
session, or last without it. Tasks start in the queue's order.

```json
{"type": "queueStart", "id": "w3", "task": "7b2e"}
```

```json
{"type": "queueMove", "id": "w4", "task": "7b2e", "before": "91c0"}
```

The queue here is the session's queued tasks, which the window's Queued rows
show. The tasks of a fleet plan that no worker took yet are not in it: their
orchestrator starts those.

`respawnAs` starts `preset`, an `[[agents.preset]]` name as
[`getConfig`](#diagnostics) lists them, in place of the agent in `pane` of
the worker's `tab`, on its worktree, branch and guard. A `pane` that no
longer runs the worker's agent, an unknown preset and a failed start answer
`conflict`, and the old agent keeps running.

```json
{"type": "respawnAs", "id": "w5", "tab": "5d0e8a2c9b1f7a34", "pane": "p9a3", "preset": "deep"}
```

<a id="pull-requests"></a>
## Pull requests

pitwall already reads pull requests in batches by GitHub remote
(`forge.Poller.Poll`, backing off as `forge.Next` and the REST budget say). Each chat's list entry carries its
tab's as `pr`, so a client sees checks and reviews change through
`sessionsChanged` and never calls GitHub itself:

```json
{"type": "sessionsChanged", "changed": [{"id": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "workspaceId": "a1b2c3d4e5f60718", "provider": "claude", "model": "", "effort": "", "mode": "default", "title": "Fix the flaky resize test", "state": "ready", "pending": 0, "queued": 0, "turns": 4, "seq": 498, "updatedAt": "2026-10-30T09:31:02.418Z", "pr": {"number": 241, "state": "open", "draft": false, "url": "https://github.com/quanticstudios/pitwall/pull/241", "review": "changes", "checks": [{"name": "linux", "state": "fail"}, {"name": "other (macos-latest)", "state": "pass"}], "conflicts": false, "head": "eb7213d2f00d4e1c", "reason": "checks_failing", "detail": "linux failing"}}], "removed": []}
```

`state` is `open`, `merged` or `closed`; `review` is `""`, `required`,
`approved` or `changes`; a check's `state` is `pending`, `pass`, `fail`,
`skip` or `""`; `reason` and `detail` are why it is not ready to merge,
as the sidebar's PR row says it. Tabs on one branch in one folder share
one pull request.

The commands below name the chat; pitwall acts on its tab's pull request,
and answers `not-found` when the tab's branch has none. They call `gh`, so
they can take seconds, and later commands on the connection do not wait
for them. A failed `gh` answers `forge`.

### reviewThreads

```json
{"type": "reviewThreads", "id": "21", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "21", "ok": true, "data": {"threads": [{"path": "internal/pane/pane_test.go", "line": 88, "comments": [{"author": "octocat", "body": "This sleep is the flake."}], "more": 0}], "changeRequests": [{"author": "octocat", "body": "Wait on the resize event instead."}]}}
```

`threads` are the unresolved review threads; `line` is the line on the
branch's version of the file, the line it was on when GitHub lost it, or 0
for a comment on the whole file. `more` counts the comments past the first
50. `changeRequests` are the standing change requests that have text.

### prPrompt

```json
{"type": "prPrompt", "id": "22", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "what": "failures"}
```

```json
{"type": "result", "id": "22", "ok": true, "data": {"text": "These checks failed on pull request #241:\n- linux: https://github.com/quanticstudios/pitwall/actions/runs/1/job/2 (no log)\n\nFix these and push."}}
```

`what` is `failures` (Send failures to agent) or `review` (Send review
comments to agent). `text` is the message those send, capped at 30 KiB
(`forge.MaxPrompt`), and `""` when there is nothing to send. The client
sends it with `send`, or starts a chat with it as `prompt`; pitwall's
`[git] send_failures_on_fail` still only reaches agent panes.

### mergePR

```json
{"type": "mergePR", "id": "23", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "expectedHead": "eb7213d2f00d4e1c9a0b5c6d7e8f9a0b1c2d3e4f"}
```

```json
{"type": "result", "id": "23", "ok": true}
```

It runs `gh pr merge <number> --repo <owner/name> --<[git] merge_method>
--match-head-commit <head>` in the tab's folder and polls the pull request
again at once, so the list shows it merged. It answers `conflict` when the
pull request is not open. Confirming is the client's, as pitwall's merge
dialog is.

`expectedHead` is required: the head commit the client shows, its list
entry's `pr.head`. It is a [git write](#git) and needs the git.write
scope in every form. Both change v0.5.0, where any token could send it
with only a `sessionId`: a v0.5.0 client gets `refused` with the plain
token and `invalid` with the git.write one, results v0.5.0's schema
already has, and nothing merges. A server that serves no git commands
answers `unsupported`. A frame whose keys do not decode, such as
`"auto": "true"`, or that has a key set to `null`, answers `invalid`, and
nothing merges. It also takes options:

```json
{"type": "mergePR", "id": "24", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "method": "rebase", "auto": false, "expectedHead": "eb7213d2f00d4e1c9a0b5c6d7e8f9a0b1c2d3e4f"}
```

`method` is `merge`, `squash` or `rebase` in place of `[git]
merge_method`. `auto` merges once the checks pass (`gh pr merge --auto`).
`deleteBranch: true` also deletes the branch, as below.

Every merge runs the [git write](#git) checks and pins the pull request
as [editPR](#createpr-editpr-and-refreshpr) does. It also pins its head
commit: GitHub's head must be `expectedHead`, else `conflict`, so a push
after the client looked does not merge unseen. pitwall passes that commit to
`--match-head-commit`. GitHub's branch rules decide whether it merges:
pitwall never passes `--admin`, and a refused merge deletes nothing.

#### deleteBranch

```json
{"type": "mergePR", "id": "26", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "expectedHead": "eb7213d2f00d4e1c9a0b5c6d7e8f9a0b1c2d3e4f", "deleteBranch": true}
```

```json
{"type": "result", "id": "26", "ok": true, "data": {"merged": true, "branchDeleted": true}}
```

A server that serves it lists `deleteBranch` in `welcome.capabilities`
of a connection with the git.write scope; pitwall v0.6.x does on Linux
only. Elsewhere `deleteBranch: true` answers `unsupported`, and nothing
merges. With `auto` it answers `unsupported` too: pitwall would have
nothing to wait on, and a later deletion would act on a branch nobody
looked at. It needs the tab trusted for web access, as a tab the local
user opened in a repo top is; else `refused`, and nothing merges.

After the merge, pitwall:

1. Asks `gh pr view <number> --repo <owner/name> --json
   state,headRefName,headRefOid,isCrossRepository`. A pull request still
   open was only queued; it keeps the branch. One from a fork keeps it
   too: the branch is the contributor's.
2. Takes the remote whose one push URL is `<owner/name>` on GitHub. When
   that repository has no such branch now, GitHub deleted it first, and
   the answer is `branchDeleted: true` whatever would have kept it. It
   keeps the branch while another tab is on it, in the same folder or in
   another clone of the repository (git, asked in the folder the tab's
   first pane is in now and in the one its shell was in at its last
   prompt, says the checkout is on the branch and has a remote whose URL,
   as git rewrites it, is `<owner/name>` on GitHub), since that tab's next
   push would recreate it with no pull request. Linux and macOS read a
   pane's folder from its running process; Windows, where `deleteBranch`
   is `unsupported`, knows only the one its shell last reported at a
   prompt. It also keeps the branch while `git rev-list --count
   <expectedHead>..<branch>` in the tab's repo is above 0, since those
   commits are in no pull request. It keeps the branch when it is the
   repository's default branch, `main` or `master`.
3. Asks `gh pr list --repo <owner/name> --base <branch> --state open`,
   and keeps a branch other open pull requests are based on. GitHub
   decides what a deletion does to them, so this check is best effort.
   It also asks `gh pr list --repo <owner/name> --head <branch> --state
   open`, and keeps a branch that another open pull request, to another
   base, comes from: deleting it would close that pull request. Then it
   checks the other tabs and the local commits again, so a checkout or a
   commit made during these calls keeps the branch too.
4. Deletes it with `git push --porcelain
   --force-with-lease=refs/heads/<branch>:<expectedHead> <url>
   :refs/heads/<branch>`, the guard's deny list checking that exact
   command. The remote deletes it only while it is at `expectedHead`, so
   a push since the merge is never lost. The local branch stays. From
   the tab's repo come the push URL and the local history `git rev-list`
   counts; nothing there reaches the remote. The push, and the `git
   ls-remote` calls that read the branch, the default branch and the
   outcome, run from an empty repo of pitwall's own, so an `insteadOf`, `pushInsteadOf` or
   credential helper the repo gains later cannot move or answer them.
   Only the person's global and system git config applies.

The merge is the commit point: once GitHub reports it merged, the
answer is `ok` with `merged: true`, whatever happens to the branch.
`merged` is `false` when the merge was only queued, and absent when the
`gh pr view` after the merge failed or the request ended first, so
pitwall cannot say. The answer has exactly one of:

| Key | Means |
| --- | --- |
| `branchDeleted: true` | the remote has no such branch now: this push deleted it, or GitHub did first |
| `branchKept: "<why>"` | the branch is on the remote, and pitwall did not delete it: `queued` (with `merged: false`), `fork`, `on in other tabs: review`, `commits past the merged head: 2`, `default branch`, `base of open pull requests: #12, #14`, `head of open pull requests: #15`, `could not check for pull requests based on it`, `could not check for pull requests from it`, `moved`, `no single push URL: ...`, `cancelled`, `unexpected answer from gh`, or git's words |
| `branchUnknown: "<why>"` | the `git ls-remote` that reads the branch before the push, the push, or the `git ls-remote` after it failed, or the request ended during the first one, so pitwall cannot say whether the branch is there; check on GitHub or send the request again |

The request can be sent again. A pull request already merged at
`expectedHead` merges nothing; the answer adds `alreadyMerged: true` and
tries the deletion again. A connection that closes before the merge
merges nothing (`canceled`, or the error of the step it stopped); one
that closes during the merge lets it finish; one that closes after it,
before the push, keeps the branch (`cancelled`), or answers
`branchUnknown` when it closes while pitwall first reads the branch from
the remote; once started, the push
runs to its 30 s deadline. When the
repository's config gained a program-valued key while git ran, the
answer stands and the result carries a `warning`.

### approveWorkflows

```json
{"type": "approveWorkflows", "id": "25", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "expectedHead": "eb7213d2f00d4e1c9a0b5c6d7e8f9a0b1c2d3e4f"}
```

```json
{"type": "result", "id": "25", "ok": true, "data": {"approved": 2}}
```

It approves the workflow runs on the pull request's head that wait for a
maintainer, a fork's or a first-time contributor's: the ones
[prChecks](#prchecks) counts in `workflowApprovalsRequired`. pitwall lists
them with `gh api repos/<owner/name>/actions/runs?status=action_required&head_sha=<head>`,
approves each one whose `head_sha` is that head with `gh api -X POST
repos/<owner/name>/actions/runs/<id>/approve`, and polls the pull request
again at once. `approved` counts them; 0 when none waited.

It is a [git write](#git) and needs the git.write scope, else `refused`.
It runs the git write checks and pins the pull request and its head as
[mergePR](#mergepr) does: `expectedHead` is required (`invalid` without
it), and a head pushed after the client looked answers `conflict` and
approves nothing, so a run on a commit the user has not seen never
starts. A pitwall without `gh`, or whose `gh` is missing or logged out,
answers `unsupported`; GitHub refusing an approval answers `forge`, and
the runs approved before it stay approved. It reads the first 100 waiting
runs on the head.

<a id="control"></a>
## Control

On the [local socket](#local-socket) only (except `hostCheck`, `queueList` and `queueDrop`, which also run over WebSocket), programs drive pitwall's tabs
as its commands for agents do ([agent-skill.md](agent-skill.md)). Each
command does what the CLI command in the table does, with the CLI's own
code, and its result's `data` holds what that command prints.

| Command | CLI | Data on success |
| --- | --- | --- |
| `listTabs` | `pitwall ls --json` | `session`, `tabs` |
| `subscribeTabs`, `unsubscribeTabs` | none | none; `tabs` frames follow |
| `subscribeEvents`, `unsubscribeEvents` | `pitwall events` | none; `event` frames follow |
| `readPane` | `pitwall read` | `text` |
| `scrollback` | `pitwall scrollback` | `text` |
| `waitPane` | `pitwall wait` | `outcome`, and `state`, `question` or `exit` |
| `newTab` | `pitwall new` | `tab`, `pane`, or `tab` and `closed` |
| `splitPane` | `pitwall split` | `pane` |
| `sendPane` | `pitwall send` | none |
| `sendKey` | `pitwall send-key` | none |
| `promptPane` | `pitwall prompt` | none, or with `wait` `outcome` and `reply` or `question` |
| `killTab`, `renameTab`, `detachTab` | `pitwall kill`, `rename`, `detach` | none |
| `focusTab` | `pitwall attach`, without opening a window | none |
| `tabNew`, `tabClose` | `pitwall tab new`, `tab close` in that pane | `tab`, none |
| `setStatus` | `pitwall status` | none |
| `worktreeNew` | `pitwall worktree new` in the repo | `tab`, `pane` |
| `queueAdd`, `queueDrop` | `pitwall queue add`, `queue rm` | none |
| `queueList` | `pitwall queue ls` | `session`, `tasks` |
| `hostCheck` | the check `pitwall new --host` asks a host for (provider-only over WebSocket) | `problems` |
| `adopt` | `pitwall adopt` run in `tab` | `adopted` |

These commands act on this machine only. A request that would start or
change a worker on another host answers `remote` and names the host, so
nothing starts there; use the CLI, or that host's socket.

A program outside a pane has no pane or session of its own, so a request
names them:

- `tab` is a tab's address as `pitwall kill` takes it, the same as
  `pane` without `TAB.N`; `@` and a tab id from `listTabs` works too.
- `pane` is an address as `pitwall read` takes it: `#N` or `N` for a tab's
  main pane, `TAB.N` for its Nth pane, a title or a unique title prefix,
  or `@` and a pane id from `listTabs`, which stays valid while tabs move.
- `session` is a session's id, its exact name or a unique prefix of its
  name. While more than one session is open, an address other than `@` and
  an id needs it, so `#1` cannot reach a tab in another session than the
  one the program meant. `listTabs` and `subscribeTabs` without it take
  the most recently used session, and their data names it.
- A key the command does not take is `invalid` (exact key names; on WebSocket, `hostCheck` takes `provider` only and refuses `cmd` and `env`).

A worker that a tab started on another host (`pitwall new --host`) shows
in `listTabs` as a stale row: `stale: true`, `state: "unknown"`, its
`host`, `addr` `@` and its id, and no panes. This daemon records the
worker but not its state. For its state, forward that host's socket as
in [The local socket](#local-socket) and ask that daemon. An address of
such a worker, or `box:3` for a host's tab, answers `remote` and names
the host.

### listTabs

`tabs` are the rows of `pitwall ls --json`, the same fields with the same
meanings ([agent-skill.md](agent-skill.md)). `children` (a pane id) lists
only the tabs that pane's tab opened, as `ls --children` run in that pane
does; `orphans` lists workers whose parent tab is gone, as
`ls --orphans`. Rows never carry a command line or an environment.

```json
{"type": "listTabs", "id": "c1", "session": "work"}
```

```json
{"type": "result", "id": "c1", "ok": true, "data": {"session": {"id": "4f1c2a9e", "name": "work"}, "tabs": [{"n": 1, "id": "a3f2", "title": "fix-login", "group": "pitwall", "cwd": "/home/me/src/pitwall", "branch": "fix-login", "agent": "claude", "state": "working", "question": "", "exit_code": null, "panes": 1, "detached": false, "pane_list": [{"n": 1, "id": "p7c1", "agent": "claude", "state": "working", "question": "", "exit_code": null, "queued": 0, "since": "2026-11-15T09:12:00Z", "repeats": 0, "repeating": ""}], "parent": "", "since": "2026-11-15T09:12:00Z", "pr_state": "", "quiet_since": null, "repeats": 0, "repeating": "", "status": "", "host": "", "addr": "#1", "stale": false, "away": null}, {"n": 0, "id": "b9e0", "title": "", "group": "", "cwd": "", "branch": "", "agent": "", "state": "unknown", "question": "", "exit_code": null, "panes": 0, "detached": false, "pane_list": [], "parent": "a3f2", "since": null, "pr_state": "", "quiet_since": null, "repeats": 0, "repeating": "", "status": "", "host": "box", "addr": "@b9e0", "stale": true, "away": null}]}}
```

### subscribeTabs and unsubscribeTabs

After its result, `subscribeTabs` pushes a `tabs` frame with the
session's tabs as `listTabs` gives them, then another each time they
change. Changes close together come as one frame, and a client that
reads slowly gets the latest list rather than every one. A second
`subscribeTabs` replaces the first; `unsubscribeTabs` stops them.

```json
{"type": "subscribeTabs", "id": "c2", "session": "work"}
```

```json
{"type": "tabs", "session": {"id": "4f1c2a9e", "name": "work"}, "tabs": []}
```

```json
{"type": "unsubscribeTabs", "id": "c3"}
```

### subscribeEvents and unsubscribeEvents

After its result, `subscribeEvents` pushes one `event` frame for each change
that occurs from then on. Optional `session` filters to one session; optional
`pane` filters to one pane (and tab-level events for that pane's tab, such as
`pr.state` and `tab.closed`). Without either, changes across all sessions are
streamed. A second `subscribeEvents` replaces the first; `unsubscribeEvents`
stops them.

| `event` | When | Fields (besides `type`, `event`, `at`, `session`, `sessionName`) |
| --- | --- | --- |
| `pane.state` | a pane's agent state, detail or agent changes | `tab`, `pane`, `agent`, `state` (`working`, `pending-approval`, `awaiting-input`, `plan-ready`, `done`, `error`, `pr-open`, `parked`, `idle`, `running`, `exited`), optional `detail` |
| `title` | a tab or pane title changes | `tab`, optional `pane`, `title` |
| `tab.opened` | a tab opens | `tab`, optional `pane`, `title`, optional `parent` |
| `tab.closed` | a tab closes | `tab`, `title`, optional `parent` |
| `pr.state` | a tab or worker's pull request state changes | `tab`, optional `parent`, `prState`, `prReason`, optional `prNumber`, `prDetail`, `prUrl` |
| `queued.sent` | a queued message is sent to a pane | `tab`, `pane`, optional `from`, `queued` (remaining count) |
| `queued.dropped` | a queued message is dropped (pane closed, exited, or agent left) | `tab`, `pane`, optional `from`, `queued` (remaining count), optional `detail` |
| `queued.failed` | typing a queued message into a pane failed | `tab`, `pane`, optional `from`, `queued` (remaining count), optional `detail` |
| `turn.end` | an agent's turn finishes | `tab`, `pane`, `agent`, `state` (`done` or `error`), optional `detail` |
| `pane.exited` | a pane's process exits | `tab`, `pane`, optional `agent`, `exitCode` |

```json
{"type": "subscribeEvents", "id": "e1", "session": "work", "pane": "@p7c1"}
```

```json
{"type": "event", "event": "pane.state", "at": "2026-11-15T09:12:51.002Z", "session": "4f1c2a9e", "sessionName": "work", "tab": "a3f2", "pane": "p7c1", "agent": "claude", "state": "pending-approval", "detail": "Bash\ngo test ./..."}
```

```json
{"type": "unsubscribeEvents", "id": "e2"}
```

### readPane and scrollback

`readPane` is the reply the pane's agent last finished, or with `screen`
the text on the pane's screen. `scrollback` is the pane's history and
screen; `lines` keeps only the last lines, at most 10,000. Both take an
optional `format`: `text` (default), `ansi` (ANSI SGR colors) or `html`
(a self-contained `<pre>` snippet with the theme's colors). `readPane`
requires `screen: true` when `format` is `ansi` or `html`. A text over
4 MiB is `tooLarge`: ask for fewer `lines`.

```json
{"type": "readPane", "id": "c4", "session": "work", "pane": "#1", "screen": true, "format": "ansi"}
```

```json
{"type": "result", "id": "c4", "ok": true, "data": {"text": "$ go test ./...\nok  \tgithub.com/quanticstudios/pitwall/internal/web\t1.2s"}}
```

```json
{"type": "scrollback", "id": "c5", "pane": "@p7c1", "lines": 200, "format": "html"}
```

### waitPane

`waitPane` answers once the pane gets to `until`, as `pitwall wait` does:
`done` (its agent finished a turn), `idle`, `blocked` or `exit`. It
remembers what it saw while it waits, so `done` after an interrupted turn
that ended idle still counts. `outcome` says why it ended:

| `outcome` | Means | Also in `data` |
| --- | --- | --- |
| `reached` | the pane got to `until` | `state` |
| `blocked` | its agent waits on a person | `question` |
| `exited` | its process ended | `exit`: `code`, `unknown`, `signal` |
| `closed` | the pane closed without an exit code, on purpose | none |

`exit.code` is the program's own, so a program that exits 2 is `exited`
with `code` 2. `unknown` means the daemon restarted while it ran;
`signal` that a signal ended it, with a negative `code`. With
`timeoutMs`, a wait that has not ended by then answers `timeout`. It is
0 for no timer, or at most 9223372036854 milliseconds. Up to
64 waits can be pending on one connection; more answer `busy`. A client
that closes its sending side gets no result of a pending wait.

```json
{"type": "waitPane", "id": "c6", "session": "work", "pane": "#2", "until": "exit", "timeoutMs": 600000}
```

```json
{"type": "result", "id": "c6", "ok": true, "data": {"outcome": "exited", "exit": {"code": 3, "unknown": false, "signal": false}}}
```

```json
{"type": "result", "id": "c7", "ok": false, "code": "timeout", "message": "timed out after 10m0s"}
```

### newTab

`newTab` opens a tab in `dir`, an absolute path, running `cmd`, a
preset's agent before `cmd`, or a shell, as `pitwall new` does with
`-n` (`name`), `-d` (`detached`), `--preset`, `--model` and `--guard`.
The daemon finds the program on its own `PATH`. `parentPane`, a pane id,
is the agent that asks for the tab, as `$PITWALL_PANE` is for the CLI:
its tab becomes the new tab's parent, and with `[agents] guard_workers`
on, an agent it starts runs under the guard. With `[agents] guard_secrets`
on, the default, the agent starts with `PITWALL_GUARD_SECRETS=1`, which
denies commands that print secrets and never refuses a start.

`startId` is 16 hex digits the client picks, so a request it retries
after a dropped connection, a timeout or a daemon handoff opens one tab:
a retry of a tab that is open answers that tab, and one of a tab that
closed since answers `closed: true`. The tab gets it as its id, so
`@` and it addresses the tab. Without `startId` the daemon picks one.
Successful start identities persist separately from the reopen archive,
so pruning that archive cannot make a retry open another tab. The history
holds at most 65,536 identities. At capacity, a new start drops one whose
tab is neither open nor in the reopen archive. Keep the daemon's saved
state to preserve this guarantee across restarts and handoffs.

The guard follows the CLI: `guard`, or a preset with `guard = true`,
starts the agent with `PITWALL_GUARD=1` once the daemon has checked
that its hooks deny a `git push`. A start the guard cannot cover is
`refused` with the reason and starts nothing.

```json
{"type": "newTab", "id": "c8", "session": "work", "dir": "/home/me/src/pitwall", "cmd": ["claude"], "name": "fix-login", "guard": true, "startId": "9f2c4e1a7b3d5c60"}
```

```json
{"type": "result", "id": "c8", "ok": true, "data": {"tab": "9f2c4e1a7b3d5c60", "pane": "p7c1"}}
```

```json
{"type": "result", "id": "c8", "ok": false, "code": "refused", "message": "guarded tab not started: no settings.json, so pitwall's hooks are not installed in /home/me/.claude; run CLAUDE_CONFIG_DIR=/home/me/.claude pitwall hooks install"}
```

### splitPane, tabNew and the guard

`splitPane` opens a pane beside the active split's last pane of `tab`,
or below it with `down`, running `cmd` or a shell. `tabNew` opens a
shell tab after the tab of `pane`, as `pitwall tab new` run there does.

A tab is guarded when one of its panes started with the guard. There a
split gets `PITWALL_GUARD=1` and the same check as `newTab`, so a split
of an agent the guard covers runs under it, and a split of a shell or
another program is `refused`. `tabNew` from a guarded tab is `refused`,
since its shell is out of the guard's reach.

```json
{"type": "splitPane", "id": "c9", "session": "work", "tab": "#1", "down": true, "cmd": ["make", "test"]}
```

```json
{"type": "result", "id": "c9", "ok": true, "data": {"pane": "p8d2"}}
```

```json
{"type": "tabNew", "id": "c10", "pane": "@p7c1"}
```

### sendPane and promptPane

`sendPane` queues `text` for the pane's agent, as `pitwall send` does;
the daemon types it once the agent sits at its prompt. `fromPane` is the
sending agent's pane id, which the message's header names, and which
may send one pane at most 20 messages until the user types there.
JSON sends also hold at most 20 queued messages per pane across all
connections, including sends without `fromPane`; further sends answer
`busy` until the queue drains.

`promptPane` waits for the agent's turn to end, then types `text`, as
`pitwall prompt` does. Without `wait` it answers once it typed. With
`wait` it answers once the turn the prompt started ends: `outcome`
`reached` with `reply`, the turn's last message, or `blocked` with the
agent's `question`. A blocked agent before the prompt answers `blocked`
too, and nothing is typed. A pane that exits answers as `waitPane`
does. A turn that has not started 30 seconds after the prompt answers
`timeout`, as does the whole of it past `timeoutMs`. Pending prompts
count toward the 64 waits a connection may have.

```json
{"type": "sendPane", "id": "c11", "pane": "@p7c1", "text": "the build is green", "fromPane": "p8d2"}
```

### sendKey

`sendKey` sends single keys by name (`enter`, `esc`, `tab`, `shift+tab`,
`up`, `down`, `left`, `right`, `ctrl+c`, digits, letters, function keys)
encoded against the pane's current terminal modes (DECCKM application cursor
keys, kitty keyboard protocol, etc.), the same way the GUI encodes them.
A guarded tab is refused with `refused`.

```json
{"type": "sendKey", "id": "c11k", "pane": "@p7c1", "keys": ["down", "enter"]}
```

```json
{"type": "promptPane", "id": "c12", "pane": "@p7c1", "text": "run the tests", "wait": true, "timeoutMs": 1800000}
```

```json
{"type": "result", "id": "c12", "ok": true, "data": {"outcome": "reached", "state": "done", "reply": "All 214 tests pass."}}
```

### killTab, renameTab, detachTab and focusTab

These do what `pitwall kill`, `rename` and `detach` do to `tab`.
`killTab` asks nothing first: a pinned tab is `conflict`. `focusTab`
brings a detached tab back and asks the windows showing its session to
show it, as `pitwall attach` does without opening a window.

```json
{"type": "renameTab", "id": "c13", "session": "work", "tab": "#1", "title": "fix-login"}
```

```json
{"type": "killTab", "id": "c14", "tab": "@9f2c4e1a7b3d5c60"}
```

```json
{"type": "detachTab", "id": "c15", "tab": "@9f2c4e1a7b3d5c60"}
```

```json
{"type": "focusTab", "id": "c16", "tab": "@9f2c4e1a7b3d5c60"}
```

```json
{"type": "tabClose", "id": "c17", "pane": "@p8d2"}
```

### setStatus

With `text`, `setStatus` sets the line under the row of the pane's tab;
an empty or missing `text` clears it. With `state`, it reports the
pane's program state instead, as `pitwall status <state>` run in the
pane does, with `app`, `progress` (working or blocked only) and
`message` ([Programs and scripts](agent-report.md#programs-and-scripts)). It stays until another report replaces or clears it, or the pane exits.

```json
{"type": "setStatus", "id": "c18", "pane": "@p8d2", "text": "deploying to staging"}
```

```json
{"type": "setStatus", "id": "c19", "pane": "@p8d2", "state": "working", "app": "deploy", "progress": 40}
```

### worktreeNew

`worktreeNew` opens a tab in a new worktree, `<repo>/.worktrees/<name>`,
as `pitwall worktree new <name>` run in `repo` does: `repo` is an
absolute path in the repository. `from`, `branch` and `pr` pick what it
checks out, as `--from`, `--branch` and `--pr`; with none, a new branch
`name` off the default branch. `cmd` runs in it, or a `preset`'s agent,
or with `lane` (fleet mode) the lane's preset with the words of `cmd` as
one brief; without them the tab opens empty. A lane whose workers start
on another host is `remote`. `guard` and `parentPane` work as for
`newTab`, and the tab joins the group of `parentPane`'s tab; without
`parentPane` it joins the repository's group in `session`, which the
daemon makes when missing. `local` is `--local`: the worker, its later stages,
respawns and fix rounds are told to commit on the branch and not to push or open a
pull request. It needs `agent` or `lane`.

`ticket`, `title` and `stack` name the worker's planned work. A lane may
set `routing` to `static` or `auto` for this launch. `driver` selects a
preset and requires `reason`. Pass `task` to link the new tab to a task
in the plan of `parentPane`'s tab. Retrying the same task returns its open
worker's tab ID. If the worker's tab closed, the retry returns `conflict`.
Remove the task with `fleetSet` and add it again to start a fresh worker.

A worktree that opened but whose setup had a problem answers `ok` with
the problem in `message`, as the CLI prints `#N` and then the problem.

```json
{"type": "worktreeNew", "id": "c20", "repo": "/home/me/src/pitwall", "name": "fix-login", "parentPane": "p7c1", "preset": "safe", "cmd": ["fix the login loop"]}
```

```json
{"type": "worktreeNew", "id": "f7", "repo": "/repo", "name": "demo-1", "parentPane": "p7c1", "lane": "normal", "task": "DEMO-1", "ticket": "DEMO-1", "title": "Fix login", "stack": "fleet/cli", "routing": "auto", "driver": "review", "reason": "Use the review preset for login", "cmd": ["Fix the login loop"]}
```

```json
{"type": "result", "id": "c20", "ok": true, "data": {"tab": "5d0e8a2c9b1f7a34", "pane": "p9a3"}}
```

### queueAdd, queueList and queueDrop

Over WebSocket, `queueList` and `queueDrop` need the
[`fleet.act`](#fleet-act) scope, and `queueAdd` is not served.

`queueAdd` queues `cmd`, or a `preset`'s agent with `cmd` after it, to
start in `dir` once the session's queue has room, as `pitwall queue add`
does with `--preset`, `--model`, `--at`, `--every` and `--worktree`.
`dir` is an absolute path. `queueList` lists the session's queued tasks,
first to start first, each with its `title` (its prompt's first line)
but never its command line or environment. `queueDrop` takes `task` off
the queue: an `id` from `queueList`, or its `n`, which needs `session`
while more than one session is open.

```json
{"type": "queueAdd", "id": "c21", "session": "work", "dir": "/home/me/src/pitwall", "cmd": ["codex", "fix the flaky test"], "at": "02:00"}
```

```json
{"type": "queueList", "id": "c22", "session": "work"}
```

```json
{"type": "result", "id": "c22", "ok": true, "data": {"session": {"id": "4f1c2a9e", "name": "work"}, "tasks": [{"n": 1, "id": "7b2e", "title": "fix the flaky test", "dir": "/home/me/src/pitwall", "group": "pitwall", "worktree": "", "freshWorktree": false, "branch": "", "nextStart": "2026-11-16T02:00:00Z", "repeatMs": 0}]}}
```

```json
{"type": "queueDrop", "id": "c23", "task": "7b2e"}
```

### hostCheck

Available on both the [local socket](#local-socket) and WebSocket, with a
narrower WebSocket surface.

On the **local socket**, `hostCheck` answers what would stop a worker with
these fields from starting on this machine: `cmd` or a `preset`'s agent on
the daemon's `PATH`, its hooks and login, with `guard` the guard's check,
and with `repo` a work tree whose origin git and `gh` can reach. It starts
nothing and enforces exact key names. `dir` and `repo` are absolute or start
with `~/`, the daemon's home folder. `clone` is origin's URL for the fix of
a missing `repo`. Raw git, SSH and `gh` error output is omitted, and
credential patterns in the remaining messages are redacted.

On **WebSocket**, `hostCheck` takes `provider` only (a provider id from
`listProviders`), resolves the executable from the daemon's own
configuration and `PATH`, and reports missing executables and confirmed
sign-outs using the same cached probes as `listProviders`. An empty
`problems` array can also mean the CLI's sign-in state was `unknown`. A
WebSocket request carrying `cmd` or `env` is refused with `invalid`, and
`repo` runs no git or GitHub command and no dry-run push.

Each problem has `what`, a `fix` and `warn`: with `warn` the worker would
start without it. The whole check has a 30-second deadline, including git
config reads and hook probes; cancelled subprocess pipes have at most one
second to close.

```json
{"type": "hostCheck", "id": "c24", "cmd": ["claude"], "guard": true, "repo": "~/src/pitwall"}
```

```json
{"type": "hostCheck", "id": "c24b", "provider": "claude"}
```

```json
{"type": "result", "id": "c24", "ok": true, "data": {"problems": [{"what": "claude is not on the daemon's PATH", "fix": "install it, or add its folder to the PATH pitwall's daemon starts with (docs/remote.md)", "warn": false}]}}
```

### adopt

`adopt` makes `tab` the parent of orphans of its session, the tabs whose
parent tab is gone, as `pitwall adopt` run in that tab does: those
`ids` lists (from `listTabs` with `orphans`), or `all`. `all` skips
`tab` itself and its own ancestors. A worker on another host is
`remote`, and `all` while one is an orphan changes nothing; adopt those
with the CLI. This daemon does not see the tabs of a session it no
longer has on other hosts, which `pitwall adopt --all` also takes.

```json
{"type": "adopt", "id": "c25", "tab": "@9f2c4e1a7b3d5c60", "all": true}
```

```json
{"type": "result", "id": "c25", "ok": true, "data": {"adopted": ["b9e0"]}}
```

`docs/examples` has two clients that list the tabs and read a pane:
[`control.py`](examples/control.py) (Python, standard library) and
[`control.sh`](examples/control.sh) (bash, `socat` and `jq`).

## Git reads

These commands read the live tab's repository. Pitwall refuses a home-directory
repository or a live folder that has moved to another repository.
Each command takes a `sessionId` and returns a data object named for the command. Look for each
command in the welcome frame's `capabilities` before using it.

`gitFiles` returns metadata. `gitDiff` returns patch text. Both take a
`scope`.

- `branch` compares the worktree with its merge base against `base`.
  Omit `base` to use the repository's default branch. The reply includes
  the chosen `base`.
- `uncommitted` compares HEAD to the index and the index to the worktree
  separately. `gitFiles` returns `staged` and `unstaged` lists.
  `gitDiff` returns `stagedPatch` and `unstagedPatch`.
- `commit` takes a full or abbreviated `commit` SHA and compares that
  commit with its first parent, or an empty tree for the initial commit.

Each metadata entry has `path`, `status`, `add` and `del`. Renamed and
copied files also have `from`. Binary files count zero lines.
The branch and commit scopes return tracked metadata under `files` and
the patch under `patch`.

Send `paths` to filter to literal repository-relative paths. For a rename,
include both paths to see its complete patch. An empty list selects the
whole repo. A request can list up to 1,000 paths, each at most 4,096
bytes and 256 KiB together. Send
`ignoreWhitespace: true` to pass Git's `-w`. An unknown base, ref or
commit returns `not-found`.
`gitDiff` also takes `contextLines` from 0 to 10,000, with 3 as the default.

```json
{"type": "gitFiles", "id": "g1", "sessionId": "s1", "scope": "branch", "base": "origin/main"}
```

```json
{"type": "result", "id": "g1", "ok": true, "data": {"gitFiles": {"base": "origin/main", "files": [{"path": "main.go", "status": "modified", "add": 2, "del": 1}], "untracked": [{"path": "notes.txt", "status": "untracked"}]}}}
```

```json
{"type": "gitDiff", "id": "g2", "sessionId": "s1", "scope": "uncommitted", "paths": ["notes.txt"], "contextLines": 0}
```

```json
{"type": "result", "id": "g2", "ok": true, "data": {"gitDiff": {"stagedPatch": "", "unstagedPatch": "", "untracked": [{"path": "notes.txt", "text": "Draft\n", "truncated": false}]}}}
```

`untracked` lists matching unignored files in the branch and uncommitted
scopes. The commit scope returns an empty list. `gitDiff` may include
`text`, or base64 `data` with `mimeType`, for untracked regular files.
A reply includes at most 1 MiB of raw untracked data in total.
`truncated` marks a partial body. A path-only entry means the body was
unavailable or the budget was exhausted. A patch larger than 1 MiB
returns `tooLarge`. Request fewer paths to fetch smaller patches.

`gitCommits` walks history from HEAD. `limit` defaults to 50 and accepts
1 through 200. It returns an ISO timestamp in `authoredAt` and Git's
relative time in `relative`. `truncated` indicates more commits exist.

```json
{"type": "gitCommits", "id": "g3", "sessionId": "s1", "limit": 1}
```

```json
{"type": "result", "id": "g3", "ok": true, "data": {"gitCommits": {"commits": [{"sha": "4f1c9a0d2b7e6f8a1c3d5e7f9a0b2c4d6e8f0a1b", "shortSha": "4f1c9a0", "subject": "Edit README", "authoredAt": "2026-10-30T09:10:02Z", "relative": "2 hours ago"}], "truncated": true}}}
```

`gitFileContents` reads a regular file by repository-relative `path`.
Use `ref` for a committed version. Omit it for a tracked or unignored
worktree file. Symlinks and Git metadata are unavailable. The command
reads up to 1 MiB. A range uses a one-based `startLine` and a
`lineCount` of 1 through 1,000. If only one is supplied, the other
defaults to line 1 or 200 lines. Ranges return text only and
`truncated` indicates there is more content after the returned slice or
the byte limit was reached. Read binary images without a range to get
base64 `data` and `mimeType`.

```json
{"type": "gitFileContents", "id": "g4", "sessionId": "s1", "ref": "HEAD", "path": "README.md", "startLine": 2, "lineCount": 1}
```

```json
{"type": "result", "id": "g4", "ok": true, "data": {"gitFileContents": {"text": "Second line\n", "startLine": 2, "truncated": true}}}
```

<a id="git"></a>
## Git

These commands work on the git checkout of a chat's tab: its branches,
status, commits, pushes and pull request. None of them takes a folder, a
program or a flag. pitwall finds the checkout from the chat, so a command
cannot reach another repository. Every `git` runs as pitwall's own does:
no repository hook, filter, `fsmonitor` or other program the repository's
config names runs, and neither git nor `gh` asks for anything: no
terminal prompt, no askpass program and no credential manager window, so
a remote that wants a password answers `conflict`. Like the
[pull request commands](#pull-requests) they answer from a goroutine, and
a failed `git` answers `conflict` with git's words, any user info in a URL
cut out.

### The git.write scope

Who may send what:

| Command | Plain token, browser session, paired phone | `gitWriteToken` |
| --- | --- | --- |
| `listRefs`, `gitStatus`, `prChecks`, `refreshPR` | yes | yes |
| every other command in this section, `mergePR` and `approveWorkflows` | `refused` | yes |
| [`deleteChat`](#deletechat) | `refused` | yes |
| [`exportHandoff`](#exporthandoff-and-moveworkspace) | `refused` | yes, on Linux |

The reads show what the session list already shows any token (the pull
request, its checks) plus the checkout's branch, files and redacted push
URL, and `refreshPR` only asks for the poll pitwall runs anyway, so they
need no scope. Only one token carries the scope: the `gitWriteToken` that
`pitwall web token --grant git.write` adds to `web.json`. It also does
everything the plain `token` does. The plain token, a browser session's
token and a paired phone never get the scope, and neither does the
[local socket](#local-socket), which serves none of these commands.
`pitwall web token --revoke git.write` takes the token away, and
`--rotate` replaces it along with the plain one. Connections already open
keep what they had until they close.

A connection with the scope finds `git.write` and the write commands in
`welcome`'s `capabilities`. Without it they are left out, and sending one
answers `refused`.

Before a write, pitwall checks three things, in this order:

- No other git write runs in the checkout; else `busy`.
- No chat or agent pane in the same checkout has a turn running,
  the chat's own included; else `busy`, naming them. The write and the
  turns share one lease per checkout: a turn that would start while the
  write runs, in a chat or as a prompt typed into an agent's pane, waits
  in its queue and starts when the write ends, and a write sent while a
  turn is starting answers `busy`. A prompt typed into an agent's pane
  keeps writes out for 5 seconds, time for the agent to report it works.
- In a guarded tab, each command the write runs, exactly as it runs it
  (such as `git add -A -- notes.txt`, `git commit --file=- --only --
  notes.txt` or `gh pr merge 241 --repo o/r --squash --match-head-commit
  eb72…`), is not on the guard's deny list or `[agents] guard_deny`;
  else `refused` with the guard's words, before that command starts. A
  `gitCommit` of paths checks its commit before it stages them, so a
  refused commit leaves nothing staged. Pushes, `createPR` and merges are
  on the built-in list, so a guarded tab leaves them to the person at
  pitwall.

<a id="scopes"></a>
### Other scopes

Every scope past `git.write` and [`fleet.act`](#fleet-act) is off until the
user grants it by name, and has a token of its own in `web.json`'s
`scopeTokens`:

| Scope | Allows |
| --- | --- |
| `agent.requests` | [`answerRequest`](#agent-requests) |
| `accounts.write` | [`addAccount`, `removeAccount`](#accounts) |
| `ignored.files` | [`files`](#clone-files) in `gitClone`, on a connection that has `git.write` too |

`pitwall web token --grant agent.requests` adds the token, `--revoke`
takes it away and `--rotate` replaces every token there is. A client sends
such a token as `hello`'s `token`, where it also does everything the plain
one does, or adds it to any other in `hello`'s `scopeTokens`:

```json
{"type": "hello", "protocol": 1, "token": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", "scopeTokens": ["1f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"], "client": {"name": "arke", "version": "1"}}
```

An entry of `scopeTokens` may be the `gitWriteToken` or the
`fleetActToken` too. One that carries
no scope adds nothing and ends nothing. `welcome`'s `capabilities` names
each scope the connection got and its commands; without the scope they are
left out and answer `refused`. A browser session, a paired phone and the
[local socket](#local-socket) never get one. Connections already open keep
what they had until they close. A server older than `scopeTokens` ignores
the key, and its `capabilities` say so.

### listRefs

```json
{"type": "listRefs", "id": "g1", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "query": "fix", "limit": 2}
```

```json
{"type": "result", "id": "g1", "ok": true, "data": {"refs": [{"name": "fix-resize", "remote": false}, {"name": "origin/fix-flake", "remote": true}], "defaultBranch": "origin/main", "github": true, "nextOffset": 2}}
```

Local branches come first, then remote ones, each in git's order. `query`
keeps names that hold it, in any case. `limit` is 1 to 500, 100 when left
out; `nextOffset` is the `offset` of the next page, left out on the last.

### gitStatus

```json
{"type": "gitStatus", "id": "g2", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "g2", "ok": true, "data": {"gitStatus": {"root": "/home/me/pitwall/.worktrees/fix-resize", "branch": "fix-resize", "detached": false, "head": "eb7213d2f00d4e1c9b0a5f3c2d1e0f9a8b7c6d5e", "upstream": "origin/fix-resize", "ahead": 1, "behind": 0, "remote": "origin", "remoteUrl": "https://github.com/quanticstudios/pitwall.git", "defaultBranch": "main", "files": [{"path": "internal/pane/pane.go", "index": "M", "worktree": "."}, {"path": "notes.txt", "index": "?", "worktree": "?"}], "hooks": ["pre-push"]}}}
```

`index` and `worktree` are git's porcelain letters for each side: `M`,
`A`, `D`, `R`, `C`, `T`, `U`, `.` for unchanged, `?` for untracked. A
rename has `from`. `remoteUrl` is the URL `gitPush` pushes to, without
user info. `hooks` are the repository's own hooks, which pitwall never
runs: a client can warn that a `pre-commit` or `pre-push` check is
skipped.

### switchBranch and createBranch

```json
{"type": "switchBranch", "id": "g3", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "branch": "fix-flake"}
```

```json
{"type": "createBranch", "id": "g4", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "branch": "fix-resize", "base": "origin/main"}
```

Both answer `ok` with no data. `switchBranch` checks out a local branch, or
makes a local one tracking `origin/<branch>` when only origin has it.
`createBranch` starts from `base`, or HEAD, without an upstream. git
refuses when local changes would be lost.

### gitStage and gitCommit

```json
{"type": "gitStage", "id": "g5", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "paths": ["internal/pane/pane.go"], "unstage": false}
```

```json
{"type": "gitCommit", "id": "g6", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "expectedBranch": "fix-resize", "message": "Wait on the resize event", "paths": ["internal/pane/pane.go"]}
```

```json
{"type": "result", "id": "g6", "ok": true, "data": {"head": "4f1c2b3a5d6e7f8091a2b3c4d5e6f708192a3b4c"}}
```

Paths are relative to the repository root and are names, never patterns.
pitwall refuses one that leaves the repository, through `..` or a
symbolic link. `gitStage` stages paths as they are on disk, a deleted one
as gone; with `unstage` it puts them back as HEAD has them. `gitCommit`
with `paths` commits those paths as they are on disk and leaves anything
else staged as it is; without `paths` it commits what is staged. Each
path must name one file the index or HEAD has, a deletion `git rm`
staged included; `./file.txt` is `file.txt`. A new file answers
`invalid` (stage new files first, with `gitStage`), and so do a folder,
a file in a merge conflict, one a sparse checkout skips and a message
that is only whitespace; nothing is written. git commits the paths from
an index of its own (`git commit --only`) and changes the real one only
once the commit is made, so a commit git refuses leaves the index as it
was. It refuses when the checkout is not on `expectedBranch`, the branch the
client shows. A repository whose own config sets a filter (`git-crypt`)
refuses both: do that in a terminal.

### gitPush and gitPull

```json
{"type": "gitPush", "id": "g7", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "expectedBranch": "fix-resize", "expectedUrl": "https://github.com/quanticstudios/pitwall.git", "expectedHead": "4f1c2b3a5d6e7f8091a2b3c4d5e6f708192a3b4c"}
```

```json
{"type": "gitPull", "id": "g8", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "expectedBranch": "fix-resize"}
```

`gitPush` pushes HEAD to the branch of the same name on the branch's
remote (origin when it has none) and makes that its upstream. It never
forces, so a push that is not a fast-forward answers `conflict`. It
refuses the default branch of the repository it pushes to, which it asks
that repository for (`git ls-remote --symref`) rather than trusting a
local `origin/HEAD` that can be stale or missing, and it refuses `main`
and `master`: changes reach those through a pull request. When that
repository does not say which branch is its default, it does not push,
nor to a remote with more than one push URL, since git would push to
each and pitwall asks only one for its default. `expectedUrl` and
`expectedHead`, from `gitStatus`, pin where it pushes and what; the push
refuses when either moved. `gitPull` fast-forwards the branch to its
upstream and refuses when it would merge or rebase.

### gitInit

```json
{"type": "gitInit", "id": "g9", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

It runs `git init` in the chat's folder, and answers `conflict` when the
folder is already in a repository.

### createPR, editPR and refreshPR

```json
{"type": "createPR", "id": "g10", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "title": "Wait on the resize event", "body": "Fixes the flaky resize test.", "base": "main", "draft": true}
```

```json
{"type": "result", "id": "g10", "ok": true, "data": {"url": "https://github.com/quanticstudios/pitwall/pull/242"}}
```

```json
{"type": "editPR", "id": "g11", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "draft": false}
```

```json
{"type": "refreshPR", "id": "g12", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

`createPR` runs `gh pr create` for the chat's branch, which must not be
the default one; `base` is the repository's default when left out.
`editPR` marks the tab's pull request ready (`draft: false`) or back to a
draft. Both poll the pull request again, so `sessionsChanged` shows it.
Every `gh` they run names the repository with `--repo`: the one pitwall's
own pull request poll reads for the checkout, never `GH_REPO` or a
repository `gh` would pick itself. `editPR` and `mergePR` first check
that the checkout is still on the tab's branch and that the pull request
the client saw is in that repository, by its URL. Then they ask GitHub
for that branch's pull request, and answer `conflict` when it is not the
open one the client saw by number. `refreshPR` only does that
poll, with no `gh` call of its own; it answers `unsupported` when this
pitwall does not poll pull requests.

### prChecks

```json
{"type": "prChecks", "id": "g13", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "g13", "ok": true, "data": {"prChecks": {"number": 241, "head": "eb7213d2f00d4e1c", "checks": [{"name": "linux", "state": "fail", "status": "failure", "url": "https://github.com/quanticstudios/pitwall/actions/runs/1/job/2", "workflow": "CI", "startedAt": "2026-10-30T09:20:11Z", "completedAt": "2026-10-30T09:24:52Z"}, {"name": "deploy", "state": "fail", "status": "action-required", "url": "", "workflow": ""}], "workflowApprovalsRequired": 1, "fetchError": "rate-limited"}}}
```

The list's `pr.checks` keep their four states, so a client that knows only
those keeps working. A client whose `hello` has `"capabilities":
["richChecks"]` gets each one's `status`, `url`, `workflow`, `startedAt`
and `completedAt` in the list too, each when known; `welcome` lists
`richChecks` when the server has pull requests. `prChecks` reads the same poll in full: `status` is
GitHub's own outcome, `pending`, `action-required`, `success`, `failure`,
`cancelled`, `skipped` or `neutral`, with the check's page, its Actions
workflow when GitHub's CLI names it, and its times. `workflowApprovalsRequired`
counts checks waiting on a maintainer. `fetchError` is why the last poll
failed, `no-gh`, `rate-limited` or `failed`; the checks are then from the
poll before it. It answers `not-found` when the tab's branch has no pull
request.
<a id="worktrees"></a>
## Worktrees, setup and handoff

These commands manage a chat's worktree, a repo's worktree settings, and
chats that move between folders and machines. The server lists them in
`capabilities` only when it serves them. Each one runs on its own, so a
slow git or setup command does not hold up the connection's other
commands.

A paired phone or a remote server can send any of them, so they follow
these rules:

- A command that names a repo by `root` takes only a repo pitwall has a
  tab in, or a git group's root (else `not-found`). An archived chat's
  folder never adds one. Neither does an imported chat's, even once
  `unarchive` opens a tab there, or a fork of it.
- Nothing a web client sends deletes a worktree or a chat for good, or
  runs a setup or teardown command. Between a preview and the action,
  what the preview showed can change, and a command runs in files an
  agent wrote. Those commands answer `unsupported`. Remove a worktree or
  run its setup from the sidebar or a terminal on the machine. No part
  of pitwall deletes a chat for good; `archive` puts one away.

### queryWorktree

```json
{"type": "queryWorktree", "id": "w1", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "w1", "ok": true, "data": {"worktree": {"path": "/home/me/src/app/.worktrees/fix-login", "owned": true, "archived": false, "root": "/home/me/src/app", "branch": "fix-login", "changed": ["src/login.ts"], "unmerged": true, "usedBy": [], "teardown": "", "teardownSkipped": "docker compose down", "setup": "pnpm install", "setupFromRepo": false}}}
```

What the chat's folder holds. It changes nothing. The chat may be live or
archived. `owned` is false, with only `path` and `archived`, when the
folder is not a worktree pitwall made. `changed` is what `git status`
lists. `unmerged` is true when the branch has commits the default branch
lacks. `usedBy` names other tabs inside the worktree, or with a running
pane whose last known folder is inside it. `teardown` is always `""`;
`teardownSkipped` is the teardown removal from the sidebar would run. An
imported chat's worktree answers `not-found` unless the repo it is of
has a tab.

### listOrphanWorktrees

```json
{"type": "listOrphanWorktrees", "id": "w2", "root": "/home/me/src/app"}
```

```json
{"type": "result", "id": "w2", "ok": true, "data": {"orphans": [{"root": "/home/me/src/app", "path": "/home/me/src/app/.worktrees/old-idea", "branch": "old-idea", "dirty": false, "owned": true, "teardown": "", "committedAt": "2026-12-01T09:30:00Z", "sessionId": "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d"}]}}
```

The worktrees under `.worktrees` that no tab or running pane uses. Without `root` it looks
in every repo pitwall has a tab in. It only reads: git runs without
optional locks, so not even an index is refreshed, and a worktree whose
folder is gone stays registered until the sidebar's cleanup prunes it. `owned`
says whether pitwall made it. `sessionId` is the archived chat
that was in it. `issues` names repos that could not be read.

### removeWorktree

```json
{"type": "removeWorktree", "id": "w3", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "removeBranch": true}
```

```json
{"type": "result", "id": "w3", "ok": true, "data": {"confirm": {"command": "removeWorktree", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "path": "/home/me/src/app/.worktrees/feat", "branch": "feat", "head": "4f2a9c1e7b3d5a8f0c6e2b9d1a4f7c3e5b8d0a2c", "changed": [], "unreached": [], "running": false, "users": [], "teardown": "", "teardownSkipped": "make clean", "trash": "/home/me/src/app/.worktrees/.trash", "purgeAfter": "2026-12-28T10:00:00.000Z", "token": "9c2e5a7b1d4f8e0a3c6b9d2f5a8e1c4b", "expiresAt": "2026-12-21T10:02:00.000Z"}}}
```

```json
{"type": "removeWorktree", "id": "w4", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "removeBranch": true, "confirm": "9c2e5a7b1d4f8e0a3c6b9d2f5a8e1c4b"}
```

```json
{"type": "result", "id": "w4", "ok": true, "data": {"removal": {"removed": true, "trash": "/home/me/src/app/.worktrees/.trash/feat-3a7c9e1f", "purgeAfter": "2026-12-28T10:00:05.000Z", "recoveryRef": "refs/pitwall/removed/feat-b2d4f6a8", "movedFrom": [], "notice": "processes pitwall cannot see, such as an agent's tool, an editor or a dev server, keep running in the moved tree; their writes land in the trash and are purged with it"}}}
```

Removes the worktree a chat's tab is in. It needs the `git.write`
scope and is served on Linux only: elsewhere it answers `unsupported`,
and capabilities list it only on Linux and with the scope. Without
`confirm` it changes nothing and answers a preview with a token that
lasts 2 minutes and works once; send the same command with `confirm` to
remove. A preview of a worktree with `changed` files needs `force` to
confirm, and `force` also interrupts a running turn.

A web removal deletes nothing at confirm time. Under the checkout lease
pitwall moves the worktree, in one rename, into
`<repo>/.worktrees/.trash/<name>-<random>`, writes git's admin files so
the worktree shows locked and `git worktree prune` keeps it, closes the
chat's tab, which archives its chat, and runs no teardown. With
`removeBranch` the branch is deleted only at the commit the preview saw,
and only while the worktree was still on it when it moved; one moved, or
left for another branch even at the same commit, or changed after it
moved and before a removal cut short is finished, is kept, and
`branchKept` says why.
`recoveryRef` keeps HEAD when commits only the worktree reached, when its
branch went, or when HEAD moved since the preview (`headMoved`). The
answer names it only once pitwall read it back at that commit: with a
`warning` it may be missing, and the next start makes it. A trash
sweeper deletes the files 7 days after the removal, `purgeAfter`;
recovery refs stay until the person deletes them.

Only a worktree this pitwall made and recorded can be removed, through a
tab trusted for web access: a worktree made by hand answers `refused`,
whatever its admin folder says. Other answers: `conflict` when the
worktree changed since the preview, holds a live pane, is renamed or
replaced in between, or another confirm already moved it (the token is
used either way, by any confirm that names it), `busy` for a running turn
without `force`, `unsupported` in a reftable repo. The preview's `users`
are the live panes whose folder, read from their process, is in the
worktree.

The rename is the commit point. A step after it that does not finish
answers `ok: true` with a `warning`, skips the steps after it, so no
branch goes before its recovery ref, and pitwall finishes them at its
next start:

```json
{"type": "result", "id": "w5", "ok": true, "warning": "the worktree is in the trash, but pitwall did not finish: step 4: the moved tree's .git does not lead to its admin folder; it finishes at its next start", "data": {"removal": {"removed": true, "trash": "/home/me/src/app/.worktrees/.trash/feat-3a7c9e1f", "purgeAfter": "2026-12-28T10:00:05.000Z", "movedFrom": [], "notice": "processes pitwall cannot see, such as an agent's tool, an editor or a dev server, keep running in the moved tree; their writes land in the trash and are purged with it"}}}
```

### deleteChat

```json
{"type": "deleteChat", "id": "w5", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "w5", "ok": true, "data": {"confirm": {"token": "8d1e4b7a2c5f9e0d3a6b1c4e7f2a5d8b", "expiresAt": "2026-12-21T10:02:00.000Z", "command": "deleteChat", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "path": "/home/me/src/app", "title": "Fix the login form", "archived": true, "running": false}}}
```

```json
{"type": "deleteChat", "id": "w6", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "confirm": "8d1e4b7a2c5f9e0d3a6b1c4e7f2a5d8b"}
```

```json
{"type": "result", "id": "w6", "ok": true, "data": {}}
```

Deletes a chat for good, in two steps. It needs the
[`git.write` scope](#the-gitwrite-scope): a connection without it does not
find `deleteChat` in `capabilities` and gets `refused`.

Without `confirm` nothing changes, and the answer is a preview with a
token that works once, for two minutes. `archived` says whether the chat
is archived; `running` whether a turn runs in a live one. The token binds
what the preview saw: an archived chat's generation, which every import,
archive, unarchive and delete of that chat moves, failed ones included,
and a live chat's last delta and whether a turn runs.

With `confirm`:

- A live chat with a running turn answers `busy`, unless `force` is true,
  which interrupts the turn first. A pinned tab answers `conflict`.
- A live chat is archived as [`archive`](#archive-and-unarchive) does, then deleted.
  A message sent to it meanwhile starts no turn and answers `conflict`.
- Anything that touched the chat since the preview (an import, an
  unarchive and a turn, a new delta) answers `conflict` and deletes
  nothing. So does a used or expired token. A token is used by its first
  confirm, whatever that confirm answers. Send `deleteChat` without
  `confirm` for a new preview.
- A second confirm for a chat another confirm is deleting answers
  `conflict` and leaves the first one's delete as it is.
- A cancel, or a failure before the commit point, deletes nothing: a live
  chat stays live, and one whose tab had closed opens again in a new tab.
- Once deleted, `read` and `unarchive` answer `not-found` and the chat is
  in no listing. Its worktree stays for the sidebar to remove.

The commit point is the archive folder's rename to a name no listing
shows. If removing its files then fails, the answer is still `ok`, with
`warning` "some of the chat's files are left; the next start removes
them", and the next start does.

| Result | When |
| --- | --- |
| `ok`, `data.confirm` | no `confirm`: the preview |
| `ok`, `data` empty | deleted; `warning` when files are left for the next start |
| `refused` | the connection lacks `git.write` |
| `invalid` | `sessionId` is not a chat id |
| `not-found` | no chat with that id, live or archived |
| `busy` | a turn runs and `force` is not true |
| `conflict` | the token is used, expired or for something else; the chat changed since the preview; another confirm is deleting it; the tab is pinned |
| `canceled` | the command was cancelled before the commit point; the chat is kept |
| `unsupported` | the daemon keeps no chats on disk, or the file system cannot rename without replacing |

### worktreeSetup and cancelWorktreeSetup

```json
{"type": "worktreeSetup", "id": "w7", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "w7", "ok": false, "code": "unsupported", "message": "pitwall runs worktree setup only from this machine: a web client cannot approve a command that runs in files an agent wrote"}
```

pitwall does not run a worktree's setup for a web client, and the server
does not list `worktreeSetup` or `cancelWorktreeSetup` in `capabilities`;
both answer `unsupported`:

```json
{"type": "cancelWorktreeSetup", "id": "w9", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

Setup runs in the worktree's files, which the chat's agent writes, and
the token from a preview proves only that the client that asked sent it
back. A chat that `start` made with `worktree` or `branch` says in its
`message` that setup did not run. Run it from a terminal on the machine.

### worktreeConfig and setWorktreeConfig

```json
{"type": "worktreeConfig", "id": "w10", "root": "/home/me/src/app"}
```

```json
{"type": "result", "id": "w10", "ok": true, "data": {"worktreeConfig": {"root": "/home/me/src/app", "file": ".pitwall/worktree.toml", "settings": {"portBase": 3000, "portStep": 10, "copy": [".env"], "link": [], "sparseCheckout": [], "submodules": "none", "setup": "pnpm install", "setupFromRepo": false, "teardown": "", "teardownFromRepo": false}, "repo": {"copy": [".env"]}, "gitDefaults": {"mergeMethod": "squash", "archiveOnMerge": false}, "repoGit": {"supported": false, "reason": "pitwall has no per-repo [git] settings: gitDefaults are this machine's config.toml, which only the machine edits"}, "issues": []}}}
```

`settings` are a repo's worktree settings as they apply: `[worktrees]` in
`config.toml` with the repo's `.pitwall/worktree.toml` over it. `repo` is
what the repo's file sets. `gitDefaults` is `[git]` from `config.toml`.
pitwall has no per-repo `[git]` settings, which `repoGit` says. `issues`
are problems in the repo's settings. `sessionId` in place of `root` names
the chat's repo.

```json
{"type": "setWorktreeConfig", "id": "w11", "root": "/home/me/src/app", "settings": {"portStep": 20, "copy": [".env", ".env.local"], "submodules": "init", "link": null}}
```

`setWorktreeConfig` sets keys of the repo's `.pitwall/worktree.toml` and
answers as `worktreeConfig` does. `null` removes a key, so it falls back to
`config.toml`. The file keeps its other lines and comments. It takes
`portBase`, `portStep`, `copy`, `link`, `sparseCheckout` and `submodules`
(`none`, `init` or `recursive`: whether a new worktree checks out its
submodules). `setup` and `teardown` are not settable here. A value the
settings refuse, a `copy` or `link` path outside the repo, or a `.pitwall`
that is a symlink answers `invalid`, and the file stays as it was. `git`
answers `unsupported`.

### listTranscripts and importTranscript

```json
{"type": "listTranscripts", "id": "w12", "provider": "claude", "dir": "/home/me/src/app", "limit": 20}
```

```json
{"type": "result", "id": "w12", "ok": true, "data": {"transcripts": [{"provider": "claude", "path": "/home/me/.claude/projects/-home-me-src-app/5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d.jsonl", "providerSessionId": "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d", "dir": "/home/me/src/app", "title": "Fix the login form", "updatedAt": "2026-12-01T10:00:05.000Z", "sizeBytes": 48211}]}}
```

The Claude Code and Codex sessions on this machine, newest first:
`projects/*/*.jsonl` under Claude Code's config folder, and
`sessions/**/rollout-*.jsonl` under `CODEX_HOME`, for the daemon's own
account only: a chat does not keep a `[profiles]` account, so it could not
resume one's session. `provider` and `dir` filter; `limit` is 50 by default
and 500 at most. Only the newest 2000 transcripts are read.

```json
{"type": "importTranscript", "id": "w13", "provider": "claude", "path": "/home/me/.claude/projects/-home-me-src-app/5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d.jsonl"}
```

```json
{"type": "result", "id": "w13", "ok": true, "data": {"sessionId": "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d", "imported": true}}
```

`importTranscript` reads the transcript into an archived chat, as
[`import`](#import) stores one. The chat id is the provider's session id;
an id that is here already, live or archived, answers `conflict`.
`unarchive` opens it in the transcript's folder, and its next message
resumes that provider session.

- `path` must be a file under the transcript folders, read through a
  handle rooted there: a symlink out of them answers `invalid`.
  `listTranscripts` reads each file's first lines the same way.
- The import reads the transcript and nothing it points to: the Codex
  reader opens no local image a line names, so they stay out of the chat.
  A FIFO or other file that is not a regular one answers `invalid` at
  once.
- A transcript over 64 MiB answers `tooLarge`, and so does one whose chat
  passes 64 MiB as it is read. Two imports run at once; a third answers
  `busy`.
- The chat's folder adds no repo a client may name, even once it is
  unarchived, and even when it is a worktree pitwall made. An archive
  `import` made before this release counts as imported too.
- `import` never replaces a chat `importTranscript` made.
- Antigravity answers `unsupported`.

### exportHandoff and moveWorkspace

```json
{"type": "exportHandoff", "id": "w14", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "w14", "ok": true, "data": {"handoff": {"chat": {"sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "dir": "/home/me/src/app", "provider": "claude", "model": "claude-opus-5-5", "effort": "", "permissionMode": "default", "title": "Fix the login form", "pinned": false, "createdAt": "2026-12-01T09:00:00.000Z", "updatedAt": "2026-12-01T10:00:00.000Z", "snapshot": {}}, "git": {"format": 1, "objectFormat": "sha1", "capture": "per-file", "branch": "fix-login", "head": "eb7213d2f00d5c0de1a2b3c4d5e6f708192a3b4c", "base": "05cf8bd1c0de4e5f6a7b8c9d0e1f2a3b4c5d6e7f", "bundle": "IyB2MiBnaXQgYnVuZGxlCg==", "patch": "ZGlmZiAtLWdpdCBhL3NyYy9sb2dpbi50cw==", "submodules": ["vendor/lib"]}}}}
```

`exportHandoff` gives a live chat and its repo's git state, for a client to
carry the work to another machine. It needs the
[git.write scope](#the-gitwrite-scope), since it carries uncommitted files
off the machine, and is served on Linux only: on macOS and Windows it
answers `unsupported` and is not in `capabilities`.

- The chat must be live, in a tab trusted for web access: a tab the
  local user opened in the repo top, or a web tab in exactly that folder.
  An archived chat, a chat whose folder came from an import, and any other
  tab answer `refused`. A running turn answers `busy`.
- `chat` holds the fields of an `import` command for the chat. `snapshot`
  is the chat's whole snapshot (shortened here).
- `git.bundle` is a git bundle of the commits since `base`: the merge base
  with the branch's upstream, else with origin's default branch, `main` or
  `master`, always a remote's ref, which the receiving side can fetch. With
  none of those, `base` is left out and the bundle holds the whole history.
  Its one ref is `HEAD` at `head`.
- `git.patch` is every change not committed, untracked files included, as
  a binary diff against `head`, holding the bytes `git add -A` would store:
  pitwall applies git's end-of-line rules (`core.autocrlf`, the `text`,
  `eol` and `crlf` attributes) itself, so the patch applies alike on Linux,
  macOS and Windows. Ignored files stay behind. Both are base64.
- No program of the repo's runs: pitwall never runs `git add`, reads each
  file through handles without following a link, and builds the patch's
  tree in an index of its own. Git reads a copy of the repo's index, made
  through the git folder's handle; an index that is not a regular file is
  read as `head`. The export's blobs and tree go to an object folder of
  its own, removed afterwards, so it writes nothing in the repo.
- Submodules keep `head`'s gitlinks and are listed in `submodules`; a
  sparse checkout's absent files are not deletions. Names that are not
  valid UTF-8 keep `head`'s entry and are listed in `skipped`, and so is
  an untracked repo inside the work tree, with a final slash.
- `capture` is `per-file`: each file is read once, whole, and read again
  if it changed meanwhile, but two files one save changed can land on
  either side of the export. Export from an idle chat.
- `format` is 1. A reader refuses a `format` it does not know; a handoff
  without one is v0.5.0's and means the same.

| Code | When |
| --- | --- |
| `refused` | no `git.write` scope; the chat is archived, imported, or its tab is not trusted for web access; the repo's git folder is not the one the tab was trusted with; a changed file has a second hard link |
| `busy` | a turn is running |
| `invalid` | the repo has no commits |
| `unsupported` | not Linux; a merge, rebase, cherry-pick, revert or bisect in progress, or unmerged files; a shallow repo with no base; a repo that borrows objects through `objects/info/alternates`; a changed file whose attributes ask for a `filter`, `ident` or `working-tree-encoding`, named in the message; two names that are one file |
| `conflict` | HEAD moved during the export; a file or folder changed while pitwall read it, named; the git folder changed while git ran |
| `tooLarge` | the bundle and patch, or the changed files read for them, pass 8 MiB; with no base, the message says to push the branch first; git's list of names passes 64 MiB; the index passes 1 GiB |

A failing git's own output stays in the daemon's log: it can quote files
git read.

```json
{"type": "applyHandoff", "id": "w15", "dir": "/home/me/src/app"}
```

```json
{"type": "result", "id": "w15", "ok": false, "code": "unsupported", "message": "pitwall does not apply handoffs: git writes the checkout by path, which an agent in the repo could redirect while it runs"}
```

pitwall does not apply a handoff either: `applyHandoff` answers
`unsupported`, and the server does not list it in `capabilities`. Git
writes a new worktree's checkout by path, so an agent in the repo that
swaps `.worktrees` for a symlink while git runs could put the checkout
anywhere it points, and no check pitwall makes before or after closes
that moment.

```json
{"type": "moveWorkspace", "id": "w16", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "dir": "/home/me/src/app-renamed"}
```

`moveWorkspace` moves an idle live chat's tab to `dir`, for a folder that
moved or is gone, and answers `ok: true`. The provider restarts there. A
provider session it cannot resume from the new folder, as Claude Code's
cannot, continues from a text recap, as after any failed resume. A
worktree the chat was in stays, and so do its ports.
`dir` in a repo pitwall has no tab in answers `not-found`. A running turn
or the terminal view answers `busy`; an archived chat answers `conflict`.

<a id="workspace-files"></a>
## Workspace files

`fsListDir`, `fsReadFile` and `fsSearchContent` read, and `fsWriteFile`
writes, the files of a chat's tab folder when that folder is a repo top
the local user trusted (docs/designs/eng-3894/fs.md). This release serves
them on Linux only; on macOS and Windows they stay out of
`welcome.capabilities` and answer `unsupported`. `fsWriteFile` needs the
`git.write` scope and is offered only to a connection that has it.

A tab is trusted when the local user opened it in a repo top, from the
window or the CLI, or when pitwall made it as a worktree of a repo
already trusted. A tab a web client or the phone made gives no trust of
its own; one whose folder is exactly a trusted tab's is served as that
repo. "Allow web access" in a tab's menu trusts its current folder again
after a restart dropped its trust. The phone's `/api/file` passes the same
gate and the same rules, so a tab without trust shows no files there
either, and on macOS and Windows it shows none. Its refusal carries the
same code in an `X-Pitwall-Code` header.

Paths are slash-separated and relative to the repo top, at most 4096
bytes. Each element is opened through the one before it and must be
exactly a folder, or at the end exactly a regular file: a symlink, a
junction or a mount point on the way is refused, and one swapped in while
pitwall opens the path answers `conflict`. Every OS refuses `..`, `.`,
empty elements, an element with `:` or `\` or ending in `.` or a space,
and Windows device names (`CON`, `NUL`, `COM1`, `LPT1`, ...) with
`invalid`.

| Code | Reason |
| --- | --- |
| `refused` | The tab has no trust: a web client or the phone made it, it came from an import, it is from before this release, or a restart dropped it. The message says which, and that Allow web access restores it. |
| `refused` | The repo top is the home folder, holds it, is an account folder or is inside one; or an account folder or the home folder is on the way to the path. Account folders are each provider's default, every profile in config.toml, and every chat's, archived chats included, compared by identity, so a link into the repo does not get past. |
| `refused` | The repo's git folder is not the one the tab was trusted with. |
| `refused` | git's own folder under any name (`.git`, `.GIT`, `.git.`, `GIT~1`, `.git::$INDEX_ALLOCATION`, with HFS+ ignorable code points), at any depth, or `.worktrees/.trash`. |
| `refused` | A file with another hard link, which can be a file outside the repo. |
| `refused` | `fsWriteFile` of agent config at any depth: `.claude`, `.codex`, `.gemini`, `.pitwall`, `.mcp.json`, `.envrc`. Change those on the machine. |
| `refused` | `fsWriteFile` without the `git.write` scope. |
| `unsupported` | The file system gives no stable file identity (no birth time: NFS, many FUSE file systems), or the OS is not served. |
| `tooLarge` | `fsReadFile` of a file over 1 MiB, or `fsWriteFile` of text over 1 MiB. |
| `conflict` | The file changed while pitwall read it, a folder went away while it listed it, a path changed while pitwall opened it, or `fsWriteFile`'s file or its temporary file was replaced before the commit point. |
| `busy` | 8 workspace commands are running, or the daemon is out of file handles or memory. |

`fsListDir` answers `entries` (name, kind `file`, `directory`, `symlink`
or `other`, and a file's size) sorted by name, without git's folder,
`skipped`, the names left out because they are not UTF-8 or not a name
pitwall opens, and `truncated`. `limit` is 1000 by default, at most 5000;
past it `truncatedBy` is `entries`, and past 100,000 names read it is
`scan`. An empty folder answers `entries: []`.

```json
{"type": "fsListDir", "id": "60", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "path": "internal/web"}
```

```json
{"type": "result", "id": "60", "ok": true, "data": {"entries": [{"name": "fs.go", "kind": "file", "size": 5120}], "skipped": 0, "truncated": false}}
```

`fsReadFile` answers `text`, all of the file or nothing.

```json
{"type": "fsReadFile", "id": "61", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "path": "README.md"}
```

`fsSearchContent` finds `query`, plain text and case-sensitive, one line,
in the files git lists below `path`: tracked files, and on Linux
untracked files git does not ignore (`untrackedSearched` says which). Each
listed name is opened under the rules above; one that fails is counted in
`skipped`, and its name is never sent. If git fails, the `provider` error
gives its exit status, never its text, which can name another tree's files. A bound answers `ok` with what was
found, `truncated: true` and `truncatedBy`: `files` (20,000 listed),
`bytes` (64 MiB read), `matches` (`limit`, 100 by default, at most 1000),
`reply` (the whole reply at 2 MiB encoded), `deadline` (10 s) or `memory` (git's listing
over 2 GiB). If the connection closes, the search stops and sends nothing.

```json
{"type": "fsSearchContent", "id": "63", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "query": "workspaceCommand", "limit": 100}
```

```json
{"type": "result", "id": "63", "ok": true, "data": {"matches": [{"path": "internal/web/fs.go", "line": 58, "text": "func (s *Server) workspaceCommand("}], "skipped": 0, "untrackedSearched": true, "truncated": false}}
```

`fsWriteFile` makes missing folders and writes `text` to a temporary file
in the file's folder, flushes it, and puts it at the file's name, which
keeps its mode, in one atomic step: an exchange with the old file, or a
rename that never replaces for a new one. That step is the commit point:
`ok` means the bytes survive a daemon restart. Both files are checked by
identity around it, so a symlink or another file put at `path`, or at
the temporary name, meanwhile answers `conflict` and stays as it is. If the folder's entry could not be flushed
after it, the result is still `ok`, with a `warning`. An existing file at
`path` must be a regular file with one link.

```json
{"type": "fsWriteFile", "id": "62", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "path": "notes/todo.md", "text": "- ship\n"}
```

```json
{"type": "result", "id": "62", "ok": true, "warning": "written; the folder was not flushed to disk"}
```

<a id="gitclone"></a>
### gitClone

```json
{"type": "gitClone", "id": "64", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "url": "https://github.com/quanticstudios/pitwall", "path": "deps/pitwall"}
```

```json
{"type": "gitCloneProgress", "id": "64", "phase": "Receiving objects", "percent": 45}
```

```json
{"type": "result", "id": "64", "ok": true, "data": {"path": "deps/pitwall"}}
```

`gitClone` clones a repo into a new folder of the repo top a chat's tab
is trusted with. It is a [git write](#git): without the `git.write` scope
it answers `refused`. It is served on Linux only: there
`welcome.capabilities` lists it to a connection with `git.write`; on macOS
and Windows it is left out and answers `unsupported`, until each OS's
tests gate the merge.

The chat's tab must be trusted for web access: a tab this machine's
window or CLI opened in a repo top, or a web tab whose folder is exactly
such a tab's. Any other tab, and a trusted tab whose folder was replaced,
answers `refused` with the reason, as the other commands that read a
tab's trust do.

`url` is https, with no user or password, or ssh, as
`ssh://[user@]host[:port]/path` or `[user@]host:path`, with no password,
query or fragment. Other transports, such as a local path or `file://`,
answer `invalid`. git uses this machine's credential helpers for an https
host, and for an ssh host the person's own `core.sshCommand` (system or
global config, never a repo's), else `GIT_SSH_COMMAND` from the daemon's
environment, else `ssh`, with `-o BatchMode=yes` added after it. Nothing
may ask: the daemon's git has no terminal, no askpass, and credential
helpers run with `credential.interactive=never`. A repo that needs a
credential the machine lacks, or an ssh host it does not know, fails with
`provider` and git's last line. git runs with only `url`'s own transport
allowed (`GIT_ALLOW_PROTOCOL=https` or `ssh`), so no `insteadOf` rewrite
or redirect switches it to another, and it clones no submodules and runs
no hooks.

`path` is a new folder below the repo top: slash-separated and relative,
with no `..`, `.` or `.git` element. Every folder on the way must exist
and be a folder, not a symlink: a missing one answers `not-found`, a
symlink `invalid`. A `path` that exists answers `conflict`.

git clones into a private folder under pitwall's state folder
(`$XDG_STATE_HOME/pitwall/clones`), which no tab's folder contains, so an
agent in a tab cannot plant links where git writes. pitwall moves the
clone into place with one rename that never replaces what is at `path`
and goes through the handles of the two folders, so a folder renamed
after pitwall opened it still gets the clone. When the destination is on
another file system than the state folder (the rename answers `EXDEV`,
as it also does between two bind mounts of one file system), pitwall
copies the clone instead, into a `.pitwall-clone-<random>` folder it
makes beside `path`, through handles it opened itself, then renames that
folder onto `path`. The copy keeps folders, file bytes, the executable
bit and symlinks, not times or extended attributes, and sets the clone's
`core.filemode`, `core.symlinks` and `core.ignorecase` from a probe in
that folder. Two names the destination takes for one answer `conflict`;
a destination that cannot hold the repo's symlinks answers
`unsupported`. The rename onto `path` is the commit point. Before it, a
failure leaves nothing in the workspace; something made at `path`
meanwhile stays, and the answer is `conflict`. After it the answer is
`ok`, with a `warning` if the staging folder or the copy's record could
not be removed. pitwall empties its clones folder at every start, and
removes a copy folder a stopped daemon left only if it is still the
folder pitwall made, in the folder it was made in. A file system without
a rename that refuses to replace answers `unsupported`.

`gitCloneProgress` frames carry git's phase (`Counting objects`,
`Receiving objects`, `Resolving deltas`, `Updating files`) and its
percent, each time either moves by 5 or more. A full send queue holds
them no longer than the clone's 10 minutes, and a newer frame replaces
one still queued. Two clones already running answer `busy`, and a clone
over 10 minutes answers `timeout`; the deadline stops git, ssh and any
credential helper git started. Closing the connection stops git, unless
the clone was already moved into place.

<a id="clone-files"></a>
### Files git ignores

A clone has no `.env`. A client that puts a project on another machine can
bring such files along, the ones the person picked one by one. It reads
them from the machine that has the project and sends them with `gitClone`
to the one that gets it; the two daemons never talk to each other.

`listIgnoredFiles` lists what there is to pick:

```json
{"type": "listIgnoredFiles", "id": "65", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a"}
```

```json
{"type": "result", "id": "65", "ok": true, "data": {"ignoredFiles": [{"path": ".env", "size": 212}, {"path": "apps/web/.env.local", "size": 88}], "skipped": 1, "truncated": false}}
```

It gives names and sizes, never contents, from `git ls-files --ignored` in
the chat's trusted repo top. A folder git has nothing else in, such as
`node_modules`, is left out whole. `limit` is 200 by default, at most 1000,
and `truncated` says there are more. `skipped` counts the names a clone
would refuse: links, files with another hard link, agent config. `fsReadFile`
then reads each picked file, UTF-8 text of at most 1 MiB.

`files` in `gitClone` adds them to the clone:

```json
{"type": "gitClone", "id": "66", "sessionId": "0b6c3e1a-5d2f-4c1e-9a7b-3f2e1d0c9b8a", "url": "https://github.com/quanticstudios/pitwall", "path": "deps/pitwall", "files": [{"path": ".env", "text": "PORT=3000\n"}]}
```

It needs the [`ignored.files` scope](#scopes) next to `git.write`, else
`refused`. Send it only when `capabilities` has `cloneFiles`: a server from
before this ignores the key and clones without the files.

The machine that gets the project checks everything itself and trusts
neither the list nor the client:

- At most 100 files, 1 MiB each and 8 MiB in all; else `tooLarge`.
- A path follows `fsWriteFile`'s rules: no `..`, no absolute path, no name
  of git's folder, no agent config (`.claude`, `.mcp.json`, `.envrc` and the
  others), else `invalid` or `refused`. pitwall checks every path before git
  starts.
- pitwall writes them into the private folder it cloned into, before the
  clone moves into place, so nothing outside the new project can change. A
  folder on the way that is a link in the repo answers `invalid`.
- A file or link the repo already has at that path answers `conflict` and
  stays as it is.
- The files get mode 0600, and nothing runs them.

Any refusal clones nothing: no project and no file is left behind.

## Sidebar state

Send `"sidebarState"` in `hello.capabilities` and check for `listSettled` in
`welcome.capabilities`. This opts in to sidebar commands, extra fields on
live `listSessions`, `sessions` and `sessionsChanged` entries, and three
additional pushes during a `subscribeSessions` subscription. Archived chats
keep their existing shape. `allProviders` still controls which providers the
client can see and operate on.

```json
{"type": "hello", "protocol": 1, "token": "token", "client": {"name": "arke", "version": "1"}, "capabilities": ["sidebarState", "allProviders"]}
```

| Live chat field | Meaning |
| --- | --- |
| `settledAt`, `snoozedUntil` | RFC 3339 timestamps when set. A snooze is active until its timestamp. |
| `autoSettleOptOut` | Skip automatic settling after idle time or a pull request merge for this tab. |
| `tabPinned` | The tab's sidebar pin, separate from the chat history's `pinned`. |
| `lastVisitedAt` | The last time the chat tab was seen, if it has been visited. |
| `unread`, `readActivityKey` | The daemon's unread flag and the opaque key of the current activity that needs attention, when present. |
| `sidebarSessionId`, `orderKey` | ID of the containing Pitwall tab set and zero-based tab position in its sidebar order, including workers after their parent. |
| `groupId`, `groupName`, `groupOrder` | Group identity, display name and one-based position within the group. Present on grouped tabs. |
| `branch`, `path` | The observed checkout branch and live workspace path. A checkout change pushes `sessionsChanged` even with no chat deltas. |
| `stats` | Optional branch stats from the Git poll, with `additions`, `deletions`, `ahead`, `behind` and `mergeStatus`. |
| `servers` | Listening dev servers under the tab, each with `name`, `ports`, `agent` and a named loopback dev proxy `url` when available. That URL is local to the daemon host. |

`setInbox` patches a live chat's tab. Supply at least one of `settled`,
`snoozedUntil` or `autoSettleOptOut`. Set `settled` to false to return the tab
to the inbox, or `snoozedUntil` to null to wake it. The daemon keeps the
sidebar's ordinary wake-on-activity rules.

```json
{"type": "setInbox", "id": "30", "sessionId": "chat-1", "snoozedUntil": "2026-12-16T08:00:00Z", "autoSettleOptOut": true}
```

`moveSession` identifies the moved live chat by `sessionId`. Set `groupId`
to a group in the same Pitwall tab set or leave it empty to move to the
top level. For a grouped move, optional `before` is the target tab's
`workspaceId` in that group. At the top level, `before` is a group ID or an
ungrouped tab's `workspaceId`. `moveGroup` identifies the moved group by
`groupId` and takes the same top-level anchors. Omit `before` to put the
item last.

```json
{"type": "moveSession", "id": "31", "sessionId": "chat-1", "groupId": "group-1", "before": "workspace-2"}
```

```json
{"type": "moveGroup", "id": "32", "groupId": "group-1", "before": "workspace-3"}
```

`listSettled` pages live settled chats by newest `settledAt` first and
chat ID ascending for ties. `limit` defaults to 50 and accepts 1 through
200. Send the previous reply's `nextCursor` as `cursor`. Its absence
marks the last page. Pages reflect the live inbox, so a newly settled or
reopened chat can change page membership. The regular session list still
includes settled chats.

```json
{"type": "listSettled", "id": "33", "limit": 25}
```

```json
{"type": "result", "id": "33", "ok": true, "data": {"chats": []}}
```

`markRead` takes the `sessionId` and `readActivityKey` from the row or its
notification. If the activity has changed, it returns `conflict` so a stale
client cannot clear a newer unread flag.

```json
{"type": "markRead", "id": "34", "sessionId": "chat-1", "readActivityKey": "opaque-activity-key"}
```

A `notice` push carries the current daemon banner on subscription and
whenever it changes, with `notice: null` when cleared. Send the banner's
`key` as `noticeKey` to dismiss it across clients. A dismissal for a key
that no longer matches succeeds without clearing the current notice.

```json
{"type": "notice", "notice": {"key": "opaque-notice-key", "message": "Worktree not removed"}}
```

```json
{"type": "dismissNotice", "id": "35", "noticeKey": "opaque-notice-key"}
```

A `notification` push carries chat activity selected by the daemon's
notification rules, including throttling, unanswered prompt reminders and
urgency for approvals and errors. The subscription's first list seeds
the notification history.

```json
{"type": "notification", "sessionId": "chat-1", "workspaceId": "workspace-1", "state": "pending-approval", "message": "Approve the proposed change", "urgent": true, "readActivityKey": "opaque-activity-key"}
```

`machineLoad` reads the latest aggregate host sample. `cpu`, `mem` and
`diskFree` are integer percentages, with `-1` for a missing metric.
`cpuPegged` reports sustained CPU saturation. `seq` is the sampler's
sequence number. The command returns `unsupported` when no sample is
available. Subscribers get `machineLoadChanged` on subscription and when
availability, a percentage, or `cpuPegged` changes. The push uses `load: null`
when unavailable.

```json
{"type": "machineLoad", "id": "36"}
```

```json
{"type": "machineLoadChanged", "load": {"cpu": 22, "mem": 54, "diskFree": 38, "cpuPegged": false, "seq": 25}}
```

A client that also sends `"refsChanged"` in `hello.capabilities`, and finds
`refsChanged` in `welcome.capabilities`, gets a `refsChanged` push during a
`subscribeSessions` subscription when a local or remote branch in a live
chat's repo is made, deleted or moved, or a checkout in the repo switches.
The push names the chat, not the change: re-read with [`listRefs`](#git).
Every chat on the repo gets one, a worktree's chats included. The daemon's
first read of a repo also pushes, so a change made between a chat's start
and that read is not lost. When a checkout switches, the chat's
`sessionsChanged` with its new `branch` comes before the push. The daemon
reads each repo's refs every 2 seconds, one read per repo however many chats
and worktrees share it, and stops when the repo's last chat closes.

```json
{"type": "refsChanged", "sessionId": "chat-1", "workspaceId": "workspace-1"}
```

<a id="diagnostics"></a>
## Diagnostics and config

Six reads tell a client what is wrong with the daemon's host and its
config. None of them changes the daemon, a log or `config.toml`. Every
transport serves them, and `welcome.capabilities` lists them when the
daemon does. A client checks for each one before it sends it. Changing the
config over the protocol, and updating pitwall, are not served yet.

`doctor` runs `pitwall doctor` on the daemon's host and answers its lines in
order. `status` is `ok`, `fail`, `warn` or `info`, and `fix` is the command
that fixes a `fail` or `warn`. `failed` is true when any check failed. One
`doctor` runs at a time on the daemon, whichever transport sends it: a
second one while it runs gets `busy`. It can take seconds, since it asks
each `[[hosts]]` machine over ssh. A doctor that ends any other way than
with its checks, such as a crash, answers `conflict` with how it ended, and
one still running after a minute answers `timeout`; neither has checks.

```json
{"type": "doctor", "id": "40"}
```

```json
{"type": "result", "id": "40", "ok": true, "data": {"failed": true, "checks": [{"status": "ok", "text": "daemon: 0.31.0, protocol 1.80"}, {"status": "fail", "text": "hooks: ~/.claude/settings.json needs: added Stop", "fix": "pitwall hooks install --dry-run, then pitwall hooks install; it keeps other tools' entries"}]}}
```

`errlog` reads `errors.jsonl`, the agents' failed commands and tool calls
that Settings, Agent errors groups. A line of kind `refusal` is a call a
hook refused: `output` is the reason, `hook` the hook when the agent names
it, and `call` the agent's id for the call. `probe` names the search that
found nothing in a `quiet` command. `timelog` reads `timing.jsonl`, each
agent turn split into model, tool and wait time, and pull request
milestones. Both take `since`, an RFC 3339 time (a day ago when left out),
and `limit`, from 1 to 1000 (200 when left out). They answer the newest
`limit` lines at or after `since`, oldest first, with `truncated: true`
when older ones were left out. The lines are the files' own, described in
the schema; commands and output have their secrets redacted.

```json
{"type": "errlog", "id": "41", "since": "2026-12-18T09:00:00Z", "limit": 50}
```

```json
{"type": "result", "id": "41", "ok": true, "data": {"truncated": false, "errors": [{"v": 1, "t": "2026-12-19T10:02:11.214Z", "pane": "p1", "tab": "t1", "name": "fix-login", "provider": "claude", "kind": "command", "tool": "Bash", "command": "go test ./internal/web", "output": "FAIL github.com/quanticstudios/pitwall/internal/web", "exit": 1, "size": 812}]}}
```

```json
{"type": "timelog", "id": "42"}
```

```json
{"type": "result", "id": "42", "ok": true, "data": {"truncated": false, "timing": [{"v": 1, "t": "2026-12-19T10:05:00Z", "kind": "turn", "pane": "p1", "provider": "claude", "start": "2026-12-19T10:00:00Z", "end": "done", "ms": 300000, "model": 180000, "wait": 60000, "tools": {"test": 60000}}]}}
```

`keepAwake` reads `[agents] keep_awake` and `keep_awake_grace`, and whether
the daemon holds a sleep lock now. `available` is false on a host that
cannot take one. `failed` means taking the lock failed, and the daemon stops
trying until it restarts.

```json
{"type": "keepAwake", "id": "43"}
```

```json
{"type": "result", "id": "43", "ok": true, "data": {"keepAwake": {"enabled": true, "graceSeconds": 900, "available": true, "holding": false, "failed": false}}}
```

`getConfig` answers the daemon's `config.toml` as it applies: every key by
its TOML name, the file's value over the default, and what the daemon runs
with for a value it rejects: the default, nothing when there is none, and a
list without the entries it leaves out, such as a `[[agents.preset]]` with a
problem. A number is never `nan` or `inf`; the config rejects both. `path` is the file. `configCheck` has what
`pitwall config check` reports: `problems`, and `notes` such as a renamed
key, each with its `file`, `line` (0 when unknown) and `message`. Secrets
never leave the daemon: `[remote.tailscale] auth_key` reads `[redacted]`,
each `env` entry of `[[agents.preset]]` and `[[agents.acp]]` keeps its name
and reads `NAME=[redacted]`, and a value anywhere else that looks like a
token is redacted as the logs redact it.

```json
{"type": "getConfig", "id": "44"}
```

```json
{"type": "result", "id": "44", "ok": true, "data": {"path": "/home/me/.config/pitwall/config.toml", "config": {"agents": {"max_running": 3, "preset": [{"name": "fast", "agent": "claude", "args": [], "env": ["ANTHROPIC_API_KEY=[redacted]"], "guard": false}]}, "remote": {"tailscale": {"auth_key": "[redacted]"}}}, "configCheck": {"problems": [], "notes": []}}}
```

The example cuts `config` short; the daemon sends every table.

`validateConfig` checks `text` as the daemon would load it in place of
`config.toml`, with the same `configCheck`, and writes nothing. A custom
theme it names is read from the themes folder next to the real file.

```json
{"type": "validateConfig", "id": "45", "text": "[agents]\nmax_runing = 2\n"}
```

```json
{"type": "result", "id": "45", "ok": true, "data": {"configCheck": {"problems": [{"file": "config.toml", "line": 2, "message": "agents.max_runing: unknown key \"max_runing\" in [agents] (did you mean \"max_running\"?)"}], "notes": []}}}
```

`errlog` and `timelog` with a bad `since` or `limit`, and `validateConfig`
without `text`, get `invalid`.

<a id="results"></a>
## Results and errors

A failed command gets `ok: false` with a `code` and a `message` for a
person. The codes are the chat loop's ([errors](managed-sessions.md#driver)):

| Code | Means |
| --- | --- |
| `not-found` | no such chat, request, turn, session, tab or pane |
| `stale` | an [`answerWorker`](#fleet-act) for a question that changed, was answered or is gone; nothing was typed |
| `conflict` | someone answered first, the chat is archived, the tab is pinned, a tab has that name; a control command the daemon refused, with its words |
| `busy` | the chat cannot take this now, for example `rewind` while a turn runs, or a queue change while the disk is full; 64 `waitPane` already pending; two `gitClone` already running |
| `unsupported` | this provider cannot, or this server does not know the command |
| `provider` | the provider refused; `message` has its words |
| `invalid` | the command is malformed: a missing field, a bad value, too many attachments |
| `forge` | `gh` failed; `message` has its words |
| `tooLarge` | the result is over 4 MiB, on the [local socket](#local-socket) |
| `ambiguous` | a [control](#control) address or session matches more than one |
| `remote` | a control address names a tab on another host, or a request would act on a worker or lane there |
| `timeout` | a `waitPane` or `promptPane` passed its `timeoutMs`, or the prompted turn never started; a `gitClone` passed its 10 minutes |
| `refused` | the guard cannot cover a `newTab`, `worktreeNew`, `splitPane` or `tabNew`, nothing started; a [git write](#git), `mergePR` included, without the `git.write` scope, or one the guard denies; a command of [Acting on the fleet](#fleet-act) without the `fleet.act` scope; a [`fleetFix`](#fleetfix) from a pane whose tab does not own the worker; a [`fleetSignOff`](#fleetsignoff) without the `fleet.act` scope |
| `canceled` | reserved for `cancelWorktreeSetup`, which pitwall answers `unsupported` |
| `jev` | deprecated: this server never sends it |

A client treats a code it does not know as a failure with `message` to
show.

A command that changes something has one commit point, named in its
section. A failure or a cancel before it undoes what the command did and
answers a code. After it the answer is `ok: true`, a cancel is ignored,
and a step left undone, such as a cleanup or a flush, adds a `warning`
for a person; pitwall finishes that step at its next start. So a client
never sees a code for a change that happened, nor `ok` for one that did
not. A client that does not know `warning` loses nothing but the note.

```json
{"type": "result", "id": "7", "ok": true, "warning": "the trash was not emptied: pitwall empties it at its next start", "data": {}}
```

`error` is for a frame the server cannot tie to a command: not JSON, or no
`id`. The connection stays open.

```json
{"type": "error", "code": "invalid", "message": "frame is not a JSON object"}
```

<a id="transport"></a>
## aide's SessionTransport

aide's renderer calls the daemon through `SessionTransport`
(`src/renderer/src/lib/session-transport.ts`, ENG-2699). ENG-2700 writes a
WebSocket implementation of it. This is the mapping, member by member.

| SessionTransport | Protocol | Notes |
| --- | --- | --- |
| `listSessions(query?)` | `listSessions` | aide filters by `query` itself. `TaskLibrarySnapshot`'s notification settings stay aide's. `projectName`, `workspaceName` and `branchName` come from joining `workspaceId` with `listProjects`. `pinned` is the chat's (`pin`). `unread` and `readActivityKey` come from [sidebar state](#sidebar-state). |
| `subscribeSessionList` | `subscribeSessions`, `unsubscribeSessions` | the listener runs on `sessions` and `sessionsChanged` |
| `updateSession(id, {archived, title, pinned, readActivityKey})` | `archive`, `unarchive`, `rename`, `pin`, `markRead` | Send `readActivityKey` with `markRead` after opting in to [sidebar state](#sidebar-state). |
| `subscribeSession` | `subscribe`, `unsubscribe` | `deltas` and `removed` become `ManagedSessionUpdate`s |
| `getSessions` | `listSessions`, then `read` per chat | |
| `getSavedSession` | `read` with `after: 0` | works on archived chats |
| `start` | `start` | renamed: `cwd` is `dir`, `mode` is `provider`. pitwall picks `sessionId`, `paneId` and `workspaceId` and returns them. Dropped: `agents`, `jevGates`, `orchestratorSelection`, `contextWindow`, `thinkingBudget`, `readOnly`, `serviceTier`, `selectionNotice`, `interactionMode` (see `setMode`). Added: `worktree`, `base`, `branch`, `fetchBase`, `pr`, `name`, `prompt`. |
| `send` | `send` | `recipients` is dropped; steer and queue are `how`; `selectedSkill` is `skill`, which aide's main process resolves to its native name and path first |
| `interrupt` | `interrupt` | `recipientAlias` is dropped |
| `resolveApproval` | `resolveApproval` | `decision` renamed: `accept` is `allow`, `accept-for-session` is `allow-session`, `deny` is `deny` |
| `resolveInput` | `resolveInput` | a string answer is sent as a one-item list |
| `setModel` | `set` with `model`, `effort` | a different provider (`mode`) is `set` with `provider`; `serviceTier` is dropped |
| `setPermissionMode` | `set` with `permissionMode` | |
| `setMode` | `set` with `permissionMode` | `plan` is `permissionMode: "plan"`, `build` is `permissionMode: "default"` |
| `fork(sessionId, responseContentItemId)` | `fork` | pitwall forks at a turn: send the item's `turnId` |
| `previewRewind` | `rewindPreview` | pitwall keeps no preview: aide holds it, and `rewind` takes the turn |
| `rewind(previewId, mode)` | `rewind` | `conversation-only` is `keepFiles: true`. The chat is rewound in place, not copied to a new one |
| `getCheckpointDiff` | `checkpointDiff` | aide splits `patch` per file |
| `close` | `archive` | closing a chat tab archives the chat in pitwall |
| Jev settings (`updateJevSettings`, `updateJevGates`) | none | `setJev` is accepted and ignored |
| `setAgents`, `acceptFleetNode` | none | fleet and multi-agent routing stay aide's ([what stays out](managed-sessions.md#out)) |

<a id="versioning"></a>
## Versioning

Three things carry the version:

- `protocol` (now 1) is this document. `hello` and `welcome` carry it.
- `deltaVersion` (now 1) is aide's `SESSION_DELTA_VERSION`, in every delta.
- `capabilities` lists the commands a server accepts.

A change that every older peer handles needs no bump:

- a new optional key in any frame (both sides ignore keys they do not know);
- a new server message `type` (clients ignore types they do not know);
- a new command, listed in `capabilities` (a client checks before it sends);
- a new value of `code`, `how` or `decision`, or a new key in `data`;
- a new optional snapshot key, as aide adds them;
- a wider value set in existing frames gated on a client capability in `hello`
  (such as `"allProviders"`, which enables Gemini CLI, OpenCode, and
  configured ACP providers in chat frames).

Each of these updates `web-protocol.schema.json` in the same change. A
peer at the same `protocol` but older than the schema still works, since
it ignores what it does not know.

Bump `protocol` when an older peer would misread the change:

- a key, message, command or value renamed or removed;
- a key's type or meaning changed, or an optional key made required;
- a default changed;
- `deltaVersion` bumped, which aide does for any delta change an older
  consumer would misapply (a new delta type included).

A bump changes `protocol` in pitwall and aide together. The server accepts
one `protocol` and closes any other with 4002, so a mismatch shows as a
plain message, never as a half-working session. A server may keep
accepting the previous `protocol` for a release while aide catches up; it
then says so in `welcome`'s `protocol`, which is always the one it will
speak on this connection.

<a id="open"></a>
## Left open

1. The queue's contents. The socket's `ChatQueue` reorders and edits
   queued messages, but neither the snapshot nor `model.Chat` (only
   `queued`, a count) shows them, so the web has no `queue` command yet.
   It needs a snapshot key for the queue first, which is additive.
2. Which pitwall session and group `start` puts a tab in: the last used
   one for now; `session` and `group` keys are additive.
3. The phone: it keeps its device tokens and its own HTTP pages
   ([phone.md](phone.md)). The full web client on a phone authenticates
   through a device token, which buys a session and its own `hello` token
   ([Web client](remote.md#web-client)).
5. What the chat loop cannot do yet answers `unsupported`. `archive` with
   `delete: true` archives a live chat as plain `archive` does, as
   `ChatArchive` does on the socket; [`deleteChat`](#deletechat) is the
   one way to delete a chat for good.
6. A page the daemon serves gets its `hello` token from
   `/_pitwall/bootstrap` with a session cookie, never from `web.json` or a
   URL ([Web client](remote.md#web-client)).
