import { connect, CommandError, ConnectionError } from "@pitwall/sdk";
import type {
  CheckpointDiffNumstatResult, Connection, ConnectOptions, Delta, Deltas, Event, Sessions, SessionsChanged,
  Success, Tool,
} from "@pitwall/sdk";

export function openClient(options: ConnectOptions) { return connect(options); }
declare const options: ConnectOptions;
await using client: Connection = await openClient(options);
const changes: AsyncIterable<Deltas> = client.deltas("chat");
const events: AsyncIterable<Event> = client.events({ session: "main" });
const list: AsyncIterable<Sessions | SessionsChanged> = client.sessions();
declare const error: CommandError | ConnectionError;
if (error instanceof CommandError) error.code.toUpperCase();
else error.code?.toFixed();
client.listSessions();
client.read({ sessionId: "chat", after: 12 });
// @ts-expect-error sessionId is mandatory
client.read({ after: 12 });
// @ts-expect-error a checkpoint needs a turn or a range
client.checkpointDiff({ sessionId: "chat" });
const files = (await client.gitFiles({ sessionId: "chat", scope: "branch" })).data.gitFiles.untracked;
declare const delta: Delta;
if (delta.type === "item.text.append") delta.text.toUpperCase();
if (delta.type === "tool.start") {
  const tool: Tool = delta.item.tool;
}
const checkpoint = await client.checkpointDiff({ sessionId: "chat", turnId: "turn" });
declare const reply: CheckpointDiffNumstatResult | Success;
const accepted: typeof checkpoint = reply;
const returned: CheckpointDiffNumstatResult | Success = checkpoint;
