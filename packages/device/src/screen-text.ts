import {z} from 'zod';
const identity=z.string().min(1).max(256);
const hash=z.string().regex(/^[a-f0-9]{64}$/);
export const ScreenTextConfigSchema=z.object({provider:z.literal('apple-vision'),languages:z.array(z.string().min(1).max(64)).min(1).max(16).refine(values=>new Set(values).size===values.length),recognitionLevel:z.enum(['accurate','fast']),revision:z.number().int().positive(),languageCorrection:z.boolean(),minimumTextHeight:z.number().finite().min(0).max(1)}).strict();
export type ScreenTextConfig=z.infer<typeof ScreenTextConfigSchema>;
export const ScreenTextCaptureSchema=z.object({deviceId:identity,appId:identity,observationId:identity,captureStartedAt:z.string().datetime(),captureEndedAt:z.string().datetime(),imageSource:z.literal('device-screen'),logicalGeometry:z.object({width:z.number().finite().positive().max(16384),height:z.number().finite().positive().max(16384)}).strict(),rotation:z.union([z.literal(0),z.literal(90),z.literal(180),z.literal(270)])}).strict().refine(value=>Date.parse(value.captureEndedAt)>=Date.parse(value.captureStartedAt));
export type ScreenTextCapture=z.infer<typeof ScreenTextCaptureSchema>;
export interface ScreenTextLine {id:string;text:string;confidence:number;geometry:'full'|'clipped-to-image';readonlyOnly:boolean;rawBounds:{x:number;y:number;width:number;height:number};bounds:{x:number;y:number;width:number;height:number}}
export interface ScreenTextIssue {code:string;stage:'input'|'asset'|'host'|'recognition'|'cleanup';nextAction:string}
export interface ScreenTextResult {protocolVersion:1;resultId:string;scope:'screen_text';source:'apple-vision';status:'completed'|'unavailable'|'failed';imageHash:string;configHash:string;config:ScreenTextConfig;capture:ScreenTextCapture;pixelWidth:number;pixelHeight:number;helperSha256?:string;assetsDigest?:string;host:{platform:string;arch:string;release:string};engine?:{revision:number;hostVersion:string;computeDevice?:'cpu'};lines:ScreenTextLine[];truncated:false;timings:{totalMs:number;validationMs:number;assetsMs:number;recognitionMs:number;cleanupMs:number};issue?:ScreenTextIssue;limitations:string[]}
export interface ScreenTextRequest {png:Buffer;config:ScreenTextConfig;capture:ScreenTextCapture;deadline:number;signal?:AbortSignal}
export interface ScreenTextProvider {recognize(request:ScreenTextRequest):Promise<ScreenTextResult>}
export const screenTextHashSchema=hash;
