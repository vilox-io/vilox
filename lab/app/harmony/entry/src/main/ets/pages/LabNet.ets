import http from '@ohos.net.http';
import webSocket from '@ohos.net.webSocket';
import util from '@ohos.util';
import cryptoFramework from '@ohos.security.cryptoFramework';
import deviceInfo from '@ohos.deviceInfo';
import connection from '@ohos.net.connection';
import { certificateManager } from '@kit.DeviceCertificateKit';
import grpc from 'liblabgrpc.so';

// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
// HTTP2 asks the system client to negotiate h2. For cleartext URLs its
// CURL_HTTP_VERSION_2_0 transport uses HTTP/1.1 Upgrade, not prior knowledge.

export interface NetResult {
  code: number;
  body: string;
}

// Mirrors lab/proto/lab.proto. Undefined optional fields preserve wire absence.
export interface LabGrpcChild {
  label?: string;
  retained: string;
  stable: string;
}

export interface LabGrpcReply {
  message: string;
  count: string;
  explicitEmpty?: string;
  selected?: LabGrpcChild;
  alternate?: string;
  child?: LabGrpcChild;
}

export function labServer(): string {
  const server = AppStorage.get<string>('labServer');
  if (server === undefined || server.length === 0) { throw new Error('LAB_PREPARATION_REQUIRED: labServer'); }
  return server;
}

function labProxy(): http.HttpProxy | undefined {
  const value = AppStorage.get<string>('labProxy') ?? '';
  if (value.length === 0) { return undefined; }
  const index = value.lastIndexOf(':');
  return { host: value.substring(0, index), port: Number(value.substring(index + 1)), exclusionList: [] };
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
  h2?: boolean, token?: string): Promise<NetResult> {
  const client = http.createHttp();
  try {
    const requestHeaders = headers(body !== undefined);
    if (token !== undefined && token.length > 0) { requestHeaders['Authorization'] = 'Bearer ' + token; }
    const options: http.HttpRequestOptions = {
      method: method,
      header: requestHeaders,
      extraData: body,
      readTimeout: 30000,
      connectTimeout: 10000,
      expectDataType: http.HttpDataType.STRING,
    };
    const proxy = labProxy();
    if (proxy !== undefined) { options.usingProxy = proxy; }
    if (h2 === true) { options.usingProtocol = http.HttpProtocol.HTTP2; }
    const res = await client.request(labServer() + path, options);
    return { code: res.responseCode, body: typeof res.result === 'string' ? res.result : '' };
  } finally {
    client.destroy();
  }
}

export function labGet(path: string, h2?: boolean, token?: string): Promise<NetResult> {
  return labRequest(http.RequestMethod.GET, path, undefined, h2, token);
}

export function labPost(path: string, json: string, token?: string): Promise<NetResult> {
  return labRequest(http.RequestMethod.POST, path, json, undefined, token);
}

// Connects to /api/ws, sends `text`, resolves with the first reply.
export function labWsEcho(text: string): Promise<string> {
  return new Promise<string>((resolve, reject) => {
    const ws = webSocket.createWebSocket();
    const url = labServer().replace(/^http/, 'ws') + '/api/ws';
    let reply: string | undefined = undefined;
    let settled = false;
    ws.on('open', () => { ws.send(text); });
    ws.on('message', (err, value) => {
      if (err || settled) { if (err && !settled) { settled = true; reject(err); } return; }
      reply = typeof value === 'string' ? value : '';
      ws.close({ code: 1000, reason: 'normal' });
    });
    ws.on('close', (err, _value) => {
      if (settled) return;
      settled = true;
      if (err) { reject(err); return; }
      if (reply === undefined) { reject(new Error('LAB_WEBSOCKET_CLOSED_BEFORE_REPLY')); return; }
      resolve(reply);
    });
    ws.on('error', (err) => { reject(err); });
    const options: webSocket.WebSocketRequestOptions = { header: headers(false) };
    const proxy = labProxy();
    if (proxy !== undefined) { options.proxy = proxy; }
    ws.connect(url, options);
  });
}

// The page owns this token; cancelling destroys only this request's system client.
export class LabRequestCancellation {
  cancelled: boolean = false;
  private stop?: () => void;
  bind(stop: () => void): void {
    this.stop = stop;
    if (this.cancelled) { stop(); }
  }
  finish(): void { this.stop = undefined; }
  cancel(): void { this.cancelled = true; this.stop?.(); }
}

