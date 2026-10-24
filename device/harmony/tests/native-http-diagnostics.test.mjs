import assert from 'node:assert/strict';
import { createHash, randomUUID } from 'node:crypto';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import { test } from 'node:test';

// Execute current ETS sources with isolated local SDK fixtures. These tests
// verify diagnostics and receipt preservation, not Harmony device acceptance.
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const native = path.resolve(here, '../entry/src/main/ets/native');
const bundle = await build({
  stdin: { contents: "export { NativeServer } from './NativeServer'; export { SchemaValidator } from './SchemaValidator'; export { JournalReadFailure, JournalReadStage } from './Journal'; export { journalChecksum, JournalChecksumStage, JournalChecksumFailure } from './JournalDigest'; export { CaptureStage, NativeObservationFailure, ObservationFailureCode } from './NativeReadError';", resolveDir: native, loader: 'ts' },
  bundle: true, platform: 'node', format: 'cjs', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'isolated-sdk-fixtures', setup(builder) {
    builder.onResolve({ filter: /^\.\/(NativeExecutor|LocalRuntime)$/ }, args => ({ path: args.path, namespace: 'fixture' }));
    builder.onLoad({ filter: /.*/, namespace: 'fixture' }, args => ({ contents:
      args.path === './NativeExecutor' ? 'export class NativeExecutor { capabilities() { return {}; } async observe() { throw fixture.observationFailure ?? new Error("unexpected observe"); } async candidate() { throw fixture.observationFailure ?? new Error("unexpected candidate"); } async execute() { fixture.nativeCalls++; throw new Error("unexpected input"); } }' :
      'export const LocalRuntime = { record() {} };', loader: 'js' }));
    builder.onResolve({ filter: /^@ohos\./ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ contents:
      args.path === '@ohos.file.fs' ? 'export default fixture.fs;' :
      args.path === '@ohos.util' ? 'export default fixture.util;' :
      args.path === '@ohos.net.socket' ? 'export default { constructTCPSocketServerInstance() { return {}; } };' :
      args.path === '@ohos.net.http' ? 'export default {};' :
      args.path === '@ohos.deviceInfo' ? 'export default { productModel: "Local fixture", osFullName: "Local fixture" };' :
      args.path === '@ohos.security.cryptoFramework' ? 'export default fixture.crypto;' :
      'export {};', loader: 'js' }));
  } }],
});
const secret = 'private-token-cookie-password-input';
const schema = fs.readFileSync(path.resolve(here, '../../../contracts/schema.json'), 'utf8');

function checksum(proof) {
  const values = ['vilox-journal-v1', proof.journalInstanceId, proof.providerInstance, proof.fenceEpoch, proof.fenceSeq,
    String(proof.complete), String(proof.atomicFence), String(proof.uniquePath), String(proof.entries.length)];
  for (const row of [...proof.entries].sort((a, b) => a.inputId < b.inputId ? -1 : a.inputId > b.inputId ? 1 : 0)) {
    values.push(row.inputId, row.payloadHash, row.epoch, row.providerInstance, row.journalInstanceId || '', row.seq || '',
      row.outcome, row.source, row.terminalBasis || '', String(row.partial === true), String(row.activeContact === true), row.at);
  }
  return createHash('sha256').update(values.map(value => Buffer.byteLength(value) + ':' + value).join('')).digest('hex');
}

