import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {Store,digest} from '../store.js';import {importedStoragePath,type AppBuild} from '../app-builds.js';
test('home relocation preserves the frozen imported receipt and rejects unrecorded or changed origins',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-home-relocation-')),store=new Store(root),from=path.join(root,'prior-home'),expected=store.file('builds','apk_'+'a'.repeat(64)+'.apk');
 const receipt:AppBuild={id:'apk_'+'a'.repeat(64)+'_project',projectId:'project',appId:'app.fixture',versionCode:'1',versionName:'1',name:'fixture.apk',hash:'a'.repeat(64),path:path.join(from,'builds',path.basename(expected)),createdAt:new Date().toISOString()};
 const before=JSON.stringify(receipt),hash=digest(receipt);
 await assert.rejects(importedStoragePath(store,receipt,expected),/storage identity/);
 await store.put('runtime','home-relocation',{version:1,from,to:root,receipts:{[receipt.id]:hash}});
 assert.equal(await importedStoragePath(store,receipt,expected),expected);assert.equal(JSON.stringify(receipt),before);assert.equal(digest(receipt),hash);
 await assert.rejects(importedStoragePath(store,{...receipt,versionCode:'2'},expected),/preserved original/);
 await assert.rejects(importedStoragePath(store,{...receipt,path:path.join(from,'other',path.basename(expected))},expected),/preserved original/);
 await store.put('runtime','home-relocation',{version:1,from,to:path.join(root,'other'),receipts:{[receipt.id]:hash}});
 await assert.rejects(importedStoragePath(store,receipt,expected),/preserved original/);
});