// Completion requires both a successful HTTP status and the system dataEnd event.
function labStream(path: string, onChunk: (chunk: Uint8Array) => void,
  onHeaders: (values: Record<string, Object>) => void, cancellation?: LabRequestCancellation): Promise<number> {
  return new Promise<number>((resolve, reject) => {
    const client = http.createHttp();
    let settled = false;
    let ended = false;
    let status: number | undefined = undefined;
    const fail = (error: Error): void => {
      if (settled) { return; }
      settled = true;
      cancellation?.finish();
      client.destroy();
      reject(error);
    };
    const finish = (): void => {
      if (settled || !ended || status === undefined) { return; }
      settled = true;
      cancellation?.finish();
      client.destroy();
      resolve(status);
    };
    cancellation?.bind(() => { fail(new Error('LAB_REQUEST_CANCELLED')); });
    if (settled) { return; }
    client.on('headersReceive', (values: Object) => { onHeaders(values as Record<string, Object>); });
    client.on('dataReceive', (chunk: ArrayBuffer) => {
      if (!settled) {
        try { onChunk(new Uint8Array(chunk)); } catch (error) { fail(error as Error); }
      }
    });
    client.on('dataEnd', () => { ended = true; finish(); });
    const options: http.HttpRequestOptions = { method: http.RequestMethod.GET, header: headers(false),
      readTimeout: 30000, connectTimeout: 10000 };
    const proxy = labProxy();
    if (proxy !== undefined) { options.usingProxy = proxy; }
    client.requestInStream(labServer() + path, options)
      .then((code: number) => {
        status = code;
        if (code !== 200) { fail(new Error('HTTP ' + code)); } else { finish(); }
      }).catch((error: Error) => { fail(error); });
  });
}

export interface LabSseResult { doneObserved: boolean; eofObserved: boolean; }

// onTick runs for every actual event; neither count nor elapsed time implies completion.
export async function labSse(path: string, onTick: (data: string) => void,
  cancellation?: LabRequestCancellation): Promise<LabSseResult> {
  const decoder = util.TextDecoder.create('utf-8');
  let buffer = '';
  let event = 'message';
  let done = false;
  const consume = (): void => {
    let nl = buffer.indexOf('\n');
    while (nl >= 0) {
      const line = buffer.substring(0, nl).replace(/\r$/, '');
      buffer = buffer.substring(nl + 1);
      if (line.startsWith('event: ')) { event = line.substring(7); }
      else if (line.startsWith('data: ') && event === 'tick') { onTick(line.substring(6)); }
      else if (line === 'data: done' && event === 'done') { done = true; }
      else if (line.length === 0) { event = 'message'; }
      nl = buffer.indexOf('\n');
    }
  };
  await labStream(path, (chunk: Uint8Array) => {
    buffer += decoder.decodeToString(chunk, { stream: true });
    consume();
  }, (_values: Record<string, Object>) => {}, cancellation);
  buffer += decoder.decodeToString(new Uint8Array(0), { stream: false });
  consume();
  return { doneObserved: done, eofObserved: true };
}

export enum LabBodyFixture { ASCII = 'ascii', BINARY = 'binary' }
export interface LabBodyFixtureResult { summary: string; facts: string; }
export function labBodyLabel(fixture: LabBodyFixture): string { return fixture === LabBodyFixture.ASCII ? 'Large body' : 'Binary body'; }

function fixtureHeader(values: Record<string, Object>, name: string): string | undefined {
  const key = Object.keys(values).find((item: string): boolean => item.toLowerCase() === name.toLowerCase());
  return key === undefined ? undefined : String(values[key]);
}

