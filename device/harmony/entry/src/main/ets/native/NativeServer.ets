import socket from '@ohos.net.socket';
import util from '@ohos.util';
import zlib from '@ohos.zlib';
import systemDateTime from '@ohos.systemDateTime';
import { BusinessError } from '@ohos.base';
import { NativeCommand, NativeActRequest } from '../protocol/Generated';
import { NativeRuntime } from './NativeRuntime';
import { EditorLayoutReader } from './EditorLayout';
import { ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';
import { SchemaValidator } from './SchemaValidator';
import { Bootstrap } from './Connection';
import { UiTestBackend } from './UiTestBackend';
import { NativeObservationFailure, ObservationFailureCode } from './NativeReadError';
import { NativeReadAbandoned } from './NativeUiTest';
import { MjpegStream } from './MjpegStream';
interface ResponseError { code: string; method: string; }
interface RequestFields { deviceId: string; sessionId: string; projection: string; verifySDK?: boolean; }
interface MjpegParameters { fps: number; maxSide: number; }
enum RequestStage { Handle = 'HANDLE', Send = 'RESPONSE_SEND' }
function requestMethod(path: string): string {
  switch (path) {
    case '/v2/hello': return 'hello';
    case '/v2/session/open': return 'session/open';
    case '/v2/session/status': return 'session_status';
    case '/v2/session/stop': return 'session_stop';
    case '/v2/observe': return 'observe';
    case '/v2/app-context': return 'app-context';
    case '/v2/default-http-proxy': return 'default-http-proxy';
    case '/v2/execute': return 'execute';
    case '/v2/act': return 'act';
    case '/v2/mjpeg': return 'mjpeg';
    default: return 'unknown';
  }
}
export class NativeServer {
  private connectionSequence: number = 0;
  // The executor serves until the platform terminates its process; there is no
  // RPC shutdown path. Awaiting this promise is awaiting process exit.
  async waitUntilClosed(): Promise<void> { await new Promise<void>((resolve: () => void): void => {}); }
  private server: socket.TCPSocketServer = socket.constructTCPSocketServerInstance();
  private runtime: NativeRuntime;
  private config: Bootstrap;
  private validator: SchemaValidator;
  private output: (message: string) => void;
  private mjpeg: MjpegStream;
  constructor(config: Bootstrap, schema: string, driver: UiTestBackend, editor: EditorLayoutReader,
    output: (message: string) => void) {
    this.config = config;
    this.output = output;
    this.mjpeg = new MjpegStream(driver);
    this.validator = new SchemaValidator(schema);
    this.runtime = new NativeRuntime(config, driver, editor, output);
  }
  private failureDiagnostic(message: string): void {
    console.error(message);
    // Hilog is transient; retain the same fixed diagnostics in the owned
    // runner stream alongside input and lifecycle receipts.
    this.output(message);
  }
  async start(): Promise<void> {
    if (this.config.listenHost !== '127.0.0.1') { throw new Error('HDC carrier uses explicit loopback forward'); }
    await this.server.listen({ address: this.config.listenHost, port: this.config.port, family: 1 });
    this.server.on('error', (error: BusinessError) => {
      console.error('VILOX_NATIVE_SOCKET_ERROR code=' + String(error.code));
    });
    this.server.on('connect', (connection: socket.TCPSocketConnection) => { this.accept(connection); });
  }
  private accept(connection: socket.TCPSocketConnection): void {
    let data = new Uint8Array(0);
    let handling = false;
    let unavailable = false;
    const connectionId = this.config.preparationId + ':' + String(++this.connectionSequence);
    let requestSequence = 0; let method = 'none';
    let closeEventObserved = false; let closeRequested = false; let closeCompleted = false;
    let closePromise: Promise<void> | undefined; let listenersDetached = false;
    let sendStarted = false; let sendCompleted = false;
    const diagnostic = (event: string, error?: BusinessError): void => {
      // Only socket SDK errors enter this diagnostic. Do not log HTTP headers,
      // request/response bodies or arbitrary parsing/handler exception messages.
      console.info('VILOX_NATIVE_CONNECTION ' + JSON.stringify({ event: event, connectionId: connectionId,
        requestSequence: requestSequence, method: method, clock: 'harmony.STARTUP.ms',
        timeMs: systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false),
        handling: handling, unavailable: unavailable, closeEventObserved: closeEventObserved,
        closeRequested: closeRequested, closeCompleted: closeCompleted, sendStarted: sendStarted, sendCompleted: sendCompleted,
        sdkCode: error?.code, sdkMessage: typeof error?.message === 'string' ? error.message.substring(0, 512) : undefined,
        sdkMessageTruncated: typeof error?.message === 'string' && error.message.length > 512 }));
    };
    const abandonReads = (): void => { unavailable = true; };
    const detach = (): void => {
      if (listenersDetached) { return; }
      listenersDetached = true;
      connection.off('message'); connection.off('close', closed); connection.off('error', failed);
    };
    const closed = (): void => {
      closeEventObserved = true; abandonReads(); diagnostic('socket_close_observed');
      // The SDK has already retired this client. Calling close() from its
      // close event asks it to close a client that no longer exists.
      detach();
    };
    const failed = (error: BusinessError): void => {
      abandonReads(); diagnostic('socket_error', error);
      if (!handling) { close(); }
    };
    connection.on('close', closed);
    connection.on('error', failed);
    const close = async (): Promise<void> => {
      abandonReads();
      if (closePromise !== undefined) { await closePromise; return; }
      if (closeEventObserved) { detach(); return; }
      closeRequested = true;
      closePromise = (async (): Promise<void> => {
        diagnostic('close_requested');
        try { await connection.close(); closeCompleted = true; diagnostic('close_completed'); }
        catch (error) {
          diagnostic('close_failed', error as BusinessError);
          console.error('VILOX_NATIVE_RESPONSE_CLOSE_FAILED connectionId=' + connectionId);
        } finally { detach(); }
      })();
      await closePromise;
    };
    diagnostic('accepted');
    const respond = async (status: string, result: Object, keep: boolean, deflate: boolean = false,
      current?: () => void): Promise<void> => {
      const body = JSON.stringify(result);
      const encoder = new util.TextEncoder();
      const raw = encoder.encodeInto(body);
      let payload = raw;
      let encoding = '';
      if (deflate && raw.length >= 16384) {
        const zip = zlib.createZipSync();
        const output = new ArrayBuffer(await zip.compressBound(raw.length));
        const info = await zip.compress2(output, raw.buffer, zlib.CompressLevel.COMPRESS_LEVEL_BEST_SPEED, raw.length);
        if (info.status !== zlib.ReturnStatus.OK) { throw new Error('NATIVE_RESPONSE_COMPRESSION_FAILED'); }
        payload = new Uint8Array(output, 0, info.destLen);
        encoding = 'Content-Encoding: deflate\r\n';
      }
      const header = encoder.encodeInto('HTTP/1.1 ' + status + '\r\nContent-Type: application/json\r\n' + encoding +
        'Content-Length: ' + String(payload.length) + '\r\nConnection: ' + (keep ? 'keep-alive' : 'close') + '\r\n\r\n');
      const response = new Uint8Array(header.length + payload.length);
      response.set(header);
      response.set(payload, header.length);
      if (closeEventObserved || closeRequested) {
        diagnostic('response_not_sent_closed');
        if (current && closeEventObserved) { current(); }
        throw new Error('NATIVE_RESPONSE_CONNECTION_CLOSED');
      }
      if (method === 'observe') {
        console.info('VILOX_OBSERVATION_BYTES sequence=' + String(requestSequence) +
          ' json=' + String(raw.length) + ' wire=' + String(payload.length));
      }
      sendStarted = true; sendCompleted = false; diagnostic('response_send_started');
      try {
        await connection.send({ data: response.buffer });
        sendCompleted = true; diagnostic('response_send_completed');
      } catch (error) { diagnostic('response_send_failed', error as BusinessError); throw error as Error; }
    };
    const pump = (): void => {
      if (handling || unavailable || data.length === 0) { return; }
      try {
        let end = -1;
        for (let i = 0; i + 3 < data.length; i++) {
          if (data[i] === 13 && data[i+1] === 10 && data[i+2] === 13 && data[i+3] === 10) { end = i; break; }
        }
        if (end < 0) { if (data.length > 16384) { close(); } return; }
        if (end >= 16384) { throw new Error('request header budget'); }
        const headers = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(data.slice(0, end)).split('\r\n');
        const first = headers[0].split(' ');
        if (first.length !== 3 || first[0] !== 'POST' || first[2] !== 'HTTP/1.1') { throw new Error('request method/version'); }
        let size: number | undefined;
        let readLifetime: string | undefined;
        let connectionClose = false;
        let deflate = false;
        for (let i = 1; i < headers.length; i++) {
          const colon = headers[i].indexOf(':');
          if (colon <= 0) { throw new Error('request header malformed'); }
          const key = headers[i].slice(0, colon).toLowerCase();
          const value = headers[i].slice(colon + 1).trim();
          if (key === 'accept-encoding' && value.toLowerCase() === 'deflate') { deflate = true; }
          if (key === 'transfer-encoding') { throw new Error('transfer encoding unsupported'); }
          if (key === 'content-length') {
            if (size !== undefined || !/^[0-9]+$/.test(value)) { throw new Error('request duplicate/invalid length'); }
            size = Number(value);
          }
          if (key === 'x-vilox-read-lifetime') {
            if (readLifetime !== undefined || value !== 'connection') { throw new Error('request read lifetime'); }
            readLifetime = value;
          }
          if (key === 'connection' && value.toLowerCase().split(',').some((part: string): boolean => part.trim() === 'close')) { connectionClose = true; }
        }
        if (size === undefined || !Number.isInteger(size) || size < 2 || size > 4 * 1024 * 1024) { throw new Error('request body budget'); }
        const offset = end + 4;
        if (data.length < offset + size) { return; }
        const body = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(data.slice(offset, offset + size));
        data = data.slice(offset + size);
        handling = true;
        method = requestMethod(first[1]); requestSequence++;
        sendStarted = false; sendCompleted = false; diagnostic('request_received');
        if (first[1] === '/v2/mjpeg') {
          const request = JSON.parse(body) as MjpegParameters;
          if (!Number.isInteger(request.fps) || request.fps < 1 || request.fps > 30 ||
            !Number.isInteger(request.maxSide) || request.maxSide < 64 || request.maxSide > 8192) {
            throw new Error('mjpeg parameters');
          }
          this.mjpeg.add(connection, request.fps, request.maxSide);
          return;
        }
        const pureRead = method === 'observe' || method === 'app-context' || method === 'default-http-proxy';
        // Closing immediately after send can cut off a large screenshot in
        // the HDC forward. Let the HTTP client finish reading and reuse the socket.
        const keep = !connectionClose;
        const current = pureRead && readLifetime === 'connection' ? (): void => {
          if (unavailable) { throw new NativeReadAbandoned(); }
        } : undefined;
        let stage: RequestStage = RequestStage.Handle;
        this.handle(first[1], body, current).then(async (result: Object) => {
          if (current) { current(); }
          stage = RequestStage.Send;
          await respond('200 OK', result, keep, method === 'observe' && deflate, current);
          if (!keep || unavailable) { await close(); }
        }).catch(async (error: Error) => {
          if (error instanceof NativeReadAbandoned) { await close(); return; }
          const failedStage = stage;
          this.failureDiagnostic('VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=' + failedStage + ' connectionId=' + connectionId);
          let readFailure: NativeObservationFailure | undefined;
          if (pureRead && !(error instanceof ExecutionAdmissionFailure) && !(error instanceof ExecutionStopped)) {
            readFailure = error instanceof NativeObservationFailure ? error :
              new NativeObservationFailure(ObservationFailureCode.CaptureFailed);
          }
          try {
            if (stage === RequestStage.Handle && readFailure === undefined && !(error instanceof NativeObservationFailure)) {
              const failure: ResponseError = { code: error instanceof ExecutionAdmissionFailure ? error.code :
                error instanceof ExecutionStopped ? 'NATIVE_SESSION_STOPPING' : 'NATIVE_REQUEST_INVALID', method: method };
              await respond('400 Bad Request', failure, false);
            }
            if (stage === RequestStage.Handle && readFailure !== undefined) {
              for (const diagnostic of readFailure.diagnostics) {
                this.failureDiagnostic('VILOX_NATIVE_CAPTURE_FAILED stage=' + diagnostic.stage + (diagnostic.sdkCode === undefined ? '' : ' sdkCode=' + String(diagnostic.sdkCode)));
              }
              const failure: ResponseError = { code: readFailure.code, method: method };
              const status = ['NATIVE_OBSERVATION_BUSY', 'NATIVE_OBSERVATION_SESSION_CHANGED', 'NATIVE_OBSERVATION_SESSION_STOPPING',
                'NATIVE_OBSERVATION_CAPTURE_CHANGED'].includes(readFailure.code) ? '409 Conflict' :
                readFailure.code === 'NATIVE_OBSERVATION_REQUEST_INVALID' ? '400 Bad Request' : '500 Internal Server Error';
              if (!current || !unavailable) { await respond(status, failure, false); }
            }
          } catch (sendError) { this.failureDiagnostic('VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=' + RequestStage.Send + ' connectionId=' + connectionId); }
          await close();
        }).finally((): void => {
          handling = false; diagnostic('request_settled');
          if (keep && !unavailable) { pump(); }
        });
      } catch (error) { diagnostic('request_parse_failed'); close(); }
    };
    connection.on('message', (event: socket.SocketMessageInfo) => {
      if (unavailable) { return; }
      const part = new Uint8Array(event.message);
      if (data.length + part.length > 4 * 1024 * 1024 + 16384) { close(); return; }
      const merged = new Uint8Array(data.length + part.length);
      merged.set(data); merged.set(part, data.length); data = merged;
      pump();
    });
  }
  private async handle(path: string, body: string, current?: () => void): Promise<Object> {
    const readSchema: string | undefined = path === '/v2/observe' ? 'NativeObservationRequest' :
      path === '/v2/app-context' || path === '/v2/default-http-proxy' ? 'NativeSessionRequest' : undefined;
    let request: RequestFields;
    try {
      request = JSON.parse(body) as RequestFields;
      if (readSchema !== undefined) { this.validator.validate(readSchema, request); }
    } catch (error) {
      // Only decoding and schema validation establish an invalid read request.
      if (readSchema !== undefined) { throw new NativeObservationFailure(ObservationFailureCode.RequestInvalid); }
      throw error as Error;
    }
    if (path === '/v2/hello') {
      this.validator.validate('NativeHelloRequest', request);
      return this.runtime.hello(request.deviceId, request.verifySDK);
    }
    if (path === '/v2/execute') {
      const command = JSON.parse(body) as NativeCommand;
      this.validator.validate('NativeCommand', command);
      this.validator.validate('input:' + command.operation, command.params);
      return this.runtime.execute(command);
    }
    if (path === '/v2/act') {
      const action = JSON.parse(body) as NativeActRequest;
      this.validator.validate('NativeActRequest', action);
      return this.runtime.act(action);
    }
    if (readSchema === undefined) { this.validator.validate('NativeSessionRequest', request); }
    if (path === '/v2/session/status') { return this.runtime.status(request.sessionId); }
    if (path === '/v2/session/stop') { return this.runtime.stop(request.sessionId); }
    if (path === '/v2/session/open') { return this.runtime.open(request.sessionId); }
    if (path === '/v2/app-context') { return this.runtime.appContext(request.sessionId, current); }
    if (path === '/v2/default-http-proxy') { return this.runtime.defaultHttpProxy(request.sessionId, current); }
    if (path === '/v2/observe') { return this.runtime.observe(request.sessionId, request.projection, current); }
    throw new ExecutionAdmissionFailure('NATIVE_METHOD_UNSUPPORTED');
  }
}
