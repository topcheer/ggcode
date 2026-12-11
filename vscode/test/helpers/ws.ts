// A minimal RFC 6455 client (text frames only) on top of node:http, so the
// integration test can drive the backend's chat WebSocket from inside the
// VS Code extension host, whose Node runtime has no global WebSocket.
import * as crypto from "node:crypto";
import * as http from "node:http";
import type { Duplex } from "node:stream";

export interface WsMessage {
  [key: string]: unknown;
}

export interface WsClient {
  /** Every parsed JSON message received so far. */
  messages: WsMessage[];
  send(message: unknown): void;
  /** Resolves with the first message that satisfies `predicate`. */
  wait(predicate: (message: WsMessage) => boolean, timeoutMs: number): Promise<WsMessage>;
  close(): void;
}

function encodeText(text: string): Buffer {
  const payload = Buffer.from(text, "utf8");
  let header: Buffer;
  if (payload.length < 126) {
    header = Buffer.from([0x81, 0x80 | payload.length]);
  } else if (payload.length < 65_536) {
    header = Buffer.alloc(4);
    header[0] = 0x81;
    header[1] = 0x80 | 126;
    header.writeUInt16BE(payload.length, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x81;
    header[1] = 0x80 | 127;
    header.writeBigUInt64BE(BigInt(payload.length), 2);
  }
  const mask = crypto.randomBytes(4);
  const masked = Buffer.alloc(payload.length);
  for (let i = 0; i < payload.length; i++) masked[i] = payload[i] ^ mask[i % 4];
  return Buffer.concat([header, mask, masked]);
}

/** Collects whole text messages from (possibly fragmented) server frames. */
class FrameReader {
  private buffer = Buffer.alloc(0);
  private fragments: Buffer[] = [];

  push(chunk: Buffer, onText: (text: string) => void, onClose: () => void): void {
    this.buffer = Buffer.concat([this.buffer, chunk]);
    for (;;) {
      if (this.buffer.length < 2) return;
      const fin = (this.buffer[0] & 0x80) !== 0;
      const opcode = this.buffer[0] & 0x0f;
      const masked = (this.buffer[1] & 0x80) !== 0;
      let length = this.buffer[1] & 0x7f;
      let offset = 2;
      if (length === 126) {
        if (this.buffer.length < 4) return;
        length = this.buffer.readUInt16BE(2);
        offset = 4;
      } else if (length === 127) {
        if (this.buffer.length < 10) return;
        length = Number(this.buffer.readBigUInt64BE(2));
        offset = 10;
      }
      if (masked) offset += 4; // servers must not mask; tolerate it anyway
      if (this.buffer.length < offset + length) return;
      const payload = this.buffer.subarray(offset, offset + length);
      this.buffer = this.buffer.subarray(offset + length);
      if (opcode === 0x8) {
        onClose();
        return;
      }
      // 0x1 text, 0x0 continuation, 0x2 binary: all forwarded as text fragments.
      if (opcode !== 0x9) this.fragments.push(payload);
      if (fin && this.fragments.length) {
        const whole = Buffer.concat(this.fragments).toString("utf8");
        this.fragments = [];
        onText(whole);
      }
    }
  }
}

export function connectWs(url: URL, headers: Record<string, string> = {}): Promise<WsClient> {
  return new Promise((resolve, reject) => {
    const key = crypto.randomBytes(16).toString("base64");
    const request = http.request({
      host: url.hostname,
      port: url.port,
      path: `${url.pathname}${url.search}`,
      headers: {
        ...headers,
        Connection: "Upgrade",
        Upgrade: "websocket",
        "Sec-WebSocket-Key": key,
        "Sec-WebSocket-Version": "13",
      },
    });
    request.on("upgrade", (res, socket: Duplex) => {
      const accept = res.headers["sec-websocket-accept"];
      const expected = crypto.createHash("sha1").update(`${key}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`).digest("base64");
      if (accept !== expected) {
        socket.destroy();
        reject(new Error("websocket handshake rejected"));
        return;
      }
      const messages: WsMessage[] = [];
      const waiters: Array<{ predicate: (m: WsMessage) => boolean; resolve: (m: WsMessage) => void; timer: NodeJS.Timeout }> = [];
      const reader = new FrameReader();
      socket.on("data", (chunk: Buffer) =>
        reader.push(
          chunk,
          (text) => {
            let message: WsMessage;
            try {
              message = JSON.parse(text) as WsMessage;
            } catch {
              return; // the chat stream also emits "[DONE]"-style control frames
            }
            messages.push(message);
            for (const waiter of waiters.slice()) {
              if (waiter.predicate(message)) {
                clearTimeout(waiter.timer);
                waiters.splice(waiters.indexOf(waiter), 1);
                waiter.resolve(message);
              }
            }
          },
          () => socket.end(),
        ),
      );
      const client: WsClient = {
        messages,
        send: (message: unknown) => socket.write(encodeText(JSON.stringify(message))),
        wait: (predicate, timeoutMs) =>
          new Promise<WsMessage>((waitResolve, waitReject) => {
            const existing = messages.find(predicate);
            if (existing) return waitResolve(existing);
            const waiter = {
              predicate,
              resolve: waitResolve,
              timer: setTimeout(() => {
                waiters.splice(waiters.indexOf(waiter), 1);
                waitReject(new Error(`no matching websocket message within ${timeoutMs} ms (seen ${messages.length})`));
              }, timeoutMs),
            };
            waiters.push(waiter);
          }),
        close: () => socket.end(),
      };
      resolve(client);
    });
    request.on("error", reject);
    request.end();
  });
}
