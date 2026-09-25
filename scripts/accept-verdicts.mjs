// Product self-test: deliberate bad expectation and deliberately unmatched fixture.
import {startServer} from '../dist/server.js';import {Store} from '../dist/store.js';import assert from 'node:assert/strict';import {writeFile} from 'node:fs/promises';
const root=process.env.MTEST_HOME,serial=process.env.MTEST_DEVICE;if(!root||!serial)throw new Error('Set explicit test home and device');
const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null),app=await startServer(root),api=app.service;
const results=[];
try{
 const project=await store.get('projects','bilibili-mock-acceptance');const device={id:serial,name:'Android acceptance device',platform:'android',kind:'physical',status:'device'};
 for(const mode of ['wrong-field','missing-hit']){
  const rpc='/bilibili.app.interface.v1.Search/DefaultWords';
  const scene=await api.call('scenario.create',{projectId:project.id,name:'判定器自测 '+mode,rules:[{id:'default-word',host:mode==='missing-hit'?'never-hit.invalid':'grpc.biliapi.net',path:rpc,protocol:'grpc',body:{show:'MTest判定器',word:'MTest判定器',showFront:'1',enableRefresh:'0'}}]});
  const checks=[{id:'foreground',kind:'foreground',description:'App stays foreground',expected:'tv.danmaku.bili'}];
  if(mode==='wrong-field')checks.push({id:'deliberately-wrong',kind:'network_field',description:'故意不匹配的自测预期，必须失败',target:rpc,field:'/show',expected:'此值不在Mock中',ruleId:'default-word'});
  const session=await api.sessions.create(project,device,checks.map(c=>({...c,target:c.target??'',direction:'response',operator:'equals',field:c.field??'',phase:'final',sourceIds:[]})),undefined,{scenario:scene,configureDeviceProxy:true},true);
  let finished=false;
  try{
   await api.sessions.act(session.run.id,{type:'wait',milliseconds:3000});
   const result=await api.sessions.finish(session.run.id);finished=true;
   const expected=mode==='wrong-field'?'failed':'blocked';results.push({mode,runId:result.id,verdict:result.verdict,checks:result.results});console.log(JSON.stringify({mode,runId:result.id,verdict:result.verdict}));assert.equal(result.verdict,expected);
  }finally{if(!finished)await api.sessions.cancel(session.run.id).catch(()=>{});}
 }
 await writeFile('artifacts/verdict-acceptance.json',JSON.stringify(results,null,2));
}finally{await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
