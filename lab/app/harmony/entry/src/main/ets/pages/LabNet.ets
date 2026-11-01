import http from '@ohos.net.http';
import webSocket from '@ohos.net.webSocket';
import util from '@ohos.util';
import { LabGrpcHeaders } from 'liblabgrpc.so';

// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
// HTTP2 asks the system client to negotiate h2. For cleartext URLs its
// CURL_HTTP_VERSION_2_0 transport uses HTTP/1.1 Upgrade, not prior knowledge.

export interface NetResult {
  code: number;
  body: string;
}

export function labServer(): string {
  const server = AppStorage.get<string>('labServer');
  if (server === undefined || server.length === 0) { throw new Error('LAB_PREPARATION_REQUIRED: labServer'); }
  return server;
}

function headers(json: boolean): Record<string, string> {
  const h: Record<string, string> = {
    'X-Lab-Client': 'harmony',
    'X-Lab-Run': AppStorage.get<string>('labRun') ?? '',
    'X-Lab-Server-Instance': AppStorage.get<string>('labServerInstance') ?? '',
  };
  if (json) { h['Content-Type'] = 'application/json'; }
  return h;
}

export async function labRequest(method: http.RequestMethod, path: string, body?: string,
  h2?: boolean): Promise<NetResult> {
  const client = http.createHttp();
  try {
    const options: http.HttpRequestOptions = {
      method: method,
      header: headers(body !== undefined),
      extraData: body,
      readTimeout: 30000,
      connectTimeout: 10000,
      expectDataType: http.HttpDataType.STRING,
    };
    if (h2 === true) { options.usingProtocol = http.HttpProtocol.HTTP2; }
    const res = await client.request(labServer() + path, options);
    return { code: res.responseCode, body: typeof res.result === 'string' ? res.result : '' };
  } finally {
    client.destroy();
  }
}

export function labGet(path: string, h2?: boolean): Promise<NetResult> {
  return labRequest(http.RequestMethod.GET, path, undefined, h2);
}

export function labPost(path: string, json: string): Promise<NetResult> {
  return labRequest(http.RequestMethod.POST, path, json);
}

// Connects to /api/ws, sends `text`, resolves with the first reply.
export function labWsEcho(text: string): Promise<string> {
  return new Promise<string>((resolve, reject) => {
    const ws = webSocket.createWebSocket();
    const url = labServer().replace(/^http/, 'ws') + '/api/ws';
    ws.on('open', () => { ws.send(text); });
    ws.on('message', (err, value) => {
      if (err) { reject(err); return; }
      resolve(typeof value === 'string' ? value : '');
      ws.close();
    });
    ws.on('error', (err) => { reject(err); });
    ws.connect(url, { header: headers(false) });
  });
}

// Streams /api/sse with requestInStream; onTick runs for every `event: tick`
// as it arrives. Resolves when the stream ends.
export function labSse(path: string, onTick: (data: string) => void): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    const client = http.createHttp();
    const decoder = util.TextDecoder.create('utf-8');
    let buffer = '';
    let event = 'message';
    const consume = (): void => {
      let nl = buffer.indexOf('\n');
      while (nl >= 0) {
        const line = buffer.substring(0, nl).replace(/\r$/, '');
        buffer = buffer.substring(nl + 1);
        if (line.startsWith('event: ')) { event = line.substring(7); }
        else if (line.startsWith('data: ') && event === 'tick') { onTick(line.substring(6)); }
        else if (line.length === 0) { event = 'message'; }
        nl = buffer.indexOf('\n');
      }
    };
    client.on('dataReceive', (chunk: ArrayBuffer) => {
      buffer += decoder.decodeToString(new Uint8Array(chunk), { stream: true });
      consume();
    });
    client.on('dataEnd', () => { consume(); client.destroy(); resolve(); });
    client.requestInStream(labServer() + path, { method: http.RequestMethod.GET, header: headers(false), readTimeout: 30000 })
      .then((code: number) => {
        if (code !== 200) { client.destroy(); reject(new Error('HTTP ' + code)); }
      })
      .catch((err: Error) => { client.destroy(); reject(err); });
  });
}

