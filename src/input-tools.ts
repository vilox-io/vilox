import { z } from 'zod';
import { Store } from './store.js';
import { inspectInput, generateInputVariants } from './field-variants.js';
import { createScenario, validateScenario } from './scenarios.js';
import type { Scenario, Suite } from './contracts.js';

export async function inspectAssignedInput(store: Store, input: any) {
  const source = z.enum(['sample', 'seed']).parse(input.source);
  const record = await store.get<any>(source === 'sample' ? 'samples' : 'scenarios', z.string().parse(input.id));
  let body = record.body;
  if (source === 'seed') {
    validateScenario(record);
    const rule = record.rules[z.number().int().min(0).parse(input.ruleIndex ?? 0)];
    if (!rule) throw Error('输入规则不存在');
    body = rule.body;
  }
  return { source, id: record.id, ...inspectInput(body, z.string().max(300).parse(input.query ?? ''), input.limit ?? 200) };
}

export async function generateAssignedVariants(store: Store, task: any, input: any) {
  if (!task || task.kind !== 'variants') throw Error('只能在当前任务的数据准备阶段生成已绑定场景');
  const scene = await store.get<Scenario>('scenarios', z.string().parse(input.seedId));
  validateScenario(scene);
  if (scene.projectId !== task.projectId || !task.seedScenarioIds?.includes(scene.id)) throw Error('输入不属于当前任务');
  const index = z.number().int().min(0).parse(input.ruleIndex ?? 0), rule = scene.rules[index];
  if (!rule || rule.mode && rule.mode !== 'replace') throw Error('完整输入变体需要已绑定接口的完整应答，定点补丁请使用原广告位构造器');
  const generated = generateInputVariants(rule.body, input.design);
  const summary = { total: generated.total, variants: generated.variants.map((v, index) => ({ index, title: v.title, hash: v.hash, changes: v.changes })), excluded: generated.excluded, acceptance: generated.acceptance };
  if (!input.bindings) return summary;
  const bindings = z.array(z.object({ index: z.number().int().min(0), caseIds: z.array(z.string()).min(1) }).strict()).parse(input.bindings);
  if (bindings.length !== generated.variants.length || new Set(bindings.map(b => b.index)).size !== bindings.length || bindings.some(b => b.index >= generated.variants.length)) throw Error('每个有效变体都必须明确绑定用例，不能静默遗漏');
  const suite = await store.get<Suite>('suites', task.suiteId);
  if (suite.projectId !== task.projectId || bindings.some(b => b.caseIds.some(id => !suite.cases.some(c => c.id === id)))) throw Error('变体只能绑定本任务冻结的用例');
  const scenarios = [];
  for (const binding of bindings) {
    const variant = generated.variants[binding.index]!;
    const next = createScenario(scene.projectId, scene.name + ' · ' + variant.title, scene.rules.map((r, i) => i === index ? { ...r, body: variant.body } : r), [], binding.caseIds, scene.strictHosts);
    next.notes = JSON.stringify({ source: 'task-input-variants', seedId: scene.id, seedHash: scene.hash, changes: variant.changes, acceptance: generated.acceptance });
    await store.put('scenarios', next.id, next, true);
    scenarios.push({ id: next.id, name: next.name, hash: next.hash, caseIds: next.caseIds });
  }
  return { ...summary, scenarios };
}