function harness() {
  const data = new Map(), handles = new Map(), locks = new Map(), events = [], logs = [];
  let nextFD = 1;
  const fixture = { faults: new Set(), nativeCalls: 0, proofCalls: 0, cryptoCalls: 0 };
  const failure = name => { if (fixture.faults.has(name)) throw Object.assign(new Error(secret + ':' + name), { code: fixture.sdkCode }); };
  const isFence = name => name.endsWith('/vilox-native-epoch.lock');
  fixture.fs = {
    OpenMode: { READ_ONLY: 0, READ_WRITE: 2, CREATE: 0o100, TRUNC: 0o1000, APPEND: 0o2000, DIR: 0o200000 },
    openSync(name, flags) {
      if (isFence(name)) failure('lock-open');
      if (!data.has(name)) {
        if (!(flags & 0o100) && !(flags & 0o200000)) { const error = new Error(secret); error.code = 13900002; throw error; }
        data.set(name, Buffer.alloc(0));
      }
      if (flags & 0o1000) data.set(name, Buffer.alloc(0));
      const file = { fd: nextFD++, path: name,
        tryLock() {
          events.push('acquire:' + path.basename(name));
          if (isFence(name)) failure('lock-acquire');
          if (locks.has(name)) throw new Error(secret);
          locks.set(name, file.fd);
        },
        unlock() {
          events.push('unlock:' + path.basename(name));
          if (isFence(name)) failure('lock-unlock');
          assert.equal(locks.get(name), file.fd); locks.delete(name);
        },
      };
      handles.set(file.fd, file); return file;
    },
    closeSync(file) {
      events.push('close:' + path.basename(file.path));
      handles.delete(file.fd);
      if (isFence(file.path)) failure('lock-close');
    },
    statSync(name) {
      if (name.endsWith('/vilox-native-epoch')) failure('epoch-sync');
      if (!data.has(name)) { const error = new Error(secret); error.code = 13900002; throw error; }
      return { size: data.get(name).length };
    },
    readTextSync(name) { return data.get(name).toString('utf8'); },
    writeSync(fd, value) {
      const file = handles.get(fd); const bytes = Buffer.from(value);
      events.push('write:' + path.basename(file.path));
      data.set(file.path, Buffer.concat([data.get(file.path), bytes])); return bytes.length;
    },
    fsyncSync() {},
    renameSync(from, to) { data.set(to, data.get(from)); data.delete(from); },
    unlinkSync(name) { if (!data.delete(name)) { const error = new Error(secret); error.code = 13900002; throw error; } },
  };
  fixture.util = {
    generateRandomUUID: () => randomUUID(),
    TextEncoder: class { encodeInto(value) {
      if (fixture.faults.has('response-utf8') && value.startsWith('{')) throw new Error(secret);
      if (value === 'vilox-journal-v1') failure('checksum-wire');
      if (value.startsWith('16:vilox-journal-v1')) failure('checksum-encode');
      assert.equal(typeof value, 'string'); return new TextEncoder().encode(value);
    } },
    TextDecoder: { create: (...args) => { const decoder = new TextDecoder(...args); return { decodeWithStream: value => decoder.decode(value) }; } },
  };
  fixture.crypto = { createMd() {
    fixture.cryptoCalls++; failure('checksum'); const digest = createHash('sha256');
    return { updateSync(blob) { failure('checksum-update'); digest.update(blob.data); }, digestSync() {
      failure('checksum-digest'); const bytes = new Uint8Array(digest.digest());
      return { data: fixture.faults.has('checksum-hex') ? { [Symbol.iterator]() { failure('checksum-hex'); } } : bytes };
    } };
  } };
  const module = { exports: {} };
  vm.runInNewContext(bundle.outputFiles[0].text, { fixture, module, exports: module.exports, Uint8Array,
    console: { error: value => logs.push(value) }, JSON: {
      parse: JSON.parse,
      stringify(value) {
        if (fixture.faults.has('response-json') && value?.entries && value?.journalInstanceId) throw new Error(secret);
        return JSON.stringify(value);
      },
    },
  });
  const source = module.exports;
  const server = new source.NativeServer({ deviceId: 'device-fixture', controllerBinding: 'binding-' + secret,
    port: 1, listenHost: '127.0.0.1', allowedApps: [], harmonyUiTestBackend: 'extension' }, '/files', schema, {});
  const journal = server.journal;
  const input = { inputId: 'input-fixture', payloadHash: 'a'.repeat(64), controllerBinding: 'binding-' + secret,
    epoch: journal.epoch, providerInstance: journal.providerInstance, journalInstanceId: journal.journalInstance, operation: 'tap', params: {} };
  const admitted = journal.admit(input, JSON.stringify(input)); journal.progress(admitted, true);
  const originalProof = journal.proof.bind(journal);
  journal.proof = () => { fixture.proofCalls++; return originalProof(); };
  const originalValues = journal.entries.values.bind(journal.entries);
  journal.entries.values = () => { failure('entries'); return originalValues(); };
  const beforeFiles = [...data].map(([name, bytes]) => [name, bytes.toString('hex')]);
  const beforeRow = JSON.stringify(journal.entries.get(input.inputId));
  const expectedProof = { journalInstanceId: journal.journalInstance, providerInstance: journal.providerInstance,
    fenceEpoch: journal.currentEpoch, fenceSeq: String(journal.seq), complete: true, atomicFence: true, uniquePath: true,
    entries: [...journal.entries], checksum: '' };
  expectedProof.entries = expectedProof.entries.map(([, row]) => row); expectedProof.checksum = checksum(expectedProof);
  const beforeCrypto = fixture.cryptoCalls;
  const beforeEvents = events.length;
  async function request(route = '/v1/journal', body = { controllerBinding: 'binding-' + secret }) {
    const sends = [], attempts = [], callbacks = new Map(); let closes = 0;
    const connection = { on(name, callback) { callbacks.set(name, callback); }, off(name, callback) { if (callbacks.get(name) === callback) callbacks.delete(name); },
      async send(options) { attempts.push(options); failure('response-send'); sends.push(options.data); },
      async close() { closes++; failure('response-close'); },
    };
    server.accept(connection);
    const encoded = typeof body === 'string' ? body : JSON.stringify(body);
    const wire = 'POST ' + route + ' HTTP/1.1\r\nContent-Type: application/json\r\nContent-Length: ' + Buffer.byteLength(encoded) + '\r\n\r\n' + encoded;
    callbacks.get('message')({ message: new TextEncoder().encode(wire).buffer });
    await new Promise(setImmediate);
    return { sends, attempts, closes };
  }
  function unchanged() {
    assert.deepEqual([...data].map(([name, bytes]) => [name, bytes.toString('hex')]), beforeFiles);
    assert.equal(JSON.stringify(journal.entries.get(input.inputId)), beforeRow);
    assert.equal(journal.entries.get(input.inputId).outcome, 'in_flight');
    assert.equal(journal.entries.get(input.inputId).activeContact, true);
    assert.equal(fixture.nativeCalls, 0);
    assert.ok(logs.every(line => !line.includes(secret)));
  }
  return { fixture, source, server, journal, events, logs, request, unchanged, expectedProof, beforeCrypto, beforeEvents };
}

