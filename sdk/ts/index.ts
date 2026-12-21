import { Commands, type Hello, type Request, type Reply, type Result, type Server, type Welcome } from "./protocol.js";
export * from "./protocol.js";

/** ConnectOptions supplies credentials from web.json and optional handshake fields. */
export interface ConnectOptions extends Partial<Pick<Hello, "client" | "capabilities" | "extendedChatFrames">> {
  url: string;
  token: string;
  autoReconnect?: boolean;
}

/** CommandError carries the failed result and its protocol code. */
export class CommandError extends Error {
  readonly code: NonNullable<Result["code"]>;
  constructor(readonly result: Extract<Result, { ok: false }>) {
    super(result.message);
    this.code = result.code;
  }
}

/** ConnectionError reports a disconnected socket and its close code when available. */
export class ConnectionError extends Error {
  constructor(message: string, readonly code?: number) {
    super(message);
  }
}

export class Connection extends Commands {
  private constructor(private readonly options: ConnectOptions) { super(); }

  private socket!: WebSocket;
  private closed = false;
  private retryTimer?: ReturnType<typeof setTimeout>;
  private retryDelay = 100;
  private nextId = 0;
  private pending = new Map<string, {
    resolve: (reply: Extract<Server, { ok: true }>) => void;
    reject: (error: Error) => void;
  }>();
  welcome?: Welcome;
  private subscriptions = new Map<string, {
    resume: () => void;
    receive: (frame: Server) => void;
    finish: (error?: Error) => void;
  }>();

  events(filter: Parameters<Commands["subscribeEvents"]>[0] = {}, signal?: AbortSignal) {
    return this.stream("events", signal, () => this.subscribeEvents(filter),
      () => this.unsubscribeEvents(), frame => frame.type === "event" ? frame : undefined);
  }

  /** sessions yields the whole list, then its changes; a reconnect sends the whole list again. */
  sessions(signal?: AbortSignal) {
    return this.stream("sessions", signal, () => this.subscribeSessions(), () => this.unsubscribeSessions(),
      frame => frame.type === "sessions" || frame.type === "sessionsChanged" ? frame : undefined);
  }

  deltas(sessionId: string, signal?: AbortSignal, after = 0) {
    return this.stream("chat:" + sessionId, signal, () => this.subscribe({ sessionId, after }),
      () => this.unsubscribe({ sessionId }), frame => {
        if (frame.type !== "deltas" || frame.sessionId !== sessionId) return;
        const expected = this.welcome?.deltaVersion;
        const other = frame.deltas.find(delta => delta.version !== expected);
        // The client cannot read this server, so it stops instead of resyncing in a loop.
        if (other) throw new Error(`delta version ${other.version}, expected ${expected}`);
        after = frame.deltas.at(-1)?.seq ?? frame.seq ?? after;
        return frame;
      });
  }

  private stream<T extends Server>(key: string, signal: AbortSignal | undefined,
    subscribe: () => Promise<unknown>, unsubscribe: () => Promise<unknown>,
    select: (frame: Server) => T | undefined): AsyncIterable<T> {
    if (!this.welcome) throw new ConnectionError("Disconnected");
    if (this.subscriptions.has(key)) throw new Error("Already subscribed to " + key);
    const abort = () => { void reader.cancel(); };
    let active = true;
    const cleanup = () => {
      if (!active) return false;
      active = false;
      signal?.removeEventListener("abort", abort);
      this.subscriptions.delete(key);
      return true;
    };
    const cancel = () => {
      if (cleanup()) void unsubscribe().catch(() => {});
    };
    const reader = new ReadableStream<T>({
      start: controller => {
        if (signal?.aborted) return controller.close();
        const finish = (error?: Error) => {
          if (!cleanup()) return;
          if (error) controller.error(error);
          else controller.close();
        };
        const resume = () => {
          const socket = this.socket;
          void subscribe().catch(error => {
            if (this.socket === socket && this.welcome) finish(error);
          });
        };
        this.subscriptions.set(key, {
          resume,
          finish,
          receive: frame => {
            let match: T | undefined;
            try {
              match = select(frame);
            } catch (error) {
              cancel();
              return controller.error(error);
            }
            if (match) controller.enqueue(match);
          },
        });
        signal?.addEventListener("abort", abort, { once: true });
        resume();
      },
      cancel,
    }).getReader();
    return {
      [Symbol.asyncIterator]: () => ({
        async next() {
          const result = await reader.read();
          return result.done ? { done: true, value: undefined } : result;
        },
        async return() {
          await reader.cancel();
          return { done: true, value: undefined };
        },
      }),
    };
  }

