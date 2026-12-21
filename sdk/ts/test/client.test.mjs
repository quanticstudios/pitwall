import test from "node:test";
import assert from "node:assert/strict";
import { connect, ConnectionError, CommandError } from "../dist/index.js";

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
  welcome(capabilities = ["subscribe", "unsubscribe", "listSessions", "read"]) {
    if (!this.closed && !this.sent.length) this.onopen();
    this.receive({ type: "welcome", protocol: 1, deltaVersion: 1,
      server: { name: "pitwall", version: "0.6.5" }, capabilities });
  }
}
globalThis.WebSocket = Socket;
const options = { url: "ws://127.0.0.1:8123", token: "secret" };

async function openClient(autoReconnect = false) {
  const opening = connect({ ...options, autoReconnect });
  Socket.current.welcome();
  return opening;
}

test("authenticates and matches reversed results by id", async () => {
  const client = await openClient();
  const socket = Socket.current;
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

test("abort ends a waiting delta reader and unsubscribes", async () => {
  const client = await openClient();
  const socket = Socket.current;
  const abort = new AbortController();
  const changes = client.deltas("chat", abort.signal)[Symbol.asyncIterator]();
  socket.receive({ type: "result", id: socket.sent.at(-1).id, ok: true });
  const waiting = changes.next();
  abort.abort();
  assert.equal((await waiting).done, true);
  assert.equal(socket.sent.at(-1).type, "unsubscribe");
  client.close();
});

test("reconnect resumes chat deltas without replaying commands", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const client = await openClient(true);
  const socket = Socket.current;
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
  t.mock.timers.tick(100);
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
  const client = await openClient();
  const socket = Socket.current;
  const changes = client.deltas("gone")[Symbol.asyncIterator]();
  socket.receive({ type: "result", id: socket.sent.at(-1).id, ok: true });
  socket.receive({ type: "removed", sessionId: "gone" });
  assert.equal((await changes.next()).done, true);
  client.close();
});

test("aborting discards buffered deltas and unsubscribes once", async () => {
  const client = await openClient();
  const socket = Socket.current;
  const stop = new AbortController();
  const changes = client.deltas("chat", stop.signal)[Symbol.asyncIterator]();
  socket.receive({ type: "deltas", sessionId: "chat", deltas: [], seq: 5 });
  stop.abort();
  assert.equal((await changes.next()).done, true);
  await changes.return();
  assert.deepEqual(socket.sent.map(frame => frame.type), ["hello", "subscribe", "unsubscribe"]);
  client.close();
});

test("returning a removed chat's buffered stream preserves its replacement", async () => {
  const client = await openClient();
  const socket = Socket.current;
  const first = client.deltas("chat")[Symbol.asyncIterator]();
  const batch = { type: "deltas", sessionId: "chat", deltas: [], seq: 1 };
  socket.receive(batch);
  socket.receive({ type: "removed", sessionId: "chat" });
  const replacement = client.deltas("chat")[Symbol.asyncIterator]();
  await first.return();
  assert.equal(socket.sent.at(-1).type, "subscribe");
  socket.receive(batch);
  assert.deepEqual((await replacement.next()).value, batch);
  client.close();
});

test("close rejects commands before the peer acknowledges and ignores queued welcome", async () => {
  const client = await openClient();
  const socket = Socket.current;
  socket.close = () => {};
  const pending = client.listSessions();
  client.close();
  socket.welcome();
  assert.equal(client.welcome, undefined);
  await assert.rejects(pending, ConnectionError);
  await assert.rejects(client.listSessions(), ConnectionError);
  assert.throws(() => client.deltas("chat"), ConnectionError);
});

test("WebSocket clients reject unavailable events without sending control commands", async () => {
  const client = await openClient();
  const events = client.events()[Symbol.asyncIterator]();
  assert.equal(Socket.current.sent.length, 1);
  await assert.rejects(events.next(), { constructor: CommandError, code: "unsupported" });
  client.close();
});

for (const data of ["{", '{"type":1}', '{"type":"result"}', '{"type":"welcome","protocol":2}']) {
  test("rejects invalid handshake " + data, async () => {
    const opening = connect(options);
    Socket.current.onmessage({ data });
    await assert.rejects(opening, ConnectionError);
    assert.ok(Socket.current.closed);
  });
}

for (const [autoReconnect, code] of [[false, 1001], [true, 1009]]) {
  test("close code " + code + " ends active streams without retry", async t => {
    t.mock.timers.enable({ apis: ["setTimeout"] });
    const client = await openClient(autoReconnect);
    const socket = Socket.current;
    const changes = client.deltas("chat")[Symbol.asyncIterator]();
    socket.close(code);
    await assert.rejects(changes.next(), { constructor: ConnectionError, code });
    t.mock.timers.tick(10000);
    assert.equal(Socket.current, socket);
  });
}

test("a pre-aborted stream sends no subscription", async () => {
  const client = await openClient();
  const changes = client.deltas("chat", AbortSignal.abort())[Symbol.asyncIterator]();
  assert.equal((await changes.next()).done, true);
  assert.equal(Socket.current.sent.length, 1);
  client.close();
});

test("only one stream owns a chat until subscribe fails", async () => {
  const client = await openClient();
  const changes = client.deltas("chat")[Symbol.asyncIterator]();
  assert.throws(() => client.deltas("chat"), /Already subscribed/);
  Socket.current.receive({ type: "result", id: Socket.current.sent.at(-1).id,
    ok: false, code: "not-found", message: "missing" });
  await assert.rejects(changes.next(), { constructor: CommandError, code: "not-found" });
  client.deltas("chat");
  client.close();
});

test("retry delay doubles until welcome, resets and stops on close", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const client = await openClient(true);
  client.deltas("chat");
  Socket.current.receive({ type: "deltas", sessionId: "chat", deltas: [], seq: 37 });
  function retryAfter(delay) {
    const socket = Socket.current;
    socket.close(1001);
    t.mock.timers.tick(delay - 1);
    assert.equal(Socket.current, socket);
    t.mock.timers.tick(1);
    assert.notEqual(Socket.current, socket);
  }
  const original = Socket.current;
  retryAfter(100);
  retryAfter(200);
  original.welcome();
  assert.equal(client.welcome, undefined);
  Socket.current.welcome();
  assert.equal(Socket.current.sent[1].after, 37);
  retryAfter(100);
  const last = Socket.current;
  last.close(1001);
  client.close();
  t.mock.timers.tick(10000);
  assert.equal(Socket.current, last);
});