test('successful journal HTTP response preserves exact proof bytes and performs one proof/hash/send/close', async () => {
  const h = harness();
  const result = await h.request();
  const encoded = JSON.stringify(h.expectedProof);
  assert.deepEqual(result.sends, ['HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ' + Buffer.byteLength(encoded) + '\r\nConnection: close\r\n\r\n' + encoded]);
  assert.equal(result.attempts.length, 1); assert.equal(result.closes, 1);
  assert.equal(h.fixture.proofCalls, 1); assert.equal(h.fixture.cryptoCalls, h.beforeCrypto + 1);
  assert.deepEqual(h.events.slice(h.beforeEvents), ['acquire:vilox-native-epoch.lock', 'unlock:vilox-native-epoch.lock', 'close:vilox-native-epoch.lock']);
  assert.deepEqual(h.logs, []); h.unchanged();
});

function inputCommand(h) {
  return { protocolVersion: '1.0.0', inputId: randomUUID(), payloadHash: 'a'.repeat(64),
    controllerBinding: h.journal.controller, epoch: h.journal.epoch, providerInstance: h.journal.providerInstance,
    journalInstanceId: h.journal.journalInstance, operation: 'tap', params: { app: 'test.app', selector: { nodeId: '1:0' } },
    observation: { captureSeq: '1', epoch: h.journal.epoch, providerInstance: h.journal.providerInstance,
      appContext: 'test.app', viewport: { physicalSize: [100, 200], logicalSize: [100, 200], transform: [1, 0, 0, 1, 0, 0], orientation: 'portrait' } } };
}

test('native input accepts a capture reference and never traverses a 21-level host UI tree', async () => {
  const h = harness(), validator = new h.source.SchemaValidator(schema);
  let node = { nodeId: '21', text: 'Agree', class: 'Button', bounds: [0, 0, 100, 100], enabled: true };
  for (let depth = 20; depth >= 0; depth--) node = { ...node, nodeId: String(depth), children: [node] };
  const observation = { ...inputCommand(h).observation, tree: [node], screenshotRef: 'host-only', contentHash: 'host-only',
    origin: { holdId: 'host-hold', connectionHash: 'b'.repeat(64) }, obsId: 'host-observation', deviceId: 'device-fixture',
    studioStart: '2026-10-22T00:00:00Z', studioEnd: '2026-10-22T00:00:01Z', afterSettled: true,
    studioInstanceId: 'host-studio', inputStateHash: 'c'.repeat(64), treeStructure: 'hierarchical' };
  const command = inputCommand(h);
  command.observation = { captureSeq: observation.captureSeq, epoch: observation.epoch,
    providerInstance: observation.providerInstance, appContext: observation.appContext, viewport: observation.viewport };
  assert.doesNotThrow(() => validator.validate('NativeCommand', command));
  assert.throws(() => validator.validate('NativeCommand', { ...command, observation }), /unknown protocol field/);
  // Reproduce the actual defect with the former complete-Observation input
  // contract, retaining the exact validator and its unchanged depth budget.
  const previousContract = JSON.parse(schema);
  previousContract.$defs.NativeCommand.properties.observation = { $ref: '#/$defs/Observation' };
  assert.throws(() => new h.source.SchemaValidator(JSON.stringify(previousContract)).validate('NativeCommand',
    { ...command, observation }), /protocol nesting budget/);
  const result = await h.request('/v1/input', command);
  assert.match(result.sends[0], /^HTTP\/1.1 200 OK/);
  assert.equal(h.fixture.nativeCalls, 0); // Existing unknown lane still rejects dispatch.
  assert.ok(Buffer.byteLength(JSON.stringify(command)) < 1200);
});

