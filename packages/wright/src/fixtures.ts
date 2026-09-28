import {test as base} from '@playwright/test';
import {readFile} from 'node:fs/promises';
import {DeviceClient,connectDeviceRuntime} from '@vela/device/client';
import {DeviceSessionClient} from '@vela/device';
import type {DeviceSessionInfo} from '@vela/device/protocol';
import {RegressionSuite} from './contract.js';
import {createPage} from './page.js';
export type WorkerConfiguration={root:string;deviceIds:string[];suiteFile:string;agentMode?:string;strategy?:{module:string;exportName:string}};
export function workerConfiguration():WorkerConfiguration{
 const value=JSON.parse(process.env.VELA_REGRESSION_CONFIG??'null');
 if(!value||typeof value.root!=='string'||typeof value.suiteFile!=='string'||!Array.isArray(value.deviceIds)||!value.deviceIds.length||value.deviceIds.some((id:unknown)=>typeof id!=='string')||new Set(value.deviceIds).size!==value.deviceIds.length)throw Error('Missing or invalid explicit regression configuration');
 return value;
}
export const test=base.extend<{device:DeviceSessionClient;screen:ReturnType<typeof createPage>},{ownedSession:DeviceSessionClient}>({
 ownedSession:[async({},use,workerInfo)=>{
  const cfg=workerConfiguration(),suite=RegressionSuite.parse(JSON.parse(await readFile(cfg.suiteFile,'utf8'))),deviceId=cfg.deviceIds[workerInfo.parallelIndex];
  if(!deviceId)throw Error('Worker has no assigned device');
  let client:DeviceClient|undefined,session:DeviceSessionClient|undefined;
  try{
   client=await connectDeviceRuntime(cfg.root);
   const devices=await client.call<Array<{id:string;platform:string;status:string}>>('list');
   if(!devices.some(d=>d.id===deviceId&&d.platform===suite.platform&&d.status==='device'))throw Error('Assigned device does not match the suite platform or is unavailable');
   const info=await client.call<DeviceSessionInfo>('open',{deviceId,appId:suite.appId,owner:`regression:${suite.id}:worker:${workerInfo.parallelIndex}`,launch:'reuse'});
   session=new DeviceSessionClient(client,info);await use(session);
  }finally{try{if(session)await session.close();}finally{client?.close();}}
 },{scope:'worker',timeout:60000}],
 device:async({ownedSession},use,testInfo)=>{
  try{await use(ownedSession);}
  finally{
   if(testInfo.status==='timedOut'||testInfo.status==='interrupted')await ownedSession.cancel().catch(()=>{});
   await testInfo.attach('device-receipts',{body:JSON.stringify(await ownedSession.history()),contentType:'application/json'});
  }
 },
 screen:async({device},use)=>{await use(createPage(device));},
});
