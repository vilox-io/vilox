import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, readFile, writeFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { resolve, dirname } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { nativeHost, nativeOutcome } from '../../worker/test/native-host.mjs';
const directory = dirname(fileURLToPath(import.meta.url));
const root = resolve(directory, '../..');
const require = createRequire(resolve(root, 'worker/package.json'));
const { build } = require('esbuild');
const ts = require('typescript');
const sdk = resolve(root, 'worker/dist/index.js');
const temporary = await mkdtemp(resolve(tmpdir(), 'vilox-bench-'));
const bundle = resolve(temporary, 'native.mjs');
await build({ entryPoints: [resolve(directory, 'native.ts')], outfile: bundle, bundle: true,
  platform: 'node', format: 'esm', plugins: [{ name: 'one-sdk', setup(builder) {
    builder.onResolve({ filter: /^@vilox\/test$/ }, () => ({ path: sdk, external: true }));
  }}] });
const { runMetric, sample, treeSummary } = await import(pathToFileURL(bundle));
const plan = { version: 'vilox-native-bench-1', iterations: 3, warmup: 1,
  caseTimeoutMs: 90000, metrics: ['tap', 'type20', 'visible', 'tree'] };

test('benchmark sources pass strict TypeScript against the actual public SDK', () => {
  const options = { noEmit: true, strict: true, skipLibCheck: true, target: ts.ScriptTarget.ES2023,
    module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
    paths: { '@vilox/test': [resolve(root, 'worker/dist/index.d.ts')] },
    typeRoots: [resolve(root, 'worker/node_modules/@types')] };
  const program = ts.createProgram([resolve(directory, 'native.ts')], options);
  const errors = ts.getPreEmitDiagnostics(program);
  assert.equal(errors.length, 0, ts.formatDiagnosticsWithColorAndContext(errors, {
    getCanonicalFileName: path => path, getCurrentDirectory: () => root, getNewLine: () => '\n' }));
});

function tree(sequence = '1', complete = true) {
  return { deviceId: 'fixture-device', appContext: 'dev.vilox.lab', projection: 'tree', treeComplete: complete,
    captureSeq: sequence, obsId: 'obs-' + sequence, treeRef: 'ev-tree-' + sequence, sessionId: 'fixture-session',
    treeStructure: 'hierarchical', tree: [{ nodeId: sequence + ':0', id: 'lab-render-surface', children: [] }] };
}

async function fixture(metric, failure, failureKind = 'unknown') {
  const attachments = [], inputs = [];
  let taps = 0, value = '', sequence = 0;
  await nativeHost(async (context, calls, state) => {
    state.projectConfig = { ...state.projectConfig,
      workspaceSnapshot: { backendOrigins: ['http://127.0.0.1:60125'] },
      labPreparation: { hostOrigin: 'http://127.0.0.1:60125', serverInstance: 'fixture-server',
        devices: { 'fixture-device': { routeId: 'fixture-route', deviceOrigin: 'http://127.0.0.1:60125',
          hostOrigin: 'http://127.0.0.1:60125', transport: 'h2c', kind: 'direct', proofRef: 'fixture-proof' } } } };
    if (failure) await assert.rejects(runMetric(context, plan, metric), failure);
    else await runMetric(context, plan, metric);
    assert.equal(calls.filter(call => call.operation === 'launch').length, 1);
    assert.equal(calls.filter(call => call.operation === 'terminate').length, 1);
  }, request => {
    const p = request.params;
    if (['launch', 'terminate'].includes(request.operation)) return { settlement: 'settled_ok' };
    if (request.operation === 'backend') return { instance: 'fixture-server' };
    if (request.operation === 'native.scroll') return nativeOutcome(request, { status: 'noop' });
    if (request.operation === 'native.action') {
      if (p.selector.id === 'lab-render-surface') { inputs.push(p); taps++; }
      if (p.selector.id === 'lab-login-nickname') { inputs.push(p); value = p.text; }
      if (failure && failureKind === 'unknown' && inputs.length === 2) return nativeOutcome(request, { status: 'interrupted', code: 'NATIVE_EXECUTION_INTERRUPTED' });
      return nativeOutcome(request);
    }
    if (request.operation === 'native.read') return { readId: 'fixture-read', property: p.property, available: true,
      value: p.selector.id === 'lab-render-taps' ? 'Custom taps: ' + taps :
        failureKind === 'readback' && inputs.length === 2 ? 'incorrect' : value, evidenceRefs: [] };
    if (request.operation === 'observe') return tree(String(++sequence));
    if (request.operation === 'artifact.attach') { attachments.push(JSON.parse(p.text)); return { evidenceId: 'fixture-evidence' }; }
    if (['check.value', 'check.ui'].includes(request.operation)) {
      const passed = request.operation === 'check.ui' ? !(failureKind === 'visible' && p.obligationId === 'correctness') :
        JSON.stringify(p.actual) === JSON.stringify(p.expected);
      return { status: passed ? 'pass' : 'fail' };
    }
    throw new Error('UNEXPECTED_OPERATION: ' + request.operation);
  });
  return { attachments, inputs };
}

