import {z} from 'zod';import {readFile} from 'node:fs/promises';import {fileURLToPath} from 'node:url';
import {runCommand} from '@vela/device/integration';import {Store,bytesHash} from './store.js';import type {Project} from './contracts.js';
export async function protocolQuery(store:Store,project:Project,input:any){
 const v=z.object({symbol:z.string().regex(/^[A-Za-z0-9_./]*$/).max(300).default(''),query:z.string().max(120).default(''),offset:z.number().int().min(0).default(0),limit:z.number().int().min(1).max(100).default(40)}).parse(input);
 if(!project.schemaPath)throw Error('当前环境尚未关联 PB 描述文件');
 const bytes=await readFile(project.schemaPath);if(bytes.length>128*1024*1024)throw Error('描述文件过大');
 const binary=process.env.VELA_NETWORK_BINARY??fileURLToPath(new URL('../bin/vela-network',import.meta.url));
 const result=JSON.parse((await runCommand(binary,['--describe-schema',project.schemaPath,'--symbol',v.symbol,'--filter',v.query,'--offset',String(v.offset),'--limit',String(v.limit)],30000)).toString());
 return{...result,projectId:project.id,schemaFileHash:bytesHash(bytes),source:'configured-local-protocol',phoneActions:false};
}