  static connect(options: ConnectOptions) {
    return new Connection(options).open();
  }

  private open(): Promise<this> {
    return new Promise((resolve, reject) => {
      const { url, token, client, capabilities, extendedChatFrames } = this.options;
      const socket = this.socket = new WebSocket(new URL("/ws", url));
      socket.onopen = () => {
        if (this.closed || this.socket !== socket) return;
        socket.send(JSON.stringify({
          type: "hello", protocol: 1, token, client: client ?? { name: "@pitwall/sdk" },
          capabilities, extendedChatFrames,
        } satisfies Hello));
      };
      socket.onclose = ({ code, reason }) => {
        if (this.socket !== socket) return;
        const canRetry = this.options.autoReconnect && !this.closed &&
          (this.welcome || this.retryTimer) && code !== 1009 && code < 4000;
        this.welcome = undefined;
        const error = new ConnectionError(reason || "WebSocket closed", code);
        reject(error);
        this.rejectPending(error);
        if (canRetry) {
          this.retryTimer = setTimeout(() => {
            void this.open().catch(() => {}); // onclose schedules the next attempt.
          }, this.retryDelay);
          this.retryDelay = Math.min(10000, this.retryDelay * 2);
        } else {
          for (const subscription of this.subscriptions.values()) subscription.finish(error);
        }
      };
      socket.onmessage = ({ data }) => {
        if (this.closed || this.socket !== socket) return;
        let frame: Server;
        try {
          frame = JSON.parse(data);
          if (typeof frame?.type !== "string") throw new Error();
        } catch {
          const error = new ConnectionError("Invalid frame");
          reject(error);
          return this.shutdown(error);
        }
        if (!this.welcome) {
          if (frame.type !== "welcome" || frame.protocol !== 1) {
            const error = new ConnectionError("Expected protocol 1 welcome");
            reject(error);
            return this.shutdown(error);
          }
          this.welcome = frame;
          this.retryDelay = 100;
          for (const subscription of this.subscriptions.values()) subscription.resume();
          resolve(this);
        } else if (frame.type === "result") {
          const request = this.pending.get(frame.id);
          this.pending.delete(frame.id);
          if (frame.ok === true) request?.resolve(frame);
          else request?.reject(new CommandError(frame));
        } else if (frame.type === "removed") {
          this.subscriptions.get("chat:" + frame.sessionId)?.finish();
        } else {
          for (const subscription of this.subscriptions.values()) subscription.receive(frame);
        }
      };
    });
  }

  request<T extends Request>(frame: T): Promise<Reply<T["type"]>> {
    return new Promise((resolve, reject) => {
      if (!this.welcome) throw new ConnectionError("Disconnected");
      const id = String(++this.nextId);
      if ((frame.type === "subscribeEvents" || frame.type === "unsubscribeEvents") &&
          !this.welcome.capabilities.includes(frame.type)) {
        throw new CommandError({ type: "result", id, ok: false, code: "unsupported",
          message: frame.type + " requires the local control socket" });
      }
      this.socket.send(JSON.stringify({ ...frame, id }));
      // The protocol identifies the reply shape by the original command id.
      this.pending.set(id, { resolve: reply => resolve(reply as Reply<T["type"]>), reject });
    });
  }

  private rejectPending(error: ConnectionError) {
    for (const request of this.pending.values()) request.reject(error);
    this.pending.clear();
  }

  close() {
    this.shutdown();
  }

  private shutdown(error?: ConnectionError) {
    if (this.closed) return;
    this.closed = true;
    clearTimeout(this.retryTimer);
    this.rejectPending(error ?? new ConnectionError("Connection closed"));
    for (const subscription of this.subscriptions.values()) subscription.finish(error);
    this.welcome = undefined;
    this.socket.close();
  }

  async [Symbol.asyncDispose]() { this.close(); }
}

/** connect resolves after the daemon accepts the token and sends welcome. */
export const connect = Connection.connect;
