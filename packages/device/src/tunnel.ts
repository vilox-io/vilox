import {randomUUID} from 'node:crypto';
import {z} from 'zod';
import type {Device} from './contracts.js';
import type {DeviceOwnership} from './native-process.js';
import {ActionRejectedError} from './errors.js';
import {hdc} from './harmony-transport.js';
import {processExited} from './lease.js';
import {DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';

type Bridge=(args:string[])=>Promise<string>;
export interface TunnelRecord {id:string;sessionId:string;deviceId:string;ownerPid:number;platform:'android'|'harmony';hostPort:number;devicePort:number;state:'prepared'|'attached'|'closed';connection?:DeviceConnection}
export function tunnelRoutes(text:string,platform:'android'|'harmony',deviceId:string){
 if(!text.trim()||text.trim()==='[Empty]')return[];
 return text.trim().split(/\r?\n/).flatMap(line=>{
  const match=platform==='android'?/^(\S+)\s+(\S+)\s+(\S+)\s*$/.exec(line):/^(\S+)\s+(\S+)\s+(\S+)\s+\[(Forward|Reverse)\]\s*$/.exec(line);
  if(!match)throw new ActionRejectedError('Port-forward inventory cannot be verified');
  if(platform==='harmony'&&(match[1]!==deviceId||match[4]!=='Reverse')||!match[2]!.startsWith('tcp:'))return[];
  const devicePort=Number(match[2]!.slice(4));if(!Number.isInteger(devicePort)||devicePort<1||devicePort>65535)throw new ActionRejectedError('Invalid device TCP route');
  const hostPort=match[3]!.startsWith('tcp:')?Number(match[3]!.slice(4)):-1;
  return[{devicePort,hostPort}];
 });
}

/** The device lease owns only a new reverse route; existing routes are never replaced. */
export class DeviceTunnel {
 private constructor(private record:TunnelRecord,private ownership:DeviceOwnership,private bridge:Bridge){}
 get address(){return `127.0.0.1:${this.record.devicePort}`;}
 private save(){return this.ownership.store.put('device-tunnels',this.record.id,this.record);}
 private async routes(){return tunnelRoutes(await this.bridge(this.record.platform==='android'?['reverse','--list']:['fport','ls']),this.record.platform,this.record.connection?.target??this.record.deviceId);}
 static async restoreAbandoned(device:Device,reference:string,ownership:DeviceOwnership,ownerPid:number,adb?:Bridge){
  if(device.platform==='ios'||!processExited(ownerPid))throw new ActionRejectedError('Tunnel recovery requires a confirmed departed device owner');
  const port=z.number().int().min(1024).max(65535),record=z.object({id:z.literal(reference),sessionId:z.literal(ownership.sessionId),deviceId:z.literal(device.id),ownerPid:z.literal(ownerPid),platform:z.literal(device.platform),hostPort:port,devicePort:port,connection:DeviceConnectionSchema.optional(),state:z.enum(['prepared','attached','closed'])}).strict().parse(await ownership.store.get('device-tunnels',reference));
  const bridge=device.platform==='android'?adb:(args:string[])=>hdc(device.id,args,10000,record.connection);if(!bridge)throw new ActionRejectedError('ADB recovery bridge is unavailable');
  await new DeviceTunnel(record,ownership,bridge).close();return true;
 }
 static async open(device:Device,hostPort:number,devicePort:number,ownership:DeviceOwnership|undefined,adb?:Bridge){
  if(!ownership?.retainResource||device.platform==='ios')throw new ActionRejectedError('Reverse routing requires an owned Android or Harmony device');
  if(![hostPort,devicePort].every(port=>Number.isInteger(port)&&port>=1024&&port<=65535))throw new ActionRejectedError('Invalid reverse port');
  const bridge=device.platform==='android'?adb:(args:string[])=>hdc(device.id,args,10000,device.connection);if(!bridge)throw new ActionRejectedError('ADB bridge unavailable');
  const record:TunnelRecord={id:'tunnel_'+randomUUID(),sessionId:ownership.sessionId,deviceId:device.id,ownerPid:process.pid,platform:device.platform,connection:device.connection,hostPort,devicePort,state:'prepared'},tunnel=new DeviceTunnel(record,ownership,bridge);
  if((await tunnel.routes()).some(route=>route.devicePort===devicePort))throw new ActionRejectedError('Device proxy port already has an owner');
  await tunnel.save();await ownership.retainResource('tunnel:'+record.id,()=>tunnel.close(),record.id);
  const response=await bridge(device.platform==='android'?['reverse','--no-rebind',`tcp:${devicePort}`,`tcp:${hostPort}`]:['rport',`tcp:${devicePort}`,`tcp:${hostPort}`]);
  if(device.platform==='harmony'&&!/Forwardport result:OK/.test(response))throw new Error('Reverse route startup was not acknowledged');
  if(!(await tunnel.routes()).some(route=>route.devicePort===devicePort&&route.hostPort===hostPort))throw new Error('Reverse route readback differs');
  record.state='attached';await tunnel.save();return tunnel;
 }
 async close(){
  if(this.record.state==='closed')return;
  const saved=await this.ownership.store.get<TunnelRecord>('device-tunnels',this.record.id);
  if(saved.sessionId!==this.record.sessionId||saved.deviceId!==this.record.deviceId||saved.hostPort!==this.record.hostPort||saved.devicePort!==this.record.devicePort)throw new Error('Reverse route ownership changed');
  const route=(await this.routes()).find(route=>route.devicePort===this.record.devicePort);
  if(route&&route.hostPort!==this.record.hostPort)throw new Error('Reverse route was replaced; replacement preserved');
  if(route)await this.bridge(this.record.platform==='android'?['reverse','--remove',`tcp:${this.record.devicePort}`]:['fport','rm',`tcp:${this.record.devicePort}`,`tcp:${this.record.hostPort}`]);
  if((await this.routes()).some(route=>route.devicePort===this.record.devicePort))throw new Error('Reverse route cleanup is unconfirmed');
  await this.ownership.store.put('device-tunnels',this.record.id,{...this.record,state:'closed'});this.record.state='closed';
 }
}
