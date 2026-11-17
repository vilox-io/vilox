import { NativeHarmonyCertificateMaterialRequest, NativeHarmonyCertificateReadRequest } from '../protocol/Generated';
import socket from '@ohos.net.socket';
import util from '@ohos.util';
import systemDateTime from '@ohos.systemDateTime';
import { BusinessError } from '@ohos.base';
import { NativeCommand, NativeActRequest, NativeActQuery, NativePreparationDisposeRequest } from '../protocol/Generated';
import { CaptureConsentPresenter } from '../networkcapture/CaptureClient';
import { NativeRuntime } from './NativeRuntime';
import { ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';
import { LocalRuntime } from './LocalRuntime';
import { SchemaValidator } from './SchemaValidator';
import { Bootstrap } from './Connection';
import { UiTestBackend } from './UiTestBackend';
import { NativeObservationFailure, ObservationFailureCode } from './NativeReadError';
import { NativeReadAbandoned } from './NativeUiTest';
import { CaptureStatusLifetime, CaptureReadAbandoned } from '../networkcapture/Journal';
interface ResponseError { code: string; method: string; }
interface RequestFields { deviceId: string; sessionId: string; projection: string; fields: Array<string>; verifySDK?: boolean; }
enum RequestStage { Handle = 'HANDLE', Send = 'RESPONSE_SEND', Dispose = 'PREPARATION_DISPOSE' }
function requestMethod(path: string): string {
  if (path.startsWith('/v2/network-capture/')) {
    const method = path.substring('/v2/network-capture/'.length);
    return ['certificate-material', 'certificate-read', 'certificate-query', 'routing', 'prepare', 'consent', 'start', 'stop', 'status', 'events', 'fence', 'retire-source'].includes(method) ?
      'network-capture/' + method : 'unknown';
  }
  switch (path) {
    case '/v2/hello': return 'hello';
    case '/v2/session/open': return 'session/open';
    case '/v2/session/status': return 'session_status';
    case '/v2/session/stop': return 'session_stop';
    case '/v2/preparation/dispose': return 'preparation/dispose';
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
  private stopFailed?: (error: Error) => void;
  private closed: Promise<void>;
  private captureReadsClosed: boolean = false;
  private connectionSequence: number = 0;
  private captureReadClosers: Set<() => void> = new Set<() => void>();
  async waitUntilClosed(): Promise<void> { await this.closed; }
  private server: socket.TCPSocketServer = socket.constructTCPSocketServerInstance();
  private runtime: NativeRuntime;
  private config: Bootstrap;
  private validator: SchemaValidator;
  private files: string;
  private output: (message: string) => void;
  constructor(config: Bootstrap, files: string, schema: string, driver: UiTestBackend,
    output: (message: string) => void, presentConsent: CaptureConsentPresenter) {
    this.config = config;
    this.closed = new Promise<void>((resolve: () => void, reject: (error: Error) => void) => {
      this.stopped = resolve; this.stopFailed = reject;
    });
    this.files = files;
    this.output = output;
    this.validator = new SchemaValidator(schema);
    this.runtime = new NativeRuntime(config, driver, files, output, presentConsent);
    LocalRuntime.record(this.files, 'prepared');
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
    LocalRuntime.record(this.files, 'listening');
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
    const captureReadClosers: Set<() => void> = new Set<() => void>();
    const abandonCaptureReads = (): void => {
      unavailable = true;
      Array.from(captureReadClosers).forEach((listener: () => void): void => { listener(); });
    };
    const captureLifetime: CaptureStatusLifetime = {
      current: (): void => { if (unavailable || this.captureReadsClosed) { throw new CaptureReadAbandoned(); } },
      onAbandon: (listener: () => void): () => void => {
        if (unavailable || this.captureReadsClosed) { listener(); return (): void => {}; }
        captureReadClosers.add(listener); this.captureReadClosers.add(listener);
        return (): void => { captureReadClosers.delete(listener); this.captureReadClosers.delete(listener); };
      }
    };
    const detach = (): void => {
      if (listenersDetached) { return; }
      listenersDetached = true;
      connection.off('message'); connection.off('close', closed); connection.off('error', failed);
    };
    const closed = (): void => {
      closeEventObserved = true; abandonCaptureReads(); diagnostic('socket_close_observed');
      // The SDK has already retired this client. Calling close() from its
      // close event asks it to close a client that no longer exists.
      detach();
    };
    const failed = (error: BusinessError): void => {
      abandonCaptureReads(); diagnostic('socket_error', error);
      if (!handling) { close(); }
    };
    connection.on('close', closed);
    connection.on('error', failed);
    const close = async (): Promise<void> => {
      abandonCaptureReads();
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
    const respond = async (status: string, result: Object, keep: boolean): Promise<void> => {
      const body = JSON.stringify(result);
      const length = new util.TextEncoder().encodeInto(body).length;
      if (closeEventObserved || closeRequested) {
        diagnostic('response_not_sent_closed');
        throw new Error('NATIVE_RESPONSE_CONNECTION_CLOSED');
      }
      sendStarted = true; sendCompleted = false; diagnostic('response_send_started');
      try {
        await connection.send({ data: 'HTTP/1.1 ' + status + '\r\nContent-Type: application/json\r\nContent-Length: ' + String(length) +
          '\r\nConnection: ' + (keep ? 'keep-alive' : 'close') + '\r\n\r\n' + body });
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
        method = requestMethod(first[1]); requestSequence++;
        sendStarted = false; sendCompleted = false; diagnostic('request_received');
        const pureRead = method === 'observe' || method === 'candidate' || method === 'app-context';
        const captureRead = method === 'network-capture/status' && readLifetime === 'connection';
        const dispose = method === 'preparation/dispose';
        const keep = !connectionClose && !pureRead && !captureRead && !dispose;
        const current = pureRead && readLifetime === 'connection' ? (): void => {
          if (unavailable) { throw new NativeReadAbandoned(); }
        } : undefined;
        let stage: RequestStage = RequestStage.Handle;
        this.handle(first[1], body, current, captureRead ? captureLifetime : undefined).then(async (result: Object) => {
          if (current) { current(); }
          if (captureRead) { captureLifetime.current(); }
          stage = RequestStage.Send;
          await respond('200 OK', result, keep);
          if (!keep || unavailable) { await close(); }
          // SDK send completion is not proof that the client received the reply.
          // A failed write cannot enter final disposal or be replaced by EOF.
          if (dispose) {
            stage = RequestStage.Dispose;
            this.output('VILOX_PREPARATION_DISPOSE ' + this.config.preparationId + ' response_sent');
            await this.close();
          }
        }).catch(async (error: Error) => {
          if (error instanceof NativeReadAbandoned || error instanceof CaptureReadAbandoned) { await close(); return; }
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
  private async handle(path: string, body: string, current?: () => void, captureLifetime?: CaptureStatusLifetime): Promise<Object> {
    if (path === '/v2/network-capture/certificate-material' || path === '/v2/network-capture/certificate-read' || path === '/v2/network-capture/certificate-query') {
      const material = path.endsWith('/certificate-material');
      const request = JSON.parse(body) as NativeHarmonyCertificateMaterialRequest | NativeHarmonyCertificateReadRequest;
      this.validator.validate(material ? 'NativeHarmonyCertificateMaterialRequest' : 'NativeHarmonyCertificateReadRequest', request);
      const result = await this.runtime.certificate(material ? 'material' : path.endsWith('/certificate-query') ? 'query' : 'read', request);
      this.validator.validate('NativeHarmonyCertificateResult', result);
      return result;
    }
    if (path === '/v2/preparation/dispose') {
      const dispose = JSON.parse(body) as NativePreparationDisposeRequest;
      this.validator.validate('NativePreparationDisposeRequest', dispose);
      return this.runtime.prepareDispose(dispose);
    }
    const readSchema: string | undefined = path === '/v2/observe' ? 'NativeObservationRequest' :
      path === '/v2/candidate' ? 'NativeCandidateRequest' : path === '/v2/app-context' ? 'NativeSessionRequest' : undefined;
    let request: RequestFields;
    try {
      request = JSON.parse(body) as RequestFields;
      if (readSchema !== undefined) { this.validator.validate(readSchema, request); }
    } catch (error) {
      // Only decoding and schema validation establish an invalid read request.
      if (readSchema !== undefined) { throw new NativeObservationFailure(ObservationFailureCode.RequestInvalid); }
      throw error as Error;
    }
    if (path.startsWith('/v2/network-capture/')) {
      const method = path.substring('/v2/network-capture/'.length);
      let schema: string = '';
      switch (method) {
        case 'routing': schema = 'NativeNetworkCaptureRoutingRequest'; break;
        case 'prepare': schema = 'NativeNetworkCapturePrepareRequest'; break;
        case 'consent': case 'start': schema = 'NativeNetworkCaptureMutationRequest'; break;
        case 'stop': schema = 'NativeNetworkCaptureStopRequest'; break;
        case 'status': schema = 'NativeNetworkCaptureStatusRequest'; break;
        case 'events': schema = 'NativeNetworkCaptureEventsRequest'; break;
        case 'fence': schema = 'NativeNetworkCaptureSourceFenceRequest'; break;
        case 'retire-source': schema = 'NativeNetworkCaptureSourceRetirementRequest'; break;
      }
      if (!schema) { throw new ExecutionAdmissionFailure('NATIVE_METHOD_UNSUPPORTED'); }
      this.validator.validate(schema, request);
      return this.runtime.networkCapture(method, request, captureLifetime);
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
    if (path === '/v2/act/query') {
      const query = JSON.parse(body) as NativeActQuery;
      this.validator.validate('NativeActQuery', query);
      return this.runtime.queryAct(query);
    }
    if (readSchema === undefined) { this.validator.validate('NativeSessionRequest', request); }
    if (path === '/v2/session/status') { return this.runtime.status(request.sessionId); }
    if (path === '/v2/session/stop') { return this.runtime.stop(request.sessionId); }
    if (path === '/v2/session/open') { return this.runtime.open(request.sessionId); }
    if (path === '/v2/app-context') { return this.runtime.appContext(request.sessionId, current); }
    if (path === '/v2/observe') { return this.runtime.observe(request.sessionId, request.projection, current); }
    if (path === '/v2/candidate') { return this.runtime.candidate(request.sessionId, request.fields, current); }
    throw new ExecutionAdmissionFailure('NATIVE_METHOD_UNSUPPORTED');
  }
  async close(): Promise<void> {
    try {
      this.captureReadsClosed = true;
      Array.from(this.captureReadClosers).forEach((listener: () => void): void => { listener(); });
      await this.server.close();
      this.output('VILOX_PREPARATION_DISPOSE ' + this.config.preparationId + ' listener_closed');
      await this.runtime.dispose();
      this.output('VILOX_PREPARATION_DISPOSE ' + this.config.preparationId + ' runtime_disposed');
      LocalRuntime.record(this.files, 'closed');
      if (this.stopped) { this.stopped(); }
    } catch (error) {
      if (this.stopFailed) { this.stopFailed(error as Error); }
      throw error as Error;
    }
  }

}
