import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store} from '../store.js';
import {Research} from '../research.js';

test('analysis separates quoted requirements from owned code evidence and permits correction',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-research-')));await store.init();
 const task={id:'task',projectId:'project',sourceId:'source'};
 await store.put('sources','source',{topics:[{id:'request',text:'show Search'}],hash:'source-hash'});
 const research=new Research(store),base={summary:'Search navigation',requirements:[{id:'r1',title:'Search',expected:'show Search',basis:'specified',sourceId:'request',quote:'show Search'}]};
 for(const key of ['request','source']){
  await assert.rejects(research.save(task,{...base,evidenceIds:[key]}),/需求来源 ID/);
  await assert.rejects(research.save(task,{...base,risks:[{title:'risk',reason:'source',category:'normal',evidenceIds:[key]}]}),/需求来源 ID/);
  await assert.rejects(research.save(task,{...base,dataNeeds:[{goal:'live',strategy:'live',fields:[],dependencies:[],evidenceIds:[key]}]}),/需求来源 ID/);
 }
 await assert.rejects(research.save(task,{...base,evidenceIds:['invented']}),/不要伪造证据/);
 await store.put('research','foreign',{taskId:'another',projectId:'project'});
 await assert.rejects(research.save(task,{...base,evidenceIds:['foreign']}),/其他任务/);
 assert.equal((await store.list('analyses')).length,0,'invalid references never persist an analysis');
 const quoted=await research.save(task,base);assert.deepEqual(quoted.evidenceIds,[]);assert.equal(quoted.requirements[0]!.sourceId,'request');
 await store.put('research','code_local',{taskId:'task',projectId:'project'});
 const owned=await research.save(task,{...base,evidenceIds:['code_local']});assert.deepEqual(owned.evidenceIds,['code_local']);
 await assert.rejects(research.save(task,{...base,requirements:[{...base.requirements[0],expected:'invented'}]}),/直接摘自/);
});
