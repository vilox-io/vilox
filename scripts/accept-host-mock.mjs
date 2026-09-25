import {startServer} from '../dist/server.js';
import {Store} from '../dist/store.js';
import {writeFile,mkdir} from 'node:fs/promises';
import assert from 'node:assert/strict';
const root=process.env.MTEST_HOME,serial=process.env.MTEST_DEVICE;
if(!root||!serial)throw new Error('Set MTEST_HOME and MTEST_DEVICE explicitly');
const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null);
const app=await startServer(root),service=app.service;
const device={id:serial,name:'Android acceptance device',platform:'android',kind:'physical',status:'device'};
async function execute(input){const t=await service.call('host.prepare',input);await service.call('host.start',{taskId:t.id,authorizeTaskTools:true});console.log(JSON.stringify({kind:t.kind,taskId:t.id}));for(let i=0;i<180;i++){await new Promise(r=>setTimeout(r,5000));const result=await service.call('host.task',{taskId:t.id});if(i%6===0)console.log(JSON.stringify({taskId:t.id,status:result.status}));if(!['pending','running'].includes(result.status))return result;}service.host.cancel(t.id);throw new Error('Acceptance deadline');}
try{
 const base=(await service.state()).projects.find(p=>p.appId==='tv.danmaku.bili');assert.ok(base);const project=await service.call('project.save',{...base,id:'bilibili-mock-acceptance',name:'哔哩哔哩 Mock 联合验收',schemaPath:base.schemaPath||store.file('schemas','bapi_8e00b0c413134f8e.json')});
 const words=['MTest场景甲','MTest场景乙'];
 const text=words.map((word,i)=>`用例${i+1}：默认搜索词${word}。本轮独立 Mock 将 grpc.biliapi.net 的 /bilibili.app.interface.v1.Search/DefaultWords 响应 show 和 word 设置为 ${word}，showFront 为字符串 1，enableRefresh 为字符串 0。开启临时代理和全程抓包，重新启动哔哩哔哩（不清理数据），点击首页顶部搜索入口。检查界面出现 ${word}；检查该接口真实返回的 /show 字段等于 ${word}；检查 default-word 规则实际命中。结束时哔哩哔哩仍在前台。禁止提交搜索、购买、登录、点击广告或发送消息。`).join('\n');
 const source=await service.call('source.import',{name:'自然语言与独立Mock联合验收.txt',base64:Buffer.from(text).toString('base64')});
 const planned=await execute({projectId:project.id,kind:'plan',sourceId:source.sourceId,device,request:'严格生成两条独立用例，对应甲和乙。采用 ui_text、network_field、mock_hit、foreground 确定性检查。既有离线协议和证书已经就绪，运行服务负责代理与冷启动。不要将执行步骤变成阻塞前提。'});
 assert.equal(planned.status,'completed',planned.error||planned.summary);
 const suite=await store.get('suites',planned.suiteIds[0]);assert.equal(suite.cases.length,2);
 const rules=[{id:'default-word',host:'grpc.biliapi.net',path:'/bilibili.app.interface.v1.Search/DefaultWords',protocol:'grpc',body:{show:words[0],word:words[0],showFront:'1',enableRefresh:'0'}}];
 const scenes=[];
 for(const word of words){const cases=suite.cases.filter(c=>c.checks.some(ch=>ch.kind==='network_field'&&ch.field==='/show'&&ch.expected===word));assert.equal(cases.length,1,'Each fixture must have an explicit frozen expectation');const scene=await service.call('scenario.create',{projectId:project.id,name:word,rules,caseIds:[cases[0].id],changes:word===words[0]?[]:[{ruleId:'default-word',patches:[{op:'replace',path:'/show',value:word},{op:'replace',path:'/word',value:word}]}]});scenes.push(scene);}
 const result=await execute({projectId:project.id,kind:'run',suiteId:suite.id,device,scenarioIds:scenes.map(s=>s.id),coldStart:true,captureNetwork:true,configureDeviceProxy:true,request:'逐份执行所有选中场景及绑定用例。禁止修改预期。每份场景独立启动会话、抓包、操作、验收并结束；整理全程接口证据。'});
 await mkdir('artifacts',{recursive:true});await writeFile('artifacts/host-mock-acceptance.json',JSON.stringify({planned,scenarioIds:scenes.map(s=>s.id),result},null,2));
 console.log(JSON.stringify({status:result.status,verdict:result.verdict,runIds:result.runIds,error:result.error}));assert.equal(result.status,'completed');assert.equal(result.verdict,'passed');
}finally{await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
