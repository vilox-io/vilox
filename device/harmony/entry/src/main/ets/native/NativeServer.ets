import { NativeIdentity } from "./NativeIdentity";
import socket from '@ohos.net.socket';
import deviceInfo from '@ohos.deviceInfo';
import util from '@ohos.util';
import { NativeCommand, Device } from '../protocol/Generated';
import { Journal } from './Journal';
import { LocalRuntime } from './LocalRuntime';
import { NativeExecutor } from './NativeExecutor';
import { SchemaValidator } from './SchemaValidator';
export interface Bootstrap { installationKey?: string; deviceId: string; controllerBinding: string; port: number; listenHost: string; caPEM: string; serverCertPEM: string; serverKeyPEM: string; allowedApps: Array<string>; }
interface RequestFields { deviceId?: string; epoch?: string; controllerBinding?: string; }
interface Hello { protocolVersion: string; schemaHash: string; sourceHash: string; device: Device; }
export class NativeServer {
  private stopped?: () => void;
  async waitUntilClosed(): Promise<void> { await new Promise<void>((resolve) => { this.stopped = resolve; }); }
  private server: socket.TLSSocketServer = socket.constructTLSSocketServerInstance();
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
    this.executor = new NativeExecutor(this.journal, cache, config.allowedApps);
    LocalRuntime.record(this.files, 'prepared');
  }
  async start(): Promise<void> {
    if (this.config.listenHost !== '127.0.0.1') { throw new Error('HDC encrypted-carrier bootstrap uses explicit loopback forward'); }
    const secure: socket.TLSSecureOptions = { ca: this.config.caPEM, cert: this.config.serverCertPEM, key: this.config.serverKeyPEM, protocols: [socket.Protocol.TLSv13], isBidirectionalAuthentication: true };
    const options: socket.TLSConnectOptions = { address: { address: this.config.listenHost, port: this.config.port, family: 1 }, secureOptions: secure, skipRemoteValidation: false };
    this.server.on('connect', (connection: socket.TLSSocketConnection) => { this.accept(connection); });
    await this.server.listen(options);
    LocalRuntime.record(this.files, 'listening');
  }
  private accept(connection: socket.TLSSocketConnection): void {
    let data = new Uint8Array(0);
    let handling = false;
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
      for (const header of headers) {
        if (header.toLowerCase().startsWith('transfer-encoding:')) { connection.close(); return; }
        if (header.toLowerCase().startsWith('content-length:')) { size = Number(header.substring(header.indexOf(':') + 1).trim()); }
      }
      const offset = end + 4;
      if (!Number.isInteger(size) || size < 2 || size > 4 * 1024 * 1024 || data.length > offset + size) { connection.close(); return; }
      if (data.length < offset + size) { return; }
      handling = true;
      const body = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(data.slice(offset));
      this.handle(first[1], body).then(async (result: Object) => {
        const encoded = JSON.stringify(result);
        const length = new util.TextEncoder().encodeInto(encoded).length;
        await connection.send('HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ' + String(length) + '\r\nConnection: close\r\n\r\n' + encoded);
        await connection.close();
      }).catch(() => { connection.close(); });
    });
  }
  private async handle(path: string, body: string): Promise<Object> {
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
      const device: Device = { deviceId: this.config.deviceId, platformIdentityRef: 'bootstrap-bound', platform: 'harmony', model: deviceInfo.productModel, osVersion: deviceInfo.osFullName, epoch: this.journal.epoch, fenced: false, controllerBinding: this.config.controllerBinding, providerInstance: this.journal.providerInstance, journalInstanceId: this.journal.journalInstance, readiness: {}, capabilities: {} };
      const result: Hello = { protocolVersion: '1.0.0', schemaHash: NativeIdentity.schemaHash, sourceHash: NativeIdentity.sourceHash, device: device }; return result;
    }
    if (request.controllerBinding !== this.config.controllerBinding) { throw new Error('binding rejected'); }
    if (path === '/v1/fence') { if (!request.epoch) { throw new Error('epoch missing'); } return this.journal.fence(request.epoch); }
    if (path === '/v1/journal') { return this.journal.proof(); }
    if (path === '/v1/observe') { return await this.executor.observe(); }
    throw new Error('native method unsupported');
  }
  async close(): Promise<void> { await this.server.close(); LocalRuntime.record(this.files, 'closed'); if (this.stopped) { this.stopped(); } }
}
