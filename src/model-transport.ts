import OpenAI from 'openai';
import {EnvHttpProxyAgent,type Dispatcher} from 'undici';
import type {ModelConfig,VisionAdapter} from '@vilox/wright';
import {ModelBudgetLedger,type ModelUsage} from './model-budget.js';
import {macSystemProxyEnv} from './network.js';

export interface ModelMessage {instructions:string;content:({type:'input_text';text:string}|{type:'input_image';image_url:string;detail:'high'})[];maxOutputTokens:number;format?:Record<string,unknown>;visionRequest?:VisionAdapter['request']}
export interface ModelTelemetry extends ModelUsage {budget:ReturnType<ModelBudgetLedger['snapshot']>;unsettledReservation?:ReturnType<ModelBudgetLedger['unsettled']>}
export interface ModelCompletion {text:string;usage:ModelTelemetry}
const failures=new WeakMap<object,ModelTelemetry>();
const proxyAgents=new Map<string,EnvHttpProxyAgent>();
export const modelFailureUsage=(error:unknown)=>error&&typeof error==='object'?failures.get(error):undefined;
export function resolveModelProxySettings(system:NodeJS.ProcessEnv,environment:NodeJS.ProcessEnv=process.env){
 const httpProxy=environment.HTTP_PROXY??environment.http_proxy??system.HTTP_PROXY;
 const httpsProxy=environment.HTTPS_PROXY??environment.https_proxy??system.HTTPS_PROXY;
 if(!httpProxy&&!httpsProxy)return;
 const noProxy=environment.NO_PROXY??environment.no_proxy??system.NO_PROXY??'localhost,127.0.0.1,::1';
 return{httpProxy,httpsProxy,noProxy};
}
async function modelDispatcher():Promise<Dispatcher|undefined>{
 const settings=resolveModelProxySettings(await macSystemProxyEnv());if(!settings)return;
 const {httpProxy,httpsProxy,noProxy}=settings;
 // Proxy credentials remain only in memory and never enter model events or reports.
 const identity=JSON.stringify({httpProxy,httpsProxy,noProxy});let agent=proxyAgents.get(identity);
 if(!agent){agent=new EnvHttpProxyAgent({...(httpProxy?{httpProxy}:{}),...(httpsProxy?{httpsProxy}:{}),noProxy});proxyAgents.set(identity,agent);}
 return agent;
}
function metered(raw:{inputTokens?:unknown;outputTokens?:unknown;cacheReadTokens?:unknown;cacheWriteTokens?:unknown}|undefined):ModelUsage{
 const usage:Record<string,number>={};
 for(const key of ['inputTokens','outputTokens','cacheReadTokens','cacheWriteTokens'] as const){const value=raw?.[key];if(value!==undefined&&value!==null){
  if(typeof value!=='number'||!Number.isSafeInteger(value)||value<0)throw new ModelTransportError({kind:'protocol'});
  usage[key]=value;
 }}
 const complete=usage.inputTokens!==undefined&&usage.outputTokens!==undefined;
 return{...usage,usageStatus:complete?'known':'unavailable',usageComplete:complete};
}

