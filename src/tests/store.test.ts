import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm, stat} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {DatabaseSync} from 'node:sqlite';
import {Store} from '../store.js';

await test('Store owns one current SQLite schema and immutable records stay immutable', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-store-'));
  const store = new Store(root);
  try {
    await store.init();
    assert.equal((await stat(path.join(root, 'workspace.sqlite'))).mode & 0o777, 0o600);
    const identity = new DatabaseSync(path.join(root, 'workspace.sqlite'), {readOnly: true});
    assert.equal((identity.prepare('PRAGMA application_id').get() as any).application_id, 0x56454c41);
    identity.close();
    await store.put('plans', 'plan_one', {value: 1}, true);
    await store.put('plans', 'plan_one', {value: 1}, true);
    await assert.rejects(store.put('plans', 'plan_one', {value: 2}, true), /Immutable/);
    assert.deepEqual(await store.get('plans', 'plan_one'), {value: 1});
    const first = await store.event('attempt_one', 'started', {step: 1});
    const second = await store.event('attempt_one', 'finished', {step: 2});
    assert.deepEqual((await store.events('attempt_one')).map(event => event.id), [first.id, second.id]);
    const artifact = await store.blob('attempt_one', 'screen.png', Buffer.from('evidence'));
    assert.equal(artifact, 'artifacts/attempt_one/screen.png');
    await assert.rejects(store.blob('attempt_one', 'screen.png', Buffer.from('replacement')), /EEXIST/);
  } finally {
    store.close();
    await rm(root, {recursive: true, force: true});
  }
});

await test('Store rejects an unbranded workspace instead of reading another Vela contract', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-store-foreign-'));
  const database = new DatabaseSync(path.join(root, 'workspace.sqlite'));
  database.exec('CREATE TABLE records(kind TEXT,key TEXT,json TEXT,immutable INTEGER,updated_at TEXT); PRAGMA user_version=1;');
  database.close();
  const store = new Store(root);
  try { await assert.rejects(store.init(), /Unsupported workspace identity/); }
  finally { store.close(); await rm(root, {recursive: true, force: true}); }
});
