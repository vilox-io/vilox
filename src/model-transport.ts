import OpenAI from 'openai';
import type {ModelConfig} from '@vela/wright';

export interface ModelMessage {instructions:string;content:({type:'input_text';text:string}|{type:'input_image';image_url:string;detail:'high'})[];maxOutputTokens:number;format?:Record<string,unknown>}
export interface ModelCompletion {text:string;usage?:{inputTokens:number;outputTokens:number;cacheReadTokens?:number;cacheWriteTokens?:number}}

async function jsonRequest(url:string,headers:Record<string,string>,body:unknown,signal?:AbortSignal){
 const response=await fetch(url,{method:'POST',headers:{'Content-Type':'application/json',...headers},body:JSON.stringify(body),signal:signal?AbortSignal.any([signal,AbortSignal.timeout(120000)]):AbortSignal.timeout(120000)});
 // Provider error bodies may echo user data. Publish status, never credentials or payloads.
 if(!response.ok){await response.body?.cancel();throw new Error(`Model request failed (HTTP ${response.status})`);}
 const reader=response.body?.getReader();if(!reader)throw new Error('Model returned no response body');
 const chunks:Uint8Array[]=[];let size=0;
 try{for(;;){const part=await reader.read();if(part.done)break;size+=part.value.length;if(size>4*1024*1024){await reader.cancel();throw new Error('Model response exceeds 4 MiB');}chunks.push(part.value);}}
 finally{reader.releaseLock();}
 return JSON.parse(Buffer.concat(chunks).toString('utf8'));
}
const endpoint=(base:string|undefined,fallback:string,suffix:string)=>(base??fallback).replace(/\/$/,'')+suffix;
const image=(url:string)=>{const match=/^data:image\/(png|jpeg);base64,([A-Za-z0-9+/=]+)$/.exec(url);if(!match)throw new Error('Model image must be an inline PNG or JPEG');return{mimeType:`image/${match[1]}`,data:match[2]!};};
export function createModelTransport(config:ModelConfig,credential:()=>string|undefined){
 if(!['openai','anthropic','gemini'].includes(config.provider))throw new Error(`Unsupported Wright model provider: ${config.provider}`);
 if(config.provider!=='openai'&&config.reasoningEffort)throw new Error('reasoningEffort is an OpenAI Responses option; it is not translated to other provider thinking settings');
 return async(request:ModelMessage,signal?:AbortSignal):Promise<ModelCompletion>=>{
  const key=credential();if(!key)throw new Error(`Missing model credential: ${config.apiKeyEnv}`);
  if(config.provider==='openai'){
   const client=new OpenAI({apiKey:key,baseURL:config.baseUrl,maxRetries:0,timeout:120000});
   const format=request.format??{type:'json_object'};
   // JSON mode requires an explicit JSON request in input messages. Preserve
   // evidence blocks as data and keep this instruction outside their JSON text.
   const input=format.type==='json_object'?[{role:'developer' as const,content:'Return exactly one JSON object following the supplied schema.'},{role:'user' as const,content:request.content}]:[{role:'user' as const,content:request.content}];
   const result=await client.responses.create({model:config.model,store:false,max_output_tokens:request.maxOutputTokens,...(config.reasoningEffort?{reasoning:{effort:config.reasoningEffort as never}}:{}),instructions:request.instructions,input,text:{format:format as never}},{signal});
   if(result.status!=='completed'||!result.output_text)throw new Error(`Model response is incomplete: ${result.status}`);
   return{text:result.output_text,usage:result.usage?{inputTokens:result.usage.input_tokens,outputTokens:result.usage.output_tokens,cacheReadTokens:result.usage.input_tokens_details?.cached_tokens??0}:undefined};
  }
  if(config.provider==='anthropic'){
   const content=request.content.map(part=>{if(part.type==='input_text')return{type:'text',text:part.text};const encoded=image(part.image_url);return{type:'image',source:{type:'base64',media_type:encoded.mimeType,data:encoded.data}};});
   const result=await jsonRequest(endpoint(config.baseUrl,'https://api.anthropic.com/v1','/messages'),{'x-api-key':key,'anthropic-version':'2023-06-01'},{model:config.model,max_tokens:request.maxOutputTokens,system:request.instructions,messages:[{role:'user',content}]},signal);
   if(result.stop_reason!=='end_turn'||!Array.isArray(result.content)||result.content.some((part:any)=>!['text','thinking','redacted_thinking'].includes(part.type)))throw new Error('Anthropic response is incomplete or requested unsupported tools');
   const text=result.content.filter((part:any)=>part.type==='text').map((part:any)=>part.text).join('');if(!text)throw new Error('Anthropic returned no text');
   return{text,usage:result.usage?{inputTokens:result.usage.input_tokens,outputTokens:result.usage.output_tokens,cacheReadTokens:result.usage.cache_read_input_tokens,cacheWriteTokens:result.usage.cache_creation_input_tokens}:undefined};
  }
  const parts=request.content.map(part=>{if(part.type==='input_text')return{text:part.text};const encoded=image(part.image_url);return{inlineData:{mimeType:encoded.mimeType,data:encoded.data}};});
  const result=await jsonRequest(endpoint(config.baseUrl,'https://generativelanguage.googleapis.com/v1beta',`/models/${encodeURIComponent(config.model)}:generateContent`),{'x-goog-api-key':key},{systemInstruction:{parts:[{text:request.instructions}]},contents:[{role:'user',parts}],generationConfig:{maxOutputTokens:request.maxOutputTokens,responseMimeType:'application/json',candidateCount:1}},signal);
  if(result.candidates?.length!==1||result.candidates[0].finishReason!=='STOP'||!Array.isArray(result.candidates[0].content?.parts))throw new Error('Gemini response is blocked or incomplete');
  const responseParts=result.candidates[0].content.parts;if(responseParts.some((part:any)=>part.functionCall||part.inlineData))throw new Error('Gemini returned unsupported output');
  const text=responseParts.filter((part:any)=>!part.thought&&typeof part.text==='string').map((part:any)=>part.text).join('');if(!text)throw new Error('Gemini returned no text');
  return{text,usage:result.usageMetadata?{inputTokens:result.usageMetadata.promptTokenCount??0,outputTokens:(result.usageMetadata.candidatesTokenCount??0)+(result.usageMetadata.thoughtsTokenCount??0),cacheReadTokens:result.usageMetadata.cachedContentTokenCount??0}:undefined};
 };
}