export async function labBodyFixture(fixture: LabBodyFixture, cancellation: LabRequestCancellation): Promise<LabBodyFixtureResult> {
  const expectedBytes = 3 * 1024 * 1024;
  const target = labServer() + '/api/body/' + fixture;
  const hash = cryptoFramework.createMd('SHA256');
  const ascii = new util.TextEncoder().encodeInto('0123456789abcdef\n');
  let received = 0;
  let firstMismatch: number | undefined = undefined;
  let responseHeaders: Record<string, Object> = {};
  const code = await labStream('/api/body/' + fixture, (chunk: Uint8Array) => {
    hash.updateSync({ data: chunk });
    for (let i = 0; i < chunk.length; i++) {
      const expected = fixture === LabBodyFixture.ASCII ? ascii[(received + i) % 17] : (received + i) & 255;
      if (firstMismatch === undefined && chunk[i] !== expected) { firstMismatch = received + i; }
    }
    received += chunk.length;
  }, (values: Record<string, Object>) => { responseHeaders = values; }, cancellation);
  const sha256 = Array.from(hash.digestSync().data).map((byte: number): string => byte.toString(16).padStart(2, '0')).join('');
  const headerHash = fixtureHeader(responseHeaders, 'X-Lab-Body-SHA256');
  const pattern = fixtureHeader(responseHeaders, 'X-Lab-Body-Pattern');
  const lengthHeader = fixtureHeader(responseHeaders, 'Content-Length');
  const transfer = fixtureHeader(responseHeaders, 'Transfer-Encoding');
  const fixtureLength = Number(fixtureHeader(responseHeaders, 'X-Lab-Body-Length'));
  const framingMatches = fixture === LabBodyFixture.ASCII ? Number(lengthHeader) === expectedBytes && transfer === undefined :
    lengthHeader === undefined && transfer?.toLowerCase() === 'chunked';
  const bodyComplete = received === expectedBytes && firstMismatch === undefined;
  const framingVerification = framingMatches ? 'matched' :
    (lengthHeader === undefined && transfer === undefined ? 'unknown' : 'mismatch');
  const complete = code === 200 && bodyComplete && fixtureLength === expectedBytes && pattern === fixture && headerHash === sha256;
  const facts = JSON.stringify({ pattern: fixture, url: target, status: code, expectedBytes: expectedBytes,
    receivedBytes: received, contentLengthHeader: lengthHeader ?? null, transferEncoding: transfer ?? null,
    fixtureLength: fixtureLength, sha256: sha256, headerSha256: headerHash, headerPattern: pattern,
    firstMismatch: firstMismatch ?? null, framingVerification: framingVerification,
    bodyComplete: bodyComplete, eofObserved: true, complete: complete });
  return { summary: complete ? labBodyLabel(fixture) + ': ' + received + ' bytes, SHA-256 ' + sha256 : labBodyLabel(fixture) + ': mismatch', facts: facts };
}

// Unary /vilox.lab.v1.Lab/Echo uses one native HTTP2 request. Its completion
// includes the final trailers and complete body. Other Lab protocols continue
// to use their system clients. Raw wire preservation belongs to capture.
interface LabGrpcError extends Error { code?: string | number; stage?: string; requestCount?: number; }
interface LabGrpcFixtureTLS { origin: string; instance: string; caDerBase64: string; caSha256: string; }

async function grpcFixtureCA(origin: string): Promise<string> {
  if (!origin.startsWith('https://')) { return ''; }
  const value = AppStorage.get<string>('labFixtureTLS');
  if (!value) { throw new Error('LAB_GRPC_TLS_FIXTURE_REQUIRED'); }
  const fixture = JSON.parse(value) as LabGrpcFixtureTLS;
  if (fixture.origin !== origin || fixture.instance !== AppStorage.get<string>('labServerInstance') ||
      !/^[0-9a-f]{64}$/.test(fixture.caSha256)) {
    throw new Error('LAB_GRPC_TLS_FIXTURE_MISMATCH');
  }
  const base64 = new util.Base64Helper();
  const der = base64.decodeSync(fixture.caDerBase64);
  const md = cryptoFramework.createMd('SHA256');
  md.updateSync({ data: der });
  const digest = Array.from(md.digestSync().data).map((byte: number): string => byte.toString(16).padStart(2, '0')).join('');
  if (digest !== fixture.caSha256 || base64.encodeToStringSync(der) !== fixture.caDerBase64) {
    throw new Error('LAB_GRPC_TLS_CA_MISMATCH');
  }
  // This Lab-only transport uses the exact frozen root after the OS confirms
  // it is enabled. libcurl still verifies the peer chain and host name.
  const listing = await certificateManager.getAllUserTrustedCertificates(certificateManager.CertScope.CURRENT_USER);
  for (const item of listing.certList ?? []) {
    const detail = (await certificateManager.getUserTrustedCertificate(item.uri)).certInfo;
    if (detail && detail.uri === item.uri && detail.state &&
        detail.fingerprintSha256.toLowerCase().replace(/[:\s]/g, '') === digest) {
      const lines: string[] = [];
      for (let offset = 0; offset < fixture.caDerBase64.length; offset += 64) {
        lines.push(fixture.caDerBase64.slice(offset, offset + 64));
      }
      return '-----BEGIN CERTIFICATE-----\n' + lines.join('\n') + '\n-----END CERTIFICATE-----\n';
    }
  }
  throw new Error('LAB_GRPC_TLS_CA_NOT_TRUSTED');
}

