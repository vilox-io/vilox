#!/usr/bin/env node
import {parseExactJSON} from './exact-json.js';
import {doctor} from './diagnostics.js';
import { parseArgs } from 'node:util';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { spawn } from 'node:child_process';
import { Store } from './store.js';
import { Service } from './service.js';
import { devices, adbPath, runCommand } from './devices.js';
import { startServer } from './server.js';

const deviceMode=process.argv[2]==='device';
const {values,positionals}=parseArgs({args:deviceMode?['help']:process.argv.slice(2),allowPositionals:true,options:{home:{type:'string'},port:{type:'string'},file:{type:'string'},device:{type:'string'},apk:{type:'string'},'no-network':{type:'boolean'},'allow-account-actions':{type:'boolean'},name:{type:'string'},'app-id':{type:'string'},'project-id':{type:'string'},'no-open':{type:'boolean'},help:{type:'boolean'}}});
const root=path.resolve(values.home??process.env.MTEST_HOME??path.join(os.homedir(),'.mtest'));
const command=positionals[0]??'help';
const print=(v:unknown)=>console.log(JSON.stringify(v,null,2));
async function main(){
  if(deviceMode){const {deviceMain}=await import('./device-kit/device-cli.js');await deviceMain(process.argv.slice(3));return;}
  if(command==='help'||values.help){console.log(`MTest — AI 移动验证工作台\n\nmtest ui [--home PATH] [--port 4210] [--no-open]\nmtest inspect [--home PATH] [--port 4210] [--no-open]\nmtest test \"验证目标\" [--file 用例.xmind] [--device SERIAL] [--apk APP.apk]\nmtest work WORK_ID\nmtest doctor\nmtest devices\nmtest init --name 项目 --app-id tv.danmaku.bili\nmtest call OPERATION --file input.json\nmtest report RUN_ID\nmtest mcp\n\n桌面用户直接打开 MTest.app。CLI 与桌面使用同一项目与证据格式。`);return;}
  if(command==='devices'){print(await devices());return;}
  if(command==='doctor'){print(await doctor());return;}
  if(command==='ui'||command==='inspect'){
    try{const info=JSON.parse(await readFile(path.join(root,'runtime/service.json'),'utf8'));if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(info.url))throw Error('Invalid service');const r=await fetch(info.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+info.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'}),signal:AbortSignal.timeout(1500)});if(r.ok){const url=info.url+'/?view='+(command==='inspect'?'inspector':'work')+'#token='+info.token;if(!values['no-open']&&process.platform==='darwin')spawn('open',[url],{stdio:'ignore'}).unref();print({connected:true,url:info.url,sharedWorkspace:true});return;}}catch{}
    const app=await startServer(root,Number(values.port??0));
    const launchUrl=command==='inspect'?`${app.url}/?view=inspector#token=${app.token}`:app.launchUrl;
    console.log(`MTest ${command==='inspect'?'实时检查器':'工作台'}: ${launchUrl}`);
    if(!values['no-open']&&process.platform==='darwin')spawn('open',[launchUrl],{stdio:'ignore'}).unref();
    let closing=false;const close=async()=>{if(closing)return;closing=true;await app.close();process.exit(0);};process.on('SIGINT',close);process.on('SIGTERM',close);return;
  }
  const store=new Store(root);await store.init();
  if(command==='mcp'){const {serveMcp}=await import('./mcp.js');await serveMcp(root);return;}
  if(command==='init'){
    const service=new Service(store);print(await service.call('project.save',{id:values['project-id'],name:values.name??'移动应用',appId:values['app-id'],platform:'android'}));return;
  }
  if(command==='report'){const id=positionals[1];if(!id)throw new Error('需要运行编号');print({run:await store.get('runs',id),events:await store.events(id)});return;}
  if(command==='test'||command==='work'){
    const endpoint=await store.get<{url:string;token:string}>('runtime','service');
    const call=async(method:string,input:any)=>{const r=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});const data:any=await r.json();if(!r.ok)throw Error(data.error);return data;};
    if(command==='work'){if(!positionals[1])throw Error('需要工作编号');print(await call('work.get',{id:positionals[1]}));return;}
    const workspace=await call('workspace.state',{}),project=workspace.projects.find((p:any)=>p.id===values['project-id'])??(!values['project-id']?workspace.projects.find((p:any)=>p.id==='bilibili')??workspace.projects[0]:undefined);
    if(!project)throw Error('请选择已配置的哔哩哔哩环境');
    const found=await call('devices',{}),deviceId=values.device??project.deviceId,device=found.find((d:any)=>d.id===deviceId&&d.status==='device');
    if(values.device&&!device)throw Error('指定设备未连接');
    const sourceIds:string[]=[],sampleIds:string[]=[];
    if(values.file){const file=path.resolve(values.file);if(file.endsWith('.json'))sampleIds.push((await call('sample.import',{projectId:project.id,name:path.basename(file),text:await readFile(file,'utf8')})).id);else sourceIds.push((await call('source.import',{path:file})).sourceId);}
    const build=values.apk?await call('app.build.import',{projectId:project.id,path:path.resolve(values.apk)}):undefined;
    print(await call('work.create',{projectId:project.id,goal:positionals.slice(1).join(' '),device,sourceIds,sampleIds,buildId:build?.id,captureNetwork:!values['no-network'],allowAccountActions:values['allow-account-actions']===true,authorizeTaskTools:true}));return;
  }
  if(command==='call'){
    const method=positionals[1];if(!method)throw new Error('需要操作名称');
    const input=values.file?parseExactJSON(await readFile(values.file,'utf8')):{};
    const endpoint=await store.get<{url:string;token:string}>('runtime','service');
    const response=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});
    const data:any=await response.json();if(!response.ok)throw new Error(data.error);print(data);return;
  }
  throw new Error(`未知命令 ${command}`);
}
main().catch(e=>{console.error(e.message);process.exitCode=1;});
