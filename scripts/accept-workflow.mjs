import {startServer} from '../dist/server.js';
import {Store} from '../dist/store.js';
import {mkdir,writeFile} from 'node:fs/promises';
import assert from 'node:assert/strict';
const root=process.env.MTEST_HOME,serial=process.env.MTEST_DEVICE;
if(!root||!serial)throw new Error('Set MTEST_HOME and MTEST_DEVICE explicitly');
const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null);
const app=await startServer(root);
try{
 const project=(await app.service.state()).projects.find(p=>p.id==='bilibili-mock-acceptance');assert.ok(project?.schemaPath);
 const request='重新启动哔哩哔哩，不清理数据，点击首页顶部搜索入口。检查搜索页显示 MTest场景甲；检查实际 DefaultWords 响应 /show 等于 MTest场景甲；检查 default-word Mock 规则真实命中。结束时哔哩哔哩仍在前台。不要提交搜索、登录、购买、点击广告或发送消息。已有离线协议和已安装的独立代理证书，只验证这一条明确路径。';
 const source=process.env.MTEST_SOURCE?{sourceId:process.env.MTEST_SOURCE}:await app.service.call('source.import',{name:'一键JSON与case验收.txt',base64:Buffer.from(request).toString('base64')});
 const parsed=await app.service.call('mock.parse',{text:JSON.stringify({id:'default-word',host:'grpc.biliapi.net',path:'/bilibili.app.interface.v1.Search/DefaultWords',protocol:'grpc',body:{show:'MTest场景甲',word:'MTest场景甲',showFront:'1',enableRefresh:'0'}})});
 const workflow=await app.service.call('workflow.start',{projectId:project.id,sourceId:source.sourceId,suiteId:process.env.MTEST_SUITE,request,device:{id:serial,name:'Android acceptance device',platform:'android',kind:'physical',status:'device'},rules:parsed.rules,authorizeTaskTools:true});
 console.log(JSON.stringify({workflowId:workflow.id}));
 const timer=setInterval(async()=>{const w=await app.service.call('workflow.get',{workflowId:workflow.id});console.log(JSON.stringify({stage:w.stage,status:w.status,activeTaskId:w.activeTaskId}));},30000);
 try{await app.service.workflows.wait(workflow.id);}finally{clearInterval(timer);}
 const result=await app.service.call('workflow.get',{workflowId:workflow.id});
 await mkdir('artifacts',{recursive:true});await writeFile('artifacts/workflow-acceptance.json',JSON.stringify(result,null,2));
 console.log(JSON.stringify({status:result.status,verdict:result.verdict,runIds:result.runIds,summary:result.status==='blocked'?result.summary:undefined}));
 assert.equal(result.status,'completed');assert.equal(result.verdict,'passed');
}finally{await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
