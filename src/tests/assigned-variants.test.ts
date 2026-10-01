import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { Store } from '../store.js';
import { createScenario, validateScenario } from '../scenarios.js';
import { generateAssignedVariants } from '../input-tools.js';
import { RuleSchema } from '../contracts.js';

test('assigned Mock variants retain source host boundaries and request matching', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-variants-'));
  try {
    const store = new Store(root); await store.init();
    const source = createScenario('p', 'feed ad', [RuleSchema.parse({ id: 'feed', host: 'api.bilibili.com', path: '/feed', method: 'GET', protocol: 'json', mode: 'replace', body: { ad: { style: 1 } }, requestFields: { '/mid': '42' }, queryFields: { from: 'home' }, required: true })], [], [], ['api.bilibili.com']);
    await store.put('scenarios', source.id, source, true);
    await store.put('suites', 'suite', { id: 'suite', projectId: 'p', cases: [{ id: 'case' }] });
    const result = await generateAssignedVariants(store, { kind: 'variants', projectId: 'p', seedScenarioIds: [source.id], suiteId: 'suite' }, {
      seedId: source.id, design: { axes: [{ address: ['/ad/style'], basis: 'fixture contract', choices: [{ label: 'horizontal', value: 0 }, { label: 'vertical', value: 1 }] }] },
      bindings: [{ index: 0, caseIds: ['case'] }, { index: 1, caseIds: ['case'] }],
    });
    assert.ok('scenarios' in result);
    assert.equal(result.scenarios.length, 2);
    for (const item of result.scenarios) {
      const variant = await store.get<ReturnType<typeof createScenario>>('scenarios', item.id);
      validateScenario(variant);
      assert.deepEqual(variant.strictHosts, source.strictHosts);
      assert.deepEqual(variant.rules[0]!.requestFields, source.rules[0]!.requestFields);
      assert.deepEqual(variant.rules[0]!.queryFields, source.rules[0]!.queryFields);
      assert.equal(variant.rules[0]!.required, true);
      assert.deepEqual(variant.caseIds, ['case']);
    }
  } finally { await rm(root, { recursive: true, force: true }); }
});
