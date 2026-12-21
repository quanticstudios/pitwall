import type { Commands, Delta } from "../protocol.js";

declare const client: Commands;
client.listSessions();
client.read({ sessionId: "chat", after: 12 });
// @ts-expect-error sessionId is mandatory
client.read({ after: 12 });
// @ts-expect-error a checkpoint needs a turn or a range
client.checkpointDiff({ sessionId: "chat" });
const files = (await client.gitFiles({ sessionId: "chat", scope: "branch" })).data.gitFiles.untracked;
declare const delta: Delta;
if (delta.type === "item.text.append") delta.text.toUpperCase();
