import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { inspectLabObligations, labAuthorEntries } from './author-obligations.mjs';

function audit(requires, checks) {
  return inspectLabObligations([{ file: 'controlled-lab.vilox.ts', source: `
    import {test,expect} from '@vilox/test';
    test('controlled Lab example', {requires: ${requires}}, async context => { ${checks} });
  ` }]);
}

test('all real Lab author entries have one terminal check for each named obligation', async () => {
  const sources = await Promise.all(labAuthorEntries.map(async file => ({
    file, source: await readFile(new URL('../' + file, import.meta.url), 'utf8'),
  })));
  const result = inspectLabObligations(sources);
  assert.deepEqual(result.errors, []);
  assert.deepEqual([...new Set(result.cases.map(entry => entry.file))].sort(), [...labAuthorEntries].sort());
  assert.equal(result.cases.reduce((total, entry) => total + entry.checks.length, 0),
    result.cases.reduce((total, entry) => total + entry.requires.length, 0));
  const combined = result.cases.find(entry => entry.title === '组合控件：Tab、图片 Banner 与 BottomSheet 切换后保留状态');
  assert.deepEqual(combined.requires.map(value => value.id), ['tab', 'banner', 'sheet', 'tabPreserved', 'bannerPreserved']);
  assert.deepEqual(combined.checks.map(value => value.id), ['tab', 'banner', 'sheet', 'tabPreserved', 'bannerPreserved']);
});

test('the original two distinct retained-state checks cannot share preserved', () => {
  const result = audit(`{preserved:'ui'}`, `
    await expect(context.ui.locator({id:'tab-result'}),'preserved').toHaveText('Tab: 1');
    await expect(context.ui.locator({id:'banner-result'}),'preserved').toHaveText('Banner: 1');
  `);
  assert.equal(result.cases[0].checks.length, 2, 'both original assertions stay visible');
  assert.deepEqual(result.errors.map(error => [error.code, error.id]), [['LAB_CHECK_REPEATED', 'preserved']]);
  assert.equal(result.errors[0].line.length, 2);
});

test('missing, undeclared and redeclared Lab obligations are detected independently', () => {
  assert.deepEqual(audit(`{missing:'ui'}`, '').errors.map(error => error.code), ['LAB_CHECK_MISSING']);
  assert.deepEqual(audit('{}', `await expect(1,'undeclared').toEqual(1);`).errors.map(error => error.code), ['LAB_CHECK_UNDECLARED']);
  assert.ok(audit(`{twice:'value',twice:'value'}`, `await expect(1,'twice').toEqual(1);`).errors.some(error => error.code === 'LAB_REQUIREMENT_REDECLARED'));
});

test('check source follows the terminal matcher rather than expected-value syntax', () => {
  for (const [requires, checks] of [
    [`{actual:'ui'}`, `await expect(true,'actual').toEqual(true);`],
    [`{actual:'value'}`, `await expect(context.ui.locator({id:'result'}),'actual').toHaveText('1');`],
  ]) assert.deepEqual(audit(requires, checks).errors.map(error => error.code), ['LAB_CHECK_SOURCE_MISMATCH']);
});

test('the controlled literal audit reports unaudited labels without changing public SDK rules', () => {
  const result = audit(`{shown:'value'}`, `const key='shown'; await expect(true,key).toEqual(true);`);
  assert.ok(result.errors.some(error => error.code === 'LAB_LITERAL_CHECK_LABEL_REQUIRED'));
});

test('real SDK toEqual label override, not-checks and dom-tree declarations retain their meaning', () => {
  assert.deepEqual(audit(`{value:'value',unchecked:'ui',web:{source:'ui',sourceStrength:'dom-tree'}}`, `
    await expect(1,'ignored').toEqual(1,'value');
    await expect(context.ui.locator({id:'check'}),'unchecked').not.toBeChecked();
    await expect(page.locator('#web'),'web').toBeVisible();
  `).errors, []);
});

test('labels belong to each individual test and quoted/commented expectations do not count', () => {
  const source = `
    test('one',{requires:{shared:'value'}},async()=>{
      const text="expect(1,'shared').toEqual(1)";
      // expect(1,'shared').toEqual(1);
      await expect(1,'shared').toEqual(1);
    });
    test('two',{requires:{shared:'value'}},async()=>{await expect(2,'shared').toEqual(2)});
  `;
  const result = inspectLabObligations([{ file: 'controlled-lab.vilox.ts', source }]);
  assert.deepEqual(result.errors, []);
  assert.deepEqual(result.cases.map(entry => entry.checks.length), [1, 1]);
});

