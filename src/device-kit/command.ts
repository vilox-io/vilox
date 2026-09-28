import {parseArgs} from 'node:util';
import {readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {z} from 'zod';
import {id} from './identity.js';
import {SelectorSchema} from './locator.js';
import {validateDeviceCall,isOperation} from './operations.js';

const selectorOptions=['selector','text','id','description','class','role','within'];
const commands:Record<string,{options:string[];usage:string}>={
 list:{options:[],usage:'list'},capabilities:{options:[],usage:'capabilities'},sessions:{options:[],usage:'sessions'},
 open:{options:['device','app','owner','launch','timeout','file'],usage:'open --device SERIAL --app tv.danmaku.bili [--launch reuse|restart|none] [--timeout MS]'},
 snapshot:{options:['session','request','image','full','since'],usage:'snapshot --session ID [--image] [--full] [--since SNAPSHOT]'},
 tap:{options:['session','request',...selectorOptions,'timeout','expect','state'],usage:'tap --session ID --text TEXT [--within \'{"description":"卡片1"}\'] [--expect SELECTOR_JSON]'},
 fill:{options:['session','request',...selectorOptions,'value','timeout','expect','state'],usage:'fill --session ID --id RESOURCE_ID --value "中文文本"'},
 clear:{options:['session','request',...selectorOptions,'timeout','expect','state'],usage:'clear --session ID --class android.widget.EditText'},
 swipe:{options:['session','request','direction','distance','duration','timeout','expect','state'],usage:'swipe --session ID --direction up|down|left|right [--distance 0.5]'},
 'open-url':{options:['session','request','url','timeout','expect','state'],usage:'open-url --session ID --url APP_DEEP_LINK [--expect SELECTOR_JSON]'},
 back:{options:['session','request','timeout','expect','state'],usage:'back --session ID [--expect SELECTOR_JSON]'},
 wait:{options:['session','request',...selectorOptions,'state','timeout'],usage:'wait --session ID --text TEXT [--state visible|absent|enabled|disabled|checked|unchecked|actionable]'},
 run:{options:['session','request','file'],usage:'run --session ID --file plan.json'},
 batch:{options:['session','request','file'],usage:'batch --session ID --file plan.json (alias of run)'},
 act:{options:['session','request','file'],usage:'act --session ID --file action.json (snapshot-bound low-level action)'},
 recover:{options:['session','request','timeout'],usage:'recover --session ID [--timeout MS]'},cancel:{options:['session'],usage:'cancel --session ID'},
 close:{options:['session'],usage:'close --session ID'},history:{options:['session'],usage:'history --session ID'},
 shutdown:{options:[],usage:'shutdown'},serve:{options:[],usage:'serve'},mcp:{options:[],usage:'mcp'},help:{options:[],usage:'help [COMMAND]'},
};
const globalOptions=['home','format','help'];
const stringOptions=[...new Set([...globalOptions,...Object.values(commands).flatMap(c=>c.options)])].filter(x=>!['help','image','full'].includes(x));
export interface DeviceCommand {command:string;root:string;format:'json'|'text';method?:string;params?:Record<string,any>;help?:string}
export function deviceHelp(command?:string){
 if(command&&command!=='help'){
  if(!commands[command])throw Error('Unknown device command: '+command);
  return 'mtest device '+commands[command].usage+'\nGlobal: --home PATH --format json|text';
 }
 return 'MTest Device — shared CLI / MCP / SDK execution\n\n'+Object.values(commands).filter(c=>!c.usage.startsWith('help')).map(c=>'  mtest device '+c.usage).join('\n')+'\n\nSelectors use exact matching; ambiguous targets are rejected. --within scopes a card/container.\n--expect adds an explicit post-action state check. A dispatched tap alone is not a test pass.\nExit: 0 completed, 2 rejected/invalid, 3 unknown (inspect history; do not replay), 4 connection/service error.\nGlobal: --home PATH --format json|text. Default output: structured JSON.';
}
/** Parse and validate completely before connecting to a daemon or touching a device. */
export async function compileDeviceCommand(args:string[]):Promise<DeviceCommand>{
 const options:any=Object.fromEntries(stringOptions.map(k=>[k,{type:'string'}]));for(const k of ['help','image','full'])options[k]={type:'boolean'};
 const {values,positionals}=parseArgs({args,allowPositionals:true,options});const v=values as Record<string,any>;
 const command=positionals[0]??'help';if(!Object.hasOwn(commands,command))throw Error('Unknown device command: '+command);
 if(positionals.length>(command==='help'?2:1))throw Error('Unexpected positional arguments');
 for(const key of Object.keys(v))if(!globalOptions.includes(key)&&!commands[command]!.options.includes(key))throw Error('--'+key+' is not valid for '+command);
 const root=path.resolve(v.home??process.env.MTEST_DEVICE_HOME??path.join(process.env.MTEST_HOME??path.join(os.homedir(),'.mtest'),'device-runtime'));
 const format=z.enum(['json','text']).parse(v.format??'json');const base={root,format,command};
 if(command==='help'||v.help)return{...base,help:deviceHelp(command==='help'?positionals[1]:command)};
 if(['serve','mcp'].includes(command))return base;
 const required=(key:string)=>{if(v[key]===undefined)throw Error('--'+key+' is required');return v[key] as string;};
 const number=(key:string,fallback:number)=>v[key]===undefined?fallback:z.coerce.number().finite().parse(v[key]);
 const fromFile=async()=>{const bytes=await readFile(path.resolve(required('file')));if(bytes.length>4*1024*1024)throw Error('Input file exceeds 4 MB');return JSON.parse(bytes.toString());};
 const selector=()=>{
  if(v.selector!==undefined&&selectorOptions.filter(x=>x!=='selector').some(x=>v[x]!==undefined))throw Error('--selector cannot be combined with selector flags');
  return SelectorSchema.parse(v.selector!==undefined?JSON.parse(v.selector):Object.fromEntries(Object.entries({text:v.text,resourceId:v.id,description:v.description,className:v.class,role:v.role,...(v.within!==undefined?{within:JSON.parse(v.within)}:{})}).filter(([,value])=>value!==undefined)));
 };
 let method=command,params:Record<string,any>={};
 if(command==='open'){
  if(v.file&&['device','app','owner','launch','timeout'].some(k=>v[k]!==undefined))throw Error('--file cannot be mixed with open flags');
  params=v.file?await fromFile():{deviceId:required('device'),appId:required('app'),owner:v.owner??'CLI',launch:v.launch??'reuse',startupTimeoutMs:number('timeout',10000)};
 }else if(!['list','capabilities','sessions','shutdown'].includes(command)){
  params.sessionId=required('session');let input:any={};
  if(command==='snapshot')input={screenshot:!!v.image,compact:!v.full,...(v.since?{since:v.since}:{})};
  else if(command==='recover')input={timeoutMs:number('timeout',10000)};
  else if(command==='act'||command==='run'||command==='batch'){input=await fromFile();if(command==='run')method='batch';}
  else if(command==='wait')input={selector:selector(),state:v.state??'visible',timeoutMs:number('timeout',10000)};
  else if(['tap','fill','clear','back','swipe','open-url'].includes(command)){
   if(v.state&&!v.expect)throw Error('--state requires --expect');
   const timeoutMs=number('timeout',15000),targetTimeout=Math.min(timeoutMs,30000);let step:any;
   if(command==='tap')step={kind:'tap',selector:selector(),timeoutMs:targetTimeout};
   else if(command==='fill'||command==='clear')step={kind:'fill',selector:selector(),text:command==='clear'?'':required('value'),timeoutMs:targetTimeout};
   else if(command==='back')step={kind:'back'};
   else if(command==='open-url')step={kind:'open_url',url:required('url')};
   else{
    const direction=z.enum(['up','down','left','right']).parse(required('direction'));
    const d=z.number().min(.05).max(.9).parse(number('distance',.5))/2;
    const vertical=direction==='up'||direction==='down',sign=direction==='up'||direction==='left'?1:-1;
    step={kind:'swipe',fromX:vertical?.5:.5+sign*d,fromY:vertical?.5+sign*d:.5,toX:vertical?.5:.5-sign*d,toY:vertical?.5-sign*d:.5,durationMs:number('duration',300)};
   }
   input={timeoutMs,steps:[step,...(v.expect?[{kind:'wait',condition:{selector:JSON.parse(v.expect),state:v.state??'visible',timeoutMs:Math.min(timeoutMs,60000)}}]:[])]};method='batch';
  }
  if(isOperation(method)){params.requestId=v.request??id('request');params.input=input;}
 }
 return{...base,method,params:method==='shutdown'?params:validateDeviceCall(method,params)};
}

export interface CommandResult {version:1;command:string;status:string;sessionId?:string;requestId?:string;result?:unknown;error?:{code:string;message:string};next?:string}
export function commandResult(command:DeviceCommand,result:any):{output:CommandResult;exitCode:number}{
 const status=result?.status??'completed';const sessionId=result?.sessionId??command.params?.sessionId??(command.command==='open'?result?.id:undefined);
 const output:CommandResult={version:1,command:command.command,status,sessionId,requestId:command.params?.requestId,result};
 if(status==='unknown')output.next='Inspect history and recover the session; never repeat the action blindly.';
 return{output,exitCode:status==='unknown'?3:['rejected','cancelled'].includes(status)?2:0};
}
export function commandError(command:string,error:any,connected=false):{output:CommandResult;exitCode:number}{
 const code=error.code??(error instanceof z.ZodError?'INVALID_ARGUMENT':connected?'DEVICE_ERROR':'INVALID_ARGUMENT');
 const uncertain=error.dispatched===true||['TRANSPORT_TIMEOUT','TRANSPORT_CLOSED','RECEIPT_UNAVAILABLE'].includes(code);
 return{output:{version:1,command,status:uncertain?'unknown':'error',error:{code,message:error.message??String(error)},...(uncertain?{next:'Inspect history before attempting another action.'}:{})},exitCode:uncertain?3:connected?4:2};
}
export function renderCommand(output:CommandResult,format:'json'|'text'){
 if(format==='json')return JSON.stringify(output,null,2);
 const lines=[`${output.command}: ${output.status}`,output.sessionId&&`session: ${output.sessionId}`,output.requestId&&`request: ${output.requestId}`,output.error&&`${output.error.code}: ${output.error.message}`,output.next];
 const receipt=output.result as any,value=receipt?.status?receipt.result:receipt,observation=value?.observation??value;
 if(receipt?.durationMs!==undefined)lines.push(`duration: ${Math.round(receipt.durationMs)} ms`);
 if(receipt?.error)lines.push(receipt.error);
 if(observation?.elements){
  lines.push(`snapshot: ${observation.id} | ${observation.appId} | ${observation.source??'unavailable'} | ${observation.elements.length}/${observation.totalElements} nodes`);
  if(observation.treeError)lines.push('tree error: '+observation.treeError);
  for(const e of observation.elements.slice(0,60))lines.push(`${e.ref} ${e.role??e.className} ${JSON.stringify(e.text||e.description||e.resourceId)}${e.enabled===false?' [disabled]':''}`);
  if(observation.elements.length>60)lines.push('… use --format json for all returned nodes');
  if(observation.screenshot)lines.push('image: '+observation.screenshot.path);
 }else if(value)lines.push(JSON.stringify(value,null,2));
 return lines.filter(Boolean).join('\n');
}
