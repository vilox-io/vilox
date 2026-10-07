import {fileURLToPath} from 'node:url';
import {OwnedNativeProcess,type DeviceOwnership} from '@vela/device/integration';
import type {WorkerRequest} from './worker-client.js';
import type {ReporterWorkerRequest} from './report.js';

/** Process isolation prevents a test's native abort/exit from killing the device owner. */
export async function startCodeProcess(request:WorkerRequest|ReporterWorkerRequest,ownership?:DeviceOwnership,entry:'worker'|'reporter-worker'='worker'){
 const owned=await OwnedNativeProcess.start(process.execPath,[fileURLToPath(new URL(`./${entry}.js`,import.meta.url))],{stdio:['ignore','pipe','pipe','ipc'],serialization:'advanced',env:{...process.env,...(process.versions.electron?{ELECTRON_RUN_AS_NODE:'1'}:{})}},ownership,'code_worker_'+crypto.randomUUID().replaceAll('-',''));
 return{owned,child:owned.child,start:()=>owned.child.send!({type:'init',request})};
}
