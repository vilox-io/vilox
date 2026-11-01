import socket from '@ohos.net.socket';
import util from '@ohos.util';
import { BusinessError } from '@ohos.base';
import { NativeCommand, NativeActRequest, NativeActQuery } from '../protocol/Generated';
import { NativeRuntime } from './NativeRuntime';
import { ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';
import { LocalRuntime } from './LocalRuntime';
import { SchemaValidator } from './SchemaValidator';
import { Bootstrap } from './Connection';
import { UiTestBackend } from './UiTestBackend';
import { NativeObservationFailure } from './NativeReadError';
import { NativeReadAbandoned } from './NativeUiTest';
interface ResponseError { code: string; method: string; }
interface RequestFields { deviceId: string; sessionId: string; projection: string; }
enum RequestStage { Handle = 'HANDLE', Send = 'RESPONSE_SEND' }
function requestMethod(path: string): string {
  switch (path) {
    case '/v2/hello': return 'hello';
    case '/v2/session/open': return 'session_open';
    case '/v2/session/status': return 'session_status';
    case '/v2/session/stop': return 'session_stop';
    case '/v2/observe': return 'observe';
    case '/v2/candidate': return 'candidate';
    case '/v2/app-context': return 'app-context';
    case '/v2/execute': return 'execute';
    case '/v2/act': return 'act';
    case '/v2/act/query': return 'act_query';
    default: return 'unknown';
  }
}
export class NativeServer {
  private stopped?: () => void;
  async waitUntilClosed(): Promise<void> { await new Promise<void>((resolve) => { this.stopped = resolve; }); }
  private server: socket.TCPSocketServer = socket.constructTCPSocketServerInstance();
  private runtime: NativeRuntime;
  private config: Bootstrap;
  private validator: SchemaValidator;
  private files: string;
  constructor(config: Bootstrap, files: string, schema: string, driver: UiTestBackend) {
    this.config = config;
    this.files = files;
    this.validator = new SchemaValidator(schema);
    this.runtime = new NativeRuntime(config, driver);
    LocalRuntime.record(this.files, 'prepared');
  }
  async start(): Promise<void> {
    if (this.config.listenHost !== '127.0.0.1') { throw new Error('HDC carrier uses explicit loopback forward'); }
    await this.server.listen({ address: this.config.listenHost, port: this.config.port, family: 1 });
    this.server.on('error', (error: BusinessError) => {
      console.error('VILOX_NATIVE_SOCKET_ERROR code=' + String(error.code));
    });
    this.server.on('connect', (connection: socket.TCPSocketConnection) => { this.accept(connection); });
    LocalRuntime.record(this.files, 'listening');
  }
  private accept(connection: socket.TCPSocketConnection): void {
    let data = new Uint8Array(0);
    let handling = false;
    let unavailable = false;
    const closed = (): void => { unavailable = true; if (!handling) { close(); } };
    const failed = (error: BusinessError): void => { unavailable = true; if (!handling) { close(); } };
    connection.on('close', closed);
    connection.on('error', failed);
    const close = async (): Promise<void> => {
      unavailable = true;
      connection.off('close', closed); connection.off('error', failed);
      try { await connection.close(); }
      catch (error) { console.error('VILOX_NATIVE_RESPONSE_CLOSE_FAILED'); }
    };
    const respond = async (status: string, result: Object, keep: boolean): Promise<void> => {
      const body = JSON.stringify(result);
      const length = new util.TextEncoder().encodeInto(body).length;
      await connection.send({ data: 'HTTP/1.1 ' + status + '\r\nContent-Type: application/json\r\nContent-Length: ' + String(length) +
        '\r\nConnection: ' + (keep ? 'keep-alive' : 'close') + '\r\n\r\n' + body });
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
        for (let i = 1; i < headers.length; i++) {
          const colon = headers[i].indexOf(':');
          if (colon <= 0) { throw new Error('request header malformed'); }
          const key = headers[i].slice(0, colon).toLowerCase();
          const value = headers[i].slice(colon + 1).trim();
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
        const method = requestMethod(first[1]);
        const pureRead = method === 'observe' || method === 'candidate' || method === 'app-context';
        const keep = !connectionClose && !pureRead;
        const current = pureRead && readLifetime === 'connection' ? (): void => {
          if (unavailable) { throw new NativeReadAbandoned(); }
        } : undefined;
        let stage: RequestStage = RequestStage.Handle;
        this.handle(first[1], body, current).then(async (result: Object) => {
          if (current) { current(); }
          stage = RequestStage.Send;
          await respond('200 OK', result, keep);
          handling = false;
          if (keep && !unavailable) { pump(); } else { await close(); }
        }).catch(async (error: Error) => {
          if (error instanceof NativeReadAbandoned) { await close(); return; }
          const failedStage = stage;
          console.error('VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=' + failedStage);
          try {
            if (stage === RequestStage.Handle && !(error instanceof NativeObservationFailure)) {
              const failure: ResponseError = { code: error instanceof ExecutionAdmissionFailure ? error.code :
                error instanceof ExecutionStopped ? 'NATIVE_SESSION_STOPPING' :
                (method === 'observe' || method === 'candidate' || method === 'app-context') ? 'NATIVE_OBSERVATION_REQUEST_INVALID' : 'NATIVE_REQUEST_INVALID', method: method };
              await respond('400 Bad Request', failure, false);
            }
            if (stage === RequestStage.Handle && (method === 'observe' || method === 'candidate' || method === 'app-context') && error instanceof NativeObservationFailure) {
              for (const diagnostic of error.diagnostics) {
                console.error('VILOX_NATIVE_CAPTURE_FAILED stage=' + diagnostic.stage + (diagnostic.sdkCode === undefined ? '' : ' sdkCode=' + String(diagnostic.sdkCode)));
              }
              const failure: ResponseError = { code: error.code, method: method };
              const status = ['NATIVE_OBSERVATION_BUSY', 'NATIVE_OBSERVATION_SESSION_CHANGED', 'NATIVE_OBSERVATION_SESSION_STOPPING',
                'NATIVE_OBSERVATION_CAPTURE_CHANGED'].includes(error.code) ? '409 Conflict' :
                error.code === 'NATIVE_OBSERVATION_REQUEST_INVALID' ? '400 Bad Request' : '500 Internal Server Error';
              if (!current || !unavailable) { await respond(status, failure, false); }
            }
          } catch (sendError) { console.error('VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=' + RequestStage.Send); }
          await close();
        });
      } catch (error) { close(); }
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
    const request = JSON.parse(body) as RequestFields;
    if (path === '/v2/hello') {
      this.validator.validate('NativeHelloRequest', request);
      return this.runtime.hello(request.deviceId);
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
    if (path === '/v2/act/query') {
      const query = JSON.parse(body) as NativeActQuery;
      this.validator.validate('NativeActQuery', query);
      return this.runtime.queryAct(query);
    }
    this.validator.validate(path === '/v2/observe' ? 'NativeObservationRequest' : path === '/v2/candidate' ? 'NativeCandidateRequest' : 'NativeSessionRequest', request);
    if (path === '/v2/session/status') { return this.runtime.status(request.sessionId); }
    if (path === '/v2/session/stop') { return this.runtime.stop(request.sessionId); }
    if (path === '/v2/session/open') { return this.runtime.open(request.sessionId); }
    if (path === '/v2/app-context') { return this.runtime.appContext(request.sessionId, current); }
    if (path === '/v2/observe') { return this.runtime.observe(request.sessionId, request.projection, current); }
    if (path === '/v2/candidate') { return this.runtime.candidate(request.sessionId, current); }
    throw new ExecutionAdmissionFailure('NATIVE_METHOD_UNSUPPORTED');
  }
  async close(): Promise<void> {
    await this.server.close();
    LocalRuntime.record(this.files, 'closed');
    if (this.stopped) { this.stopped(); }
  }

}
