#!/usr/bin/env node
import {requireOops} from '@vela/cli/oops';
import {fileURLToPath} from 'node:url';
import {parseExactJSON} from './exact-json.js';
import {doctor} from './diagnostics.js';
import { parseArgs } from 'node:util';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { spawn } from 'node:child_process';
import {setTimeout as sleep} from 'node:timers/promises';
import { Store } from './store.js';
import { Service } from './service.js';
import { devices, adbPath, runCommand } from './devices.js';
import { startServer } from './server.js';
import {assertServiceRuntime} from './runtime-identity.js';

const {values,positionals}=parseArgs({args:process.argv.slice(2),allowPositionals:true,options:{profile:{type:'string'},home:{type:'string'},port:{type:'string'},file:{type:'string'},device:{type:'string'},apk:{type:'string'},'no-network':{type:'boolean'},'allow-account-actions':{type:'boolean'},name:{type:'string'},'app-id':{type:'string'},'project-id':{type:'string'},'no-open':{type:'boolean'},help:{type:'boolean'}}});
process.env.VELA_DEVICE_ASSETS??=fileURLToPath(new URL('../bin/',import.meta.url));
const root=path.resolve(values.home??process.env.VELA_HOME??path.join(os.homedir(),'.vela'));
const command=positionals[0]??'help';
const print=(v:unknown)=>console.log(JSON.stringify(v,null,2));
async function workbenchConnection(store:Store){
  let endpoint:{url:string;token:string}|undefined;
  try{endpoint=await store.get('runtime','service');}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(endpoint){
    if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(endpoint.url))throw Error('Invalid local service address');
    let response:Response|undefined;
    try{response=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'}),signal:AbortSignal.timeout(3000)});}
    catch(error:any){if(error?.cause?.code!=='ECONNREFUSED')throw new Error('现有 Vela 服务状态无法确认，请先检查它再运行任务',{cause:error});}
    if(response){
      if(!response.ok)throw Error(`现有 Vela 服务拒绝连接 (${response.status})`);
      await assertServiceRuntime(await response.json());
    const call=async(method:string,input:any={})=>{
      const response=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method,input}),signal:AbortSignal.timeout(30000)});
      const data:any=await response.json();if(!response.ok)throw Error(data.error);return data;
    };
      return{call,close:async()=>{}};
    }
  }
  const app=await startServer(root);
  return{call:(method:string,input:any={})=>app.service.call(method,input),close:()=>app.close()};
}
async function awaitWork(call:(method:string,input:any)=>Promise<any>,workId:string,stopping:()=>boolean){
  let current=await call('work.get',{id:workId}),lastStage='';
  while(current.status==='running'){
    if(stopping()){current=await call('work.pause',{id:workId});break;}
    const stage=current.current?.stage??'running';if(stage!==lastStage){console.error(`Vela ${workId}: ${stage}`);lastStage=stage;}
    await sleep(1000);current=await call('work.get',{id:workId});
  }
  return current;
}
async function main(){
  if(command==='help'||values.help){console.log(`Vela — 移动自动化与验证\n\nvela ui [--home PATH] [--port 4210] [--no-open]\nvela inspect [--home PATH] [--port 4210] [--no-open]\nvela task \"验证目标\" [--project-id ID] [--file 用例.xmind] [--device SERIAL] [--apk APP.apk] [--no-network]\nvela work WORK_ID\nvela doctor\nvela devices\nvela init --name 项目 --app-id tv.danmaku.bili\nvela call OPERATION --file input.json\nvela report RUN_ID\nvela mcp [--profile generic|bilibili]\nvela device help\nvela test suite.json --devices SERIAL1,SERIAL2\n\n桌面用户直接打开 Vela.app。CLI 与桌面使用同一项目与证据格式。`);return;}
  await requireOops();
  if(command==='devices'){print(await devices());return;}
  if(command==='doctor'){print(await doctor());return;}
  if(command==='ui'||command==='inspect'){
    let responded=false;
    try{const info=JSON.parse(await readFile(path.join(root,'runtime/service.json'),'utf8'));if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(info.url))throw Error('Invalid service');const r=await fetch(info.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+info.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'}),signal:AbortSignal.timeout(1500)});responded=true;if(!r.ok)throw Error(`现有 Vela 服务拒绝连接 (${r.status})`);await assertServiceRuntime(await r.json());if(r.ok){const url=info.url+'/?view='+(command==='inspect'?'inspector':'work')+'#token='+info.token;if(!values['no-open']&&process.platform==='darwin')spawn('open',[url],{stdio:'ignore'}).unref();print({connected:true,url:info.url,sharedWorkspace:true});return;}}catch(error){if(responded)throw error;}
    const app=await startServer(root,Number(values.port??0));
    const launchUrl=command==='inspect'?`${app.url}/?view=inspector#token=${app.token}`:app.launchUrl;
    console.log(`Vela ${command==='inspect'?'实时检查器':'工作台'}: ${launchUrl}`);
    if(!values['no-open']&&process.platform==='darwin')spawn('open',[launchUrl],{stdio:'ignore'}).unref();
    let closing=false;const close=async()=>{if(closing)return;closing=true;await app.close();process.exit(0);};process.on('SIGINT',close);process.on('SIGTERM',close);return;
  }
  const store=new Store(root);await store.init();
  if(command==='mcp'){const {serveMcp}=await import('./mcp.js');await serveMcp(root,values.profile as 'generic'|'bilibili'|undefined);return;}
  if(command==='init'){
    const service=new Service(store);print(await service.call('project.save',{id:values['project-id'],name:values.name??'移动应用',appId:values['app-id'],platform:'android'}));return;
  }
  if(command==='report'){const id=positionals[1];if(!id)throw new Error('需要运行编号');print({run:await store.get('runs',id),events:await store.events(id)});return;}
  if(command==='task'||command==='work'){
    if(command==='work'&&!positionals[1])throw Error('需要工作编号');
    const connection=await workbenchConnection(store),{call}=connection;
    let stopping=false;const onSignal=()=>{stopping=true;};
    process.on('SIGINT',onSignal);process.on('SIGTERM',onSignal);
    try{
    if(command==='work'){print(await call('work.get',{id:positionals[1]}));return;}
    await call('bilibili.workspace',{});
    const workspace=await call('workspace.state',{}),project=workspace.projects.find((p:any)=>p.id===values['project-id'])??(!values['project-id']?workspace.projects.find((p:any)=>p.id==='bilibili-android')??workspace.projects[0]:undefined);
    if(!project)throw Error('请选择已配置的哔哩哔哩环境');
    if(project.platform!=='android'&&values.file?.toLowerCase().endsWith('.json'))throw Error('该平台当前仅支持界面验证；JSON Mock 数据尚不能注入');
    if(project.platform!=='android'&&values.apk)throw Error('当前仅 Android 支持从工作台安装 APK');
    const found=await call('devices',{}),deviceId=values.device??project.deviceId,device=found.find((d:any)=>d.id===deviceId&&d.status==='device');
    if(values.device&&!device)throw Error('指定设备未连接');
    const sourceIds:string[]=[],sampleIds:string[]=[];
    if(values.file){const file=path.resolve(values.file);if(file.endsWith('.json'))sampleIds.push((await call('sample.import',{projectId:project.id,name:path.basename(file),text:await readFile(file,'utf8')})).id);else sourceIds.push((await call('source.import',{path:file})).sourceId);}
    const build=values.apk?await call('app.build.import',{projectId:project.id,path:path.resolve(values.apk)}):undefined;
    const work=await call('work.create',{projectId:project.id,goal:positionals.slice(1).join(' '),device,sourceIds,sampleIds,buildId:build?.id,captureNetwork:project.platform==='android'&&!values['no-network'],allowAccountActions:values['allow-account-actions']===true,authorizeTaskTools:true});
    console.error(`Vela work ${work.id}`);
    const result=await awaitWork(call,work.id,()=>stopping);
    print(result);
    if(result.verdict==='failed')process.exitCode=1;else if(result.verdict!=='passed')process.exitCode=2;
    return;
    }finally{process.off('SIGINT',onSignal);process.off('SIGTERM',onSignal);await connection.close();}
  }
  if(command==='call'){
    const method=positionals[1];if(!method)throw new Error('需要操作名称');
    const input=values.file?parseExactJSON(await readFile(values.file,'utf8')):{};
    const endpoint=await store.get<{url:string;token:string}>('runtime','service');
    if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(endpoint.url))throw Error('Invalid local service address');
    const status=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info',input:{}}),signal:AbortSignal.timeout(3000)});
    if(!status.ok)throw Error(`现有 Vela 服务拒绝连接 (${status.status})`);
    await assertServiceRuntime(await status.json());
    const response=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});
    const data:any=await response.json();if(!response.ok)throw new Error(data.error);print(data);return;
  }
  throw new Error(`未知命令 ${command}`);
}
main().catch(e=>{console.error(e.message);process.exitCode=1;});
