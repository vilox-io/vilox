import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import http2 from 'node:http2';
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { randomUUID } from 'node:crypto';
import { fileURLToPath, pathToFileURL } from 'node:url';
import os from 'node:os';
import path from 'node:path';

const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../../worker/package.json'));
const { build } = require('esbuild');
const directory = mkdtempSync(path.join(os.tmpdir(), 'vilox-harmony-grpc-'));
after(() => rmSync(directory, { recursive: true, force: true }));
const addon = path.join(directory, 'labgrpc.node');
const nodeHeaders = path.resolve(path.dirname(process.execPath), '../include/node');
execFileSync('xcrun', ['clang++', '-std=c++17', '-shared', '-undefined', 'dynamic_lookup', '-arch', process.arch === 'arm64' ? 'arm64' : 'x86_64',
  '-Wall', '-Wextra', '-Werror', '-DLAB_GRPC_HOST_TEST', '-I' + nodeHeaders, '-I' + here,
  path.resolve(here, '../entry/src/main/cpp/lab_grpc_headers.cpp'), '-o', addon]);
const observer = require(addon);
globalThis.labGrpcHeaders = observer;
let origin = '', requests = [], abortNext = false;
globalThis.AppStorage = { get: key => ({ labServer: origin, labRun: 'protocol-run', labServerInstance: 'protocol-server' })[key] };
globalThis.labGrpcUtil = {
  generateRandomUUID: () => randomUUID().replaceAll('-', ''),
  TextEncoder: class { encodeInto(value) { return new TextEncoder().encode(value); } },
  TextDecoder: { create: (encoding, options) => ({ decodeToString: value => new TextDecoder(encoding, options).decode(value) }) },
};
const deferred = () => { let resolve; const promise = new Promise(done => resolve = done); return { promise, resolve }; };
globalThis.labGrpcHttp = {
  RequestMethod: { POST: 'POST', GET: 'GET' }, HttpProtocol: { HTTP2: 'HTTP2' }, HttpDataType: { ARRAY_BUFFER: 'ARRAY_BUFFER' },
  createHttp() {
    let child, finished = false;
    const client = {
      destroy() { if (child && !finished) child.kill('SIGTERM'); },
      request(url, options) {
        assert.equal(options.usingProtocol, 'HTTP2'); assert.equal(options.maxRedirects, 0);
        const record = { url, options, client, completed: deferred() }; requests.push(record);
        const folder = mkdtempSync(path.join(directory, 'rpc-'));
        const input = path.join(folder, 'in'), output = path.join(folder, 'out'), headers = path.join(folder, 'headers');
        writeFileSync(input, Buffer.from(options.extraData));
        // This Node HTTP/2-only fixture tests framing/trailers, not the system
        // client's h2c negotiation. That client maps HTTP2 to curl --http2
        // (Upgrade), covered against the actual Lab server in h2c_upgrade_test.go.
        const args = ['--silent', '--show-error', '--http2-prior-knowledge', '--noproxy', '*', '--max-time', '10', '--request', 'POST',
          '--data-binary', '@' + input, '--dump-header', headers, '--output', output, '--write-out', '%{http_code}'];
        for (const [name, value] of Object.entries(options.header)) args.push('--header', name + ': ' + value);
        child = spawn('/usr/bin/curl', [...args, url]); let status = '', error = '';
        child.stdout.on('data', bytes => status += bytes); child.stderr.on('data', bytes => error += bytes);
        const response = new Promise((resolve, reject) => child.on('close', code => {
          finished = true;
          try {
            if (code !== 0) { reject(new Error('system HTTP transport failed: ' + (error || 'cancelled'))); return; }
            const raw = readFileSync(headers, 'utf8');
            record.rawHeaders = raw;
            observer.emit(options.header['X-Lab-Grpc-Token'], url, raw.split('\r\n').filter(Boolean));
            const initial = raw.split('\r\n\r\n')[0], header = {};
            for (const line of initial.split('\r\n')) {
              const colon = line.indexOf(':'); if (colon >= 0) header[line.slice(0, colon).toLowerCase()] = line.slice(colon + 1).trim();
            }
            const body = readFileSync(output);
            resolve({ responseCode: Number(status), header, result: body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength) });
          } catch (failure) { reject(failure); }
          finally { rmSync(folder, { recursive: true, force: true }); record.completed.resolve(); }
        }));
        if (abortNext) { abortNext = false; setTimeout(() => client.destroy(), 40); }
        return response;
      },
    };
    return client;
  },
};
const built = await build({ entryPoints: [path.resolve(here, '../entry/src/main/ets/pages/LabNet.ets')], bundle: true, platform: 'node', format: 'esm', write: false,
  loader: { '.ets': 'ts' }, plugins: [{ name: 'official-http-boundary', setup(builder) {
    builder.onResolve({ filter: /^(@ohos\.|liblabgrpc\.so$)/ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ loader: 'js', contents:
      args.path === '@ohos.net.http' ? 'export default globalThis.labGrpcHttp;' : args.path === '@ohos.util' ? 'export default globalThis.labGrpcUtil;' :
      args.path === 'liblabgrpc.so' ? 'export default globalThis.labGrpcHeaders;' : 'export default {};' }));
  } }] });
