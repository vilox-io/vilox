#!/usr/bin/env node
import { parseArgs } from 'node:util';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { spawn } from 'node:child_process';
import { Store } from './store.js';
import { Service } from './service.js';
import { devices, adbPath, runCommand } from './devices.js';
import { startServer } from './server.js';

const {values,positionals}=parseArgs({allowPositionals:true,options:{home:{type:'string'},port:{type:'string'},file:{type:'string'},name:{type:'string'},'app-id':{type:'string'},'project-id':{type:'string'},'no-open':{type:'boolean'},help:{type:'boolean'}}});
const root=path.resolve(values.home??process.env.MTEST_HOME??path.join(os.homedir(),'.mtest'));
const command=positionals[0]??'help';
const print=(v:unknown)=>console.log(JSON.stringify(v,null,2));
async function main(){
  if(command==='help'||values.help){console.log(`MTest — AI 移动验证工作台\n\nmtest ui [--home PATH] [--port 4210] [--no-open]\nmtest doctor\nmtest devices\nmtest init --name 项目 --app-id tv.danmaku.bili\nmtest call OPERATION --file input.json\nmtest report RUN_ID\nmtest mcp\n\n桌面用户直接打开 MTest.app。CLI 与桌面使用同一项目与证据格式。`);return;}
  if(command==='devices'){print(await devices());return;}
  if(command==='doctor'){
    const checks:Record<string,unknown>={node:process.version,platform:process.platform,home:root,devices:await devices()};
    for(const [name,file,args] of [['adb',await adbPath(),['version']],['xcode','xcodebuild',['-version']],['hdc',process.env.MTEST_HDC_PATH??'hdc',['-v']]] as const){try{checks[name]=(await runCommand(file,[...args])).toString().trim();}catch(e:any){checks[name]={available:false,reason:e.message};}}
    print(checks);return;
  }
  if(command==='ui'){
    const app=await startServer(root,Number(values.port??0));console.log(`MTest 工作台: ${app.launchUrl}`);
    if(!values['no-open']&&process.platform==='darwin')spawn('open',[app.launchUrl],{stdio:'ignore'}).unref();
    let closing=false;const close=async()=>{if(closing)return;closing=true;await app.close();process.exit(0);};process.on('SIGINT',close);process.on('SIGTERM',close);return;
  }
  const store=new Store(root);await store.init();
  if(command==='mcp'){const {serveMcp}=await import('./mcp.js');await serveMcp(root);return;}
  if(command==='init'){
    const service=new Service(store);print(await service.call('project.save',{id:values['project-id'],name:values.name??'移动应用',appId:values['app-id'],platform:'android'}));return;
  }
  if(command==='report'){const id=positionals[1];if(!id)throw new Error('需要运行编号');print({run:await store.get('runs',id),events:await store.events(id)});return;}
  if(command==='call'){
    const method=positionals[1];if(!method)throw new Error('需要操作名称');
    const input=values.file?JSON.parse(await readFile(values.file,'utf8')):{};
    const endpoint=await store.get<{url:string;token:string}>('runtime','service');
    const response=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});
    const data:any=await response.json();if(!response.ok)throw new Error(data.error);print(data);return;
  }
  throw new Error(`未知命令 ${command}`);
}
main().catch(e=>{console.error(e.message);process.exitCode=1;});
