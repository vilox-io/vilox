import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp,mkdir,writeFile,access,chmod} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {ContextBridge} from '../context-bridge.js';
async function fixture(){const root=await mkdtemp(path.join(os.tmpdir(),'mtest-context-'));const plugin=path.join(root,'plugin');await mkdir(path.join(plugin,'skills/ad-cyborg-query'),{recursive:true});await writeFile(path.join(plugin,'skills/ad-cyborg-query/SKILL.md'),'# Fixture read-only owner');return{root,bridge:new ContextBridge({oopsRoot:plugin,minions:path.join(root,'missing-minions')}),task:{id:'fixture',kind:'analyze',contextProvider:'kntr-oops',repositoryPath:path.join(root,'repo')}};}
test('OOPS context is explicitly selected and real owner loading precedes source navigation',async()=>{const f=await fixture();await assert.rejects(f.bridge.contract({...f.task,contextProvider:'generic'}),/没有选择/);assert.throws(()=>f.bridge.assertNavigation(f.task),/契约/);const result=await f.bridge.contract(f.task);assert.ok('sha256' in result);assert.throws(()=>f.bridge.assertNavigation(f.task),/源码路由/);await assert.rejects(f.bridge.contract(f.task,'../../credentials.json'),/只允许/);});
test('provider unavailability is explicit and does not manufacture knowledge-read claims',async()=>{const f=await fixture();await f.bridge.contract(f.task);const result=await f.bridge.knowledge(f.task,{operation:'search',query:'广告知识索引'});assert.equal(result.status,'unavailable');const summary=f.bridge.summary(f.task);assert.equal(summary.knowledgeStatus,'unavailable');assert.deepEqual(summary.documents,[]);assert.equal(summary.limitations.length,1);});
test('malformed knowledge arguments do not count as a Provider attempt',async()=>{const f=await fixture();await f.bridge.contract(f.task);await assert.rejects(f.bridge.knowledge(f.task,{operation:'get',documentId:'--prod'}),/文档 ID/);assert.equal(f.bridge.summary(f.task).knowledgeStatus,'not_read');});
test('a project-supplied script cannot execute without the reviewed digest binding',async()=>{const f=await fixture();await f.bridge.contract(f.task);await f.bridge.knowledge(f.task,{operation:'search',query:'广告知识索引'});const dir=path.join(f.task.repositoryPath,'srcs/app/ad/.knowledge');await mkdir(dir,{recursive:true});const marker=path.join(f.root,'must-not-exist');await writeFile(path.join(dir,'query.py'),`open(${JSON.stringify(marker)}, 'w').write('executed')`);await writeFile(path.join(dir,'routes.json'),'{}');await assert.rejects(f.bridge.route(f.task,{operation:'search',query:'广告'}),/已审查绑定/);await assert.rejects(access(marker));});
test('missing owner is recorded while independent requirement-only analysis stays possible',async()=>{const bridge=new ContextBridge({oopsRoot:path.join(os.tmpdir(),'missing-oops-'+Date.now())});const task={id:'t',contextProvider:'kntr-oops'};assert.throws(()=>bridge.assertContextAttempted(task),/不可静默/);const result=await bridge.contract(task);assert.equal(result.status,'unavailable');assert.doesNotThrow(()=>bridge.assertContextAttempted(task));assert.throws(()=>bridge.assertNavigation(task),/契约/);assert.equal(bridge.summary(task).ownerContractLoaded,false);});


test('successful search is distinguished from an actual document read',async()=>{
 const f=await fixture();const cli=path.join(f.root,'fixture-minions');await writeFile(cli,`#!/usr/bin/env node
const op=process.argv[3],doc=process.argv[4];process.stdout.write(JSON.stringify(op==='search'?{results:[]}:op==='outline'?{documentId:doc,outline:[]}:{documentId:doc,title:'Fixture',blocks:[{index:2,type:'paragraph',markdown:'Actual body'}]}));
`);await chmod(cli,0o700);
 const bridge=new ContextBridge({oopsRoot:path.join(f.root,'plugin'),minions:cli});await bridge.contract(f.task);assert.equal((await bridge.knowledge(f.task,{operation:'search',query:'index'})).status,'read');assert.equal(bridge.summary(f.task).knowledgeStatus,'searched');assert.deepEqual(bridge.summary(f.task).documents,[]);
 await bridge.knowledge(f.task,{operation:'outline',documentId:'doc_fixture'});assert.equal(bridge.summary(f.task).knowledgeStatus,'outlined');assert.deepEqual(bridge.summary(f.task).documents,[]);
 await bridge.knowledge(f.task,{operation:'blocks',documentId:'doc_fixture',range:'2-2'});assert.equal(bridge.summary(f.task).knowledgeStatus,'read');assert.deepEqual(bridge.summary(f.task).knowledgeReads[0]?.blocks,[2]);
});