// Unary /vilox.lab.v1.Lab/Echo: the normal system HTTP request still owns
// transport, routing and TLS trust. A read-only public API24 observer supplies
// its final raw trailers; HttpResponse.header can omit that last header block.
// The Lab server accepts the system client's cleartext h2c Upgrade. A real
// HTTP/1.1 fallback still receives 505; it cannot satisfy this gRPC call.
export async function labGrpcEcho(message: string): Promise<string> {
  const text = new util.TextEncoder().encodeInto(message);
  const msg: number[] = [0x0A];
  let n = text.length;
  while (n >= 0x80) { msg.push((n & 0x7F) | 0x80); n = n >>> 7; }
  msg.push(n);
  text.forEach((b: number) => { msg.push(b); });
  const frame = new Uint8Array(5 + msg.length);
  const len = msg.length;
  frame[1] = (len >>> 24) & 0xFF; frame[2] = (len >>> 16) & 0xFF; frame[3] = (len >>> 8) & 0xFF; frame[4] = len & 0xFF;
  frame.set(msg, 5);
  let observer: LabGrpcHeaders;
  try { observer = (await import('liblabgrpc.so')).default; }
  catch (error) { throw new Error('LAB_GRPC_TRAILERS_UNAVAILABLE: public API24 observer required'); }
  const token = util.generateRandomUUID(true);
  const url = labServer() + '/vilox.lab.v1.Lab/Echo';
  const client = http.createHttp();
  let registered = false;
  try {
    observer.begin(token, url); registered = true;
    const h = headers(false);
    h['Content-Type'] = 'application/grpc';
    h['TE'] = 'trailers';
    h['X-Lab-Grpc-Token'] = token;
    const res = await client.request(url, {
      method: http.RequestMethod.POST,
      header: h,
      extraData: frame.buffer,
      usingProtocol: http.HttpProtocol.HTTP2,
      expectDataType: http.HttpDataType.ARRAY_BUFFER,
      readTimeout: 10000,
      connectTimeout: 10000,
      usingCache: false,
      maxRedirects: 0,
    });
    if (res.responseCode !== 200) { throw new Error('HTTP ' + res.responseCode); }
    requireGrpcSuccess(observer.read(token));
    if (!(res.result instanceof ArrayBuffer)) { throw new Error('invalid gRPC response body'); }
    const body = new Uint8Array(res.result as ArrayBuffer);
    if (body.length < 5) { throw new Error('empty gRPC reply'); }
    const size = body[1] * 16777216 + body[2] * 65536 + body[3] * 256 + body[4];
    if (body[0] !== 0 || size !== body.length - 5) { throw new Error('invalid gRPC response frame'); }
    return decodeStringField1(body.subarray(5));
  } finally {
    try { if (registered) { observer.drop(token); } }
    finally { client.destroy(); }
  }
}

function requireGrpcSuccess(rawHeaders: Array<string>): void {
  let status: string | undefined; let message: string | undefined; let contentType: string | undefined;
  for (const raw of rawHeaders) {
    for (const line of raw.split('\n')) {
      const colon = line.indexOf(':');
      if (colon < 0) { continue; }
      const name = line.substring(0, colon).trim().toLowerCase();
      const value = line.substring(colon + 1).trim();
      if (name === 'content-type') { contentType = value; }
      if (name === 'grpc-status') {
        if (status !== undefined) { throw new Error('duplicate grpc-status'); }
        status = value;
      }
      if (name === 'grpc-message') {
        if (message !== undefined) { throw new Error('duplicate grpc-message'); }
        message = value;
      }
    }
  }
  if (contentType === undefined || !/^application\/grpc(?:\+proto)?(?:\s*;.*)?$/i.test(contentType)) { throw new Error('invalid gRPC content-type'); }
  if (status === undefined) { throw new Error('LAB_GRPC_STATUS_UNAVAILABLE'); }
  if (!/^(0|[1-9][0-9]*)$/.test(status)) { throw new Error('invalid grpc-status'); }
  if (status !== '0') { throw new Error('grpc-status ' + status + (message === undefined ? '' : ': ' + decodeURIComponent(message))); }
}

function decodeStringField1(b: Uint8Array): string {
  let i = 0;
  let out = '';
  const varint = (maximum: number = 5): number => {
    let result = 0;
    for (let offset = 0; offset < maximum && i < b.length; offset++) {
      const c = b[i++];
      if (maximum === 5) { result += (c & 0x7F) * Math.pow(2, offset * 7); }
      if (c < 0x80) {
        if (offset === maximum - 1 && c > (maximum === 5 ? 15 : 1)) { throw new Error('invalid varint'); }
        return result;
      }
    }
    throw new Error('invalid or truncated varint');
  };
  while (i < b.length) {
    const tag = varint();
    const wire = tag % 8;
    const field = Math.floor(tag / 8);
    if (field === 0 || field === 1 && wire !== 2) { throw new Error('invalid protobuf field'); }
    if (wire === 0) { varint(10); }
    else if (wire === 1 || wire === 5) {
      const size = wire === 1 ? 8 : 4;
      if (i + size > b.length) { throw new Error('truncated fixed field'); }
      i += size;
    }
    else if (wire === 2) {
      const l = varint();
      if (i + l > b.length) { throw new Error('truncated field'); }
      if (field === 1) { out = util.TextDecoder.create('utf-8', { fatal: true }).decodeToString(b.subarray(i, i + l)); }
      i += l;
    } else { throw new Error('unsupported wire type'); }
  }
  return out;
}
