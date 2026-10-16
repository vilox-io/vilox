import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm, stat} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {DatabaseSync} from 'node:sqlite';
import {Store} from '../store.js';
import {parseExactJSON} from '@vilox/wright';

await test('Store owns one current SQLite schema and immutable records stay immutable', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-store-'));
  const store = new Store(root);
  try {
    await store.init();
    assert.equal((await stat(path.join(root, 'workspace.sqlite'))).mode & 0o777, 0o600);
    const identity = new DatabaseSync(path.join(root, 'workspace.sqlite'), {readOnly: true});
    assert.equal((identity.prepare('PRAGMA application_id').get() as any).application_id, 0x56494c58);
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

await test('Store rejects an unbranded workspace instead of reading another Vilox contract', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-store-foreign-'));
  const database = new DatabaseSync(path.join(root, 'workspace.sqlite'));
  database.exec('CREATE TABLE records(kind TEXT,key TEXT,json TEXT,immutable INTEGER,updated_at TEXT); PRAGMA user_version=1;');
  database.close();
  const store = new Store(root);
  try { await assert.rejects(store.init(), /Unsupported workspace identity/); }
  finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('history pages project metadata, retain every saved record, and resume timestamp ties without duplicates',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-store-pages-')),store=new Store(root);
  try{
    await store.init();
    const fields={title:'title',closed:'closed',exact:'exact',nested:'device.id',body:'cases'};
    const body={title:'Retained',closed:true,exact:parseExactJSON('900719925474099312345'),device:{id:'fixture-device'},cases:[{body:'x'.repeat(200000)}]};
    for(let index=0;index<7;index++)await store.put('history','entry_'+index,{...body,closed:index%2===0},true);
    const db=new DatabaseSync(path.join(root,'workspace.sqlite'));
    db.prepare('UPDATE records SET updated_at=? WHERE kind=?').run('2026-10-10T12:00:00.000Z','history');
    const plan=db.prepare('EXPLAIN QUERY PLAN SELECT key FROM records WHERE kind=? ORDER BY updated_at DESC,key DESC LIMIT ?').all('history',3) as any[];
    assert.ok(plan.some(row=>row.detail.includes('records_history')));db.close();
    const ids:string[]=[];let cursor:string|undefined;
    do{
      const page=await store.summaryPage('history',fields,{limit:3,cursor});
      assert.equal(page.total,7);assert.ok(page.items.length<=3);
      for(const item of page.items){assert.equal(item.title,'Retained');assert.deepEqual(item.exact,body.exact);assert.equal(item.nested,'fixture-device');assert.equal(typeof item.closed,'boolean');assert.equal('body'in item,false);ids.push(item.id);}
      cursor=page.nextCursor;
    }while(cursor);
    assert.deepEqual(ids,['entry_6','entry_5','entry_4','entry_3','entry_2','entry_1','entry_0']);
    assert.equal(new Set(ids).size,7);
    assert.equal((await store.get<any>('history','entry_0')).cases[0].body,body.cases[0]!.body);
    assert.equal((await store.list('history')).length,7);
    assert.deepEqual(await store.summaryPage('empty',fields,{limit:3}),{items:[],total:0});
  }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('history pagination rejects wrong-scope cursors, malformed inputs and unsafe metadata paths',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-store-cursor-')),store=new Store(root);
  try{
    await store.init();for(const key of ['one','two'])await store.put('plans',key,{title:key});
    const cursor=(await store.summaryPage('plans',{title:'title'},{limit:1})).nextCursor!;
    await assert.rejects(store.summaryPage('reports',{title:'title'},{limit:1,cursor}),{code:'INVALID_INPUT'});
    for(const malformed of ['?','eyJraW5kIjoi','a'.repeat(2049)])await assert.rejects(store.summaryPage('plans',{title:'title'},{limit:1,cursor:malformed}),{code:'INVALID_INPUT'});
    for(const limit of [0,101,1.5,NaN])await assert.rejects(store.summaryPage('plans',{title:'title'},{limit}),/page limit/);
    await assert.rejects(store.summaryPage('plans',{title:"title'); DROP TABLE records; --"},{limit:1}),/metadata field/);
    assert.equal((await store.list('plans')).length,2);
  }finally{store.close();await rm(root,{recursive:true,force:true});}
});
