# @pitwall/sdk

Use Node 24 or later with the built-in WebSocket and Web Streams APIs.
Enable `[web] enabled = true` in pitwall's config.toml. Read the URL and
token from the daemon's private web.json file each time you start.
The SDK sends the token in the first frame. Keep the file out of logs.

Run `npm ci && npm run build` in this directory. Install the local package
in your application with `npm install /path/to/pitwall/sdk/ts`.

```ts
import { readFile } from "node:fs/promises";
import { homedir } from "node:os";
import { connect, CommandError } from "@pitwall/sdk";

const path = homedir() + "/.local/state/pitwall/web.json";
const { url, token } = JSON.parse(await readFile(path, "utf8"));
await using client = await connect({ url, token, autoReconnect: true });
try {
  const { data } = await client.listSessions();
  const chat = data?.chats?.[0];
  if (chat) {
    for await (const batch of client.deltas(chat.id, AbortSignal.timeout(5000))) {
      console.log(batch.sessionId, batch.deltas.length);
    }
  }
} catch (error) {
  if (!(error instanceof CommandError)) throw error;
  console.error(error.code, error.message);
}
```

Use `client.close()` if your runtime lacks `await using`. Every command
also accepts the frame form, for example
`client.request({ type: "listSessions" })`. Omit the request id. The SDK
assigns one and returns the matching successful result, including warnings.
Most commands share the schema's optional result fields. Git reads have
specific result types. TypeScript checks frame shapes at compile time.
The client trusts the daemon's payloads at runtime.

The generated methods cover both transports. Check `client.welcome?.capabilities`
before using a command. Pitwall serves `subscribeEvents` only on its local
control socket. On `/ws`, reading `client.events()` raises `CommandError`
with code `unsupported`. Use `pitwall events` for pane events.

`client.sessions()` yields the session list, then its changes.
Use one delta stream per chat.
Breaking the loop or aborting sends the matching unsubscribe command.
A removed chat ends its stream. A delta whose `version` is not
`welcome.deltaVersion` ends the stream with an error and unsubscribes. Avoid mixing these streams with manual
subscribe commands on the same connection.
Other pushed frames, such as `tabs` and `fleet`, have no stream yet.

With `autoReconnect`, a dropped connection retries the same URL with
backoff after a successful handshake. Active streams resubscribe, and the session list arrives whole again.
Chat streams resume after the last received sequence. Pending commands reject
with `ConnectionError`. The SDK never replays them. If the daemon changes
ports or rejects the token, read web.json again and call `connect` with
the new values.

## Development

Run `npm run generate` after changing
[the schema](../../docs/web-protocol.schema.json). Commit protocol.ts.
Run `npm test` to check freshness, build, typecheck examples and run
the generator and mock WebSocket tests. See [the protocol](../../docs/web-protocol.md)
for command semantics and server capabilities.
