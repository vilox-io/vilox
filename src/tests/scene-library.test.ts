import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {Store} from '../store.js';import {ProjectSchema,RuleSchema} from '../contracts.js';import {createScenario} from '../scenarios.js';import {ensureBilibiliWorkspace,configureBilibili} from '../bilibili-workspace.js';import {saveSceneAsset,sceneAsset,libraryBundle,importLibraryBundle} from '../scene-library.js';
async function setup(){const s=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-library-')));await s.init();const w=await ensureBilibiliWorkspace(s);return{s,p:w.projects[0]!}}
test('Bilibili workspace creates known clients without touching historical generic projects',async()=>{
 const {s,p}=await setup();assert.equal(p.appId,'tv.danmaku.bili');await s.put('projects','other',ProjectSchema.parse({id:'other',name:'old',appId:'other.app'}));assert.equal((await ensureBilibiliWorkspace(s)).projects.length,1);assert.ok(await s.get('projects','other'));await assert.rejects(configureBilibili(s,{projectId:p.id,targetId:'ios'}),/客户端身份/);
 const harmony=await configureBilibili(s,{targetId:'harmony'});assert.equal(harmony.appId,'yylx.danmaku.bili');assert.equal(harmony.platform,'harmony');
 assert.equal((await ensureBilibiliWorkspace(s)).projects.length,2);
 await assert.rejects(configureBilibili(s,{targetId:'harmony',context:'overwrite'}),/已存在/);
 assert.equal((await s.get<any>('projects',harmony.id)).context,'');
});
test('scene versions and verified bundles survive another local workspace without rewriting originals',async()=>{
 const {s,p}=await setup();const scene=createScenario(p.id,'title',[RuleSchema.parse({id:'rule',host:'app.bilibili.com',path:'/x/v2/feed/index',method:'GET',body:{data:{items:[]}}})]);await s.put('scenarios',scene.id,scene,true);
 const a=await saveSceneAsset(s,{projectId:p.id,name:'scene',scenarioIds:[scene.id]});const b=await saveSceneAsset(s,{projectId:p.id,name:'revision',scenarioIds:[scene.id],previousId:a.id});assert.equal(a.familyId,b.familyId);assert.notEqual(a.id,b.id);assert.equal((await sceneAsset(s,a.id)).name,'scene');
 const bundle=await libraryBundle(s,[a.id,b.id]),other=await setup();const result=await importLibraryBundle(other.s,other.p.id,bundle);assert.equal(result.imported.length,2);assert.equal((await other.s.list('scenarios')).length,1);
 const bad=structuredClone(bundle);bad.assets[0]!.name='tampered';await assert.rejects(importLibraryBundle(other.s,other.p.id,bad),/哈希/);assert.equal((await other.s.list('scene-assets')).length,2);
});

test('immutable artifacts publish atomically and reject a competing writer',async()=>{
 const {s}=await setup();const a={value:'a'.repeat(200000)},b={value:'b'.repeat(200000)};
 const result=await Promise.allSettled([s.put('atomic','same',a,true),s.put('atomic','same',b,true)]);assert.equal(result.filter(r=>r.status==='fulfilled').length,1);const actual=await s.get<any>('atomic','same');assert.ok(actual.value===a.value||actual.value===b.value);assert.deepEqual(await s.keys('atomic'),['same']);
});
