import {z} from 'zod';
/** JSON-RPC 2.0 request/response profile over NDJSON, inspired by mobilecli/daemon/protocol.go. */
export const rpcVersion='2.0' as const;
export const rpcId=z.union([z.string().min(1).max(160),z.number().int().safe(),z.null()]);
export const RpcRequest=z.object({jsonrpc:z.literal(rpcVersion),id:rpcId,method:z.string().min(1),params:z.unknown().optional()}).strict();
export const RpcResponse=z.union([
 z.object({jsonrpc:z.literal(rpcVersion),id:rpcId,result:z.unknown()}).strict().refine(v=>Object.hasOwn(v,'result'),'Missing result'),
 z.object({jsonrpc:z.literal(rpcVersion),id:rpcId,error:z.object({code:z.number().int(),message:z.string(),data:z.object({code:z.string(),dispatched:z.boolean(),retryable:z.literal(false)}).strict().optional()}).strict()}).strict(),
]);
export class RpcError extends Error {
 constructor(readonly rpcCode:number,readonly code:string,message:string,readonly dispatched=false){super(message);}
}
export function rpcFailure(id:unknown,error:any){
 return{jsonrpc:rpcVersion,id:rpcId.safeParse(id).success?id:null,error:{code:error instanceof RpcError?error.rpcCode:-32000,message:error.message??String(error),data:{code:error.code??'DEVICE_ERROR',dispatched:error.dispatched===true,retryable:false}}};
}
export function rpcSuccess(id:unknown,result:unknown){return{jsonrpc:rpcVersion,id,result};}
