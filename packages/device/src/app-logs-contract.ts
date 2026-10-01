import {z} from 'zod';

export const AppLogRequest=z.object({seconds:z.number().int().min(1).max(120).default(10),timeoutMs:z.number().int().min(100).max(10000).default(5000),maxBytes:z.number().int().min(1024).max(262144).default(65536),maxEntries:z.number().int().min(1).max(1000).default(200)}).strict();
export type AppLogOptions=z.infer<typeof AppLogRequest>;
export type AppLogCapture=z.infer<typeof AppLogResult>;

const nonnegative=z.number().int().nonnegative();
export const AppLogResult=z.object({
 appId:z.string().min(1),pid:z.number().int().positive(),source:z.enum(['android-logcat','ios-log-show','harmony-hilog']),
 startedAt:z.iso.datetime(),endedAt:z.iso.datetime(),endReason:z.enum(['limit','source-exit']),
 entries:z.array(z.object({timestamp:z.string().min(1),pid:z.number().int().positive(),text:z.string()}).strict()).max(1000),
 bytes:nonnegative.max(262144),sha256:z.string().regex(/^[a-f0-9]{64}$/),truncated:z.boolean(),
 unparsedLines:nonnegative,excludedLines:nonnegative,complete:z.literal(false),warnings:z.array(z.string()).min(1),
}).strict();
