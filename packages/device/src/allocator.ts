import {z} from 'zod';
import type {Device} from './contracts.js';
import type {DeviceOwnership} from './native-process.js';
import type {Driver} from './driver.js';

export const DeviceCriteriaSchema=z.object({id:z.string().min(1).optional(),platform:z.enum(['android','ios','harmony']).optional(),kind:z.enum(['physical','simulator']).optional(),name:z.string().min(1).optional(),osVersion:z.string().min(1).optional()}).strict();
export type DeviceCriteria=z.infer<typeof DeviceCriteriaSchema>;
export interface DeviceLeaseStore {file(...parts:string[]):string;put(kind:string,key:string,value:unknown,immutable?:boolean):Promise<void>;get<T>(kind:string,key:string):Promise<T>;list?<T>(kind:string):Promise<T[]>}
export interface DeviceAllocator {readonly acquisitionScope?:'lease-only';list():Promise<Device[]>;open(device:Device,ownership?:DeviceOwnership):Driver;acquire(store:DeviceLeaseStore,deviceId:string,sessionId?:string,signal?:AbortSignal):Promise<()=>Promise<void>>}
export function matchDevice(device:Device,criteria:DeviceCriteria){return(!criteria.id||device.id===criteria.id)&&(!criteria.platform||device.platform===criteria.platform)&&(!criteria.kind||device.kind===criteria.kind)&&(!criteria.name||device.name.includes(criteria.name))&&(!criteria.osVersion||device.osVersion===criteria.osVersion);}
