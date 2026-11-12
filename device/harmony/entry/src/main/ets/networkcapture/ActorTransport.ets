import socket from '@ohos.net.socket';
import util from '@ohos.util';
import { BusinessError } from '@ohos.base';

const MAX_FRAME: number = 8 * 1024 * 1024;
export interface ActorCall { token: string; method: string; request: Object; }
interface ActorReply { ok: boolean; result?: Object; error?: string; }
export function frame(value: Object): ArrayBuffer {
  const bytes = new util.TextEncoder().encodeInto(JSON.stringify(value));
  if (bytes.length === 0 || bytes.length > MAX_FRAME) { throw new Error('HARMONY_CAPTURE_CONTROL_FRAME_TOO_LARGE'); }
  const packet = new Uint8Array(bytes.length + 4);
  new DataView(packet.buffer).setUint32(0, bytes.length, false); packet.set(bytes, 4);
  return packet.buffer;
}
class FrameReader {
  private bytes: Uint8Array = new Uint8Array(0);
  take(part: ArrayBuffer): Object | undefined {
    if (this.bytes.length + part.byteLength > MAX_FRAME + 4) { throw new Error('HARMONY_CAPTURE_CONTROL_FRAME_TOO_LARGE'); }
    const combined = new Uint8Array(this.bytes.length + part.byteLength);
    combined.set(this.bytes); combined.set(new Uint8Array(part), this.bytes.length); this.bytes = combined;
    if (combined.length < 4) { return undefined; }
    const size = new DataView(combined.buffer).getUint32(0, false);
    if (size === 0 || size > MAX_FRAME || combined.length > size + 4) { throw new Error('HARMONY_CAPTURE_CONTROL_FRAME_INVALID'); }
    if (combined.length < size + 4) { return undefined; }
    return JSON.parse(util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(combined.slice(4))) as Object;
  }
}
export async function actorCall(port: number, call: ActorCall): Promise<Object> {
  const connection = socket.constructTCPSocketInstance();
  await connection.bind({ address: '127.0.0.1', port: 0, family: 1 });
  let settled: boolean = false;
  const reader = new FrameReader();
  let rejectResult: (error: Error) => void = (): void => {};
  const response = new Promise<Object>((resolve, reject) => {
    rejectResult = reject;
    connection.on('message', (message: socket.SocketMessageInfo) => {
      if (settled) { return; }
      try {
        const value = reader.take(message.message) as ActorReply | undefined;
        if (!value) { return; }
        settled = true;
        if (!value.ok || value.result === undefined) { reject(new Error(value.error || 'HARMONY_CAPTURE_ACTOR_REJECTED')); }
        else { resolve(value.result); }
      } catch (error) { settled = true; reject(error as Error); }
    });
    connection.on('close', () => { if (!settled) { settled = true; reject(new Error('HARMONY_CAPTURE_ACTOR_REPLY_UNCONFIRMED')); } });
    connection.on('error', (error: BusinessError) => { if (!settled) { settled = true; reject(new Error('HARMONY_CAPTURE_ACTOR_CONNECTION_FAILED')); } });
  });
  try {
    await connection.connect({ address: { address: '127.0.0.1', port: port, family: 1 } });
    await connection.send({ data: frame(call) });
  } catch (error) { settled = true; rejectResult(new Error('HARMONY_CAPTURE_ACTOR_DISPATCH_UNCONFIRMED')); }
  try { return await response; }
  finally { await connection.close(); }
}
export class ActorServer {
  private server: socket.TCPSocketServer = socket.constructTCPSocketServerInstance();
  private connections: Array<socket.TCPSocketConnection> = [];
  private closing: Map<socket.TCPSocketConnection, Promise<void>> = new Map();
  private handlers: Map<socket.TCPSocketConnection, Promise<void>> = new Map();
  private accepting: boolean = true;
  private serverClosed: boolean = false;
  private closureFailed: boolean = false;
  private retirement?: Promise<void>;
  private token: string;
  private handle: (method: string, request: Object) => Promise<Object>;
  constructor(token: string, handle: (method: string, request: Object) => Promise<Object>) { this.token = token; this.handle = handle; }
  async start(): Promise<number> {
    this.server.on('connect', (connection: socket.TCPSocketConnection) => {
      this.connections.push(connection);
      const reader = new FrameReader();
      let admitted: boolean = false;
      connection.on('message', (message: socket.SocketMessageInfo) => {
        if (admitted || !this.accepting) { return; }
        try {
          const value = reader.take(message.message) as ActorCall | undefined;
          if (!value) { return; }
          admitted = true;
          if (value.token !== this.token || !value.method || value.request === undefined) { throw new Error('HARMONY_CAPTURE_ACTOR_OWNER_MISMATCH'); }
          const task = this.reply(connection, value).then(() => {
            this.handlers.delete(connection);
          }, (error: Error) => {
            // reply() has settled through its socket-close finally. Losing a
            // reply is not a live producer; actual close failures are retained
            // independently by closeConnection and still block retirement.
            this.handlers.delete(connection);
            console.error('VILOX_CAPTURE_CONTROL_RESPONSE_UNCONFIRMED');
          });
          this.handlers.set(connection, task);
        } catch (error) { admitted = true; this.closeUnadmitted(connection); }
      });
      connection.on('error', (error: BusinessError) => { this.closeUnadmitted(connection); });
      connection.on('close', () => {
        const index = this.connections.indexOf(connection);
        if (index >= 0) { this.connections.splice(index, 1); }
        // A close event does not settle the SDK close Promise or a handler.
      });
      if (!this.accepting) { this.closeUnadmitted(connection); }
    });
    await this.server.listen({ address: '127.0.0.1', port: 0, family: 1 });
    const address = await this.server.getLocalAddress();
    if (address.port === undefined || address.port <= 0) { throw new Error('HARMONY_CAPTURE_ACTOR_PORT_UNAVAILABLE'); }
    return address.port;
  }
  fence(): void { this.accepting = false; }
  private async reply(connection: socket.TCPSocketConnection, call: ActorCall): Promise<void> {
    try {
      let reply: ActorReply;
      try { reply = { ok: true, result: await this.handle(call.method, call.request) }; }
      catch (error) { reply = { ok: false, error: (error as Error).message }; }
      await connection.send({ data: frame(reply) });
    } finally { await this.closeConnection(connection); }
  }
  private closeUnadmitted(connection: socket.TCPSocketConnection): void {
    this.closeConnection(connection).catch((error: Error) => {
      this.closureFailed = true; console.error('VILOX_CAPTURE_CONTROL_CLOSE_UNCONFIRMED');
    });
  }
  private async closeConnection(connection: socket.TCPSocketConnection): Promise<void> {
    let pending = this.closing.get(connection);
    if (!pending) {
      if (this.connections.indexOf(connection) < 0) { return; }
      pending = connection.close(); this.closing.set(connection, pending);
    }
    try {
      await pending;
      const index = this.connections.indexOf(connection);
      if (index >= 0) { this.connections.splice(index, 1); }
    } catch (error) { this.closureFailed = true; throw error as Error; }
    finally { this.closing.delete(connection); }
  }
  async close(): Promise<void> {
    this.fence();
    if (!this.retirement) { this.retirement = this.closeOwned(); }
    return this.retirement;
  }
  private async closeOwned(): Promise<void> {
    // Stop returns a running receipt; it never awaits this independent task.
    // Keep every admitted handler through its reply and socket-close result.
    for (const connection of this.connections.slice()) {
      if (!this.handlers.has(connection)) { this.closeUnadmitted(connection); }
    }
    await Promise.all(Array.from(this.handlers.values()));
    // Some SDKs close child sockets with the listener. Finish original replies
    // before invoking that close, while the synchronous fence rejects admission.
    try { await this.server.close(); this.serverClosed = true; }
    catch (error) { this.closureFailed = true; }
    for (const connection of this.connections.slice()) { await this.closeConnection(connection); }
    await Promise.all(Array.from(this.closing.values()));
    if (this.closureFailed || !this.serverClosed || this.connections.length > 0 || this.handlers.size > 0 || this.closing.size > 0) {
      throw new Error('HARMONY_CAPTURE_CONTROL_CLOSURE_UNCONFIRMED');
    }
  }
}
