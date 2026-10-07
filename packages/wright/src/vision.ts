import {z} from 'zod';

/** Model names never choose a coordinate system implicitly. */
export const VisionAdapterSchema=z.object({
 family:z.enum(['generic','ui-tars','qwen-vl','gemini']),
 coordinates:z.enum(['normalized-1','normalized-1000','pixels']),
 order:z.enum(['xy','yx']).default('xy'),
 output:z.enum(['bounds-json','coordinates-json','ui-tars-text']),
 request:z.object({jsonMode:z.boolean().optional(),temperature:z.number().min(0).max(2).optional(),qwen:z.object({thinking:z.object({enabled:z.boolean(),budgetTokens:z.number().int().positive().max(32768).optional()}).strict().optional(),highResolution:z.literal(true).optional()}).strict().optional()}).strict().optional(),
 image:z.object({maxEdge:z.number().int().min(64).max(4096),padToMultiple:z.number().int().min(1).max(128).default(1)}).strict().optional(),
}).strict().superRefine((value,ctx)=>{
 if(value.output==='bounds-json'&&(value.coordinates!=='normalized-1'||value.order!=='xy'))ctx.addIssue({code:'custom',message:'Bounds JSON requires normalized xy coordinates'});
 if(value.output==='ui-tars-text'&&value.family!=='ui-tars')ctx.addIssue({code:'custom',message:'UI-TARS text is a declared UI-TARS adapter format'});
 if(value.request?.qwen&&value.family!=='qwen-vl')ctx.addIssue({code:'custom',message:'Qwen request options require a declared Qwen adapter'});
 if(value.request?.qwen?.thinking&&value.request.qwen.highResolution)ctx.addIssue({code:'custom',message:'Qwen thinking and Qwen 2.5 high-resolution options belong to different model generations'});
 if(value.request?.qwen?.thinking?.budgetTokens&&!value.request.qwen.thinking.enabled)ctx.addIssue({code:'custom',message:'A Qwen thinking budget requires thinking to be enabled'});
});
export type VisionAdapter=z.infer<typeof VisionAdapterSchema>;
