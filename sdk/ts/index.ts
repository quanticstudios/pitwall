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

class Connection extends Commands {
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

  deltas(sessionId: string, signal?: AbortSignal, after = 0) {
    return this.stream("chat:" + sessionId, signal, () => this.subscribe({ sessionId, after }),
      () => this.unsubscribe({ sessionId }), frame => {
        if (frame.type !== "deltas" || frame.sessionId !== sessionId) return;
        after = frame.deltas.at(-1)?.seq ?? frame.seq ?? after;
        return frame;
      });
  }

  private stream<T extends Server>(key: string, signal: AbortSignal | undefined,
    subscribe: () => Promise<unknown>, unsubscribe: () => Promise<unknown>,
    select: (frame: Server) => T | undefined): AsyncIterable<T> {
    if (!this.welcome) throw new ConnectionError("Disconnected");
    if (this.subscriptions.has(key)) throw new Error("Already subscribed to " + key);
    let controller: ReadableStreamDefaultController<T>;
    const cleanup = () => {
      signal?.removeEventListener("abort", abort);
      this.subscriptions.delete(key);
    };
    const cancel = () => {
      cleanup();
      void unsubscribe().catch(() => {});
    };
    const abort = () => {
      cancel();
      controller.close();
    };
    return new ReadableStream<T>({
      start: stream => {
        controller = stream;
        if (signal?.aborted) return controller.close();
        const finish = (error?: Error) => {
          if (this.subscriptions.get(key)?.finish !== finish) return;
          cleanup();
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
            const match = select(frame);
            if (match) controller.enqueue(match);
          },
        });
        signal?.addEventListener("abort", abort, { once: true });
        resume();
      },
      cancel,
    });
  }

  static connect(options: ConnectOptions) {
    return new Connection(options).open();
  }

  private open(): Promise<this> {
    return new Promise((resolve, reject) => {
      const { url, token, client, capabilities, extendedChatFrames } = this.options;
      const socket = this.socket = new WebSocket(new URL("/ws", url));
      socket.onopen = () => socket.send(JSON.stringify({
        type: "hello", protocol: 1, token, client: client ?? { name: "@pitwall/sdk" },
        capabilities, extendedChatFrames,
      } satisfies Hello));
      socket.onclose = ({ code, reason }) => {
        const canRetry = this.options.autoReconnect && !this.closed &&
          (this.welcome || this.retryTimer) && code !== 1009 && code < 4000;
        this.welcome = undefined;
        const error = new ConnectionError(reason || "WebSocket closed", code);
        reject(error);
        for (const request of this.pending.values()) request.reject(error);
        this.pending.clear();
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
        let frame: Server;
        try {
          frame = JSON.parse(data);
          if (typeof frame?.type !== "string") throw new Error();
        } catch {
          this.close();
          return;
        }
        if (!this.welcome) {
          if (frame.type !== "welcome" || frame.protocol !== 1) return this.close();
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
      this.socket.send(JSON.stringify({ ...frame, id }));
      // The protocol identifies the reply shape by the original command id.
      this.pending.set(id, { resolve: reply => resolve(reply as Reply<T["type"]>), reject });
    });
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    clearTimeout(this.retryTimer);
    for (const subscription of this.subscriptions.values()) subscription.finish();
    this.welcome = undefined;
    this.socket.close();
  }

  async [Symbol.asyncDispose]() { this.close(); }
}

/** connect resolves after the daemon accepts the token and sends welcome. */
export const connect = Connection.connect;