test('new malformed input gets an exact pre-admission refusal, without a receipt or journal mutation', async () => {
  const h = harness(), command = inputCommand(h);
  command.params.unrecognized = true;
  const result = await h.request('/v1/input', command);
  assert.equal(result.sends.length, 1); assert.match(result.sends[0], /^HTTP\/1.1 400 Bad Request/);
  const refusal = JSON.parse(result.sends[0].split('\r\n\r\n')[1]);
  assert.deepEqual(refusal, { code: 'NATIVE_INPUT_NOT_ADMITTED', method: 'input', inputId: command.inputId,
    payloadHash: command.payloadHash, controllerBinding: command.controllerBinding, epoch: command.epoch,
    providerInstance: command.providerInstance, journalInstanceId: command.journalInstanceId, operation: command.operation });
  assert.equal(refusal.source, undefined); assert.equal(refusal.outcome, undefined); assert.equal(refusal.seq, undefined);
  h.unchanged();
});

test('existing IDs, wrong native identity and unreadable journal never promise no admission', async () => {
  for (const mutation of ['inputId', 'controllerBinding', 'providerInstance', 'journalInstanceId', 'epoch', 'unreadable', 'incomplete']) {
    const h = harness(), command = inputCommand(h); command.params.unrecognized = true;
    if (mutation === 'inputId') command.inputId = 'input-fixture';
    else if (mutation === 'unreadable') h.fixture.faults.add('checksum');
    else if (mutation === 'incomplete') h.journal.broken = true;
    else command[mutation] = 'wrong';
    const result = await h.request('/v1/input', command);
    assert.equal(result.sends.length, 1);
    assert.deepEqual(JSON.parse(result.sends[0].split('\r\n\r\n')[1]), { code: 'NATIVE_REQUEST_INVALID', method: 'input' });
    h.unchanged();
  }
});

test('malformed JSON has an explicit request error without inventing an input identity', async () => {
  const h = harness(), result = await h.request('/v1/input', '{?');
  assert.deepEqual(JSON.parse(result.sends[0].split('\r\n\r\n')[1]), { code: 'NATIVE_REQUEST_INVALID', method: 'input' });
  h.unchanged();
});

test('journal admission and executor failures remain uncertain and cannot enter the validation-refusal path', async () => {
  for (const stage of ['admit', 'dispatch']) {
    const h = harness(), command = inputCommand(h);
    if (stage === 'admit') h.journal.admit = () => { throw new Error('admission persistence unknown'); };
    else h.journal.finish(h.journal.entries.get('input-fixture'), 'native_settled_error', 'completed fixture');
    const result = await h.request('/v1/input', command);
    assert.equal(result.sends.length, 0); assert.equal(result.closes, 1);
    assert.equal(h.fixture.nativeCalls, stage === 'dispatch' ? 1 : 0);
    if (stage === 'dispatch') assert.equal(h.journal.entries.get(command.inputId).outcome, 'in_flight');
  }
});

test('only a typed observation failure emits the canonical HTTP read error; no input is settled or replayed', async () => {
  for (const code of ['CaptureChanged', 'Busy', 'CaptureFailed']) {
    const h = harness();
    h.fixture.observationFailure = new h.source.NativeObservationFailure(h.source.ObservationFailureCode[code]);
    const result = await h.request('/v1/observe');
    const body = JSON.stringify({ code: h.source.ObservationFailureCode[code], method: 'observe' });
    assert.deepEqual(result.sends, ['HTTP/1.1 500 Internal Server Error\r\nContent-Type: application/json\r\nContent-Length: ' + Buffer.byteLength(body) + '\r\nConnection: close\r\n\r\n' + body]);
    assert.equal(result.closes, 1); h.unchanged();
  }
  const h = harness(); h.fixture.observationFailure = new Error('NATIVE_OBSERVATION_CAPTURE_CHANGED ' + secret);
  const result = await h.request('/v1/observe');
  assert.equal(result.sends.length, 0); assert.equal(result.closes, 1); h.unchanged();
});

