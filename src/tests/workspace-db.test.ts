import test from 'node:test';
import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import path from 'node:path';
import { WorkspaceDatabase, WORKSPACE_SCHEMA_VERSION } from '../workspace-db.js';
import { temporaryWorkspace } from './support/workspace-fixture.js';

test('one current schema initializes atomically and preserves records on reopen', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const first = w.database.event('run-a', 'created', { ready: true });
  assert.equal(w.database.db.prepare('PRAGMA user_version').get()!.user_version, WORKSPACE_SCHEMA_VERSION);
  assert.deepEqual(w.database.db.prepare('PRAGMA foreign_key_check').all(), []);
  w.database.close(); assert.deepEqual(w.database.events(), [first]);
  assert.throws(() => w.database.transaction(() => { w.database.event('run-a', 'rolled-back', {}); throw Error('stop'); }), /stop/);
  assert.deepEqual(w.database.events(), [first]);
});

test('unsupported database is refused without converting or deleting its contents', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const file = path.join(w.root, 'workspace.sqlite'), old = new DatabaseSync(file);
  old.exec("CREATE TABLE untouched(value TEXT); INSERT INTO untouched VALUES('preserved'); PRAGMA user_version=1;"); old.close();
  assert.throws(() => new WorkspaceDatabase(w.root).db, /Unsupported workspace schema/);
  const read = new DatabaseSync(file);
  try { assert.equal(read.prepare('SELECT value FROM untouched').get()!.value, 'preserved'); assert.equal(read.prepare('PRAGMA user_version').get()!.user_version, 1); }
  finally { read.close(); }
});
