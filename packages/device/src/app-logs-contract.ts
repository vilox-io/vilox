import {z} from 'zod';

export const AppLogCaptureId=z.string().regex(/^logs_[a-f0-9]{32}$/);
export const AppLogRequest=z.object({mode:z.enum(['recent','follow']).default('recent'),captureId:AppLogCaptureId.optional(),durationMs:z.number().int().min(1000).max(120000).optional(),seconds:z.number().int().min(1).max(120).default(10),timeoutMs:z.number().int().min(100).max(130000).default(5000),maxBytes:z.number().int().min(1024).max(262144).default(65536),maxEntries:z.number().int().min(1).max(1000).default(200)}).strict().superRefine((value,ctx)=>{
 if(value.mode==='follow'&&(!value.captureId||!value.durationMs||value.timeoutMs<value.durationMs+1000))ctx.addIssue({code:'custom',message:'Follow requires captureId, durationMs and a timeout at least 1000ms longer than its duration'});
 if(value.mode==='recent'&&(value.durationMs!==undefined||value.timeoutMs>10000))ctx.addIssue({code:'custom',message:'Recent logs have no follow duration and a maximum 10000ms timeout'});
});
export type AppLogOptions=z.infer<typeof AppLogRequest>;
export type AppLogCapture=z.infer<typeof AppLogResult>;

const nonnegative=z.number().int().nonnegative();
export const AppLogResult=z.object({
 appId:z.string().min(1),pid:z.number().int().positive(),source:z.enum(['android-logcat','ios-log-show','ios-log-stream','ios-coredevice-console','harmony-hilog']),mode:z.enum(['recent','follow']).optional(),captureId:AppLogCaptureId.optional(),durationMs:z.number().int().min(1000).max(120000).optional(),
 startedAt:z.iso.datetime(),endedAt:z.iso.datetime(),endReason:z.enum(['limit','source-exit','duration']),
 entries:z.array(z.object({timestamp:z.string().min(1),pid:z.number().int().positive(),text:z.string()}).strict()).max(1000),
 bytes:nonnegative.max(262144),sha256:z.string().regex(/^[a-f0-9]{64}$/),truncated:z.boolean(),
 unparsedLines:nonnegative,excludedLines:nonnegative,complete:z.literal(false),warnings:z.array(z.string()).min(1),
}).strict();