test('fixed capture stages use the existing diagnostic log without changing the public read-error response or input journal', async () => {
  for (const stage of Object.values(harness().source.CaptureStage)) {
    const h = harness();
    h.fixture.observationFailure = new h.source.NativeObservationFailure(h.source.ObservationFailureCode.CaptureFailed,
      stage, { code: 2300001, message: secret });
    const result = await h.request('/v1/observe');
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=observe stage=HANDLE',
      'VILOX_NATIVE_CAPTURE_FAILED stage=' + stage + ' sdkCode=2300001']);
    const expected = JSON.stringify({code:h.source.ObservationFailureCode.CaptureFailed,method:'observe'});
    assert.equal(result.sends.length,1);
    assert.equal(result.sends[0].split('\r\n\r\n')[1],expected);
    assert.equal(result.closes,1); h.unchanged();
  }
});

test('primary invalidation and cleanup diagnostics retain both fixed stages without exposing unchecked codes', async () => {
  const h = harness();
  const failure = new h.source.NativeObservationFailure(h.source.ObservationFailureCode.CaptureChanged,
    h.source.CaptureStage.FinalRead,{code:secret,message:secret});
  failure.recordStage(h.source.CaptureStage.Cleanup,{code:13900001,message:secret});
  h.fixture.observationFailure = failure;
  const result = await h.request('/v1/observe');
  assert.deepEqual(h.logs,['VILOX_NATIVE_REQUEST_FAILED method=observe stage=HANDLE',
    'VILOX_NATIVE_CAPTURE_FAILED stage=final_read','VILOX_NATIVE_CAPTURE_FAILED stage=cleanup sdkCode=13900001']);
  assert.equal(result.sends.length,1);
  assert.equal(result.sends[0].split('\r\n\r\n')[1],JSON.stringify({code:h.source.ObservationFailureCode.CaptureChanged,method:'observe'}));
  h.unchanged();
});

test('successful observation emits no failure diagnostics and performs no input or journal mutation', async () => {
  const h = harness(); h.server.executor.observe = async () => ({appContext:'test-app'});
  const result = await h.request('/v1/observe');
  assert.equal(result.sends.length,1); assert.match(result.sends[0],/^HTTP\/1.1 200 OK/);
  assert.deepEqual(h.logs,[]); h.unchanged();
});

test('candidate read errors retain the exact canonical method and never settle input', async () => {
  for (const code of ['CaptureChanged', 'Busy', 'CaptureFailed']) {
    const h = harness();
    h.fixture.observationFailure = new h.source.NativeObservationFailure(h.source.ObservationFailureCode[code]);
    const result = await h.request('/v1/candidate');
    assert.equal(result.sends.length, 1);
    assert.deepEqual(JSON.parse(result.sends[0].split('\r\n\r\n')[1]), {code: h.source.ObservationFailureCode[code], method: 'candidate'});
    assert.equal(result.closes, 1); h.unchanged();
  }
  const h = harness(); h.fixture.observationFailure = new Error('NATIVE_OBSERVATION_CAPTURE_CHANGED ' + secret);
  const result = await h.request('/v1/candidate');
  assert.equal(result.sends.length, 0); assert.equal(result.closes, 1); h.unchanged();
});

for (const [fault, stage] of [['lock-open', 'JOURNAL_LOCK'], ['lock-acquire', 'JOURNAL_LOCK'],
  ['epoch-sync', 'JOURNAL_EPOCH_SYNC'], ['entries', 'JOURNAL_ENTRIES'], ['checksum', 'JOURNAL_CHECKSUM'],
  ['lock-unlock', 'JOURNAL_LOCK'], ['lock-close', 'JOURNAL_LOCK']]) {
  test('journal ' + fault + ' failure logs only its fixed stage and preserves unknown input', async () => {
    const h = harness(); h.fixture.faults.add(fault);
    const result = await h.request();
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=' + stage +
      (fault === 'checksum' ? ' checksumStage=create_md' : '')]);
    assert.equal(result.attempts.length, 0); assert.equal(result.closes, 1);
    assert.equal(h.fixture.proofCalls, 1); h.unchanged();
  });
}

test('finally unlock or close failure overrides an earlier epoch/checksum stage without leaking either cause', async () => {
  for (const primary of ['epoch-sync', 'entries', 'checksum']) for (const cleanup of ['lock-unlock', 'lock-close']) {
    const h = harness(); h.fixture.faults.add(primary); h.fixture.faults.add(cleanup);
    const result = await h.request();
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=JOURNAL_LOCK']);
    assert.equal(result.attempts.length, 0); assert.equal(result.closes, 1); h.unchanged();
  }
});

