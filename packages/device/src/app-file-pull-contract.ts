import {z} from 'zod';
import {AppFilePath} from './app-files-contract.js';
import {AppFileMutationBinding} from './app-file-mutations.js';

export const AppFileTransferId=z.string().regex(/^transfer_[a-f0-9]{32}$/);
export const AppFileByteCount=z.string().regex(/^(0|[1-9]\d*)$/).max(19).refine(value=>/^(0|[1-9]\d*)$/.test(value)&&value.length<=19&&BigInt(value)<=9223372036854775807n,'Expected a canonical nonnegative int64 decimal');
export const AppFilePullRequest=z.object({transferId:AppFileTransferId,operation:z.literal('pull'),path:AppFilePath.refine(value=>value!=='.'),timeoutMs:z.number().int().min(100).max(600000)}).strict();
export type AppFilePullOptions=z.infer<typeof AppFilePullRequest>;
const identity=z.string().regex(/^\d+:\d+:\d+$/),hash=z.string().regex(/^[a-f0-9]{64}$/),remote={fileIdentity:identity,observedSize:AppFileByteCount};
export const NativeAppFilePullBegin=z.object({protocol:z.literal(1),operation:z.literal('pull'),path:AppFilePullRequest.shape.path,phase:z.literal('begin'),...remote,chunkBytes:z.literal(65536),atomic:z.literal(false)}).strict();
export const NativeAppFilePullEnd=z.object({protocol:z.literal(1),operation:z.literal('pull'),path:AppFilePullRequest.shape.path,phase:z.literal('end'),...remote,bytes:AppFileByteCount,sha256:hash,changedDuringRead:z.boolean(),atomic:z.literal(false),completed:z.literal(true),truncated:z.literal(false)}).strict();
export type NativeAppFilePullCompletion=z.infer<typeof NativeAppFilePullEnd>;
export const AppFilePullTransportCompletion=z.object({completion:NativeAppFilePullEnd,exitCode:z.literal(0),exitSignal:z.null()}).strict();
export type AppFilePullTransportCompletion=z.infer<typeof AppFilePullTransportCompletion>;
export const AppFilePullArtifact=z.object({id:AppFileTransferId,fileIdentity:identity,bytes:AppFileByteCount,sha256:hash}).strict();
const common={version:z.literal(1),request:AppFilePullRequest,requestHash:hash,binding:AppFileMutationBinding,startedAt:z.iso.datetime(),acknowledgedAt:z.iso.datetime().optional(),artifactRemovedAt:z.iso.datetime().optional()};
export const AppFilePullOutcome=z.discriminatedUnion('state',[
 z.object({...common,state:z.literal('intent')}).strict(),
 z.object({...common,state:z.literal('completed'),endedAt:z.iso.datetime(),result:NativeAppFilePullEnd,artifact:AppFilePullArtifact}).strict(),
 z.object({...common,state:z.literal('unknown'),endedAt:z.iso.datetime(),reason:z.string().min(1).max(2048)}).strict(),
]);
export type AppFilePullOutcome=z.infer<typeof AppFilePullOutcome>;
export const AppFilePullChunkRequest=z.object({transferId:AppFileTransferId,offset:AppFileByteCount,maxBytes:z.number().int().min(1).max(65536)}).strict();
export const AppFilePullChunk=z.object({id:AppFileTransferId,offset:AppFileByteCount,bytes:z.number().int().min(0).max(65536),nextOffset:AppFileByteCount,eof:z.boolean(),data:z.string().max(87384),sha256:hash}).strict();
export type AppFilePullChunk=z.infer<typeof AppFilePullChunk>;