const source = path.join(directory, 'LabNet.mjs'); writeFileSync(source, built.outputFiles[0].text);
const { labGrpcEcho } = await import(pathToFileURL(source).href);
function message(text) {
  const value = Buffer.from(text), prefix = [10]; let size = value.length;
  while (size >= 128) { prefix.push((size & 127) | 128); size >>>= 7; }
  prefix.push(size); return Buffer.concat([Buffer.from(prefix), value]);
}
function frame(payload) { const prefix = Buffer.alloc(5); prefix.writeUInt32BE(payload.length, 1); return Buffer.concat([prefix, payload]); }
async function server(handler, body) {
  const service = http2.createServer(); const sessions = new Set();
  service.on('session', session => { sessions.add(session); session.on('close', () => sessions.delete(session)); });
  service.on('stream', (stream, headers) => { stream.on('error', () => {}); let request = Buffer.alloc(0);
    stream.on('data', bytes => request = Buffer.concat([request, bytes]));
    stream.on('end', () => handler(stream, headers, request));
  });
  await new Promise(resolve => service.listen(0, '127.0.0.1', resolve));
  origin = 'http://127.0.0.1:' + service.address().port; requests = [];
  try { await body(); }
  finally { for (const session of sessions) session.destroy(); await new Promise(resolve => service.close(resolve)); }
  assert.deepEqual(observer.state(), { pending: 0, installed: false });
}
function reply(stream, payload, trailers = { 'grpc-status': '0', 'grpc-message': '' }) {
  stream.respond({ ':status': 200, 'content-type': 'application/grpc' }, { waitForTrailers: true });
  stream.on('wantTrailers', () => stream.sendTrailers(trailers)); stream.end(payload);
}