for (const [fault, stage] of [['response-json', 'RESPONSE_JSON'], ['response-utf8', 'RESPONSE_UTF8'], ['response-send', 'RESPONSE_SEND']]) {
  test(fault + ' failure closes without a success response or another proof', async () => {
    const h = harness(); h.fixture.faults.add(fault);
    const result = await h.request();
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=' + stage]);
    assert.equal(result.sends.length, 0); assert.equal(result.closes, 1);
    assert.equal(result.attempts.length, fault === 'response-send' ? 1 : 0);
    assert.equal(h.fixture.proofCalls, 1); h.unchanged();
  });
}

test('response close failures retain the close stage, handle cleanup rejection and never resend', async () => {
  const h = harness(); h.fixture.faults.add('response-close');
  const result = await h.request();
  assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=RESPONSE_CLOSE',
    'VILOX_NATIVE_REQUEST_FAILED method=journal stage=RESPONSE_CLOSE']);
  assert.equal(result.sends.length, 1); assert.equal(result.attempts.length, 1); assert.equal(result.closes, 2);
  assert.equal(h.fixture.proofCalls, 1); h.unchanged();
});

test('cleanup connection failure cannot replace the primary diagnostic with an exception value', async () => {
  const h = harness(); h.fixture.faults.add('checksum'); h.fixture.faults.add('response-close');
  const result = await h.request();
  assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=JOURNAL_CHECKSUM checksumStage=create_md',
    'VILOX_NATIVE_REQUEST_FAILED method=journal stage=RESPONSE_CLOSE']);
  assert.equal(result.attempts.length, 0); assert.equal(result.closes, 1); h.unchanged();
});

test('checksum failures retain only fixed substage and checked SDK code without retrying or settling input', async () => {
  for (const [fault, substage] of [['checksum-wire', 'wire_fields'], ['checksum', 'create_md'],
    ['checksum-encode', 'encode'], ['checksum-update', 'update_md'], ['checksum-digest', 'digest_md'], ['checksum-hex', 'hex_digest']]) {
    const h = harness(); h.fixture.faults.add(fault); h.fixture.sdkCode = 17630001;
    const result = await h.request();
    const wire = fault === 'checksum-wire' ? ' wireField=version wireStep=encode valueType=string encodedType=unread' : '';
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=JOURNAL_CHECKSUM checksumStage=' + substage + ' sdkCode=17630001' + wire]);
    assert.equal(result.attempts.length, 0); assert.equal(result.closes, 1);
    assert.equal(h.fixture.proofCalls, 1); h.unchanged();
  }
});

test('checksum wire assembly, ordering and caller hash failures preserve their exact fixed boundaries', () => {
  const h = harness();
  const proof = h.expectedProof;
  h.fixture.sdkCode = 401;
  h.fixture.faults.add('checksum-wire');
  assert.throws(() => h.source.journalChecksum(proof, checksum), error => {
    assert.ok(error instanceof h.source.JournalChecksumFailure);
    assert.equal(error.stage, 'wire_fields'); assert.equal(error.sdkCode, 401);
    assert.deepEqual({ ...error.wire }, { field: 'version', step: 'encode', valueType: 'string', encodedType: 'unread' }); return true;
  });
  h.fixture.faults.clear();
  const badEntries = { slice() { throw Object.assign(new Error(secret), { code: 17620001 }); } };
  assert.throws(() => h.source.journalChecksum({ ...proof, entries: badEntries }, checksum), error => {
    assert.equal(error.stage, 'sort_entries'); assert.equal(error.sdkCode, 17620001); return true;
  });
  assert.throws(() => h.source.journalChecksum(proof, () => { throw Object.assign(new Error(secret), { code: 17630001 }); }), error => {
    assert.equal(error.stage, 'hash_text'); assert.equal(error.sdkCode, 17630001); return true;
  });
  h.unchanged();
});

test('wire encoder construction and absent results have distinct fixed diagnostics without a hash or retry', async () => {
  for (const [mode, step, encodedType] of [['construct', 'create_encoder', 'unread'],
    ['undefined', 'read_length', 'undefined'], ['null', 'read_length', 'null'],
    ['object', 'read_length', 'object'], ['number', 'read_length', 'number']]) {
    const h = harness(), Original = h.fixture.util.TextEncoder;
    let calls = 0;
    h.fixture.util.TextEncoder = class extends Original {
      constructor() { super(); if (mode === 'construct') { calls++; throw new Error(secret); } }
      encodeInto(value) {
        calls++;
        if (value !== 'vilox-journal-v1') throw new Error('unexpected second encode');
        if (mode === 'undefined') return undefined;
        if (mode === 'null') return null;
        if (mode === 'object') return { token: secret, length: 16 };
        if (mode === 'number') return 16;
        throw new Error('unexpected encode');
      }
    };
    const result = await h.request();
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=JOURNAL_CHECKSUM checksumStage=wire_fields' +
      ' wireField=version wireStep=' + step + ' valueType=string encodedType=' + encodedType]);
    assert.equal(calls, 1); assert.equal(h.fixture.cryptoCalls, h.beforeCrypto);
    assert.equal(result.attempts.length, 0); assert.equal(h.fixture.proofCalls, 1); h.unchanged();
  }
});

