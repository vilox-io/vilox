import http from '@ohos.net.http';
import webSocket from '@ohos.net.webSocket';
import util from '@ohos.util';

// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
// HTTP/2 and gRPC request HTTP/2 via usingProtocol; whether that works as
// cleartext prior knowledge must be verified on device.

export interface NetResult {
  code: number;
  body: string;
}

export function labServer(): string {
  return AppStorage.get<string>('labServer') ?? 'http://127.0.0.1:8787';
}

function headers(json: boolean): Record<string, string> {
  const h: Record<string, string> = {
    'X-Lab-Client': 'harmony',
    'X-Lab-Run': AppStorage.get<string>('labRun') ?? '',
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

// Unary /vilox.lab.v1.Lab/Echo, hand-framed like Android:
// 5-byte gRPC prefix + EchoRequest{string message = 1}, over HTTP/2.
// Whether @ohos.net.http speaks cleartext HTTP/2 with prior knowledge must be
// verified on device; if it falls back to HTTP/1.1 the server answers 505.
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
  const client = http.createHttp();
  try {
    const h = headers(false);
    h['Content-Type'] = 'application/grpc';
    h['TE'] = 'trailers';
    const res = await client.request(labServer() + '/vilox.lab.v1.Lab/Echo', {
      method: http.RequestMethod.POST,
      header: h,
      extraData: frame.buffer,
      usingProtocol: http.HttpProtocol.HTTP2,
      expectDataType: http.HttpDataType.ARRAY_BUFFER,
      readTimeout: 10000,
      connectTimeout: 10000,
    });
    if (res.responseCode !== 200) { throw new Error('HTTP ' + res.responseCode); }
    // Trailers are not exposed by @ohos.net.http; a status in headers means an error.
    const hdr = res.header as Record<string, string>;
    const status = hdr['grpc-status'] ?? hdr['Grpc-Status'];
    if (status !== undefined && status !== '0') { throw new Error('grpc-status ' + status); }
    const body = new Uint8Array(res.result as ArrayBuffer);
    if (body.length < 5) { throw new Error('empty gRPC reply'); }
    return decodeStringField1(body.subarray(5));
  } finally {
    client.destroy();
  }
}

function decodeStringField1(b: Uint8Array): string {
  let i = 0;
  let out = '';
  const varint = (): number => {
    let shift = 0;
    let result = 0;
    while (i < b.length) {
      const c = b[i++];
      result += (c & 0x7F) * Math.pow(2, shift);
      if (c < 0x80) { return result; }
      shift += 7;
    }
    throw new Error('truncated varint');
  };
  while (i < b.length) {
    const tag = varint();
    const wire = tag % 8;
    if (wire === 0) { varint(); }
    else if (wire === 1) { i += 8; }
    else if (wire === 5) { i += 4; }
    else if (wire === 2) {
      const l = varint();
      if (i + l > b.length) { throw new Error('truncated field'); }
      if (Math.floor(tag / 8) === 1) { out = util.TextDecoder.create('utf-8').decodeToString(b.subarray(i, i + l)); }
      i += l;
    } else { throw new Error('unsupported wire type'); }
  }
  return out;
}