test('production Lab gRPC reads real HTTP/2 trailing HEADERS omitted from the Ark response header', async () => {
  const text = 'echo é🙂';
  await server((stream, headers, request) => {
    assert.equal(headers['x-lab-client'], 'harmony'); assert.equal(headers['x-lab-run'], 'protocol-run');
    assert.equal(headers['x-lab-server-instance'], 'protocol-server'); assert.deepEqual(request, frame(message(text)));
    reply(stream, frame(Buffer.concat([message(text), Buffer.from([16, 7])])));
  }, async () => {
    assert.equal(await labGrpcEcho(text), text); assert.match(requests[0].rawHeaders, /\r\n\r\ngrpc-status: 0/);
    assert.ok(!requests[0].rawHeaders.endsWith('\r\n\r\n'));
  });
});
test('nonzero trailers preserve gRPC status and percent-decoded message', async () => {
  await server(stream => reply(stream, Buffer.alloc(0), { 'grpc-status': '7', 'grpc-message': 'permission%20denied' }), async () => {
    await assert.rejects(labGrpcEcho('error'), /grpc-status 7: permission denied/);
  });
});
test('trailers-only error replies are parsed before expecting a unary message', async () => {
  await server(stream => stream.respond({ ':status': 200, 'content-type': 'application/grpc', 'grpc-status': '3', 'grpc-message': 'bad%20input' }, { endStream: true }), async () => {
    await assert.rejects(labGrpcEcho('error'), /grpc-status 3: bad input/);
  });
});
test('trailers-only success cannot fabricate the missing unary message', async () => {
  await server(stream => stream.respond({ ':status': 200, 'content-type': 'application/grpc', 'grpc-status': '0' }, { endStream: true }), async () => {
    await assert.rejects(labGrpcEcho('empty'), /empty gRPC reply/);
  });
});
test('truncated frame and fixed-width protobuf fields reject despite grpc-status zero', async () => {
  for (const [bytes, expected] of [[Buffer.from([0, 0, 0, 0, 10, 10]), /invalid gRPC response frame/], [frame(Buffer.from([17, 1])), /truncated fixed field/]]) {
    await server(stream => reply(stream, bytes), async () => { await assert.rejects(labGrpcEcho('truncated'), expected); });
  }
});
test('transport truncation and caller cancellation release only their registered observer', async () => {
  await server(stream => { stream.respond({ ':status': 200, 'content-type': 'application/grpc' }); stream.write(Buffer.from([0, 0])); setTimeout(() => stream.close(http2.constants.NGHTTP2_INTERNAL_ERROR), 10); }, async () => {
    // This libcurl settles after the reset with HTTP 200. The absent terminal
    // gRPC status must still prevent a successful RPC result.
    await assert.rejects(labGrpcEcho('broken'), /system HTTP transport failed|LAB_GRPC_STATUS_UNAVAILABLE/);
  });
  await server(stream => { stream.respond({ ':status': 200, 'content-type': 'application/grpc' }); stream.write(Buffer.from([0])); }, async () => {
    abortNext = true; await assert.rejects(labGrpcEcho('cancelled'), /system HTTP transport failed/);
    const request = requests[0];
    observer.emit(request.options.header['X-Lab-Grpc-Token'], request.url, ['content-type: application/grpc', 'grpc-status: 0']);
    assert.throws(() => observer.read(request.options.header['X-Lab-Grpc-Token']), /STATUS_UNAVAILABLE/);
  });
});
test('missing or duplicate statuses never become a successful RPC', async () => {
  for (const trailers of [{ 'grpc-message': 'no status' }, { 'grpc-status': ['0', '7'] }]) {
    await server(stream => reply(stream, frame(message('value')), trailers), async () => {
      await assert.rejects(labGrpcEcho('invalid'), /STATUS_UNAVAILABLE|duplicate grpc-status/);
    });
  }
});
test('a gRPC redirect is not followed and cannot capture another URL response', async () => {
  await server(stream => { stream.respond({ ':status': 302, location: origin + '/different' }); stream.end(); }, async () => {
    await assert.rejects(labGrpcEcho('redirect'), /HTTP 302/); assert.equal(requests.length, 1);
  });
});
test('native token and exact URL ownership prevent cross-request and late-response contamination', () => {
  const a = 'a'.repeat(32), b = 'b'.repeat(32), urlA = 'http://localhost/a', urlB = 'http://localhost/b';
  observer.begin(a, urlA); observer.begin(b, urlB);
  observer.emit(a, urlB, ['grpc-status: 7']); assert.throws(() => observer.read(a), /STATUS_UNAVAILABLE/);
  observer.emit(b, urlB, ['grpc-status: 3']); assert.deepEqual(observer.read(b), ['grpc-status: 3']);
  observer.emit(a, urlA, ['grpc-status: 0']); assert.deepEqual(observer.read(a), ['grpc-status: 0']);
  observer.drop(a); observer.emit(a, urlA, ['grpc-status: 7']); assert.deepEqual(observer.read(b), ['grpc-status: 3']);
  observer.drop(b); assert.deepEqual(observer.state(), { pending: 0, installed: false });
});
test('concurrent real RPCs keep separate terminal headers and remove only the final observer', async () => {
  await server((stream, headers, request) => {
    assert.equal(typeof headers['x-lab-grpc-token'], 'string');
    reply(stream, request);
  }, async () => {
    assert.deepEqual(await Promise.all([labGrpcEcho('one'), labGrpcEcho('two')]), ['one', 'two']);
    assert.equal(new Set(requests.map(request => request.options.header['X-Lab-Grpc-Token'])).size, 2);
  });
});
test('unsupported public interceptor fails before dispatching any gRPC request', async () => {
  observer.support(false); requests = [];
  try { await assert.rejects(labGrpcEcho('unsupported'), /TRAILERS_UNAVAILABLE/); assert.equal(requests.length, 0); }
  finally { observer.support(true); }
  assert.deepEqual(observer.state(), { pending: 0, installed: false });
});