test('wire length-read and framing failures cannot expose SDK exception content or change a receipt', async () => {
  for (const [mode, step] of [['length', 'read_length'], ['append', 'append']]) {
    const h = harness(), Original = h.fixture.util.TextEncoder;
    let calls = 0;
    h.fixture.util.TextEncoder = class extends Original {
      encodeInto(value) {
        calls++;
        const encoded = super.encodeInto(value);
        return new Proxy(encoded, { get(target, key) {
          if (key === 'length') {
            if (mode === 'length') throw Object.assign(new Error(secret), { code: 401 });
            return { toString() { throw Object.assign(new Error(secret), { code: 401 }); } };
          }
          return Reflect.get(target, key, target);
        } });
      }
    };
    const result = await h.request();
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=JOURNAL_CHECKSUM checksumStage=wire_fields sdkCode=401' +
      ' wireField=version wireStep=' + step + ' valueType=string encodedType=uint8array']);
    assert.equal(calls, 1); assert.equal(h.fixture.cryptoCalls, h.beforeCrypto);
    assert.equal(result.attempts.length, 0); h.unchanged();
  }
});

test('wire field read tags are selected before header or receipt getters execute', () => {
  for (const [where, name, tag] of [['header', 'journalInstanceId', 'journal_instance'],
    ['header', 'providerInstance', 'provider_instance'], ['header', 'fenceEpoch', 'fence_epoch'],
    ['header', 'fenceSeq', 'fence_sequence'], ['header', 'complete', 'complete'],
    ['header', 'atomicFence', 'atomic_fence'], ['header', 'uniquePath', 'unique_path'],
    ['entry', 'inputId', 'entry_input_id'], ['entry', 'payloadHash', 'entry_payload_hash'],
    ['entry', 'epoch', 'entry_epoch'], ['entry', 'providerInstance', 'entry_provider_instance'],
    ['entry', 'journalInstanceId', 'entry_journal_instance'], ['entry', 'seq', 'entry_sequence'],
    ['entry', 'outcome', 'entry_outcome'], ['entry', 'source', 'entry_source'],
    ['entry', 'terminalBasis', 'entry_terminal_basis'], ['entry', 'partial', 'entry_partial'],
    ['entry', 'activeContact', 'entry_active_contact'], ['entry', 'at', 'entry_at']]) {
    const h = harness(), row = { ...h.expectedProof.entries[0] }, proof = { ...h.expectedProof, entries: [row] };
    Object.defineProperty(where === 'header' ? proof : row, name,
      { get() { throw Object.assign(new Error(secret), { code: 401 }); } });
    let hashes = 0;
    assert.throws(() => h.source.journalChecksum(proof, () => { hashes++; return 'unexpected'; }), error => {
      assert.equal(error.stage, 'wire_fields'); assert.equal(error.sdkCode, 401);
      assert.deepEqual({ ...error.wire }, { field: tag, step: 'read', valueType: 'unread', encodedType: 'unread' });
      assert.ok(!JSON.stringify(error).includes(secret)); return true;
    });
    assert.equal(hashes, 0); h.unchanged();
  }
  const h = harness();
  const proof = { ...h.expectedProof, entries: { get length() { throw new Error(secret); } } };
  assert.throws(() => h.source.journalChecksum(proof, checksum), error => {
    assert.deepEqual({ ...error.wire }, { field: 'entry_count', step: 'read', valueType: 'unread', encodedType: 'unread' }); return true;
  });
  h.unchanged();
});

