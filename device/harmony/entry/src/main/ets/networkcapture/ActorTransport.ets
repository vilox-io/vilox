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
  new DataView(packet.buffer).setUint32(0, bytes.length, false);
  packet.set(bytes, 4);
  return packet.buffer;
}

class FrameReader {
  private bytes: Uint8Array = new Uint8Array(0);
  take(part: ArrayBuffer): Object | undefined {
    if (this.bytes.length + part.byteLength > MAX_FRAME + 4) { throw new Error('HARMONY_CAPTURE_CONTROL_FRAME_TOO_LARGE'); }
    const combined = new Uint8Array(this.bytes.length + part.byteLength);
    combined.set(this.bytes);
    combined.set(new Uint8Array(part), this.bytes.length);
    this.bytes = combined;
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
  const reader = new FrameReader();
  let settled: boolean = false;
  let rejectReply: (error: Error) => void = (): void => {};
  const response = new Promise<Object>((resolve, reject) => {
    rejectReply = reject;
    connection.on('message', (message: socket.SocketMessageInfo) => {
      if (settled) { return; }
      try {
        const value = reader.take(message.message) as ActorReply | undefined;
        if (!value) { return; }
        settled = true;
        if (!value.ok || value.result === undefined) { reject(new Error(value.error || 'HARMONY_CAPTURE_ACTOR_REJECTED')); }
        else { resolve(value.result); }
      } catch (error) {
        settled = true;
        reject(error as Error);
      }
    });
    connection.on('close', () => {
      if (!settled) { settled = true; reject(new Error('HARMONY_CAPTURE_ACTOR_REPLY_FAILED')); }
    });
    connection.on('error', (_error: BusinessError) => {
      if (!settled) { settled = true; reject(new Error('HARMONY_CAPTURE_ACTOR_CONNECTION_FAILED')); }
    });
  });
  try {
    await connection.connect({ address: { address: '127.0.0.1', port: port, family: 1 } });
    await connection.send({ data: frame(call) });
  } catch (error) {
    settled = true;
    rejectReply(new Error('HARMONY_CAPTURE_ACTOR_DISPATCH_FAILED'));
  }
  try { return await response; }
  finally { await connection.close(); }
}

export class ActorServer {
  private server: socket.TCPSocketServer = socket.constructTCPSocketServerInstance();
  private connections: Set<socket.TCPSocketConnection> = new Set<socket.TCPSocketConnection>();
  private token: string;
  private handle: (method: string, request: Object) => Promise<Object>;
  private accepting: boolean = true;
  private afterReply?: () => Promise<void>;
  constructor(token: string, handle: (method: string, request: Object) => Promise<Object>) {
    this.token = token;
    this.handle = handle;
  }
  async start(): Promise<number> {
    this.server.on('connect', (connection: socket.TCPSocketConnection) => {
      this.connections.add(connection);
      const reader = new FrameReader();
      let handled: boolean = false;
      connection.on('message', (message: socket.SocketMessageInfo) => {
        if (handled) { return; }
        try {
          const value = reader.take(message.message) as ActorCall | undefined;
          if (!value) { return; }
          handled = true;
          if (!this.accepting || value.token !== this.token || !value.method || value.request === undefined) {
            throw new Error('HARMONY_CAPTURE_ACTOR_OWNER_MISMATCH');
          }
          this.reply(connection, value).catch((error: Error) => {
            console.error('HARMONY_CAPTURE_ACTOR_REPLY_FAILED ' + error.message);
          });
        } catch (error) {
          handled = true;
          this.closeConnection(connection).catch((): void => {});
        }
      });
      connection.on('error', (_error: BusinessError) => {
        this.closeConnection(connection).catch((): void => {});
      });
      connection.on('close', () => { this.connections.delete(connection); });
      if (!this.accepting) { this.closeConnection(connection).catch((): void => {}); }
    });
    await this.server.listen({ address: '127.0.0.1', port: 0, family: 1 });
    const address = await this.server.getLocalAddress();
    if (address.port === undefined || address.port <= 0) { throw new Error('HARMONY_CAPTURE_ACTOR_PORT_UNAVAILABLE'); }
    return address.port;
  }
  private async reply(connection: socket.TCPSocketConnection, call: ActorCall): Promise<void> {
    try {
      let reply: ActorReply;
      try { reply = { ok: true, result: await this.handle(call.method, call.request) }; }
      catch (error) { reply = { ok: false, error: (error as Error).message }; }
      await connection.send({ data: frame(reply) });
    } finally {
      await this.closeConnection(connection);
      const action = this.afterReply;
      this.afterReply = undefined;
      if (action) {
        try { await action(); }
        catch (error) { console.error('HARMONY_CAPTURE_ACTOR_AFTER_REPLY_FAILED'); }
      }
    }
  }
  afterNextReply(action: () => Promise<void>): void { this.afterReply = action; }
  private async closeConnection(connection: socket.TCPSocketConnection): Promise<void> {
    if (!this.connections.delete(connection)) { return; }
    try { await connection.close(); }
    catch (error) { console.error('HARMONY_CAPTURE_ACTOR_CLOSE_FAILED'); }
  }
  async close(): Promise<void> {
    this.accepting = false;
    try { await this.server.close(); }
    catch (error) { console.error('HARMONY_CAPTURE_ACTOR_SERVER_CLOSE_FAILED'); }
    await Promise.all(Array.from(this.connections).map((connection: socket.TCPSocketConnection): Promise<void> =>
      this.closeConnection(connection)));
  }
}
