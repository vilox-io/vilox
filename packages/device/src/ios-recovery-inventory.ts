import {createHash} from 'node:crypto';
import {iosWdaClosureConfirmed} from './ios-wda.js';
import {processExited} from './lease.js';
import type {DeviceLeaseStore} from './allocator.js';
import {ActionRejectedError} from './errors.js';

export function wdaRecordHash(record:unknown){const canonical=(value:any):any=>Array.isArray(value)?value.map(canonical):value&&typeof value==='object'?Object.fromEntries(Object.keys(value).sort().map(key=>[key,canonical(value[key])])):value;return createHash('sha256').update(JSON.stringify(canonical(record))).digest('hex');}
/** Legacy closed journals can lack remote cleanup proof after their old lease
 * was released. Keep them discoverable and block new Runner admission. */
export async function pendingWdaRecovery(store:DeviceLeaseStore,deviceId?:string){
 if(!store.list)throw new ActionRejectedError('WDA recovery inventory is unavailable in this ownership store; no Runner admitted');
 const records=await store.list<any>('native-drivers');
 const pending:Array<{id:string;deviceId:string;ownerPid:number;kind?:'physical'|'simulator';recordHash:string;canRecover:boolean;reason:string}>=[];
 for(const record of records){
  if(record.kind!=='wda'||deviceId&&record.deviceId!==deviceId)continue;
  if(!/^session_[a-f0-9]{16}$/.test(record.id)||typeof record.deviceId!=='string'||!Number.isSafeInteger(record.ownerPid)||record.ownerPid<=0)throw Error('Native WDA journal identity is invalid');
  let session:any;try{session=await store.get<any>('device-sessions',record.id);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(!session||session.id!==record.id||session.device?.id!==record.deviceId||session.device.platform!=='ios'||session.ownerPid!==record.ownerPid||!['physical','simulator'].includes(session.device.kind)){
   pending.push({id:record.id,deviceId:record.deviceId,ownerPid:record.ownerPid,recordHash:wdaRecordHash(record),canRecover:false,reason:'Native WDA journal has no matching device session; recovery identity is incomplete'});continue;
  }
  const kind=session.device.kind as 'physical'|'simulator';
  if(iosWdaClosureConfirmed(record,kind))continue;
  const exited=processExited(record.ownerPid);if(record.state!=='closed'&&!exited)continue;
  const recordHash=wdaRecordHash(record);let receipt:any;
  try{receipt=await store.get<any>('native-recovery-receipts',record.id);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(receipt?.id===record.id&&receipt.deviceId===record.deviceId&&receipt.ownerPid===record.ownerPid&&receipt.recordHash===recordHash&&receipt.hostCleanupConfirmed===true&&receipt.closedRecord?.id===record.id&&receipt.closedRecord.deviceId===record.deviceId&&receipt.closedRecord.ownerPid===record.ownerPid&&iosWdaClosureConfirmed(receipt.closedRecord,kind))continue;
  pending.push({id:record.id,deviceId:record.deviceId,ownerPid:record.ownerPid,kind,recordHash,canRecover:exited,reason:'Native Runner cleanup is unconfirmed; a closed journal or missing lease is not a stop receipt'});
 }
 return pending;
}