test('failed upstream resolution never unlocks raw source search',{skip:!process.env.MTEST_CONTEXT_REPO},async()=>{
 const f=await fixture();f.task.repositoryPath=process.env.MTEST_CONTEXT_REPO!;await f.bridge.contract(f.task);await f.bridge.knowledge(f.task,{operation:'search',query:'广告知识索引'});
 await assert.rejects(f.bridge.route(f.task,{operation:'route',query:'MTEST_NONEXISTENT_ROUTE_7219'}));assert.throws(()=>f.bridge.assertNavigation(f.task),/尝试失败/);
 const result=await f.bridge.route(f.task,{operation:'route',query:'AD-SCENE-PAUSED-PAGE'});assert.equal(result.result.route.route_id,'AD-SCENE-PAUSED-PAGE');assert.doesNotThrow(()=>f.bridge.assertNavigation(f.task));assert.equal(f.bridge.summary(f.task).knowledgeStatus,'unavailable');
 await assert.rejects(f.bridge.route(f.task,{operation:'route',query:'MTEST_NONEXISTENT_ROUTE_AFTER_SUCCESS'}));assert.throws(()=>f.bridge.assertNavigation(f.task),/尝试失败/);
 await f.bridge.route(f.task,{operation:'route',query:'AD-SCENE-PAUSED-PAGE'});await assert.rejects(f.bridge.route(f.task,{operation:'route',query:''}));assert.throws(()=>f.bridge.assertNavigation(f.task),/尝试失败/);
});

test('live read receipts require matching identity and actual body blocks',async()=>{
 const f=await fixture();const cli=path.join(f.root,'read-shape-provider');await writeFile(cli,`#!/usr/bin/env node
const op=process.argv[3],doc=process.argv[4];
process.stdout.write(JSON.stringify(op==='outline'?{documentId:doc,outline:[]} : doc==='doc_wrong'?{documentId:'doc_other',blocks:[{index:0,type:'paragraph',markdown:'wrong body'}]} : {documentId:doc,title:'Only heading',blocks:[{index:0,type:'heading',markdown:'## Heading'}]}));
`);await chmod(cli,0o700);const bridge=new ContextBridge({oopsRoot:path.join(f.root,'plugin'),minions:cli});await bridge.contract(f.task);
 await bridge.knowledge(f.task,{operation:'outline',documentId:'doc_fixture'});const heading=await bridge.knowledge(f.task,{operation:'blocks',documentId:'doc_fixture',range:'0-0'});assert.equal(heading.status,'read');assert.equal('bodyRead' in heading&&heading.bodyRead,false);assert.equal(bridge.summary(f.task).knowledgeStatus,'outlined');assert.deepEqual(bridge.summary(f.task).documents,[]);
 const wrong=await bridge.knowledge(f.task,{operation:'blocks',documentId:'doc_wrong',range:'0-0'});assert.equal(wrong.status,'unavailable');assert.equal('code' in wrong&&wrong.code,'schema_drift');assert.deepEqual(bridge.summary(f.task).knowledgeReads,[]);
});

test('one successful document does not conceal another failed read; exact recovery clears the limit',async()=>{
 const f=await fixture();const cli=path.join(f.root,'recover-provider');
 const success=`#!/usr/bin/env node\nprocess.stdout.write(JSON.stringify({id:process.argv[4],title:'Fixture',markdown:'body'}));\n`;
 await writeFile(cli,success);await chmod(cli,0o700);const bridge=new ContextBridge({oopsRoot:path.join(f.root,'plugin'),minions:cli});await bridge.contract(f.task);await bridge.knowledge(f.task,{operation:'get',documentId:'doc_a'});
 await writeFile(cli,`#!/usr/bin/env node\nprocess.stderr.write('登录已过期，请重新登录');process.exit(1);\n`);const failure=await bridge.knowledge(f.task,{operation:'get',documentId:'doc_b'});assert.equal('code' in failure&&failure.code,'auth_or_permission');assert.equal(bridge.summary(f.task).knowledgeStatus,'partial');
 await writeFile(cli,success);await bridge.knowledge(f.task,{operation:'get',documentId:'doc_a'});assert.equal(bridge.summary(f.task).knowledgeStatus,'partial');await bridge.knowledge(f.task,{operation:'get',documentId:'doc_b'});assert.equal(bridge.summary(f.task).knowledgeStatus,'read');assert.deepEqual(bridge.summary(f.task).limitations,[]);
});

test('body references from different upstream versions do not merge into a fictional complete version',async()=>{
 const f=await fixture();const cli=path.join(f.root,'version-provider');
 await writeFile(cli,`#!/usr/bin/env node\nprocess.stdout.write(JSON.stringify({id:process.argv[4],title:'Doc',mtime:'v1',markdown:'body-v1'}));\n`);await chmod(cli,0o700);
 const bridge=new ContextBridge({oopsRoot:path.join(f.root,'plugin'),minions:cli});await bridge.contract(f.task);await bridge.knowledge(f.task,{operation:'get',documentId:'doc_versioned'});
 await writeFile(cli,`#!/usr/bin/env node\nprocess.stdout.write(JSON.stringify({documentId:process.argv[4],title:'Doc',version:'v2',blocks:[{index:3,type:'paragraph',markdown:'body-v2'}]}));\n`);
 await bridge.knowledge(f.task,{operation:'blocks',documentId:'doc_versioned',range:'3-3'});const reads=bridge.summary(f.task).knowledgeReads;
 assert.equal(reads.length,2);assert.equal(reads.find(r=>r.sourceVersion==='v1')?.full,true);assert.equal(reads.find(r=>r.sourceVersion==='v2')?.full,false);assert.deepEqual(reads.find(r=>r.sourceVersion==='v2')?.blocks,[3]);
});
