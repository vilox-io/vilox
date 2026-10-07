import OpenAI from 'openai';
import type {ModelConfig,VisionAdapter} from '@vela/wright';

export interface ModelMessage {instructions:string;content:({type:'input_text';text:string}|{type:'input_image';image_url:string;detail:'high'})[];maxOutputTokens:number;format?:Record<string,unknown>;visionRequest?:VisionAdapter['request']}
export interface ModelCompletion {text:string;usage?:{inputTokens:number;outputTokens:number;cacheReadTokens?:number;cacheWriteTokens?:number}}

// Pull a short, non-sensitive error message out of a provider error body.
// Anthropic/Gemini/OpenAI all document stable envelopes; parse those by shape
// and otherwise discard the body so echoed user payloads never surface.
function parseErrorEnvelope(bytes:Uint8Array):{code?:string;message?:string}{
 try{
  const parsed=JSON.parse(Buffer.from(bytes).toString('utf8'));
  const err=parsed?.error;
  if(err&&typeof err==='object'){
   const code=typeof err.type==='string'?err.type:typeof err.code==='string'?err.code:undefined;
   const message=typeof err.message==='string'&&err.message.length<=256?err.message:undefined;
   return{code,message};
  }
 }catch{/* opaque body; swallow */}
 return{};
}
function transportCause(status:number,retryAfter:string|null,envelope:{code?:string;message?:string}):string{
 const parts=[`HTTP ${status}`];
 if(envelope.code)parts.push(envelope.code);
 if(envelope.message)parts.push(envelope.message);
 if(retryAfter)parts.push(`retry-after=${retryAfter}`);
 return parts.join(' | ');
}
async function jsonRequest(url:string,headers:Record<string,string>,body:unknown,signal?:AbortSignal){
 let response:Response;
 try{
  response=await fetch(url,{method:'POST',headers:{'Content-Type':'application/json',...headers},body:JSON.stringify(body),signal:signal?AbortSignal.any([signal,AbortSignal.timeout(120000)]):AbortSignal.timeout(120000)});
 }catch(error){
  if(signal?.aborted)throw signal.reason;
  const cause=error instanceof Error?error.message:String(error);
  // Preserve network-level cause: DNS, TLS, aborted stream read differently from a provider rejection.
  throw new Error(`Model network transport failed: ${cause}`);
 }
 if(!response.ok){
  const retryAfter=response.headers.get('retry-after');
  // Capture a small bounded body for the envelope; opaque bodies stay discarded.
  let payload:Uint8Array|undefined;
  try{
   const reader=response.body?.getReader();
   if(reader){
    const chunks:Uint8Array[]=[];let size=0;
    for(;;){const part=await reader.read();if(part.done)break;size+=part.value.length;if(size>16*1024){await reader.cancel();break;}chunks.push(part.value);}
    reader.releaseLock();
    if(chunks.length)payload=Buffer.concat(chunks);
   }
  }catch{await response.body?.cancel().catch(()=>{});}
  throw new Error(`Model request failed (${transportCause(response.status,retryAfter,payload?parseErrorEnvelope(payload):{})})`);
 }
 const reader=response.body?.getReader();if(!reader)throw new Error('Model returned no response body');
 const chunks:Uint8Array[]=[];let size=0;
 try{for(;;){const part=await reader.read();if(part.done)break;size+=part.value.length;if(size>4*1024*1024){await reader.cancel();throw new Error('Model response exceeds 4 MiB');}chunks.push(part.value);}}
 finally{reader.releaseLock();}
 return JSON.parse(Buffer.concat(chunks).toString('utf8'));
}
const endpoint=(base:string|undefined,fallback:string,suffix:string)=>(base??fallback).replace(/\/$/,'')+suffix;
const image=(url:string)=>{const match=/^data:image\/(png|jpeg);base64,([A-Za-z0-9+/=]+)$/.exec(url);if(!match)throw new Error('Model image must be an inline PNG or JPEG');return{mimeType:`image/${match[1]}`,data:match[2]!};};
async function sdkRequest<T>(operation:()=>Promise<T>,signal?:AbortSignal){
 try{return await operation();}
 catch(error){
  if(signal?.aborted)throw signal.reason;
  if(error instanceof OpenAI.APIError){
   const status=error.status;
   // The SDK already parses the OpenAI error envelope; keep its code+message.
   const envelope={code:(error as{code?:unknown}).code?String((error as{code?:unknown}).code):undefined,message:typeof error.message==='string'&&error.message.length<=256?error.message:undefined};
   const retryAfter=(error.headers as Record<string,string>|undefined)?.['retry-after']??null;
   if(status)throw new Error(`Model request failed (${transportCause(status,retryAfter,envelope)})`);
  }
  const cause=error instanceof Error?error.message:String(error);
  throw new Error(`Model transport failed: ${cause}`);
 }
}
export function createModelTransport(config:ModelConfig,credential:()=>string|undefined){
 if(!['openai','openai-chat','anthropic','gemini'].includes(config.provider))throw new Error(`Unsupported Wright model provider: ${config.provider}`);
 if(config.provider!=='openai'&&config.reasoningEffort)throw new Error('reasoningEffort is an OpenAI Responses option; it is not translated to other provider thinking settings');
 return async(request:ModelMessage,signal?:AbortSignal):Promise<ModelCompletion>=>{
  const format=request.format??{type:'json_object'},generation=request.visionRequest;
  if(generation?.qwen&&config.provider!=='openai-chat')throw new Error('Qwen request options require the declared openai-chat transport');
  const key=credential();if(!key)throw new Error(`Missing model credential: ${config.apiKeyEnv}`);
  if(config.provider==='openai-chat'){
   const client=new OpenAI({apiKey:key,baseURL:config.baseUrl,maxRetries:0,timeout:120000});
   const qwen=generation?.qwen,options={...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),...(qwen?.thinking?{enable_thinking:qwen.thinking.enabled,...(qwen.thinking.budgetTokens?{thinking_budget:qwen.thinking.budgetTokens}:{})}:{}),...(qwen?.highResolution?{vl_high_resolution_images:true}:{})};
   const content=request.content.map(part=>part.type==='input_text'?{type:'text' as const,text:part.text}:{type:'image_url' as const,image_url:{url:part.image_url}});
   const responseFormat=format.type==='json_schema'?{type:'json_schema',json_schema:{name:format.name,schema:format.schema,strict:format.strict}}:format;
   const result=await sdkRequest(()=>client.chat.completions.create({model:config.model,max_tokens:request.maxOutputTokens,stream:false,messages:[{role:'system',content:request.instructions},{role:'user',content}],...(format.type==='text'?{}:{response_format:responseFormat as never}),...options},{signal}),signal);
   if(result.choices.length!==1||result.choices[0]!.finish_reason!=='stop'||result.choices[0]!.message.tool_calls?.length||result.choices[0]!.message.refusal||!result.choices[0]!.message.content)throw new Error('Chat model response is blocked, incomplete or requested unsupported tools');
   return{text:result.choices[0]!.message.content,usage:result.usage?{inputTokens:result.usage.prompt_tokens,outputTokens:result.usage.completion_tokens,cacheReadTokens:result.usage.prompt_tokens_details?.cached_tokens}:undefined};
  }
  if(config.provider==='openai'){
   const client=new OpenAI({apiKey:key,baseURL:config.baseUrl,maxRetries:0,timeout:120000});
   // JSON mode requires an explicit JSON request in input messages. Preserve
   // evidence blocks as data and keep this instruction outside their JSON text.
   const input=format.type==='json_object'?[{role:'developer' as const,content:'Return exactly one JSON object following the supplied schema.'},{role:'user' as const,content:request.content}]:[{role:'user' as const,content:request.content}];
   const result=await sdkRequest(()=>client.responses.create({model:config.model,store:false,max_output_tokens:request.maxOutputTokens,...(config.reasoningEffort?{reasoning:{effort:config.reasoningEffort as never}}:{}),...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),instructions:request.instructions,input,text:{format:format as never}},{signal}),signal);
   if(result.status!=='completed'||!result.output_text)throw new Error(`Model response is incomplete: ${result.status}`);
   return{text:result.output_text,usage:result.usage?{inputTokens:result.usage.input_tokens,outputTokens:result.usage.output_tokens,cacheReadTokens:result.usage.input_tokens_details?.cached_tokens??0}:undefined};
  }
  if(config.provider==='anthropic'){
   const content=request.content.map(part=>{if(part.type==='input_text')return{type:'text',text:part.text};const encoded=image(part.image_url);return{type:'image',source:{type:'base64',media_type:encoded.mimeType,data:encoded.data}};});
   const result=await jsonRequest(endpoint(config.baseUrl,'https://api.anthropic.com/v1','/messages'),{'x-api-key':key,'anthropic-version':'2023-06-01'},{model:config.model,max_tokens:request.maxOutputTokens,...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),system:request.instructions,messages:[{role:'user',content}]},signal);
   if(result.stop_reason!=='end_turn'||!Array.isArray(result.content)||result.content.some((part:any)=>!['text','thinking','redacted_thinking'].includes(part.type)))throw new Error('Anthropic response is incomplete or requested unsupported tools');
   const text=result.content.filter((part:any)=>part.type==='text').map((part:any)=>part.text).join('');if(!text)throw new Error('Anthropic returned no text');
   return{text,usage:result.usage?{inputTokens:result.usage.input_tokens,outputTokens:result.usage.output_tokens,cacheReadTokens:result.usage.cache_read_input_tokens,cacheWriteTokens:result.usage.cache_creation_input_tokens}:undefined};
  }
  const parts=request.content.map(part=>{if(part.type==='input_text')return{text:part.text};const encoded=image(part.image_url);return{inlineData:{mimeType:encoded.mimeType,data:encoded.data}};});
  const result=await jsonRequest(endpoint(config.baseUrl,'https://generativelanguage.googleapis.com/v1beta',`/models/${encodeURIComponent(config.model)}:generateContent`),{'x-goog-api-key':key},{systemInstruction:{parts:[{text:request.instructions}]},contents:[{role:'user',parts}],generationConfig:{maxOutputTokens:request.maxOutputTokens,...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),responseMimeType:format.type==='text'?'text/plain':'application/json',candidateCount:1}},signal);
  if(result.candidates?.length!==1||result.candidates[0].finishReason!=='STOP'||!Array.isArray(result.candidates[0].content?.parts))throw new Error('Gemini response is blocked or incomplete');
  const responseParts=result.candidates[0].content.parts;if(responseParts.some((part:any)=>part.functionCall||part.inlineData))throw new Error('Gemini returned unsupported output');
  const text=responseParts.filter((part:any)=>!part.thought&&typeof part.text==='string').map((part:any)=>part.text).join('');if(!text)throw new Error('Gemini returned no text');
  return{text,usage:result.usageMetadata?{inputTokens:result.usageMetadata.promptTokenCount??0,outputTokens:(result.usageMetadata.candidatesTokenCount??0)+(result.usageMetadata.thoughtsTokenCount??0),cacheReadTokens:result.usageMetadata.cachedContentTokenCount??0}:undefined};
 };
}
