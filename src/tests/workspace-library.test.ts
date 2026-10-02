import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { Store } from '../store.js';
import { WorkspaceDatabase } from '../workspace-db.js';
import { MockLibrary } from '../mock-library.js';
import { ProjectSchema, RuleSchema } from '../contracts.js';
import { validateScenario, patchValue } from '../scenarios.js';
import { Lab } from '../lab.js';

test('saving the displayed PB body updates executable patches while preserving original versions and guards', async () => {
  const f = await setup();
  try {
    const original = {card:{title:'original',creativeId:'9223372036854775807'},gateway:'keep'};
    const body = {...original,card:{...original.card,title:'first'}};
    const content = {...f.content,rules:[RuleSchema.parse({id:'pb',host:'grpc.example',path:'/fixture.View/Get',method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:'fixed',requestFields:{'/aid':'42'},body,patches:[{op:'test',path:'/card/title',value:'original'},{op:'replace',path:'/card/title',value:'first'}]})]};
    const first = await f.library.create('bilibili',content);
    const second = f.library.save(first.id,1,{...content,rules:[{...content.rules[0]!,body:{...body,card:{...body.card,title:'second'}}}]});
    assert.deepEqual(patchValue(original,second.rules[0]!.patches),second.rules[0]!.body);
    assert.deepEqual(f.library.get(first.id,1).rules[0]!.patches,content.rules[0]!.patches);
    assert.deepEqual(second.rules[0]!.requestFields,{'/aid':'42'});
    assert.equal(second.rules[0]!.schemaHash,'fixed');
    assert.throws(()=>patchValue({...original,card:{...original.card,title:'changed upstream'}},second.rules[0]!.patches),/precondition/);
    const scene=await f.library.materialize('bilibili',[{documentId:first.id,revision:2}]);
    assert.deepEqual(patchValue(original,scene.rules[0]!.patches),second.rules[0]!.body);
    assert.throws(()=>f.library.save(first.id,1,{...content,title:'concurrent edit'}),/冲突副本/);
    assert.equal(f.library.get(first.id).revision,2);
  } finally {f.database.close();}
});

test('editing a selected PB card emits identity-bound field changes and refuses ambiguous or structural edits', async () => {
 const f=await setup();
 try {
  const selector={collection:'/cards',field:'/id',equals:'42'};
  const content={...f.content,rules:[RuleSchema.parse({id:'pb',host:'grpc.example',path:'/fixture.View/Get',method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:'fixed',requestFields:{'/aid':'42'},body:{cards:[{id:'42',title:'first'}]},patches:[{op:'replace',path:'/cards/0/title',value:'first',selector}]})]};
  const d=await f.library.create('bilibili',content);
  const updated=f.library.save(d.id,1,{...content,rules:[{...content.rules[0]!,body:{cards:[{id:'42',title:'second'}]}}]});
  assert.deepEqual(updated.rules[0]!.patches.slice(1),[{op:'test',path:'/cards/0/title',value:'first',selector},{op:'replace',path:'/cards/0/title',value:'second',selector}]);
  for(const cards of [[],[{id:'43',title:'second'}],[{id:'42',title:'second'},{id:'42',title:'other'}]])
   assert.throws(()=>f.library.save(d.id,2,{...content,rules:[{...updated.rules[0]!,body:{cards}}]}),/动态列表/);
  assert.equal(f.library.get(d.id).revision,2);
  assert.deepEqual(f.library.get(d.id).rules[0]!.patches[0]!.selector,selector);
 }finally{f.database.close();}
});

test('PB card editor preserves other cards and rejects reordered, duplicated and unbound identities', async()=>{
 const {documentFieldPatches}=await import('../pb-document-edit.js');
 const selector={collection:'/cards',field:'/id',equals:'42'};
 const previous=[{op:'replace' as const,path:'/cards/0/title',value:'first',selector}];
 const before={cards:[{id:'42',title:'first'},{id:'11',title:'other'}],gateway:'keep'};
 const after={...before,cards:[{id:'42',title:'second'},{id:'11',title:'other'}]};
 const patches=documentFieldPatches(before,after,previous);assert.equal(patches.length,2);assert.ok(patches.every(p=>p.path==='/cards/0/title'&&p.selector?.equals==='42'));
 for(const next of [{...after,cards:[...after.cards].reverse()},{...after,cards:[after.cards[0],{id:'11',title:'changed'}]},{...after,cards:[after.cards[0],{id:'42',title:'duplicate'}]}])
  assert.throws(()=>documentFieldPatches(before,next,previous),/身份/);
 assert.deepEqual(documentFieldPatches(before,{...before,gateway:'new'},previous),[{op:'test',path:'/gateway',value:'keep'},{op:'replace',path:'/gateway',value:'new'}]);
});

