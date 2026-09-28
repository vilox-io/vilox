import {getField} from './scenarios.js';
import {isDeepStrictEqual} from 'node:util';
import {RuleSchema,type NetworkFlow,type Patch} from './contracts.js';
import {parseExactJSON,exactNumberLiteral} from './exact-json.js';
import {createScenario} from './scenarios.js';
import {digest,id} from './store.js';
export function changedFields(before:unknown,after:unknown,path=''):string[]{
 if(isDeepStrictEqual(before,after))return [];
 const object=(v:unknown):v is Record<string,unknown>=>!!v&&typeof v==='object'&&!Array.isArray(v)&&exactNumberLiteral(v)===undefined;
 if(object(before)&&object(after))return [...new Set([...Object.keys(before),...Object.keys(after)])].flatMap(k=>changedFields(before[k],after[k],path+'/'+k.replaceAll('~','~0').replaceAll('/','~1')));
 return[path||'/'];
}
export function capturedMock(projectId:string,runId:string,flow:NetworkFlow,name:string,text:string,queryKeys:string[],options:{schemaHash?:string;requestFields?:Record<string,unknown>}={}){
 if(!flow.complete||flow.error||flow.decodeError||flow.truncated||flow.responseJson===undefined)throw Error('需要完整、成功解码的响应，不能从不完整流量创建 Mock');
 const grpc=flow.grpcStatus!==undefined||flow.contentType?.includes('application/grpc');
 if(grpc&&(!flow.schemaHash||flow.schemaHash!==options.schemaHash||flow.grpcStatus!=='0'||!flow.requestComplete))throw Error('PB 编辑需要与抓包一致的描述符，以及完整成功的 unary 请求和响应');
 const url=new URL(flow.url);if(url.port)throw Error('当前规则不支持独立端口匹配');
 if(Buffer.byteLength(text)>8*1024*1024)throw Error('编辑数据超过 8 MB');
 const body=parseExactJSON(text,false),queryFields:Record<string,string>={};
 for(const key of queryKeys){if(['__proto__','constructor','prototype'].includes(key)||url.searchParams.getAll(key).length!==1)throw Error('查询条件必须是原请求中唯一的参数');queryFields[key]=url.searchParams.get(key)!;}
 const requestFields=options.requestFields??{};
 for(const [field,value] of Object.entries(requestFields)){const found=getField(flow.requestJson,field);if(!found.exists||!isDeepStrictEqual(found.value,value))throw Error('请求匹配字段必须来自这次抓包');}
 if(grpc&&!Object.keys(requestFields).length)throw Error('PB 规则需要至少一个明确的请求身份字段');
 const patches:Patch[]=grpc?fieldPatches(flow.responseJson,body):[];
 if(grpc&&!patches.length)throw Error('PB 响应没有字段修改');
 const rule=RuleSchema.parse({id:id('rule'),host:url.hostname,path:url.pathname,method:flow.method,protocol:grpc?'grpc':'json',mode:grpc?'pb_patch':'replace',body,status:flow.status,headers:grpc?{}:{'Content-Type':'application/json'},queryFields,requestFields,schemaHash:grpc?flow.schemaHash:undefined,patches,required:true});
 const scene=createScenario(projectId,name,[rule]);
 scene.notes=JSON.stringify({source:'manual-captured-response',runId,flowId:flow.id,responseHash:digest(flow.responseJson),changedFields:changedFields(flow.responseJson,body),queryKeys,scope:grpc?'device-session; descriptor-checked live PB field patch; not a test verdict':'device-session; local response replacement; not a test verdict'});
 return scene;
}

export function fieldPatches(before:unknown,after:unknown,path=''):Patch[]{
 if(isDeepStrictEqual(before,after))return [];
 const object=(v:unknown):v is Record<string,unknown>=>!!v&&typeof v==='object'&&!Array.isArray(v)&&exactNumberLiteral(v)===undefined;
 if(object(before)&&object(after))return [...new Set([...Object.keys(before),...Object.keys(after)])].flatMap(k=>{
  const field=path+'/'+k.replaceAll('~','~0').replaceAll('/','~1');
  if(!Object.hasOwn(after,k))return[{op:'test',path:field,value:before[k]},{op:'remove',path:field}] as Patch[];
  if(!Object.hasOwn(before,k))return[{op:'add',path:field,value:after[k]}] as Patch[];
  return fieldPatches(before[k],after[k],field);
 });
 if(!path)throw Error('PB 字段补丁不能替换整个消息');
 return[{op:'test',path,value:before},{op:'replace',path,value:after}];
}