// Execute the real controlled author callback through its first count. The local
// context is a scheduling fixture; it does not assert a device/list outcome.
async function duplicateAuthorCase(check) {
  const root = fileURLToPath(new URL('../../../', import.meta.url));
  const requireWorker = createRequire(join(root, 'worker/package.json'));
  const { build } = requireWorker('esbuild');
  const sdkPath = join(root, 'worker/dist/index.js');
  const sdk = await import(pathToFileURL(sdkPath).href);
  const previous = globalThis[Symbol.for('dev.vilox.author.runtime')];
  const directory = await mkdtemp(join(tmpdir(), 'vilox-lab-readiness-'));
  const route = { routeId: 'local-route', proofRef: 'local-proof', kind: 'reverse',
    transport: 'h2c', hostOrigin: 'http://lab-host.invalid', deviceOrigin: 'http://lab-device.invalid' };
  try {
    sdk.installRuntime({ mode: 'collect', root: join(root, 'lab/tests'), tests: [], assets: {},
      currentFile: 'ui.vilox.ts', signal: new AbortController().signal, fenced: false, frozen: true,
      projectConfig: { labPreparation: { hostOrigin: route.hostOrigin, serverInstance: 'local-instance',
        devices: { 'device-a': route } }, workspaceSnapshot: { backendOrigins: [route.hostOrigin] } } });
    const outfile = join(directory, 'ui.mjs');
    await build({ entryPoints: [join(root, 'lab/tests/ui.vilox.ts')], outfile,
      platform: 'node', format: 'esm', bundle: true,
      plugins: [{ name: 'actual-worker-sdk', setup(builder) {
        builder.onResolve({ filter: /^@vilox\/test$/ }, () => ({ path: sdkPath, external: true }));
      } }] });
    await import(pathToFileURL(outfile).href);
    const entry = sdk.runtime().tests.find(value => value.title === '重名：10 个“删除”按作用域定位，动态 id 不可依赖');
    assert.ok(entry);
    assert.deepEqual(entry.options.requires, { ambiguous: 'value', deleted: 'ui', remaining: 'ui' });
    const events = [];
    const context = { deviceId: 'device-a',
      backend: { get: async () => ({ instance: 'local-instance' }) },
      app: { terminate: async () => {}, launch: async () => {} },
      ui: { locator: selector => ({
        scrollIntoViewIfNeeded: async () => {},
        click: async () => { events.push(['click', selector]); },
      }) } };
    await check(entry.fn, context, events);
  } finally {
    if (previous === undefined) delete globalThis[Symbol.for('dev.vilox.author.runtime')];
    else sdk.installRuntime(previous);
    await rm(directory, { recursive: true, force: true });
  }
}

test('real Duplicates author waits for its stable row before taking the count snapshot', () => duplicateAuthorCase(async (run, context, events) => {
  const entered = Promise.withResolvers();
  const ready = Promise.withResolvers();
  const stopAtCount = new Error('LOCAL_COUNT_REACHED');
  const locator = context.ui.locator;
  context.ui.locator = selector => ({ ...locator(selector), waitFor: (...args) => {
    events.push(['waitFor', selector, args]);
    entered.resolve();
    return ready.promise;
  } });
  context.ui.getByText = text => ({ count: async () => { events.push(['count', text]); throw stopAtCount; } });
  const finished = assert.rejects(run(context), error => error === stopAtCount);
  assert.equal(await Promise.race([entered.promise.then(() => 'waiting'), finished.then(() => 'counted')]), 'waiting');
  assert.deepEqual(events, [['click', { id: 'lab-nav-dup' }], ['waitFor', { id: 'lab-dup-row-7' }, []]]);
  ready.resolve();
  await finished;
  assert.deepEqual(events.at(-1), ['count', '删除']);
}));

test('real Duplicates author stops on row-readiness failure without counting or shuffling', () => duplicateAuthorCase(async (run, context, events) => {
  const failure = new Error('LOCAL_WAIT_FAILED');
  const locator = context.ui.locator;
  context.ui.locator = selector => ({ ...locator(selector), waitFor: async () => {
    events.push(['waitFor', selector]);
    throw failure;
  } });
  context.ui.getByText = () => ({ count: async () => assert.fail('count must not run after failed readiness') });
  await assert.rejects(run(context), error => error === failure);
  assert.deepEqual(events, [['click', { id: 'lab-nav-dup' }], ['waitFor', { id: 'lab-dup-row-7' }]]);
}));
