import {startServer} from '../dist/server.js';import {Store} from '../dist/store.js';import {writeFile} from 'node:fs/promises';
const root=process.env.MTEST_HOME;if(!root)throw new Error('Set MTEST_HOME explicitly');
const serial=process.env.MTEST_DEVICE;if(!serial)throw new Error('Set MTEST_DEVICE explicitly');
const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null);
const app=await startServer(root),service=app.service;
const p=(await service.state()).projects.find(p=>p.appId==='tv.danmaku.bili');if(!p)throw new Error('Bilibili test project missing');
const device={id:serial,name:'Android acceptance device',platform:'android',kind:'physical',status:'device'};
async function waitTask(id){for(let i=0;i<120;i++){await new Promise(r=>setTimeout(r,5000));const t=await service.call('host.task',{taskId:id});if(i%6===0)console.log(JSON.stringify({taskId:id,status:t.status}));if(!['running','pending'].includes(t.status))return t;}service.host.cancel(id);throw new Error('Task acceptance deadline exceeded');}
try{
 let planned=process.env.MTEST_SUITE?{status:'completed',suiteIds:[process.env.MTEST_SUITE]}:null;
 if(!planned){
 const source=await service.call('source.import',{name:'产品自动化入口验收.txt',base64:Buffer.from('在已连接的安卓真机上验证哔哩哔哩。打开首页，点击首页顶部的搜索入口，检查搜索页显示“搜索发现”。随后返回首页，检查被测应用仍在前台。不要输入搜索词，不要点击广告、购买、登录或发送任何消息。本次只验证这条明确路径，不扩展其他用例。').toString('base64')});
 const task=await service.call('host.prepare',{projectId:p.id,kind:'plan',sourceId:source.sourceId,device,request:'将原文转换为一个有来源关联的固定验收用例。执行者已选定当前 Codex GPT，无需选择其他 worker。'});
 await service.call('host.start',{taskId:task.id,authorizeTaskTools:true});console.log(JSON.stringify({stage:'plan',taskId:task.id}));
 planned=await waitTask(task.id);console.log(JSON.stringify({stage:'plan_finished',status:planned.status,error:planned.error,suiteIds:planned.suiteIds}));
 }
 if(planned.status==='completed'){
  const runTask=await service.call('host.prepare',{projectId:p.id,kind:'run',suiteId:planned.suiteIds[0],device,request:'执行完整用例，保留真实证据。执行者已选定当前 Codex GPT。'});
  await service.call('host.start',{taskId:runTask.id,authorizeTaskTools:true});console.log(JSON.stringify({stage:'run',taskId:runTask.id}));
  const result=await waitTask(runTask.id);await writeFile('artifacts/host-acceptance.json',JSON.stringify({planned,result},null,2));
  console.log(JSON.stringify({stage:'run_finished',status:result.status,verdict:result.verdict,error:result.error,runIds:result.runIds}));
 }
}finally{await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
