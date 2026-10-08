import {z} from 'zod';

/** Model names never choose coordinates, generation options or a serving dialect. */
export const VisionAdapterSchema=z.object({
 family:z.enum(['generic','ui-tars','qwen-vl','qwen3','doubao-seed','gemini']),
 coordinates:z.enum(['normalized-1','normalized-1000','pixels']),
 order:z.enum(['xy','yx']).default('xy'),
 output:z.enum(['bounds-json','coordinates-json','native-json','ui-tars-text']),
 request:z.object({
  jsonMode:z.boolean().optional(),temperature:z.number().min(0).max(2).optional(),
  qwen:z.object({
   thinking:z.object({enabled:z.boolean(),budgetTokens:z.number().int().positive().max(32768).optional()}).strict().optional(),
   highResolution:z.literal(true).optional(),
   parameterLocation:z.enum(['top-level','chat-template']).optional(),
   reasoningEffort:z.enum(['low','medium','xhigh']).optional(),
   preserveThinking:z.boolean().optional(),
  }).strict().optional(),
  doubao:z.object({thinking:z.object({enabled:z.boolean()}).strict().optional(),reasoningEffort:z.enum(['low','medium','high']).optional()}).strict().optional(),
 }).strict().optional(),
 image:z.object({maxEdge:z.number().int().min(64).max(4096),padToMultiple:z.number().int().min(1).max(128).default(1)}).strict().optional(),
}).strict().superRefine((value,ctx)=>{
 const issue=(message:string)=>ctx.addIssue({code:'custom',message});
 if(value.output==='bounds-json'&&(value.coordinates!=='normalized-1'||value.order!=='xy'))issue('Bounds JSON requires normalized xy coordinates');
 if(value.output==='ui-tars-text'&&value.family!=='ui-tars')issue('UI-TARS text is a declared UI-TARS adapter format');
 if(value.output==='native-json'&&!['qwen3','doubao-seed'].includes(value.family))issue('Native JSON requires an explicitly declared Qwen3 or Doubao Seed adapter');
 if(value.output==='native-json'&&(value.coordinates!=='normalized-1000'||value.order!=='xy'))issue('Qwen3 and Doubao native coordinates require normalized-1000 xy');
 const qwen=value.request?.qwen,doubao=value.request?.doubao;
 if(qwen&&!['qwen-vl','qwen3'].includes(value.family))issue('Qwen request options require a declared Qwen adapter');
 if(qwen?.highResolution&&(value.family!=='qwen-vl'||qwen.thinking||qwen.parameterLocation||qwen.reasoningEffort||qwen.preserveThinking!==undefined))issue('Qwen 2.5 high-resolution options cannot be combined with newer generation options');
 if(qwen?.thinking?.budgetTokens&&!qwen.thinking.enabled)issue('A Qwen thinking budget requires thinking to be enabled');
 if(qwen?.thinking?.budgetTokens&&qwen.reasoningEffort)issue('Select the supported Qwen thinking budget or reasoning effort, not both');
 if(qwen?.parameterLocation==='chat-template'&&qwen.thinking?.budgetTokens)issue('Qwen thinking_budget is a top-level hosted API option');
 if(qwen&&(qwen.reasoningEffort||qwen.preserveThinking!==undefined)){
  if(value.family!=='qwen3')issue('Qwen reasoning effort and preserved thinking require an explicitly selected Qwen3 protocol');
  if(!qwen.parameterLocation)issue('Select the Qwen parameter location explicitly for reasoning effort or preserved thinking');
  if(qwen.reasoningEffort&&qwen.thinking?.enabled===false)issue('Qwen reasoning effort requires thinking not to be explicitly disabled');
 }
 if(doubao&&value.family!=='doubao-seed')issue('Doubao request options require a declared Doubao Seed adapter');
 if(doubao?.reasoningEffort&&doubao.thinking?.enabled!==true)issue('Doubao reasoning effort requires thinking to be explicitly enabled');
});
export type VisionAdapter=z.infer<typeof VisionAdapterSchema>;
