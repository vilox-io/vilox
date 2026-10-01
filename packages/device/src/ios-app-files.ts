import {lstat} from 'node:fs/promises';
import {randomUUID} from 'node:crypto';
import path from 'node:path';
import type {Device} from './contracts.js';
import {ActionRejectedError} from './errors.js';
import {AppFileRequest,AppFileBudget,AppFileProcessOwner,parseAppFileFrames,validateAppFileCapture,verifiedAppFileAsset,type AppFileOptions} from './app-files.js';

export async function iosAppFileRoot(device:Device,appId:string,budget:AppFileBudget,owner:AppFileProcessOwner){
 if(device.platform!=='ios'||device.kind!=='simulator'||process.platform!=='darwin'||process.arch!=='arm64')throw new ActionRejectedError('当前 iOS App 文件通道仅支持 Apple Silicon 主机上的明确模拟器');
 if(!/^[a-f0-9-]{36}$/i.test(device.id)||!/^\w[\w.-]*$/.test(appId))throw new ActionRejectedError('iOS 设备或 App 身份无效');
   const output=await budget.read((timeout,signal)=>owner.capture('xcrun',['simctl','get_app_container',device.id,appId,'data'],timeout,16384,signal),3000);
   if(output.code!==0||output.signal)throw new ActionRejectedError('simctl 无法读取所选 App 的数据容器');
   let container:string;try{container=new TextDecoder('utf-8',{fatal:true}).decode(output.raw).trim();}catch{throw new ActionRejectedError('simctl 数据容器不是有效 UTF-8');}
   if(!path.isAbsolute(container)||/[\0\r\n]/.test(container)||!container.includes('/Devices/'+device.id+'/data/Containers/Data/Application/'))throw new ActionRejectedError('simctl 未返回所选 App 的明确数据容器');
   const info=await budget.read(()=>lstat(container,{bigint:true}));
   if(!info.isDirectory()||info.isSymbolicLink())throw new ActionRejectedError('App 数据容器不是明确的普通目录');
   return{container,identity:info.uid+':'+info.dev+':'+info.ino};
}

/** Private adapter: root comes only from simctl for the explicitly selected App. No public host-path input. */
export async function iosAppFiles(device:Device,appId:string,input:AppFileOptions,owner:AppFileProcessOwner,signal?:AbortSignal){
 const options=AppFileRequest.parse(input);
 if(device.platform!=='ios'||device.kind!=='simulator'||process.platform!=='darwin'||process.arch!=='arm64')throw new ActionRejectedError('当前 iOS App 文件通道仅支持 Apple Silicon 主机上的明确模拟器');
 if(!/^[a-f0-9-]{36}$/i.test(device.id)||!/^\w[\w.-]*$/.test(appId))throw new ActionRejectedError('iOS 设备或 App 身份无效');
 const budget=new AppFileBudget(options.timeoutMs,signal),startedAt=new Date().toISOString();
 try{
  const root=()=>iosAppFileRoot(device,appId,budget,owner);
  const before=await root(),asset=await verifiedAppFileAsset('darwin-arm64',budget);
  const token='files_'+randomUUID().replaceAll('-',''),captured=await budget.read((timeout,signal)=>owner.capture(asset.file,[
   '--root',before.container,'--owner',token,'--request-b64',Buffer.from(JSON.stringify({...options,timeoutMs:Math.max(100,Math.min(10000,timeout))})).toString('base64'),'--root-id',before.identity,
  ],timeout,Math.max(4096,Math.ceil(options.maxBytes*4/3)+16384),signal));
  const frames=parseAppFileFrames(captured.raw,token,process.getuid!(),options);
  if(captured.code!==0||captured.signal||frames.pid!==captured.pid)throw new ActionRejectedError('App 文件工具未正常退出或 PID 不一致');
  const after=await root();
  if(before.container!==after.container||before.identity!==after.identity)throw new ActionRejectedError('文件读取期间 App 数据容器已更换');
  budget.check();
  return validateAppFileCapture({...frames.result,appId,deviceId:device.id,source:'ios-simctl-container',scope:'app-data',containerIdentity:before.identity,helperSha256:asset.sha256,
   startedAt,endedAt:new Date().toISOString(),warnings:['文件与目录观察不是原子快照；枚举结束不能证明并发场景下文件不存在。',
    '只覆盖当前 App 数据容器；changedDuringRead:false 不能证明读取期间没有任何并发修改。']},appId,device.id,device.platform,options);
 }finally{budget.close();}
}