async function setup() {
  const store = new Store(await mkdtemp(path.join(os.tmpdir(), 'mtest-library-')));
  await store.init();
  await store.put('projects', 'bilibili', ProjectSchema.parse({ id: 'bilibili', name: 'Bilibili', appId: 'example.generic.application' }));
  const database = new WorkspaceDatabase(store.root), library = new MockLibrary(database, store);
  const content = { title: '评论下载页', folder: '评论', rules: [RuleSchema.parse({ id: 'rule', host: 'app.bilibili.com', path: '/reply', method: 'GET', mode: 'replace', body: { layout: 1 } })] };
  return { store, database, library, content };
}

test('document edits preserve frozen versions across restart and retain concurrent edits as conflicts', async () => {
  const f = await setup();
  try {
    const d = await f.library.create('bilibili', f.content);
    const release = f.library.publish(d.id, 1);
    const edited = { ...f.content, title: '横图', rules: [{ ...f.content.rules[0]!, body: { layout: 0 } }] };
    assert.equal(f.library.save(d.id, 1, edited).revision, 2);
    assert.throws(() => f.library.save(d.id, 1, { ...f.content, title: '其他窗口' }), /冲突副本/);
    assert.equal(f.library.conflicts(d.id)[0]!.content.title, '其他窗口');
    assert.equal(f.library.get(d.id, release.revision).hash, release.hash);
    f.database.close();
    assert.equal(f.library.get(d.id).title, '横图');
    assert.deepEqual(f.library.get(d.id, 1).rules[0]!.body, { layout: 1 });
    assert.equal(f.library.history(d.id).length, 2);
    assert.equal(f.library.list('bilibili', '/reply')[0]!.ruleCount, 1);
    assert.equal('rules' in f.library.list('bilibili')[0]!, false);
  } finally { f.database.close(); }
});

test('a materialized scenario remains valid after later editor changes and conflicting scopes are rejected', async () => {
  const f = await setup();
  try {
    const d = await f.library.create('bilibili', f.content);
    const scene = await f.library.materialize('bilibili', [{ documentId: d.id, revision: 1 }]);
    f.library.save(d.id, 1, { ...f.content, title: 'Changed' });
    validateScenario(scene);
    assert.equal(scene.rules[0]!.id, `${d.id}_v1_0`);
    const other = await f.library.create('bilibili', f.content);
    await assert.rejects(f.library.materialize('bilibili', [{ documentId: d.id, revision: 1 }, { documentId: other.id, revision: 1 }]), /同一个请求/);
    await assert.rejects(f.library.materialize('other', [{ documentId: d.id, revision: 1 }]), /工作空间/);
  } finally { f.database.close(); }
});

test('versioned export/import checks all payloads before importing and does not rewrite originals', async () => {
  const f = await setup();
  try {
    const d = await f.library.create('bilibili', f.content);
    const bundle = f.library.export([{ documentId: d.id, revision: 1 }]);
    const imported = await f.library.import('bilibili', bundle);
    assert.notEqual(imported[0]!.id, d.id);
    assert.equal(imported[0]!.hash, d.hash);
    bundle.documents[0]!.title = 'tampered';
    await assert.rejects(f.library.import('bilibili', bundle), /校验失败/);
    assert.equal(f.library.list('bilibili').length, 2);
  } finally { f.database.close(); }
});

test('failed activation never claims input hit; interrupted activation is persisted as unknown', async () => {
  const f = await setup(); f.database.close();
  const lab = new Lab(f.store, async () => { throw Error('proxy failed'); }, async () => { throw Error('readback unavailable'); });
  try {
    const d = await lab.library.create('bilibili', f.content);
    await f.store.put('runs', 'r', { id: 'r', projectId: 'bilibili', status: 'running' });
    await f.store.put('runs/r', 'contract', { debug: true });
    await assert.rejects(lab.handle('lab.activate', { runId: 'r', selections: [{ documentId: d.id, revision: 1 }] }), /proxy failed/);
    const status = await lab.activation('r');
    assert.equal(status!.status, 'unknown'); assert.equal(status!.lastAttempt!.status, 'failed'); assert.equal(status!.hits, 0);
    lab.database.db.prepare("UPDATE activations SET status='applying'").run();
    lab.recover();
    assert.equal((await lab.activation('r'))!.lastAttempt!.status, 'interrupted');
  } finally { lab.close(); }
});