for (const data of ["{", '{"type":1}']) {
  test("invalid frame rejects pending commands and streams " + data, async () => {
    const client = await openClient(true);
    const changes = client.deltas("chat")[Symbol.asyncIterator]();
    const pending = client.listSessions();
    const waiting = changes.next();
    Socket.current.onmessage({ data });
    const error = { constructor: ConnectionError, message: "Invalid frame" };
    await Promise.all([assert.rejects(pending, error), assert.rejects(waiting, error)]);
    assert.ok(Socket.current.closed);
  });
}

test("bad reconnect welcome rejects the surviving stream and stops retries", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const client = await openClient(true);
  const changes = client.deltas("chat")[Symbol.asyncIterator]();
  const pending = client.listSessions();
  Socket.current.close(1001);
  await assert.rejects(pending, { constructor: ConnectionError, code: 1001 });
  t.mock.timers.tick(100);
  const replacement = Socket.current;
  replacement.onopen();
  await assert.rejects(client.listSessions(), { constructor: ConnectionError, message: "Disconnected" });
  replacement.receive({ type: "welcome", protocol: 2 });
  await assert.rejects(changes.next(), { constructor: ConnectionError, message: "Expected protocol 1 welcome" });
  assert.ok(replacement.closed);
  t.mock.timers.tick(10000);
  assert.equal(Socket.current, replacement);
});