test('production SDK workloads use one formal path, explicit warmup and exact checks', async () => {
  for (const metric of plan.metrics) {
    const { attachments, inputs } = await fixture(metric);
    assert.equal(attachments.length, plan.iterations + plan.warmup);
    assert.deepEqual(attachments.map(item => item.phase), ['warmup', 'measured', 'measured', 'measured']);
    assert.equal(attachments.every(item => item.status === 'passed' && item.operationMs >= 0), true);
    if (metric === 'tap') assert.equal(inputs.length, 4);
    if (metric === 'type20') {
      assert.equal(inputs.length, 5);
      const values = inputs.map(item => item.text);
      assert.equal(new Set(values).size, 5);
      assert.equal(values.every(value => value.length === 20), true);
      assert.equal(inputs.every(item => item.replace === true), true);
      assert.deepEqual(attachments.map(item => item.validation.actual), values.slice(1));
    }
    if (metric === 'tree') assert.equal(attachments.every(item => item.validation.captureSeq &&
      item.validation.treeRef && item.validation.targetCount === 1 && item.validation.compactTreeEndpointMeasured === false), true);
  }
});

test('unknown input is attached as failed and stops before a second dispatch', async () => {
  const { inputs, attachments } = await fixture('tap', /NATIVE_EXECUTION_INTERRUPTED/);
  assert.equal(inputs.length, 2);
  assert.equal(attachments.length, 2);
  assert.equal(attachments[1].status, 'failed');
  assert.equal(attachments[1].failureStage, 'operation');
  assert.equal(attachments[1].error, 'NATIVE_EXECUTION_INTERRUPTED');
});

test('actual SDK failed readback and failed visible receipt cannot become timing successes', async () => {
  const typed = await fixture('type20', /BENCH_CHECK_NOT_PASSED/, 'readback');
  assert.equal(typed.attachments.length, 1);
  assert.equal(typed.attachments[0].status, 'failed');
  assert.equal(typed.attachments[0].validation.actual, 'incorrect');
  assert.equal(typed.inputs.length, 2);
  const visible = await fixture('visible', /BENCH_CHECK_NOT_PASSED/, 'visible');
  assert.equal(visible.attachments.length, 1);
  assert.equal(visible.attachments[0].status, 'failed');
  assert.equal(visible.attachments[0].validation.status, 'fail');
});

test('validation exceptions retain failed timing records', async () => {
  for (const failure of [new Error('VALUE_MISMATCH'), 'unknown receipt']) {
    const records = [];
    const context = { deviceId: 'fixture-device', testInfo: { attach: async (_name, body) => records.push(JSON.parse(body.body)) } };
    await assert.rejects(sample(context, plan, 'type20', 'measured', 0,
      async () => ({ status: 'succeeded' }), async () => { throw failure; }));
    assert.equal(records[0].status, 'failed');
    assert.equal(records[0].failureStage, 'validation');
  }
});

test('tree completeness, source identity and duplicate/missing target are mandatory', () => {
  assert.equal(treeSummary(tree(), 'fixture-device').targetCount, 1);
  for (const invalid of [tree('1', false), { ...tree(), deviceId: 'different' }, { ...tree(), treeRef: '' },
    { ...tree(), tree: [] }, { ...tree(), tree: [...tree().tree, ...tree().tree] }]) {
    assert.throws(() => treeSummary(invalid, 'fixture-device'), /BENCH_TREE_/);
  }
});

test('real collector freezes generated plan/source/helper with selected tests and no retries', async () => {
  const entry = resolve(directory, '.checks', 'local-check-' + process.pid, 'native.vilox.ts');
  const { mkdir } = await import('node:fs/promises');
  await mkdir(dirname(entry), { recursive: true });
  try {
    const command = `import importlib.util,json;from pathlib import Path;s=importlib.util.spec_from_file_location('bench',${JSON.stringify(resolve(directory, 'run.py'))});m=importlib.util.module_from_spec(s);s.loader.exec_module(m);print(m.entry_source(json.loads(${JSON.stringify(JSON.stringify(plan))})))`;
    const source = execFileSync('python3', ['-c', command], { encoding: 'utf8' });
    await writeFile(entry, source);
    const input = resolve(temporary, 'collect.json'), snapshot = resolve(temporary, 'snapshot.json');
    await writeFile(input, JSON.stringify({ root: resolve(directory, '..'), entryPoints: [entry], config: { nativeBenchmark: plan } }));
    execFileSync(process.execPath, [resolve(root, 'worker/dist/runner.js'), 'collect', input, snapshot], { stdio: 'pipe' });
    const frozen = JSON.parse(await readFile(snapshot));
    assert.deepEqual(frozen.config.nativeBenchmark, plan);
    assert.deepEqual(frozen.manifest.map(item => item.title), plan.metrics.map(metric => 'bench.' + metric));
    assert.equal(frozen.manifest.every(item => item.options.timeoutMs === plan.caseTimeoutMs && item.options.retry === 0), true);
    assert.equal(Object.keys(frozen.sourceGraph).some(path => path.endsWith('bench/native.ts')), true);
    assert.equal(Object.keys(frozen.sourceGraph).some(path => path.endsWith('tests/lab.ts')), true);
  } finally { await rm(dirname(entry), { recursive: true, force: true }); }
});

after(async () => { await rm(temporary, { recursive: true, force: true }); });