function logGrpcFailure(stage: string, requestInvoked: boolean, error: Object): void {
  const detail = error as LabGrpcError;
  console.error('VILOX_LAB_GRPC_FAILED ' + JSON.stringify({
    stage: stage, nativeStage: detail.stage, sdkApiVersion: deviceInfo.sdkApiVersion,
    transport: 'native-http2', requestInvoked: requestInvoked, requestCount: detail.requestCount,
    name: detail.name, code: detail.code, message: detail.message
  }));
}
export async function labGrpcEcho(message: string): Promise<LabGrpcReply> {
  let stage = 'request_prepare';
  let requestInvoked = false;
  try {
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
    const h = headers(false);
    h['Content-Type'] = 'application/grpc';
    h['TE'] = 'trailers';
    const origin = labServer();
    stage = 'tls_policy';
    const caPem = await grpcFixtureCA(origin);
    stage = 'system_proxy';
    const proxy = labProxy() ?? await connection.getDefaultHttpProxy();
    stage = 'request'; requestInvoked = true;
    const res = await grpc.post(util.generateRandomUUID(true), origin + '/vilox.lab.v1.Lab/Echo',
      h, frame.buffer, proxy, caPem);
    stage = 'response_status';
    if (res.responseCode !== 200) { throw new Error('HTTP ' + res.responseCode); }
    stage = 'response_trailers';
    requireGrpcSuccess(res.headers, res.trailers, res.body.byteLength === 0);
    stage = 'response_body';
    const body = new Uint8Array(res.body);
    if (body.length < 5) { throw new Error('empty gRPC reply'); }
    const size = body[1] * 16777216 + body[2] * 65536 + body[3] * 256 + body[4];
    if (body[0] !== 0 || size !== body.length - 5) { throw new Error('invalid gRPC response frame'); }
    const reply = decodeGrpcReply(body.subarray(5));
    console.info('VILOX_LAB_GRPC_COMPLETED ' + JSON.stringify({
      httpVersion: res.httpVersion, requestCount: res.requestCount, responseCode: res.responseCode,
      grpcStatus: res.trailers['grpc-status'], bodyBytes: body.length
    }));
    return reply;
  } catch (error) {
    logGrpcFailure(stage, requestInvoked, error as Object);
    throw error as Error;
  }
}

function requireGrpcSuccess(headers: Record<string, string>, trailers: Record<string, string>, trailersOnly: boolean): void {
  const contentType = headers['content-type'];
  if (contentType === undefined || !/^application\/grpc(?:\+proto)?(?:\s*;.*)?$/i.test(contentType)) {
    throw new Error('invalid gRPC content-type');
  }
  // A trailers-only error may put terminal metadata in the initial HEADERS.
  // A reply containing DATA must carry its terminal status in final trailers.
  const terminal = trailers['grpc-status'] !== undefined ? trailers : (trailersOnly ? headers : trailers);
  const status = terminal['grpc-status'];
  const message = terminal['grpc-message'];
  if (status === undefined) { throw new Error('LAB_GRPC_STATUS_UNAVAILABLE'); }
  if (!/^(0|[1-9][0-9]*)$/.test(status)) { throw new Error('invalid grpc-status'); }
  if (status !== '0') { throw new Error('grpc-status ' + status + (message === undefined ? '' : ': ' + decodeURIComponent(message))); }
}

function decodeGrpcReply(bytes: Uint8Array): LabGrpcReply {
  const reader = new ProtoReader(bytes);
  const reply: LabGrpcReply = { message: '', count: '0' };
  while (reader.hasNext()) {
    const tag = reader.tag();
    switch (tag.field) {
      case 1: reply.message = reader.string(tag); break;
      case 2: reply.count = reader.int64(tag); break;
      case 3: reply.explicitEmpty = reader.string(tag); break;
      case 4:
        // The same oneof message merges; switching members discards its old value.
        reply.selected = decodeGrpcChild(reader.message(tag), reply.selected);
        reply.alternate = undefined;
        break;
      case 5:
        reply.alternate = reader.string(tag);
        reply.selected = undefined;
        break;
      case 6: reply.child = decodeGrpcChild(reader.message(tag), reply.child); break;
      default: reader.skip(tag);
    }
  }
  return reply;
}

function decodeGrpcChild(bytes: Uint8Array, previous?: LabGrpcChild): LabGrpcChild {
  const reader = new ProtoReader(bytes);
  const child: LabGrpcChild = previous === undefined ? { retained: '', stable: '' } : previous;
  while (reader.hasNext()) {
    const tag = reader.tag();
    switch (tag.field) {
      case 1: child.label = reader.string(tag); break;
      case 2: child.retained = reader.string(tag); break;
      case 3: child.stable = reader.string(tag); break;
      default: reader.skip(tag);
    }
  }
  return child;
}