test("late open callbacks never send credentials after replacement or close", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const client = await openClient(true);
  const original = Socket.current;
  original.close(1001);
  t.mock.timers.tick(100);
  original.onopen();
  client.close();
  Socket.current.onopen();
  assert.equal(original.sent.length, 1);
  assert.deepEqual(Socket.current.sent, []);
});

test("late close leaves the replacement socket and its requests active", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const client = await openClient(true);
  const original = Socket.current;
  original.close(1001);
  t.mock.timers.tick(100);
  const replacement = Socket.current;
  replacement.welcome();
  const pending = client.listSessions();
  original.close(1001);
  replacement.receive({ type: "result", id: replacement.sent.at(-1).id, ok: true, data: { chats: [] } });
  assert.deepEqual((await pending).data.chats, []);
  assert.equal(client.welcome.protocol, 1);
  t.mock.timers.tick(10000);
  assert.equal(Socket.current, replacement);
  client.close();
});

test("events forwards the filter, yields only events and unsubscribes on return", async () => {
  const opening = connect(options);
  const socket = Socket.current;
  socket.welcome(["subscribeEvents", "unsubscribeEvents"]);
  const client = await opening;
  const events = client.events({ session: "main" })[Symbol.asyncIterator]();
  const subscription = socket.sent.at(-1);
  assert.equal(subscription.type, "subscribeEvents");
  assert.equal(subscription.session, "main");
  socket.receive({ type: "result", id: subscription.id, ok: true });
  socket.receive({ type: "deltas", sessionId: "chat", deltas: [], seq: 5 });
  const event = { type: "event", event: "tab.opened", session: "main", at: "2026-12-01T10:00:00Z" };
  socket.receive(event);
  assert.deepEqual((await events.next()).value, event);
  await events.return();
  assert.equal(socket.sent.at(-1).type, "unsubscribeEvents");
  client.close();
});

test("sessions yields the list and its changes, resubscribes on reconnect and unsubscribes on return", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const client = await openClient(true);
  const socket = Socket.current;
  const list = client.sessions()[Symbol.asyncIterator]();
  assert.equal(socket.sent.at(-1).type, "subscribeSessions");
  socket.receive({ type: "result", id: socket.sent.at(-1).id, ok: true });
  socket.receive({ type: "deltas", sessionId: "chat", deltas: [], seq: 5 });
  const full = { type: "sessions", chats: [] };
  const changed = { type: "sessionsChanged", changed: [], removed: ["chat"] };
  socket.receive(full);
  socket.receive(changed);
  assert.deepEqual((await list.next()).value, full);
  assert.deepEqual((await list.next()).value, changed);
  socket.close(1001);
  t.mock.timers.tick(100);
  const replacement = Socket.current;
  replacement.welcome();
  assert.deepEqual(replacement.sent.map(frame => frame.type), ["hello", "subscribeSessions"]);
  await list.return();
  assert.equal(replacement.sent.at(-1).type, "unsubscribeSessions");
  client.close();
});

test("a delta from another deltaVersion ends the stream and unsubscribes", async () => {
  const client = await openClient(true);
  const socket = Socket.current;
  const changes = client.deltas("chat")[Symbol.asyncIterator]();
  socket.receive({ type: "result", id: socket.sent.at(-1).id, ok: true });
  socket.receive({ type: "deltas", sessionId: "chat", deltas: [
    { type: "live", sessionId: "chat", seq: 7, version: 2, revision: 1, updatedAt: "2026-12-01T10:00:00Z", live: [] },
  ] });
  await assert.rejects(changes.next(), /delta version 2, expected 1/);
  assert.equal(socket.sent.at(-1).type, "unsubscribe");
  client.close();
});
