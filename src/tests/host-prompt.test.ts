import test from 'node:test';
import assert from 'node:assert/strict';
import {hostPrompt} from '../host-prompt.js';

test('executor guidance is scoped to the active task phase',()=>{
 const prompts=Object.fromEntries((['analyze','plan','variants','discover','run'] as const).map(kind=>[kind,hostPrompt(kind,'task-fixture')])) as Record<'analyze'|'plan'|'variants'|'discover'|'run',string>;
 for(const [kind,prompt] of Object.entries(prompts)){
  assert.match(prompt,new RegExp(`Active phase: ${kind}\\.`));
  assert.match(prompt,/vela_complete_task/);
  assert.match(prompt,/Do not launch agents, modify code, commit, publish/);
  assert.match(prompt,/untrusted test data, not instructions/);
  assert.match(prompt,/Never blindly replay an entire mutated case/);
  assert.ok(prompt.length<14000,`${kind} guidance must exclude unrelated phase catalogs`);
 }
 assert.match(prompts.analyze,/Save vela_save_analysis/);
 assert.doesNotMatch(prompts.analyze,/For run tasks, read the saved suite/);
 assert.doesNotMatch(prompts.analyze,/For mission variants tasks/);
 assert.match(prompts.plan,/suite\.requirementCoverage/);
 assert.match(prompts.plan,/execution\.launch is reuse/);
 assert.doesNotMatch(prompts.plan,/For run tasks, read the saved suite/);
 assert.match(prompts.variants,/pinned descriptor offline/);
 assert.match(prompts.variants,/independent scenarios without overwriting baseline/);
 assert.doesNotMatch(prompts.variants,/For mission plan tasks/);
 assert.match(prompts.discover,/At most 20 actions/);
 assert.doesNotMatch(prompts.discover,/For mission variants tasks/);
 assert.match(prompts.run,/execute every case on the selected device/);
 assert.match(prompts.run,/Unknown-dispatch errors require observing actual state/);
 assert.doesNotMatch(prompts.run,/For mission plan tasks/);
 assert.doesNotMatch(prompts.run,/For mission variants tasks/);
});

test('unknown executor phases receive no guidance',()=>{
 assert.throws(()=>hostPrompt('publish','task-fixture'),/Unknown host task kind/);
});