export function labGrpcFacts(reply: LabGrpcReply): string {
  let selection = 'selection=absent';
  if (reply.selected !== undefined) { selection = 'selection=selected {' + grpcChildFacts(reply.selected) + '}'; }
  else if (reply.alternate !== undefined) { selection = 'selection=alternate ' + JSON.stringify(reply.alternate); }
  return 'gRPC wire facts: count=' + reply.count + '\nexplicit_empty=' + grpcOptional(reply.explicitEmpty) + '\n' +
    selection + '\n' + (reply.child === undefined ? 'child=absent' : 'child=present {' + grpcChildFacts(reply.child) + '}');
}

function grpcOptional(value?: string): string {
  return value === undefined ? 'absent' : 'present ' + JSON.stringify(value);
}

function grpcChildFacts(value: LabGrpcChild): string {
  return 'label=' + grpcOptional(value.label) + ', retained=' + JSON.stringify(value.retained) +
    ', stable=' + JSON.stringify(value.stable);
}

interface ProtoTag { field: number; wire: number; }
interface ProtoVarint { high: number; low: number; }

class ProtoReader {
  private bytes: Uint8Array;
  private offset: number = 0;

  constructor(bytes: Uint8Array) { this.bytes = bytes; }
  hasNext(): boolean { return this.offset < this.bytes.length; }

  tag(): ProtoTag {
    const value = this.varint();
    const field = Math.floor(value.low / 8);
    if (value.high !== 0 || field === 0) { throw new Error('invalid protobuf field tag'); }
    return { field: field, wire: value.low % 8 };
  }

  int64(tag: ProtoTag): string {
    this.requireWire(tag, 0);
    const value = this.varint();
    const negative = value.high >= 0x80000000;
    let low = value.low;
    let high = value.high;
    if (negative) {
      low = (~low + 1) >>> 0;
      high = (~high + (low === 0 ? 1 : 0)) >>> 0;
    }
    // Divide two 32-bit limbs; every intermediate stays below Number's exact
    // integer limit, so signed int64 is displayed without decimal rounding.
    let decimal = '';
    do {
      const quotient = Math.floor(high / 10);
      const remainder = (high - quotient * 10) * 4294967296 + low;
      high = quotient;
      low = Math.floor(remainder / 10);
      decimal = (remainder % 10).toString() + decimal;
    } while (high !== 0 || low !== 0);
    return (negative ? '-' : '') + decimal;
  }

  string(tag: ProtoTag): string {
    return util.TextDecoder.create('utf-8', { fatal: true }).decodeToString(this.message(tag));
  }

  message(tag: ProtoTag): Uint8Array {
    this.requireWire(tag, 2);
    const size = this.varint();
    if (size.high !== 0 || size.low > this.bytes.length - this.offset) {
      throw new Error('truncated protobuf field ' + tag.field);
    }
    const start = this.offset;
    this.offset += size.low;
    return this.bytes.subarray(start, this.offset);
  }

  skip(tag: ProtoTag): void {
    switch (tag.wire) {
      case 0: this.varint(); break;
      case 1: this.advance(8); break;
      case 2: this.message(tag); break;
      case 5: this.advance(4); break;
      default: throw new Error('unsupported protobuf wire type ' + tag.wire);
    }
  }

  private requireWire(tag: ProtoTag, wire: number): void {
    if (tag.wire !== wire) { throw new Error('invalid wire type for protobuf field ' + tag.field); }
  }

  private advance(size: number): void {
    if (size > this.bytes.length - this.offset) { throw new Error('truncated protobuf fixed field'); }
    this.offset += size;
  }

  private varint(): ProtoVarint {
    let low = 0;
    let high = 0;
    for (let index = 0; index < 10; index++) {
      if (!this.hasNext()) { throw new Error('truncated protobuf varint'); }
      const byte = this.bytes[this.offset++];
      if (index === 9 && byte > 1) { throw new Error('protobuf varint overflow'); }
      const bits = byte & 0x7F;
      if (index < 4) { low = (low | (bits << (index * 7))) >>> 0; }
      else if (index === 4) {
        low = (low | (bits << 28)) >>> 0;
        high = bits >>> 4;
      } else { high = (high | (bits << (index * 7 - 32))) >>> 0; }
      if (byte < 0x80) { return { high: high, low: low }; }
    }
    throw new Error('protobuf varint overflow');
  }
}
