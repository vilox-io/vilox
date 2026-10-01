import {z} from 'zod';
import {AppFilePath} from './app-files-contract.js';
import {AppFileByteCount,AppFileTransferId} from './app-file-pull-contract.js';
import {AppFileMutationBinding} from './app-file-mutations.js';

export const AppFileSourceId=z.string().regex(/^source_[a-f0-9]{32}$/);
export const AppFileSourceSpec=z.object({sourceId:AppFileSourceId,name:z.string().min(1).max(255).refine(v=>!/[\x00\r\n/\\]/.test(v)),bytes:AppFileByteCount}).strict();
const sha=z.string().regex(/^[a-f0-9]{64}$/);
export const AppFileSourceChunk=z.object({sourceId:AppFileSourceId,offset:AppFileByteCount,data:z.string().min(1).max(87384),sha256:sha}).strict();
export const AppFileSourceStatus=z.discriminatedUnion('state',[
 z.object({...AppFileSourceSpec.shape,state:z.literal('receiving'),receivedBytes:AppFileByteCount}).strict(),
 z.object({...AppFileSourceSpec.shape,state:z.literal('sealed'),receivedBytes:AppFileByteCount,sha256:sha}).strict(),
 z.object({...AppFileSourceSpec.shape,state:z.literal('incomplete'),receivedBytes:AppFileByteCount}).strict(),
 z.object({...AppFileSourceSpec.shape,state:z.literal('removed'),receivedBytes:AppFileByteCount}).strict(),
]);
export type AppFileSourceStatus=z.infer<typeof AppFileSourceStatus>;
export const AppFilePushRequest=z.object({transferId:AppFileTransferId,operation:z.literal('push'),sourceId:AppFileSourceId,path:AppFilePath.refine(v=>v!=='.'),bytes:AppFileByteCount,sha256:sha,
 mode:z.enum(['create','replace']),publication:z.enum(['atomic','direct']),timeoutMs:z.number().int().min(100).max(600000)}).strict();
export type AppFilePushOptions=z.infer<typeof AppFilePushRequest>;
export const AppFilePushRefusalCode=z.enum(['INVALID_INVOCATION','INVALID_REQUEST','CONTAINER_UNAVAILABLE','CONTAINER_CHANGED','GATE_UNAVAILABLE','GATE_REVOKED','PROTECTION_UNAVAILABLE','PROTECTED_TOOL_PATH','PUSH_ADMISSION_REJECTED']);
const inode=z.string().regex(/^\d+:\d+:\d+$/);
export const AppFilePushResult=z.object({protocol:z.literal(1),operation:z.literal('push-stream'),transferId:z.string().regex(/^[a-f0-9]{32}$/),path:AppFilePushRequest.shape.path,phase:z.literal('end'),mode:AppFilePushRequest.shape.mode,publication:AppFilePushRequest.shape.publication,
 bytes:AppFileByteCount,sha256:sha,parentIdentity:inode,sourceIdentity:z.string().regex(/^(stdin|tcp):source_[a-f0-9]{32}$/),targetIdentity:inode,journalName:z.string().min(1),journalIdentity:inode,atomic:z.literal(false),namespaceAtomic:z.boolean(),syncConfirmed:z.literal(true),completed:z.literal(true)}).strict();
const base={version:z.literal(1),request:AppFilePushRequest,requestHash:sha,binding:AppFileMutationBinding,parentIdentity:inode,startedAt:z.iso.datetime(),acknowledgedAt:z.iso.datetime().optional(),artifactsRemovedAt:z.iso.datetime().optional()};
export const AppFilePushOutcome=z.discriminatedUnion('state',[
 z.object({...base,state:z.literal('intent')}).strict(),
 z.object({...base,state:z.literal('completed'),endedAt:z.iso.datetime(),result:AppFilePushResult}).strict(),
 z.object({...base,state:z.literal('rejected'),endedAt:z.iso.datetime(),nativeCode:AppFilePushRefusalCode}).strict(),
 z.object({...base,state:z.literal('unknown'),endedAt:z.iso.datetime(),reason:z.string().min(1).max(2048)}).strict(),
]);
export type AppFilePushOutcome=z.infer<typeof AppFilePushOutcome>;
