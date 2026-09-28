import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {Store} from '../store.js';import {readDraft,saveDraft} from '../drafts.js';
test('work and response drafts are isolated and switching documents does not replace prior input',async()=>{
 const s=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-drafts-')));await s.init();await s.put('projects','p',{id:'p'});await s.put('test-works','first',{id:'first',projectId:'p'});await s.put('test-works','second',{id:'second',projectId:'p'});
 for(const [ownerId,documentId,text] of [['first','one','first request'],['first','two','second request'],['second','one','other work']])await saveDraft(s,{projectId:'p',kind:'mock',ownerId,documentId,revision:0,payload:{text}});
 assert.equal((await readDraft(s,'p','mock','first','one')).payload.text,'first request');assert.equal((await readDraft(s,'p','mock','first')).payload.text,'second request');assert.equal((await readDraft(s,'p','mock','second')).payload.text,'other work');
 await assert.rejects(saveDraft(s,{projectId:'p',kind:'mock',ownerId:'first',documentId:'one',revision:0,payload:{text:'conflicting edit'}}),/独立保留/);assert.equal((await readDraft(s,'p','mock','first','one')).payload.text,'first request');assert.equal((await s.list<any>('draft-conflicts'))[0].payload.text,'conflicting edit');
});