// Only documented diagnostic identifiers cross the provider boundary. Error
// messages, SDK messages and opaque network causes can echo prompts or keys.
const providerCodes=new Set(['invalid_request_error','authentication_error','permission_error','not_found_error','request_too_large','rate_limit_error','api_error','overloaded_error','invalid_api_key','insufficient_quota','rate_limit_exceeded','model_not_found','context_length_exceeded','invalid_value','INVALID_ARGUMENT','UNAUTHENTICATED','PERMISSION_DENIED','RESOURCE_EXHAUSTED','NOT_FOUND','UNAVAILABLE','INTERNAL','DEADLINE_EXCEEDED']);
const networkCodes=new Set(['ECONNREFUSED','ECONNRESET','ENOTFOUND','EAI_AGAIN','ETIMEDOUT','EPIPE','ENETUNREACH','EHOSTUNREACH','CERT_HAS_EXPIRED','DEPTH_ZERO_SELF_SIGNED_CERT','UNABLE_TO_VERIFY_LEAF_SIGNATURE','ERR_TLS_CERT_ALTNAME_INVALID']);
const providerCode=(value:unknown)=>typeof value==='string'&&providerCodes.has(value)?value:undefined;
function parseErrorEnvelope(bytes:Uint8Array):{code?:string}{
 try{const err=JSON.parse(Buffer.from(bytes).toString('utf8'))?.error;return{code:providerCode(err?.type)??providerCode(err?.code)??providerCode(err?.status)};}catch{return{};}
}
function retryAfter(value:string|null){
 if(!value||value.length>64)return undefined;
 if(/^\d{1,9}$/.test(value))return value;
 if(/^(Mon|Tue|Wed|Thu|Fri|Sat|Sun), \d{2} [A-Z][a-z]{2} \d{4} \d{2}:\d{2}:\d{2} GMT$/.test(value)&&Number.isFinite(Date.parse(value)))return value;
 return undefined;
}
export class ModelTransportError extends Error{
 readonly code='MODEL_TRANSPORT_FAILED';
 constructor(readonly diagnostic:{kind:'http'|'network'|'protocol';status?:number;providerCode?:string;retryAfter?:string;networkCode?:string}){
  super(diagnostic.kind==='http'?`Model request failed (HTTP ${diagnostic.status}${diagnostic.providerCode?' | '+diagnostic.providerCode:''}${diagnostic.retryAfter?' | retry-after='+diagnostic.retryAfter:''})`:diagnostic.kind==='protocol'?'Model returned an invalid or oversized JSON response':`Model network transport failed${diagnostic.networkCode?' ('+diagnostic.networkCode+')':''}`);
 }
}
function networkFailure(error:unknown){
 let cause=error as {code?:unknown;name?:unknown;cause?:unknown}|undefined,code:string|undefined;
 for(let depth=0;cause&&depth<4;depth++){
  if(typeof cause.code==='string'&&networkCodes.has(cause.code)){code=cause.code;break;}
  if(cause.name==='TimeoutError'){code='TIMEOUT';break;}
  cause=cause.cause&&typeof cause.cause==='object'?cause.cause as typeof cause:undefined;
 }
 return new ModelTransportError({kind:'network',...(code?{networkCode:code}:{})});
}
async function jsonRequest(url:string,headers:Record<string,string>,body:unknown,signal?:AbortSignal){
 let response:Response;
 try{
  const dispatcher=await modelDispatcher();
  response=await fetch(url,{method:'POST',headers:{'Content-Type':'application/json',...headers},body:JSON.stringify(body),signal:signal?AbortSignal.any([signal,AbortSignal.timeout(120000)]):AbortSignal.timeout(120000),...(dispatcher?{dispatcher}:{})} as RequestInit&{dispatcher?:Dispatcher});
 }catch(error){
  if(signal?.aborted)throw signal.reason;
  throw networkFailure(error);
 }
 if(!response.ok){
  const retry=retryAfter(response.headers.get('retry-after'));
  // Capture a small bounded body for the envelope; opaque bodies stay discarded.
  let payload:Uint8Array|undefined;
  const reader=response.body?.getReader();
  try{
   if(reader){
    const chunks:Uint8Array[]=[];let size=0,oversized=false;
    for(;;){const part=await reader.read();if(part.done)break;size+=part.value.length;if(size>16*1024){oversized=true;await reader.cancel();break;}chunks.push(part.value);}
    if(!oversized&&chunks.length)payload=Buffer.concat(chunks);
   }
  }catch{await reader?.cancel().catch(()=>{});}
  finally{reader?.releaseLock();}
  if(signal?.aborted)throw signal.reason;
  throw new ModelTransportError({kind:'http',status:response.status,...(retry?{retryAfter:retry}:{}),...(payload?{providerCode:parseErrorEnvelope(payload).code}:{})});
 }
 const reader=response.body?.getReader();if(!reader)throw new ModelTransportError({kind:'protocol',status:response.status});
 const chunks:Uint8Array[]=[];let size=0;
 try{for(;;){const part=await reader.read();if(part.done)break;size+=part.value.length;if(size>4*1024*1024)throw new ModelTransportError({kind:'protocol',status:response.status});chunks.push(part.value);}}
 catch(error){await reader.cancel().catch(()=>{});if(signal?.aborted)throw signal.reason;if(error instanceof ModelTransportError)throw error;throw networkFailure(error);}
 finally{reader.releaseLock();}
 try{return JSON.parse(Buffer.concat(chunks).toString('utf8'));}catch{throw new ModelTransportError({kind:'protocol',status:response.status});}
}
const endpoint=(base:string|undefined,fallback:string,suffix:string)=>(base??fallback).replace(/\/$/,'')+suffix;
const image=(url:string)=>{const match=/^data:image\/(png|jpeg);base64,([A-Za-z0-9+/=]+)$/.exec(url);if(!match)throw new Error('Model image must be an inline PNG or JPEG');return{mimeType:`image/${match[1]}`,data:match[2]!};};
async function sdkRequest<T>(operation:()=>Promise<T>,signal?:AbortSignal){
 try{return await operation();}
 catch(error){
  if(signal?.aborted)throw signal.reason;
  if(error instanceof OpenAI.APIError&&error.status){
   const retry=retryAfter(error.headers?.get('retry-after')??null);
   throw new ModelTransportError({kind:'http',status:error.status,providerCode:providerCode(error.code),...(retry?{retryAfter:retry}:{})});
  }
  throw networkFailure(error);
 }
}
export function createModelTransport(config:ModelConfig,credential:()=>string|undefined,options:{budget?:ModelBudgetLedger}={}){
 if(!['openai','openai-chat','anthropic','gemini'].includes(config.provider))throw new Error(`Unsupported Wright model provider: ${config.provider}`);
 if(config.provider!=='openai'&&config.reasoningEffort)throw new Error('reasoningEffort is an OpenAI Responses option; it is not translated to other provider thinking settings');
 if(config.authentication&&config.provider!=='anthropic')throw new Error('Explicit authentication mode is only an Anthropic Messages setting');
 const budget=options.budget??new ModelBudgetLedger();
 return async(request:ModelMessage,signal?:AbortSignal):Promise<ModelCompletion>=>{
  const invoke=async<T>(payload:unknown,send:()=>Promise<T>,readUsage:(value:T)=>Parameters<typeof metered>[0],readText:(value:T)=>string):Promise<ModelCompletion>=>{
   let reservation:ReturnType<ModelBudgetLedger['reserve']>;
   try{reservation=budget.reserve(config,payload,request.maxOutputTokens);}catch(error){if(error&&typeof error==='object')failures.set(error,{usageStatus:'known',usageComplete:true,inputTokens:0,outputTokens:0,budget:budget.snapshot()});throw error;}
   let usage:ModelUsage={usageStatus:'unavailable',usageComplete:false};
   try{
    const result=await send();usage=metered(readUsage(result));budget.settle(reservation,usage);
    return{text:readText(result),usage:{...usage,budget:budget.snapshot(),unsettledReservation:budget.unsettled(reservation,usage)}};
   }catch(error){
    if(!reservation.settled)budget.settle(reservation);
    if(error&&typeof error==='object')failures.set(error,{...usage,budget:budget.snapshot(),unsettledReservation:budget.unsettled(reservation,usage)});
    throw error;
   }
  };
  const format=request.format??{type:'json_object'},generation=request.visionRequest;
  if(generation?.qwen&&config.provider!=='openai-chat')throw new Error('Qwen request options require the declared openai-chat transport');
  if(generation?.doubao&&config.provider!=='openai-chat')throw new Error('Doubao request options require the declared openai-chat transport');
  if(generation?.qwen&&generation?.doubao)throw new Error('A request cannot mix Qwen and Doubao protocol settings');
  const key=credential();if(!key)throw new Error(`Missing model credential: ${config.apiKeyEnv}`);
  if(config.provider==='openai-chat'){
   const dispatcher=await modelDispatcher(),client=new OpenAI({apiKey:key,baseURL:config.baseUrl,maxRetries:0,timeout:120000,...(dispatcher?{fetchOptions:{dispatcher}}:{})});
   const qwen=generation?.qwen,doubao=generation?.doubao;
   const qwenTemplate={...(qwen?.thinking?{enable_thinking:qwen.thinking.enabled,...(qwen.thinking.budgetTokens?{thinking_budget:qwen.thinking.budgetTokens}:{})}:{}),...(qwen?.preserveThinking!==undefined?{preserve_thinking:qwen.preserveThinking}:{})};
   const options={...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),...(qwen?.parameterLocation==='chat-template'?{chat_template_kwargs:qwenTemplate}:qwenTemplate),...(qwen?.reasoningEffort?{reasoning_effort:qwen.reasoningEffort}:{}),...(qwen?.highResolution?{vl_high_resolution_images:true}:{}),...(doubao?.thinking?{thinking:{type:doubao.thinking.enabled?'enabled':'disabled'}}:{}),...(doubao?.reasoningEffort?{reasoning_effort:doubao.reasoningEffort}:{})};
   const content=request.content.map(part=>part.type==='input_text'?{type:'text' as const,text:part.text}:{type:'image_url' as const,image_url:{url:part.image_url}});
   const responseFormat=format.type==='json_schema'?{type:'json_schema',json_schema:{name:format.name,schema:format.schema,strict:format.strict}}:format;
   const payload={model:config.model,max_tokens:request.maxOutputTokens,stream:false as const,messages:[{role:'system' as const,content:request.instructions},{role:'user' as const,content}],...(format.type==='text'?{}:{response_format:responseFormat as never}),...options};
   return invoke(payload,()=>sdkRequest(()=>client.chat.completions.create(payload,{signal}),signal),result=>result.usage?{inputTokens:result.usage.prompt_tokens,outputTokens:result.usage.completion_tokens,cacheReadTokens:result.usage.prompt_tokens_details?.cached_tokens}:undefined,result=>{
    if(result.choices.length!==1||result.choices[0]!.finish_reason!=='stop'||result.choices[0]!.message.tool_calls?.length||result.choices[0]!.message.refusal||!result.choices[0]!.message.content)throw new Error('Chat model response is blocked, incomplete or requested unsupported tools');return result.choices[0]!.message.content;
   });
  }
  if(config.provider==='openai'){
   const dispatcher=await modelDispatcher(),client=new OpenAI({apiKey:key,baseURL:config.baseUrl,maxRetries:0,timeout:120000,...(dispatcher?{fetchOptions:{dispatcher}}:{})});
   // JSON mode requires an explicit JSON request in input messages. Preserve
   // evidence blocks as data and keep this instruction outside their JSON text.
   const input=format.type==='json_object'?[{role:'developer' as const,content:'Return exactly one JSON object following the supplied schema.'},{role:'user' as const,content:request.content}]:[{role:'user' as const,content:request.content}];
   const payload={model:config.model,store:false,max_output_tokens:request.maxOutputTokens,...(config.reasoningEffort?{reasoning:{effort:config.reasoningEffort as never}}:{}),...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),instructions:request.instructions,input,text:{format:format as never}};
   return invoke(payload,()=>sdkRequest(()=>client.responses.create(payload,{signal}),signal),result=>result.usage?{inputTokens:result.usage.input_tokens,outputTokens:result.usage.output_tokens,cacheReadTokens:result.usage.input_tokens_details?.cached_tokens}:undefined,result=>{
    if(result.status!=='completed'||!result.output_text)throw new Error('OpenAI response is incomplete or contains no text');return result.output_text;
   });
  }
  if(config.provider==='anthropic'){
   const content=request.content.map(part=>{if(part.type==='input_text')return{type:'text',text:part.text};const encoded=image(part.image_url);return{type:'image',source:{type:'base64',media_type:encoded.mimeType,data:encoded.data}};});
   const payload={model:config.model,max_tokens:request.maxOutputTokens,...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),system:request.instructions,messages:[{role:'user',content}]};
   const authorization:Record<string,string>=config.authentication==='bearer'?{Authorization:'Bearer '+key}:{'x-api-key':key};
   return invoke(payload,()=>jsonRequest(endpoint(config.baseUrl,'https://api.anthropic.com/v1','/messages'),{...authorization,'anthropic-version':'2023-06-01'},payload,signal),result=>{
    if(!result.usage)return;const u=result.usage,checked=metered({inputTokens:u.input_tokens,outputTokens:u.output_tokens,cacheReadTokens:u.cache_read_input_tokens,cacheWriteTokens:u.cache_creation_input_tokens});
    return{...checked,inputTokens:checked.inputTokens===undefined?undefined:checked.inputTokens+(checked.cacheReadTokens??0)+(checked.cacheWriteTokens??0)};
   },result=>{
    if(result.stop_reason!=='end_turn'||!Array.isArray(result.content)||result.content.some((part:any)=>!['text','thinking','redacted_thinking'].includes(part.type)))throw new Error('Anthropic response is incomplete or requested unsupported tools');
    const text=result.content.filter((part:any)=>part.type==='text').map((part:any)=>part.text).join('');if(!text)throw new Error('Anthropic returned no text');return text;
   });
  }
  const parts=request.content.map(part=>{if(part.type==='input_text')return{text:part.text};const encoded=image(part.image_url);return{inlineData:{mimeType:encoded.mimeType,data:encoded.data}};});
  const payload={systemInstruction:{parts:[{text:request.instructions}]},contents:[{role:'user',parts}],generationConfig:{maxOutputTokens:request.maxOutputTokens,...(generation?.temperature!==undefined?{temperature:generation.temperature}:{}),responseMimeType:format.type==='text'?'text/plain':'application/json',candidateCount:1}};
  return invoke(payload,()=>jsonRequest(endpoint(config.baseUrl,'https://generativiloxnguage.googleapis.com/v1beta',`/models/${encodeURIComponent(config.model)}:generateContent`),{'x-goog-api-key':key},payload,signal),result=>{
   if(!result.usageMetadata)return;const u=result.usageMetadata,checked=metered({inputTokens:u.promptTokenCount,outputTokens:u.candidatesTokenCount,cacheReadTokens:u.cachedContentTokenCount}),thoughts=metered({outputTokens:u.thoughtsTokenCount}).outputTokens;
   return{inputTokens:checked.inputTokens,outputTokens:checked.outputTokens===undefined?undefined:checked.outputTokens+(thoughts??0),cacheReadTokens:checked.cacheReadTokens};
  },result=>{
   if(result.candidates?.length!==1||result.candidates[0].finishReason!=='STOP'||!Array.isArray(result.candidates[0].content?.parts))throw new Error('Gemini response is blocked or incomplete');
   const responseParts=result.candidates[0].content.parts;if(responseParts.some((part:any)=>part.functionCall||part.inlineData))throw new Error('Gemini returned unsupported output');
   const text=responseParts.filter((part:any)=>!part.thought&&typeof part.text==='string').map((part:any)=>part.text).join('');if(!text)throw new Error('Gemini returned no text');return text;
  });
 };
}
