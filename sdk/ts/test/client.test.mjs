import test from "node:test";
import assert from "node:assert/strict";
import { connect, CommandError } from "../dist/index.js";

class Socket {
  sent = [];
  constructor(url) {
    this.url = String(url);
    Socket.current = this;
  }
  send(frame) { this.sent.push(JSON.parse(frame)); }
  receive(frame) { this.onmessage({ data: JSON.stringify(frame) }); }
  close(code = 1000, reason = "") {
    this.closed = true;
    this.onclose({ code, reason });
  }
  welcome() {
    this.onopen();
    this.receive({ type: "welcome", protocol: 1, deltaVersion: 1,
      server: { name: "pitwall", version: "0.6.5" }, capabilities: [] });
  }
}
globalThis.WebSocket = Socket;
const options = { url: "ws://127.0.0.1:8123", token: "secret" };

test("authenticates and matches reversed results by id", async () => {
  const opening = connect(options);
  const socket = Socket.current;
  socket.welcome();
  const client = await opening;
  assert.equal(socket.url, options.url + "/ws");
  assert.equal(socket.sent[0].token, options.token);
  assert.equal(socket.sent[0].type, "hello");
  const list = client.listSessions();
  const read = client.read({ sessionId: "missing" });
  const [, first, second] = socket.sent;
  assert.notEqual(first.id, second.id);
  socket.receive({ type: "result", id: second.id, ok: false, code: "not-found", message: "missing" });
  socket.receive({ type: "result", id: first.id, ok: true, data: { chats: [] } });
  await assert.rejects(read, { constructor: CommandError, code: "not-found", message: "missing" });
  assert.deepEqual((await list).data.chats, []);
  await client[Symbol.asyncDispose]();
  assert.ok(socket.closed);
});

test("abort ends a waiting event reader and unsubscribes", async () => {
  const opening = connect(options);
  const socket = Socket.current;
  socket.welcome();
  const client = await opening;
  const abort = new AbortController();
  const events = client.events({ pane: "@abc" }, abort.signal)[Symbol.asyncIterator]();
  const subscription = socket.sent.at(-1);
  assert.equal(subscription.type, "subscribeEvents");
  socket.receive({ type: "result", id: subscription.id, ok: true });
  socket.receive({ type: "event", event: "turn.end", at: "2026-12-01T10:00:00Z" });
  assert.equal((await events.next()).value.event, "turn.end");
  const waiting = events.next();
  abort.abort();
  assert.equal((await waiting).done, true);
  assert.equal(socket.sent.at(-1).type, "unsubscribeEvents");
  client.close();
});

test("reconnect resumes chat deltas without replaying commands", async () => {
  const opening = connect({ ...options, autoReconnect: true });
  const socket = Socket.current;
  socket.welcome();
  const client = await opening;
  const changes = client.deltas("chat")[Symbol.asyncIterator]();
  socket.receive({ type: "result", id: socket.sent.at(-1).id, ok: true });
  socket.receive({ type: "deltas", sessionId: "other", deltas: [] });
  socket.receive({ type: "deltas", sessionId: "chat", deltas: [
    { type: "live", sessionId: "chat", seq: 42, version: 1, revision: 1, updatedAt: "2026-12-01T10:00:00Z", live: [] },
  ] });
  assert.equal((await changes.next()).value.sessionId, "chat");
  const pending = client.listSessions();
  socket.close(1001);
  await assert.rejects(pending, { code: 1001 });
  await new Promise(resolve => setTimeout(resolve, 150));
  const replacement = Socket.current;
  assert.notEqual(replacement, socket);
  replacement.welcome();
  assert.deepEqual(replacement.sent.map(frame => frame.type), ["hello", "subscribe"]);
  assert.equal(replacement.sent[1].after, 42);
  await changes.return();
  assert.equal(replacement.sent.at(-1).type, "unsubscribe");
  client.close();
});

test("bad credentials end the handshake", async () => {
  const opening = connect({ ...options, autoReconnect: true });
  Socket.current.close(4001, "bad token");
  await assert.rejects(opening, { code: 4001, message: "bad token" });
});

test("removed ends the matching chat stream", { timeout: 1000 }, async () => {
  const opening = connect(options);
  const socket = Socket.current;
  socket.welcome();
  const client = await opening;
  const changes = client.deltas("gone")[Symbol.asyncIterator]();
  socket.receive({ type: "result", id: socket.sent.at(-1).id, ok: true });
  socket.receive({ type: "removed", sessionId: "gone" });
  assert.equal((await changes.next()).done, true);
  client.close();
});
