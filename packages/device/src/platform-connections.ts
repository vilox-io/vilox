import {z} from 'zod';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {connectionBinding,savedDeviceConnections,saveDeviceConnection,forgetDeviceConnection,NetworkEndpoint,DeviceConnectionSchema,type DeviceConnection} from './device-connection.js';
import {coreDeviceCommand,coreDeviceIdentity,type CoreDeviceCommand} from './ios-coredevice.js';
import {usbmuxDevices,assertUsbmuxRoute} from './ios-usbmux.js';
import {hdcPath} from './harmony-transport.js';
import {wirelessOperation} from './wireless.js';
import {ActionRejectedError} from './errors.js';

export const PlatformConnectionInputSchema=z.object({operation:z.enum(['discover','pair','connect','forget']),platform:z.enum(['android','ios','harmony']).default('android'),deviceId:z.string().regex(/^[A-Za-z0-9_-]{1,128}$/).optional(),address:NetworkEndpoint.optional(),code:z.string().regex(/^\d{6}$/).optional(),transport:z.enum(['usb','network']).optional()}).strict();
const exec=promisify(execFile);
export interface PlatformConnectionPorts {adb?:string;hdc?:string;run?:(file:string,args:string[],timeoutMs:number)=>Promise<string>;apple?:CoreDeviceCommand;mux?:()=>Promise<any[]>}
export function harmonyUdid(text:string){const match=/^udid of current device is\s*:\s*\r?\n([a-fA-F0-9]{64})\s*$/i.exec(text.trim());if(!match)throw new ActionRejectedError('Harmony did not return the official bm get --udid identity; no device input dispatched');return match[1]!.toUpperCase();}
export function harmonyTargets(text:string){return text.trim().split(/\r?\n/).flatMap(line=>{const match=/^(\S+)\s+(USB|TCP)\s+(Connected|Offline)(?:\s+.*)?$/.exec(line.trim());return match?[{target:match[1]!,transport:match[2]!,state:match[3]!}]:[];});}
export async function verifyIosConnection(connection:DeviceConnection,ports:Pick<PlatformConnectionPorts,'apple'|'mux'>&{exclusive?:boolean}={}){
 connection=DeviceConnectionSchema.parse(connection);
 if(connection.platform!=='ios'||connection.deviceId!==connection.nativeIdentity.value)throw new ActionRejectedError('Apple connection identity differs');
 const identity=coreDeviceIdentity(await(ports.apple??coreDeviceCommand)(['device','info','details','--device',connection.deviceId],15000),connection.deviceId,connection.transport);
 const inventory=await(ports.mux??usbmuxDevices)(),route=assertUsbmuxRoute(inventory,connection.deviceId,connection.transport),exclusive=inventory.filter(value=>value?.Properties?.SerialNumber===connection.deviceId).length===1;
 if(ports.exclusive&&!exclusive)throw new ActionRejectedError('WebKit requires one exclusive selected usbmux route; remove the other transport before DOM input. No automatic fallback is allowed.');
 return{identity,route:{...route,exclusive}};
}
export async function platformConnectionOperation(raw:unknown,ports:PlatformConnectionPorts={}){
 const input=PlatformConnectionInputSchema.parse(raw),run=ports.run??(async(file,args,timeout)=>{const r=await exec(file,args,{timeout,maxBuffer:4*1024*1024});return r.stdout;}),apple=ports.apple??coreDeviceCommand;
 if(input.platform==='android'){const{platform:_platform,transport,...request}=input;if(transport==='usb')throw new ActionRejectedError('Select the Android USB device directly; wireless pairing uses the network transport');return wirelessOperation(ports.adb??'adb',request);}
 const saved=await savedDeviceConnections(input.platform);
 if(input.operation==='discover'){
  if(input.platform==='ios'){const inventory=await apple(['list','devices'],15000);return{platform:'ios',devices:inventory.result?.devices??[],saved,systemAuthorizationRequired:true,instructions:'在 Xcode 完成系统配对与网络连接。选择网络前确认 Apple 当前连接为网络；不会启动 Runner。'};}
  return{platform:'harmony',devices:harmonyTargets(await run(ports.hdc??await hdcPath(),['list','targets','-v'],10000)),saved,systemAuthorizationRequired:true,instructions:'首次通过已授权 USB 设备绑定系统 UDID；开启系统支持的网络调试后填写连接地址。普通连接不会执行 tmode、重启或 root。'};
 }
 if(!input.deviceId)throw new ActionRejectedError('Choose the exact stable device identity');
 const previous=saved.find(value=>value.deviceId===input.deviceId);
 if(input.operation==='forget'){
  if(!previous)throw new ActionRejectedError('No saved connection for this device');
  if(input.platform==='harmony'&&previous.transport==='network'){const file=ports.hdc??await hdcPath(),identity=harmonyUdid(await run(file,['-t',previous.target,'shell','bm','get','--udid'],5000));if(identity!==previous.nativeIdentity.value)throw new ActionRejectedError('Original Harmony peer identity differs; no disconnect dispatched');await run(file,['tconn',previous.target,'-remove'],10000);const inventory=harmonyTargets(await run(file,['list','targets','-v'],5000));if(inventory.some(value=>value.target===previous.target&&value.state==='Connected'))throw Error('Original Harmony connection removal unconfirmed; saved responsibility retained');}
  await forgetDeviceConnection(previous);return{deviceId:input.deviceId,platform:input.platform,forgotten:true,systemTrustRevoked:false};
 }
 if(input.operation==='pair'){
  if(input.platform!=='ios')throw new ActionRejectedError('Harmony trust is granted through its system developer authorization; no pairing-code or reboot operation is implied');
  await apple(['manage','pair','--device',input.deviceId],30000);const details=await apple(['device','info','details','--device',input.deviceId],15000),value=details.result,hardware=value?.hardwareProperties??value?.properties?.hardware,connection=value?.connectionProperties??value?.properties?.connection;
  if(hardware?.udid!==input.deviceId||connection?.pairingState!=='paired'&&!(connection?.state==='connected'&&connection?.authenticationType==='manualPairing'))throw Error('Apple pairing has no matching device confirmation; inspect before another pair');
  return{platform:'ios',deviceId:input.deviceId,paired:true,connected:false,instructions:'系统配对已确认。选择 USB 或网络连接并核验；配对不等于 Runner 就绪。'};
 }
 const transport=input.transport??'network';
 if(input.platform==='ios'){
  const connection=connectionBinding({deviceId:input.deviceId,platform:'ios',backend:'usbmux',transport,target:input.deviceId,nativeIdentity:{kind:'apple-udid',value:input.deviceId},aliases:[input.deviceId]});const proof=await verifyIosConnection(connection,{apple,mux:ports.mux});await saveDeviceConnection(connection);return{...connection,connection,connected:true,proof,runnerStarted:false};
 }
 const file=ports.hdc??await hdcPath(),inventory=harmonyTargets(await run(file,['list','targets','-v'],10000));
 let identity=previous?.nativeIdentity.value;
 if(!identity){if(!inventory.some(value=>value.target===input.deviceId&&value.transport==='USB'&&value.state==='Connected'))throw new ActionRejectedError('First Harmony enrollment needs the exact authorized USB device to anchor its stable ID; no input or tmode dispatched');identity=harmonyUdid(await run(file,['-t',input.deviceId,'shell','bm','get','--udid'],5000));}
 const target=transport==='usb'?input.deviceId:input.address;if(!target)throw new ActionRejectedError('Provide the exact Harmony TCP endpoint');
 if(transport==='network'&&!inventory.some(value=>value.target===target&&value.transport==='TCP'&&value.state==='Connected')){const ack=await run(file,['tconn',target],15000);if(!/\bConnect OK\b/.test(ack))throw Error('Harmony connection outcome unconfirmed; inspect its original endpoint before retrying');}
 const current=harmonyTargets(await run(file,['list','targets','-v'],5000));if(!current.some(value=>value.target===target&&value.transport===(transport==='usb'?'USB':'TCP')&&value.state==='Connected'))throw new ActionRejectedError('Selected Harmony transport is unavailable; no alternate transport was selected');
 if(harmonyUdid(await run(file,['-t',target,'shell','bm','get','--udid'],5000))!==identity)throw new ActionRejectedError('Harmony TCP hardware identity differs; no input dispatched or unrelated connection removed');
 const connection=connectionBinding({deviceId:input.deviceId,platform:'harmony',backend:'hdc',transport,target,nativeIdentity:{kind:'harmony-udid',value:identity},aliases:[input.deviceId]});await saveDeviceConnection(connection);return{...connection,connection,connected:true,nativePrepared:false};
}
