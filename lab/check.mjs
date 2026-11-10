#!/usr/bin/env node
// Local acceptance of Lab author sources. No Engine, device, or backend is used.
import assert from 'node:assert/strict';
import { mkdtemp, readFile, writeFile, rm, access } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { spawnSync } from 'node:child_process';
import { inspectLabObligations, labAuthorEntries } from './tests/local/author-obligations.mjs';

const lab = dirname(fileURLToPath(import.meta.url));
const root = dirname(lab);
const worker = join(root, 'worker');
const requireWorker = createRequire(join(worker, 'package.json'));
const entries = labAuthorEntries;
const preparation = {
  hostOrigin: 'http://lab-host.invalid',
  serverInstance: 'local-collection-instance',
  devices: {
    'device-a': { routeId: 'fixture-route-a', deviceOrigin: 'http://lab-device-a.invalid',
      hostOrigin: 'http://lab-host.invalid', transport: 'h2c', kind: 'reverse', proofRef: 'fixture-only:a' },
    'device-b': { routeId: 'fixture-route-b', deviceOrigin: 'https://lab-device-b.invalid',
      hostOrigin: 'https://lab-lan.invalid', transport: 'tls', kind: 'direct', proofRef: 'fixture-only:b' },
  },
};
const workspace = {
  apps: { android: 'dev.vilox.lab', ios: 'dev.vilox.lab', harmony: 'dev.vilox.lab' },
  allowedApps: {},
  backendOrigins: [preparation.hostOrigin, preparation.devices['device-b'].hostOrigin],
};

async function iosLaunchChannel() {
  const executor = await readFile(join(root, 'device', 'ios', 'Runner', 'NativeExecutor.swift'), 'utf8');
  const app = await readFile(join(lab, 'app', 'ios', 'ViloxLab', 'LabApp.swift'), 'utf8');
  // Assert the cross-owner contract against the real producer and consumer.
  // No substitute Swift executor or emulated launch parser can satisfy this.
  assert.match(executor, /if let arguments = params\["arguments"\] as\? \[String: String\] \{\s*app\.launchEnvironment = arguments\s*\}/,
    'the production iOS executor must transport the portable map as launchEnvironment');
  const reader = /static func value\(_ key: String\) -> String\? \{([\s\S]*?)\n    \}/.exec(app)?.[1];
  assert.ok(reader, 'missing iOS Lab configuration reader');
  assert.match(reader, /return ProcessInfo\.processInfo\.environment\[key\]/,
    'iOS Lab must consume the real native executor channel');
  assert.doesNotMatch(reader, /processInfo\.arguments|UserDefaults|firstIndex|\?\?/,
    'iOS Lab must use a single launch channel without fallback');
  return 'portable launch-map -> XCUIApplication.launchEnvironment -> device ProcessInfo.environment';
}

function typecheck() {
  const ts = requireWorker('typescript');
  const program = ts.createProgram({
    rootNames: [...entries, 'lab.ts', 'vilox.config.ts', 'author-api.typecheck.ts'].map(name => join(lab, 'tests', name)),
    options: {
      strict: true, noEmit: true,
      target: ts.ScriptTarget.ES2023,
      module: ts.ModuleKind.ESNext,
      moduleResolution: ts.ModuleResolutionKind.Bundler,
      baseUrl: root,
      paths: { '@vilox/test': [join(worker, 'dist', 'index.d.ts')] },
      types: ['node'], typeRoots: [join(worker, 'node_modules', '@types')],
      esModuleInterop: true,
    },
  });
  const diagnostics = ts.getPreEmitDiagnostics(program);
  if (diagnostics.length) {
    process.stderr.write(ts.formatDiagnosticsWithColorAndContext(diagnostics, {
      getCanonicalFileName: name => name,
      getCurrentDirectory: () => root,
      getNewLine: () => '\n',
    }));
    throw new Error('LAB_TYPECHECK_FAILED');
  }
}

