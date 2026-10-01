import {z} from 'zod';
import {DeviceSchema} from './contracts.js';

// Pool size is not a concurrency policy. Scheduling still respects case resources.
export const RegressionDevicesSchema=z.array(DeviceSchema).min(1).superRefine((devices,ctx)=>{
 const seen=new Set<string>();
 devices.forEach((device,index)=>{
  if(seen.has(device.id))ctx.addIssue({code:'custom',path:[index,'id'],message:'不能重复分配同一台设备'});
  seen.add(device.id);
 });
});
