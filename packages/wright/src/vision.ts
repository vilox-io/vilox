import {z} from 'zod';

/** Model names never choose a coordinate system implicitly. */
export const VisionAdapterSchema=z.object({
 family:z.enum(['generic','ui-tars','qwen-vl','gemini']),
 coordinates:z.enum(['normalized-1','normalized-1000','pixels']),
 order:z.enum(['xy','yx']).default('xy'),
 output:z.enum(['bounds-json','coordinates-json','ui-tars-text']),
 image:z.object({maxEdge:z.number().int().min(64).max(4096),padToMultiple:z.number().int().min(1).max(128).default(1)}).strict().optional(),
}).strict().superRefine((value,ctx)=>{
 if(value.output==='bounds-json'&&(value.coordinates!=='normalized-1'||value.order!=='xy'))ctx.addIssue({code:'custom',message:'Bounds JSON requires normalized xy coordinates'});
 if(value.output==='ui-tars-text'&&value.family!=='ui-tars')ctx.addIssue({code:'custom',message:'UI-TARS text is a declared UI-TARS adapter format'});
});
export type VisionAdapter=z.infer<typeof VisionAdapterSchema>;
