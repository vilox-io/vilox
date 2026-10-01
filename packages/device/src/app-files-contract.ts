import {z} from 'zod';

const utf8=(value:string)=>new TextDecoder('utf-8',{fatal:true}).decode(new TextEncoder().encode(value))===value;
/** Syntax is deliberately narrower than a host pathname. Descriptor containment is enforced by the native engine. */
export const AppFilePath=z.string().min(1).refine(value=>utf8(value)&&new TextEncoder().encode(value).length<=4096&&!/[\\\0\r\n]/.test(value)&&
 (value==='.'||value.split('/').every(part=>!!part&&part!=='.'&&part!=='..')),'Expected a canonical relative App path');
const bounds={path:AppFilePath,timeoutMs:z.number().int().min(100).max(10000).default(5000)};
export const AppFileRequest=z.discriminatedUnion('operation',[
 z.object({...bounds,operation:z.literal('list'),maxBytes:z.number().int().min(1024).max(1048576).default(65536),maxEntries:z.number().int().min(1).max(1000).default(200)}).strict(),
 z.object({...bounds,path:AppFilePath.refine(value=>value!=='.','Read requires a file path'),operation:z.literal('read'),maxBytes:z.number().int().min(1).max(1048576).default(65536)}).strict(),
]);
export type AppFileOptions=z.infer<typeof AppFileRequest>;
const safeSize=z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER);
const common={protocol:z.literal(1),path:AppFilePath,atomic:z.literal(false),truncated:z.boolean()};
const entry=z.object({name:z.string().min(1).refine(value=>utf8(value)&&value!=='.'&&value!=='..'&&!/[\/\0]/.test(value)),
 path:z.string().min(1).refine(utf8),kind:z.enum(['file','directory','symlink','other']),size:safeSize,modifiedAt:z.iso.datetime()}).strict();
const list={...common,operation:z.literal('list'),entries:z.array(entry).max(1000),listingComplete:z.boolean()};
const read={...common,operation:z.literal('read'),data:z.string().max(1398104),bytes:safeSize.max(1048576),sha256:z.string().regex(/^[a-f0-9]{64}$/),observedSize:safeSize,changedDuringRead:z.boolean()};
export const NativeAppFileResult=z.discriminatedUnion('operation',[z.object(list).strict(),z.object(read).strict()]);
const identity={appId:z.string().min(1),deviceId:z.string().min(1),source:z.enum(['android-run-as','ios-simctl-container','harmony-debug-bundle']),
 scope:z.enum(['app-data','el2-base']),containerIdentity:z.string().regex(/^\d+:\d+:\d+$/),helperSha256:z.string().regex(/^[a-f0-9]{64}$/),
 startedAt:z.iso.datetime(),endedAt:z.iso.datetime(),warnings:z.array(z.string().min(1)).min(1).max(10)};
export const AppFileResult=z.discriminatedUnion('operation',[z.object({...identity,...list}).strict(),z.object({...identity,...read}).strict()]);
export type AppFileCapture=z.infer<typeof AppFileResult>;
export const AppFilePreparationOptions=z.object({timeoutMs:z.number().int().min(100).max(60000).default(15000)}).strict();
const preparation={protocol:z.literal(1),appId:z.string().min(1),deviceId:z.string().min(1),
 preparationId:z.string().regex(/^files_[a-f0-9]{32}$/),containerIdentity:identity.containerIdentity,helperSha256:identity.helperSha256,
 temporaryDirectory:AppFilePath,prepared:z.literal(true),warnings:z.array(z.string().min(1)).min(1).max(10)};
export const AppFilePreparation=z.discriminatedUnion('source',[
 z.object({...preparation,source:z.literal('android-run-as')}).strict(),
 z.object({...preparation,source:z.literal('harmony-debug-bundle'),temporaryScope:z.literal('device-staging')}).strict(),
]);
export const AppFileRelease=z.object({protocol:z.literal(1),appId:z.string().min(1),deviceId:z.string().min(1),source:z.enum(['android-run-as','harmony-debug-bundle']),
 preparationIds:z.array(z.string().regex(/^files_[a-f0-9]{32}$/)).max(100),released:z.literal(true)}).strict();
export type AppFilePrepared=z.infer<typeof AppFilePreparation>;
export type AppFileReleased=z.infer<typeof AppFileRelease>;
