import { NativeIdentity } from "./NativeIdentity";
import socket from '@ohos.net.socket';
import deviceInfo from '@ohos.deviceInfo';
import util from '@ohos.util';
import { BusinessError } from '@ohos.base';
import { NativeCommand, Device } from '../protocol/Generated';
import { Journal, JournalReadFailure } from './Journal';
import { LocalRuntime } from './LocalRuntime';
import { NativeExecutor } from './NativeExecutor';
import { SchemaValidator } from './SchemaValidator';
import { Bootstrap } from './Connection';
import { NativeObservationFailure } from './NativeReadError';
import { NativeReadAbandoned } from './NativeUiTest';
interface RequestFields { deviceId?: string; epoch?: string; controllerBinding?: string; }
interface Hello { protocolVersion: string; schemaHash: string; sourceHash: string; device: Device; }
enum RequestStage { Handle = 'HANDLE', JSON = 'RESPONSE_JSON', UTF8 = 'RESPONSE_UTF8', Send = 'RESPONSE_SEND', Close = 'RESPONSE_CLOSE' }
function requestMethod(path: string): string {
  switch (path) {
    case '/v1/hello': return 'hello';
    case '/v1/journal': return 'journal';
    case '/v1/observe': return 'observe';
    case '/v1/fence': return 'fence';
    case '/v1/input': return 'input';
    default: return 'unknown';
  }
}
export class NativeServer {
  private stopped?: () => void;
  async waitUntilClosed(): Promise<void> { await new Promise<void>((resolve) => { this.stopped = resolve; }); }
  private server: socket.TCPSocketServer = socket.constructTCPSocketServerInstance();
  private journal: Journal;
  private executor: NativeExecutor;
  private config: Bootstrap;
  private validator: SchemaValidator;
  private files: string;
  constructor(config: Bootstrap, files: string, cache: string, schema: string) {
    this.config = config;
    this.files = files;
    this.validator = new SchemaValidator(schema);
    this.journal = new Journal(files, config.controllerBinding);
    this.executor = new NativeExecutor(this.journal, config.allowedApps, config.controllerBinding);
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
    const closed = (): void => { unavailable = true; };
    const failed = (error: BusinessError): void => { unavailable = true; };
    connection.on('close', closed);
    connection.on('error', failed);
    connection.on('message', (event: socket.SocketMessageInfo) => {
      if (handling) { return; }
      const part = new Uint8Array(event.message);
      if (data.length + part.length > 4 * 1024 * 1024) { connection.close(); return; }
      const merged = new Uint8Array(data.length + part.length); merged.set(data); merged.set(part, data.length); data = merged;
      let end = -1;
      for (let i = 0; i + 3 < data.length; i++) { if (data[i] === 13 && data[i+1] === 10 && data[i+2] === 13 && data[i+3] === 10) { end = i; break; } }
      if (end < 0) { if (data.length > 16384) { connection.close(); } return; }
      const text = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(data.slice(0, end));
      const headers = text.split('\r\n');
      const first = headers[0].split(' ');
      if (first.length !== 3 || first[0] !== 'POST') { connection.close(); return; }
      let size = 0;
      let readLifetime: string | undefined;
      let duplicateReadLifetime = false;
      for (const header of headers) {
        if (header.toLowerCase().startsWith('transfer-encoding:')) { connection.close(); return; }
        if (header.toLowerCase().startsWith('content-length:')) { size = Number(header.substring(header.indexOf(':') + 1).trim()); }
        if (header.toLowerCase().startsWith('x-vilox-read-lifetime:')) {
          if (readLifetime !== undefined) { duplicateReadLifetime = true; }
          readLifetime = header.substring(header.indexOf(':') + 1).trim();
        }
      }
      if (first[1] === '/v1/observe' && duplicateReadLifetime) { connection.close(); return; }
      const offset = end + 4;
      if (!Number.isInteger(size) || size < 2 || size > 4 * 1024 * 1024 || data.length > offset + size) { connection.close(); return; }
      if (data.length < offset + size) { return; }
      handling = true;
      const body = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(data.slice(offset));
      const method = requestMethod(first[1]);
      // The official close event includes FIN half-close. It means abandonment
      // only for clients which explicitly bind this pure read to the connection.
      const current = first[1] === '/v1/observe' && readLifetime === 'connection' ? (): void => {
        if (unavailable) { throw new NativeReadAbandoned(); }
      } : undefined;
      let stage: RequestStage = RequestStage.Handle;
      this.handle(first[1], body, current).then(async (result: Object) => {
        if (current) { current(); }
        stage = RequestStage.JSON;
        const encoded = JSON.stringify(result);
        stage = RequestStage.UTF8;
        const length = new util.TextEncoder().encodeInto(encoded).length;
        stage = RequestStage.Send;
        await connection.send({ data: 'HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ' + String(length) + '\r\nConnection: close\r\n\r\n' + encoded });
        stage = RequestStage.Close;
        await connection.close();
      }).catch(async (error: Error) => {
        if (error instanceof NativeReadAbandoned) {
          try { await connection.close(); } catch (closeError) { /* The caller already abandoned this read. */ }
          return;
        }
        const failedStage = stage === RequestStage.Handle && error instanceof JournalReadFailure ? error.stage : stage;
        const checksumDiagnostic = stage === RequestStage.Handle && error instanceof JournalReadFailure && error.checksumStage !== undefined ?
          ' checksumStage=' + error.checksumStage + (error.sdkCode === undefined ? '' : ' sdkCode=' + String(error.sdkCode)) : '';
        const wireDiagnostic = stage === RequestStage.Handle && error instanceof JournalReadFailure && error.checksumWire !== undefined ?
          ' wireField=' + error.checksumWire.field + ' wireStep=' + error.checksumWire.step +
          ' valueType=' + error.checksumWire.valueType + ' encodedType=' + error.checksumWire.encodedType : '';
        console.error('VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=' + failedStage + checksumDiagnostic + wireDiagnostic);
        if (stage === RequestStage.Handle && method === 'observe' && error instanceof NativeObservationFailure) {
          for (const diagnostic of error.diagnostics) {
            console.error('VILOX_NATIVE_CAPTURE_FAILED stage=' + diagnostic.stage +
              (diagnostic.sdkCode === undefined ? '' : ' sdkCode=' + String(diagnostic.sdkCode)));
          }
          // Fixed canonical codes only; never serialize exception descriptions,
          // native identities, or App content. Engine owns any bounded resample.
          const body = JSON.stringify({ code: error.code, method: 'observe' });
          const length = new util.TextEncoder().encodeInto(body).length;
          try { if (!current || !unavailable) { await connection.send({ data: 'HTTP/1.1 500 Internal Server Error\r\nContent-Type: application/json\r\nContent-Length: ' + String(length) + '\r\nConnection: close\r\n\r\n' + body }); } }
          catch (sendError) { console.error('VILOX_NATIVE_REQUEST_FAILED method=observe stage=' + RequestStage.Send); }
        }
        try { await connection.close(); }
        catch (closeError) { console.error('VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=' + RequestStage.Close); }
      }).finally(() => {
        connection.off('close', closed);
        connection.off('error', failed);
      });
    });
  }
  private async handle(path: string, body: string, current?: () => void): Promise<Object> {
    if (path === '/v1/input') {
      const command = JSON.parse(body) as NativeCommand;
      this.validator.validate('NativeCommand', command);
      this.validator.validate('input:' + command.operation, command.params);
      if (command.protocolVersion !== '1.0.0' || !command.inputId || !command.payloadHash || !command.operation || typeof command.params !== 'object') { throw new Error('protocol invalid'); }
      const existing = this.journal.contains(command.inputId);
      const receipt = this.journal.admit(command, body);
      if (existing || receipt.outcome !== 'in_flight') { return receipt; }
      return await this.executor.execute(command, receipt);
    }
    const request = JSON.parse(body) as RequestFields;
    if (path === '/v1/hello') {
      if (request.deviceId !== this.config.deviceId) { throw new Error('device identity mismatch'); }
      const device: Device = { deviceId: this.config.deviceId, platformIdentityRef: 'bootstrap-bound', platform: 'harmony', kind: 'unknown', model: deviceInfo.productModel, osVersion: deviceInfo.osFullName, epoch: this.journal.epoch, fenced: false, controllerBinding: this.config.controllerBinding, providerInstance: this.journal.providerInstance, journalInstanceId: this.journal.journalInstance, readiness: {}, capabilities: this.executor.capabilities() };
      const result: Hello = { protocolVersion: '1.0.0', schemaHash: NativeIdentity.schemaHash, sourceHash: NativeIdentity.sourceHash, device: device }; return result;
    }
    if (request.controllerBinding !== this.config.controllerBinding) { throw new Error('binding rejected'); }
    if (path === '/v1/fence') { if (!request.epoch) { throw new Error('epoch missing'); } return this.journal.fence(request.epoch); }
    if (path === '/v1/journal') { return this.journal.proof(); }
    if (path === '/v1/observe') { return await this.executor.observe(current); }
    throw new Error('native method unsupported');
  }
  async close(): Promise<void> { await this.server.close(); LocalRuntime.record(this.files, 'closed'); if (this.stopped) { this.stopped(); } }
}