async function collect(directory) {
  const input = join(directory, 'collect-input.json');
  const output = join(directory, 'snapshot.json');
  await writeFile(input, JSON.stringify({
    root: join(lab, 'tests'), entryPoints: entries,
    config: { labPreparation: preparation, workspaceSnapshot: workspace },
  }));
  // Do not inherit any Engine socket/token or preload options from the host.
  const env = Object.fromEntries(['PATH', 'HOME', 'TMPDIR', 'LANG'].filter(key => process.env[key] !== undefined)
    .map(key => [key, process.env[key]]));
  const runner = join(worker, 'dist', 'runner.js');
  const result = spawnSync(process.execPath, [runner, 'collect', input, output], {
    cwd: root, env, encoding: 'utf8', maxBuffer: 16 * 1024 * 1024,
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    process.stderr.write(result.stdout ?? '');
    process.stderr.write(result.stderr ?? '');
    // The production CLI may intentionally redact its exception to WORKER_FAILED.
    // Re-run that same exported collector in an equally isolated child only to
    // report the original validation error. A diagnostic success never overrides
    // the failed CLI result, and no registration/production check is bypassed.
    const diagnostic = spawnSync(process.execPath, ['--input-type=module', '--eval', `
      const { collect } = await import(${JSON.stringify(pathToFileURL(runner).href)});
      try { await collect(${JSON.stringify(input)}, ${JSON.stringify(join(directory, 'diagnostic-snapshot.json'))}); }
      catch (error) { console.error(error?.stack ?? error); process.exitCode = 1; }
    `], { cwd: root, env, encoding: 'utf8', maxBuffer: 16 * 1024 * 1024 });
    if (diagnostic.error) process.stderr.write(String(diagnostic.error) + '\n');
    process.stderr.write(diagnostic.stdout ?? '');
    process.stderr.write(diagnostic.stderr ?? '');
    throw new Error('LAB_REAL_COLLECTION_FAILED: exit ' + result.status);
  }
  const snapshot = JSON.parse(await readFile(output, 'utf8'));
  assert.ok(snapshot.manifest.length > 0, 'the Lab author entries must register cases');
  assert.deepEqual(snapshot.config.labPreparation, preparation, 'preparation must survive the actual frozen snapshot');
  assert.deepEqual(snapshot.config.workspaceSnapshot, workspace, 'host backend scope must survive the snapshot');
  assert.equal(new Set(snapshot.manifest.map(test => test.testId)).size, snapshot.manifest.length,
    'each collected Lab case must have a unique test ID');
  for (const test of snapshot.manifest) {
    assert.ok(Object.keys(test.options.requires).length, 'missing obligations: ' + test.title);
    assert.equal(test.options.recovery?.max ?? 0, 0, 'Lab must not automatically recover a failed case: ' + test.title);
    assert.equal(test.options.retry ?? 0, 0, 'Lab must not retry a failed case: ' + test.title);
    assert.equal(test.options.platforms, undefined, 'Lab cases may not silently exclude a platform: ' + test.title);
  }
  return snapshot;
}

async function preparationChecks(snapshot, directory) {
  const sdk = await import(pathToFileURL(join(worker, 'dist', 'index.js')).href);
  const { build } = requireWorker('esbuild');
  const helper = join(directory, 'lab-helper.mjs');
  await build({
    entryPoints: [join(lab, 'tests', 'lab.ts')], outfile: helper,
    platform: 'node', format: 'esm', bundle: true,
    plugins: [{ name: 'one-worker-sdk', setup(builder) {
      builder.onResolve({ filter: /^@vilox\/test$/ }, () => ({ path: join(worker, 'dist', 'index.js'), external: true }));
    } }],
  });
  const { launchArguments, open, backendState } = await import(pathToFileURL(helper).href);
  function fixture(config, deviceId = 'device-a', serverInstance = preparation.serverInstance) {
    sdk.installRuntime({
      mode: 'attempt', root: directory, tests: [], assets: {}, currentFile: '',
      projectConfig: config, signal: new AbortController().signal, fenced: false, frozen: true,
    });
    const events = [];
    const backendCalls = [];
    return {
      events,
      backendCalls,
      deviceId,
      ui: { observe: async () => { assert.fail('Lab preparation must not call ui.observe to discover device identity'); } },
      backend: { get: async (path, options) => {
        backendCalls.push({ path, options });
        assert.deepEqual(options, { origin: preparation.hostOrigin }, 'Lab must explicitly select the frozen host origin');
        if (path.startsWith('/qa/state?run=')) return { counts: {}, requests: [], logins: 0, orders: [], wsMessages: 0, sseStreams: 0, grpcCalls: 0 };
        assert.equal(path, '/qa/preparation');
        return { instance: serverInstance };
      } },
      app: {
        terminate: async () => { events.push({ type: 'terminate' }); },
        launch: async options => { events.push({ type: 'launch', options }); },
      },
    };
  }
  const checks = [];
  const frozen = JSON.parse(JSON.stringify(snapshot.config));
  for (const device of ['device-a', 'device-b']) {
    const context = fixture(frozen, device);
    const args = await launchArguments(context, 'local-run');
    assert.equal(args.labServer, preparation.devices[device].deviceOrigin);
    assert.equal(args.labServerInstance, preparation.serverInstance);
    assert.equal(args.labRun, 'local-run');
    await backendState(context, 'local-run');
    assert.deepEqual(context.backendCalls.at(-1), { path: '/qa/state?run=local-run', options: { origin: preparation.hostOrigin } });
    assert.deepEqual(context.events, []);
  }
  checks.push('frozen attempt deviceId selects the route and shared server instance without ui.observe');
  const context = fixture(frozen, 'device-b');
  const run = await open(context, 'home', { renderDelay: 'off' });
  assert.deepEqual(context.events, [
    { type: 'terminate' },
    { type: 'launch', options: { arguments: {
      labServer: preparation.devices['device-b'].deviceOrigin,
      labServerInstance: preparation.serverInstance, labRenderDelay: 'off', labRun: run, labStartup: 'off',
    } } },
  ]);
  checks.push('open forwards that preparation as launch arguments');
  for (const [name, mutate, device, instance, error] of [
    ['missing preparation', config => { delete config.labPreparation; }, 'device-a', preparation.serverInstance, /LAB_PREPARATION_REQUIRED/],
    ['workspace origin mismatch', config => { config.workspaceSnapshot.backendOrigins = ['http://other.invalid']; }, 'device-a', preparation.serverInstance, /LAB_PREPARATION_BACKEND_ORIGIN_MISMATCH/],
    ['unprepared device', () => {}, 'device-missing', preparation.serverInstance, /LAB_PREPARATION_DEVICE_ROUTE_MISSING/],
    ['unconfirmed route', config => { delete config.labPreparation.devices['device-a'].proofRef; }, 'device-a', preparation.serverInstance, /LAB_PREPARATION_DEVICE_ROUTE_UNCONFIRMED/],
    ['unauthorized route host', config => { config.labPreparation.devices['device-a'].hostOrigin = 'http://unscoped.invalid'; }, 'device-a', preparation.serverInstance, /LAB_PREPARATION_BACKEND_ORIGIN_MISMATCH/],
    ['transport mismatch', config => { config.labPreparation.devices['device-a'].transport = 'tls'; }, 'device-a', preparation.serverInstance, /LAB_PREPARATION_TRANSPORT_MISMATCH/],
    ['server replacement', () => {}, 'device-a', 'new-server-instance', /LAB_PREPARATION_SERVER_REPLACED/],
  ]) {
    const config = JSON.parse(JSON.stringify(frozen));
    mutate(config);
    const rejected = fixture(config, device, instance);
    await assert.rejects(() => open(rejected, 'home'), error, name);
    assert.deepEqual(rejected.events, [], 'invalid preparation must fail before terminating or launching the app');
    checks.push(name + ' rejects before app input');
  }
  return checks;
}

let directory;
try {
  assert.ok(Number(process.versions.node.split('.')[0]) >= 24, 'use the product Node 24 runtime');
  await access(join(worker, 'dist', 'runner.js'));
  await access(join(worker, 'dist', 'index.d.ts'));
  const iosChannel = await iosLaunchChannel();
  const obligations = inspectLabObligations(await Promise.all(entries.map(async file => ({
    file, source: await readFile(join(lab, 'tests', file), 'utf8'),
  }))));
  assert.deepEqual(obligations.errors, [], 'Lab obligations and terminal checks must correspond one-to-one');
  typecheck();
  directory = await mkdtemp(join(tmpdir(), 'vilox-lab-check-'));
  const snapshot = await collect(directory);
  assert.equal(obligations.cases.length, snapshot.manifest.length, 'the audit must cover every real registration');
  for (const entry of obligations.cases) {
    const registered = snapshot.manifest.find(item => item.file === entry.file && item.title === entry.title);
    assert.ok(registered, 'audited Lab case missing from real collection: ' + entry.title);
    assert.deepEqual(Object.fromEntries(entry.requires.map(value => [value.id, value.source])),
      Object.fromEntries(Object.entries(registered.options.requires).map(([id, value]) =>
        [id, typeof value === 'string' ? value : value.source])), 'registered obligations differ from source: ' + entry.title);
  }
  const checks = await preparationChecks(snapshot, directory);
  console.log(JSON.stringify({
    typecheck: 'passed', realCollection: 'passed', iosLaunchChannel: iosChannel, preparationChecks: checks,
    obligationChecks: obligations.cases.reduce((total, entry) => total + entry.checks.length, 0),
    testCount: snapshot.manifest.length,
    tests: snapshot.manifest.map(test => ({
      testId: test.testId, title: test.title, file: test.file, obligations: test.options.requires,
    })),
  }, null, 2));
} catch (error) {
  console.error(error);
  process.exitCode = 1;
} finally {
  if (directory) await rm(directory, { recursive: true, force: true });
}