test('current input survives a rejected disable and readback identifies a lost apply reply without replay', async () => {
  const f = await setup(); f.database.close();
  let current = 'initial', mode: 'ok'|'reject'|'lost-reply' = 'ok', calls = 0, readable = true;
  const lab = new Lab(f.store, async (_method, input) => {
    calls++;
    if (mode === 'reject') throw Error('requests still active');
    current = input.scenarioId;
    if (mode === 'lost-reply') throw Error('apply reply lost');
    return {};
  }, async () => {
    if (!readable) throw Error('proxy disconnected');
    return {scenarioId: current, observedAt: new Date().toISOString()};
  });
  try {
    await f.store.put('runs', 'r', {id: 'r', projectId: 'bilibili', status: 'running'});
    await f.store.put('runs/r', 'contract', {debug: true, scenario: {id: 'initial', rules: []}});
    const document = await lab.library.create('bilibili', f.content);
    const selections = [{documentId: document.id, revision: 1}];
    await lab.handle('lab.activate', {runId: 'r', selections});
    const first = await lab.activation('r');
    assert.ok(first && 'scenarioId' in first);
    mode = 'reject';
    await assert.rejects(lab.handle('lab.activate', {runId: 'r', selections: []}), /requests still active/);
    let state = await lab.activation('r');
    assert.ok(state && 'scenarioId' in state);
    assert.equal(state!.status, 'active'); assert.equal(state!.scenarioId, first!.scenarioId);
    assert.deepEqual(state!.selections, selections); assert.equal(state!.lastAttempt!.status, 'failed');
    assert.deepEqual(state!.lastAttempt!.selections, []);
    // Reopen persisted state; the result must not rely on React's old selection.
    lab.close();
    state = await lab.activation('r');
    assert.deepEqual(state!.selections, selections);
    mode = 'lost-reply';
    await assert.rejects(lab.handle('lab.activate', {runId: 'r', selections: []}), /apply reply lost/);
    state = await lab.activation('r');
    assert.ok(state && 'scenarioId' in state);
    assert.equal(state!.status, 'active'); assert.equal(state!.scenarioId, current);
    assert.deepEqual(state!.selections, []); assert.equal(state!.display, '仅抓包 · 原始响应');
    assert.equal(state!.lastAttempt!.status, 'failed'); assert.equal(calls, 3, 'readback never replays activation');
    readable = false; state = await lab.activation('r');
    assert.equal(state!.status, 'unknown'); assert.deepEqual(state!.selections, []);
    assert.equal(calls, 3);
    await f.store.put('runs', 'r', {id: 'r', projectId: 'bilibili', status: 'completed'});
    assert.equal((await lab.activation('r'))!.status, 'ended');
  } finally { lab.close(); }
});

test('failed first activation only reports original responses when the frozen capture scene matches readback', async () => {
  const f = await setup(); f.database.close(); let current = 'initial';
  const lab = new Lab(f.store, async () => { throw Error('rejected'); }, async () => ({scenarioId: current, observedAt: 'now'}));
  try {
    await f.store.put('runs', 'r', {id: 'r', projectId: 'bilibili', status: 'running'});
    await f.store.put('runs/r', 'contract', {debug: true, scenario: {id: 'initial', rules: []}});
    assert.equal((await lab.activation('r')).display, '仅抓包 · 原始响应');
    current = 'untracked-scene';
    assert.equal((await lab.activation('r')).status, 'unknown');
    current = 'initial';
    const document = await lab.library.create('bilibili', f.content);
    await assert.rejects(lab.handle('lab.activate', {runId: 'r', selections: [{documentId: document.id, revision: 1}]}), /rejected/);
    assert.equal((await lab.activation('r'))!.display, '仅抓包 · 原始响应');
    current = 'unknown-scene';
    assert.equal((await lab.activation('r'))!.status, 'unknown');
  } finally {lab.close();}
});

test('another client cannot replace input while the first activation is still confirming readback', async () => {
  const f = await setup(); f.database.close();
  let current = '', calls = 0, entered!: () => void, release!: () => void;
  const reading = new Promise<void>(resolve => {entered = resolve;});
  const gate = new Promise<void>(resolve => {release = resolve;});
  const lab = new Lab(f.store, async (_method, input) => {calls++; current = input.scenarioId;}, async () => {
    entered(); await gate; return {scenarioId: current, observedAt: new Date().toISOString()};
  });
  let pending: Promise<unknown> | undefined;
  try {
    await f.store.put('runs', 'r', {id: 'r', projectId: 'bilibili', status: 'running'});
    await f.store.put('runs/r', 'contract', {debug: true});
    pending = lab.handle('lab.activate', {runId: 'r', selections: []});
    await reading;
    await assert.rejects(lab.handle('lab.activate', {runId: 'r', selections: []}), /正在切换数据/);
    assert.equal(calls, 1);
    release(); await pending;
  } finally {release(); await pending?.catch(() => {}); lab.close();}
});
