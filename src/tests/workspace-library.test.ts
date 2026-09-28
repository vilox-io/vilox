import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { Store } from '../store.js';
import { WorkspaceDatabase } from '../workspace-db.js';
import { MockLibrary } from '../mock-library.js';
import { ProjectSchema, RuleSchema } from '../contracts.js';
import { validateScenario } from '../scenarios.js';
import { Lab } from '../lab.js';

async function setup() {
  const store = new Store(await mkdtemp(path.join(os.tmpdir(), 'mtest-library-')));
  await store.init();
  await store.put('projects', 'bilibili', ProjectSchema.parse({ id: 'bilibili', name: 'Bilibili', appId: 'tv.danmaku.bili' }));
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
  const lab = new Lab(f.store, async () => { throw Error('proxy failed'); });
  try {
    const d = await lab.library.create('bilibili', f.content);
    await f.store.put('runs', 'r', { id: 'r', projectId: 'bilibili', status: 'running' });
    await f.store.put('runs/r', 'contract', { debug: true });
    await assert.rejects(lab.handle('lab.activate', { runId: 'r', selections: [{ documentId: d.id, revision: 1 }] }), /proxy failed/);
    const status = await lab.activation('r');
    assert.equal(status!.status, 'failed'); assert.equal(status!.hits, 0);
    lab.database.db.prepare("UPDATE activations SET status='applying'").run();
    lab.recover();
    assert.equal((await lab.activation('r'))!.status, 'interrupted');
  } finally { lab.close(); }
});
