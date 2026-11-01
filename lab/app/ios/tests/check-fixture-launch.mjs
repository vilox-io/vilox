import assert from 'node:assert/strict';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { createHash } from 'node:crypto';
import { dirname, resolve } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { installRuntime } from '../../../../worker/dist/index.js';

const directory = dirname(fileURLToPath(import.meta.url));
const root = resolve(directory, '../../../..');
const require = createRequire(resolve(root, 'worker/package.json'));
const { build } = require('esbuild');
const temporary = await mkdtemp(resolve(tmpdir(), 'vilox-fixture-launch-'));
try {
  const bundle = resolve(temporary, 'helper.mjs');
  await build({ entryPoints: [resolve(root, 'lab/tests/lab.ts')], outfile: bundle, bundle: true,
    platform: 'node', format: 'esm', plugins: [{ name: 'one-sdk', setup(builder) {
      builder.onResolve({ filter: /^@vilox\/test$/ }, () => ({ path: resolve(root, 'worker/dist/index.js'), external: true }));
    }}] });
  const { launchArguments } = await import(pathToFileURL(bundle));
  const receipt = JSON.parse(await readFile(process.argv[2]));
  const device = 'explicit-ios-fixture';
  const route = { routeId: 'fixture-route', deviceOrigin: receipt.httpOrigins[0], hostOrigin: receipt.httpOrigins[0],
    transport: 'h2c', kind: 'direct', proofRef: 'fixture-route-proof' };
  const frozen = { labPreparation: { hostOrigin: receipt.httpOrigins[0], serverInstance: receipt.instance, devices: { [device]: route } },
    workspaceSnapshot: { backendOrigins: [...receipt.httpOrigins, ...receipt.tlsOrigins] },
    tlsFixture: { ...receipt, receiptSha256: 'fixture-receipt-hash', devices: { [device]: {
      origin: receipt.tlsOrigins[0], controlOrigin: receipt.httpOrigins[0], routeId: route.routeId, routeProofRef: route.proofRef } } } };
  const context = { deviceId: device, backend: { get: async () => ({ instance: receipt.instance }) } };
  function install(config) {
    installRuntime({ mode: 'attempt', platform: 'ios', deviceId: device, root, tests: [], assets: {}, currentFile: 'fixture.vilox.ts',
      signal: new AbortController().signal, fenced: false, frozen: true, projectConfig: config });
  }
  install(frozen);
  const args = await launchArguments(context, 'fixture-run', 'off');
  assert.equal(args.labServer, route.deviceOrigin, 'HTTP control route must not be relabeled TLS');
  assert.deepEqual(JSON.parse(args.labFixtureTLS), { origin: receipt.tlsOrigins[0], instance: receipt.instance,
    caDerBase64: receipt.caDerBase64, caSha256: receipt.caSha256 });
  for (const mutate of [
    value => { value.tlsFixture.instance = 'different-instance'; },
    value => { value.tlsFixture.devices = { 'other-device': value.tlsFixture.devices[device] }; },
    value => { value.tlsFixture.caSha256 = '0'.repeat(64); },
    value => { value.tlsFixture.caDerBase64 += '!'; },
    value => {
      const pem = Buffer.from('-----BEGIN CERTIFICATE-----\n' + receipt.caDerBase64 + '\n-----END CERTIFICATE-----\n');
      value.tlsFixture.caDerBase64 = pem.toString('base64');
      value.tlsFixture.caSha256 = createHash('sha256').update(pem).digest('hex');
    },
    value => { value.tlsFixture.devices[device].routeId = 'other-route'; },
    value => { value.tlsFixture.devices[device].routeProofRef = 'other-proof'; },
    value => { value.workspaceSnapshot.backendOrigins = [...receipt.httpOrigins]; },
    value => { value.tlsFixture.devices[device].origin = 'https://127.0.0.2:55555'; },
  ]) {
    const changed = structuredClone(frozen);
    mutate(changed);
    install(changed);
    await assert.rejects(launchArguments(context, 'fixture-run'), /LAB_FIXTURE_TLS_/);
  }
  const noFixture = structuredClone(frozen);
  delete noFixture.tlsFixture;
  install(noFixture);
  assert.equal('labFixtureTLS' in await launchArguments(context, 'fixture-run'), false);
  console.log('Production Lab TLS launch binding: exact origin/device/instance/route/CA DER/hash; 11 checks passed.');
} finally {
  await rm(temporary, { recursive: true, force: true });
}
