import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {ActionRejectedError} from './errors.js';

export type CoreDeviceCommand=(args:string[],timeoutMs:number)=>Promise<{info:{outcome:string;commandType?:string};result?:any}>;
const exec=promisify(execFile);
/** JSON receipts from Apple's documented CLI, never output scraped as an ACK. */
export const coreDeviceCommand:CoreDeviceCommand=async(args,timeoutMs)=>{
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-coredevice-')),file=path.join(directory,'receipt.json');
 try{await exec('xcrun',['devicectl',...args,'--timeout',String(Math.ceil(timeoutMs/1000)),'--quiet','--json-output',file],{timeout:timeoutMs+1000,maxBuffer:4*1024*1024});const receipt=JSON.parse(await readFile(file,'utf8'));if(receipt.info?.outcome!=='success')throw Error('CoreDevice command has no success receipt');return receipt;}
 finally{await rm(directory,{recursive:true,force:true});}
};
export function coreDeviceIdentity(receipt:any,deviceId:string,transport:'usb'|'network'='usb'){
 if(receipt.info?.outcome!=='success')throw new ActionRejectedError('CoreDevice details did not complete');
 const value=receipt.result,hardware=value?.properties?.hardware??value?.hardwareProperties,state=value?.properties?.state??value?.deviceProperties,connection=value?.properties?.connection??value?.connectionProperties;
 const mode=state?.developerModeStatus,enabled=mode==='enabled'||mode?.enabled?.mode===1,paired=connection?.pairingState==='paired'||connection?.state==='connected'&&connection?.authenticationType==='manualPairing';
 const selected=transport==='usb'?connection?.transportType==='wired':['network','localNetwork'].includes(connection?.transportType);
 if(hardware?.udid!==deviceId||state?.bootState!=='booted'||!enabled||!paired||!selected||typeof value.identifier!=='string')throw new ActionRejectedError('The exact paired, '+(transport==='usb'?'wired':'network-connected')+', booted iPhone with Developer Mode is not ready');
 return{deviceId,coreDeviceId:value.identifier,bootState:state.bootState,developerMode:'enabled',transport:connection.transportType};
}
export async function physicalIosReadiness(deviceId:string,command:CoreDeviceCommand=coreDeviceCommand,transport:'usb'|'network'='usb'){
 const identity=coreDeviceIdentity(await command(['device','info','details','--device',deviceId],15000),deviceId,transport),lock=await command(['device','info','lockState','--device',deviceId],15000);
 if(lock.result?.deviceIdentifier!==identity.coreDeviceId||lock.result?.passcodeRequired!==false||lock.result?.unlockedSinceBoot!==true)throw new ActionRejectedError('iPhone requires current unlock and first unlock after boot; no Runner dispatched');
 return identity;
}