test('missing or invalid required wire scalars fail without converting them into a valid-looking proof', () => {
  for (const [where, name, tag] of [['header', 'journalInstanceId', 'journal_instance'],
    ['header', 'providerInstance', 'provider_instance'], ['header', 'fenceEpoch', 'fence_epoch'],
    ['header', 'fenceSeq', 'fence_sequence'], ['entry', 'inputId', 'entry_input_id'],
    ['entry', 'payloadHash', 'entry_payload_hash'], ['entry', 'epoch', 'entry_epoch'],
    ['entry', 'providerInstance', 'entry_provider_instance'], ['entry', 'outcome', 'entry_outcome'],
    ['entry', 'source', 'entry_source'], ['entry', 'at', 'entry_at']]) {
    for (const [value, type] of [[undefined, 'undefined'], [null, 'null'], [401, 'number'],
      [false, 'boolean'], [{ token: secret }, 'object']]) {
      const h = harness(), row = { ...h.expectedProof.entries[0] }, proof = { ...h.expectedProof, entries: [row] };
      (where === 'header' ? proof : row)[name] = value;
      let hashes = 0;
      assert.throws(() => h.source.journalChecksum(proof, () => { hashes++; return 'unexpected'; }), error => {
        assert.equal(error.stage, 'wire_fields'); assert.equal(error.sdkCode, undefined);
        assert.deepEqual({ ...error.wire }, { field: tag, step: 'read', valueType: type, encodedType: 'unread' });
        assert.ok(!JSON.stringify(error).includes(secret)); return true;
      });
      assert.equal(hashes, 0); h.unchanged();
    }
  }
});

test('checksum diagnostics preserve the UTF-8 byte framing, sorted entries and optional boolean normalization', () => {
  const h = harness();
  const first = h.expectedProof.entries[0];
  const proof = { ...h.expectedProof, entries: [
    { ...first, inputId: 'b', terminalBasis: '原生完成🌏', partial: true, activeContact: undefined },
    { ...first, inputId: 'a', terminalBasis: '', partial: undefined, activeContact: false },
  ] };
  const before = JSON.stringify(proof);
  assert.equal(h.source.journalChecksum(proof, wire => createHash('sha256').update(wire).digest('hex')), checksum(proof));
  assert.equal(JSON.stringify(proof), before);
  assert.deepEqual(h.logs, []); h.unchanged();
});

test('journal reads preserve in-flight receipts when the SDK cannot allocate empty encoded bytes', async () => {
  const h = harness(), Original = h.fixture.util.TextEncoder;
  let emptyCalls = 0;
  h.fixture.util.TextEncoder = class extends Original {
    encodeInto(value) {
      if (value.length === 0) { emptyCalls++; return undefined; }
      return super.encodeInto(value);
    }
  };
  const result = await h.request();
  assert.equal(result.attempts.length, 1);
  assert.match(result.attempts[0].data, /^HTTP\/1\.1 200 OK\r\n/);
  const proof = JSON.parse(result.attempts[0].data.split('\r\n\r\n')[1]);
  assert.equal(proof.entries[0].outcome, 'in_flight');
  assert.equal(proof.entries[0].terminalBasis, undefined);
  assert.equal(proof.checksum, checksum(proof));
  assert.equal(emptyCalls, 0);
  assert.equal(h.fixture.proofCalls, 1);
  assert.deepEqual(h.logs, []);
  h.unchanged();
});

test('checksum diagnostics never coerce arbitrary codes or include private exception text', async () => {
  for (const code of [0, -2147483648, 2147483647, '17630001', secret, 1.5, NaN, Infinity, 2147483648, null]) {
    const h = harness(); h.fixture.faults.add('checksum-update'); h.fixture.sdkCode = code;
    const result = await h.request();
    const suffix = typeof code === 'number' && Number.isInteger(code) && code >= -2147483648 && code <= 2147483647 ? ' sdkCode=' + code : '';
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=JOURNAL_CHECKSUM checksumStage=update_md' + suffix]);
    assert.equal(result.attempts.length, 0); assert.equal(h.fixture.proofCalls, 1); h.unchanged();
  }
});

test('only controlled typed journal failures can select a journal stage; exception strings cannot inject codes', async () => {
  const h = harness();
  h.journal.proof = () => { throw Object.assign(new Error('JOURNAL_CHECKSUM\n' + secret), { stage: 'JOURNAL_LOCK\n' + secret }); };
  const result = await h.request();
  assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=journal stage=HANDLE']);
  assert.equal(result.attempts.length, 0); h.unchanged();
});

test('diagnostics expose only fixed method names, never input fields or an unknown path', async () => {
  for (const [route, method] of [['/v1/hello', 'hello'], ['/v1/observe', 'observe'], ['/v1/fence', 'fence'],
    ['/v1/input', 'input'], ['/v1/journal', 'journal'], ['/' + secret, 'unknown']]) {
    const h = harness(); h.server.handle = async () => { throw new Error(secret); };
    const result = await h.request(route, { token: secret, input: secret });
    assert.deepEqual(h.logs, ['VILOX_NATIVE_REQUEST_FAILED method=' + method + ' stage=HANDLE']);
    assert.equal(result.attempts.length, 0); assert.equal(result.closes, 1); h.unchanged();
  }
});
