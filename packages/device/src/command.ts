import {parseArgs} from 'node:util';
import {readFile,realpath} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {z} from 'zod';
import {id,bytesHash} from './identity.js';
import {SelectorSchema} from './locator.js';
import {validateDeviceCall,isOperation} from './operations.js';

const sessionOptions=['session','session-id'];
const selectorOptions=['selector','text','id','description','class','role','within'];
const commands:Record<string,{options:string[];usage:string}>={
 doctor:{options:['platform','kind'],usage:'doctor --platform android|ios|harmony [--kind simulator|physical] (host prerequisites only)'},
 install:{options:['device'],usage:'install --device SERIAL (installs bundled Android helper; system permission may need user action)'},
 list:{options:[],usage:'list'},capabilities:{options:[],usage:'capabilities'},sessions:{options:[],usage:'sessions'},
 open:{options:['device','app','session','launch','timeout'],usage:'open APP_ID --device SERIAL [--session NAME] [--launch reuse|restart|none] [--timeout MS]'},
 screenshot:{options:[...sessionOptions,'request','output'],usage:'screenshot [FILE.png] [--session NAME] [-o FILE.png]'},
 snapshot:{options:[...sessionOptions,'request','image','full','since'],usage:'snapshot [--session NAME] [--image] [--full] [--since SNAPSHOT]'},
 click:{options:[...sessionOptions,'request',...selectorOptions,'timeout','expect','state'],usage:'click [--session NAME] --text TEXT [--within \'{"description":"卡片1"}\'] [--expect SELECTOR_JSON]'},
 fill:{options:[...sessionOptions,'request',...selectorOptions,'value','timeout','expect','state'],usage:'fill [--session NAME] --id RESOURCE_ID --value "中文文本"'},
 clear:{options:[...sessionOptions,'request',...selectorOptions,'timeout','expect','state'],usage:'clear [--session NAME] --class android.widget.EditText'},
 swipe:{options:[...sessionOptions,'request','direction','distance','duration','timeout','expect','state'],usage:'swipe [--session NAME] --direction up|down|left|right [--distance 0.5]'},
 'open-url':{options:[...sessionOptions,'request','url','timeout','expect','state'],usage:'open-url [--session NAME] --url APP_DEEP_LINK [--expect SELECTOR_JSON]'},
 back:{options:[...sessionOptions,'request','timeout','expect','state'],usage:'back [--session NAME] [--expect SELECTOR_JSON]'},
 wait:{options:[...sessionOptions,'request',...selectorOptions,'state','timeout'],usage:'wait [--session NAME] --text TEXT [--state visible|absent|enabled|disabled|checked|unchecked|actionable]'},
 batch:{options:[...sessionOptions,'request','file'],usage:'batch [--session NAME] --file plan.json'},
 act:{options:[...sessionOptions,'request','file'],usage:'act [--session NAME] --file action.json (snapshot-bound low-level action)'},
 recover:{options:[...sessionOptions,'request','timeout'],usage:'recover [--session NAME] [--timeout MS]'},cancel:{options:[...sessionOptions],usage:'cancel [--session NAME]'},
 close:{options:[...sessionOptions],usage:'close [--session NAME]'},history:{options:[...sessionOptions],usage:'history [--session NAME]'},
 daemon:{options:[],usage:'daemon start|stop'},mcp:{options:[],usage:'mcp'},help:{options:[],usage:'help [COMMAND]'},
};
const globalOptions=['home','format','json','help'];
const stringOptions=[...new Set([...globalOptions,...Object.values(commands).flatMap(c=>c.options)])].filter(x=>!['help','image','full','json'].includes(x));
export interface SessionBinding {name:string;owner:string}
export interface DeviceCommand {binding?:SessionBinding;daemonAction?:'start'|'stop';output?:string;command:string;root:string;format:'json'|'text';method?:string;params?:Record<string,any>;help?:string}
export function deviceHelp(command?:string){
 if(command&&command!=='help'){
  if(!commands[command])throw Error('Unknown device command: '+command);
  return 'vela device '+commands[command].usage+'\nGlobal: --home PATH --format json|text';
 }
 return 'Vela Device — shared CLI / MCP / SDK execution\n\n'+Object.values(commands).filter(c=>!c.usage.startsWith('help')).map(c=>'  vela device '+c.usage).join('\n')+'\n\nSelectors use exact matching; ambiguous targets are rejected. --within scopes a card/container.\n--expect adds an explicit post-action state check. A dispatched tap alone is not a test pass.\nExit: 0 completed, 2 rejected/invalid, 3 unknown (inspect history; do not replay), 4 connection/service error.\nGlobal: --home PATH --format json|text. Default output: structured JSON. -s/--session NAME is scoped to the current directory (default: default); --session-id addresses an explicit SDK session. --json forces JSON. -d selects a device at open/install; -o saves a screenshot.';
}
/** Parse and validate completely before connecting to a daemon or touching a device. */
export async function compileDeviceCommand(args:string[]):Promise<DeviceCommand>{
 const options:any=Object.fromEntries(stringOptions.map(k=>[k,{type:'string'}]));for(const k of ['help','image','full','json'])options[k]={type:'boolean'};
 for(const [key,short] of Object.entries({device:'d',session:'s',output:'o',help:'h'}))options[key].short=short;
 const {values,positionals}=parseArgs({args,allowPositionals:true,options});const v=values as Record<string,any>;
 const command=positionals[0]??'help';if(!Object.hasOwn(commands,command))throw Error('Unknown device command: '+command);
 if(positionals.length>(['help','open','screenshot','daemon'].includes(command)?2:1))throw Error('Unexpected positional arguments');
 for(const key of Object.keys(v))if(!globalOptions.includes(key)&&!commands[command]!.options.includes(key))throw Error('--'+key+' is not valid for '+command);
 const root=path.resolve(v.home??process.env.VELA_DEVICE_HOME??path.join(process.env.VELA_HOME??path.join(os.homedir(),'.vela'),'device-runtime'));
 if(v.json&&v.format&&v.format!=='json')throw Error('--json conflicts with --format text');
 const format=z.enum(['json','text']).parse(v.json?'json':v.format??'json');const base={root,format,command};
 if(command==='help'||v.help)return{...base,help:deviceHelp(command==='help'?positionals[1]:command)};
 if(command==='daemon')return{...base,daemonAction:z.enum(['start','stop']).parse(positionals[1]),method:positionals[1]==='stop'?'shutdown':undefined,params:{}};
 if(command==='mcp')return base;
 if(command==='doctor')return{...base,params:{platform:z.enum(['android','ios','harmony']).parse(v.platform),kind:z.enum(['simulator','physical']).parse(v.kind??'simulator')}};
 if(command==='install')return{...base,params:{deviceId:z.string().trim().min(1).refine(s=>!s.startsWith('-')).parse(v.device)}};
 const required=(key:string)=>{if(v[key]===undefined)throw Error('--'+key+' is required');return v[key] as string;};
 const number=(key:string,fallback:number)=>v[key]===undefined?fallback:z.coerce.number().finite().parse(v[key]);
 const fromFile=async()=>{const bytes=await readFile(path.resolve(required('file')));if(bytes.length>4*1024*1024)throw Error('Input file exceeds 4 MB');return JSON.parse(bytes.toString());};
 const selector=()=>{
  if(v.selector!==undefined&&selectorOptions.filter(x=>x!=='selector').some(x=>v[x]!==undefined))throw Error('--selector cannot be combined with selector flags');
  return SelectorSchema.parse(v.selector!==undefined?JSON.parse(v.selector):Object.fromEntries(Object.entries({text:v.text,resourceId:v.id,description:v.description,className:v.class,role:v.role,...(v.within!==undefined?{within:JSON.parse(v.within)}:{})}).filter(([,value])=>value!==undefined)));
 };
 let binding:SessionBinding|undefined;
 if(v.session!==undefined&&v['session-id']!==undefined)throw Error('Choose --session NAME or --session-id ID');
 if(command==='open'||commands[command]!.options.includes('session')&&!v['session-id']){
  const name=z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$/).parse(v.session??'default');
  binding={name,owner:'CLI:'+bytesHash(Buffer.from(await realpath(process.cwd()))).slice(0,24)+':'+name};
 }
 let method=command,params:Record<string,any>={};
 if(command==='open'){
  if(v.app&&positionals[1])throw Error('Choose positional APP_ID or --app');
  params={deviceId:required('device'),appId:v.app??positionals[1]??required('app'),owner:binding!.owner,launch:v.launch??'reuse',startupTimeoutMs:number('timeout',10000)};
 }else if(!['list','capabilities','sessions','shutdown'].includes(command)){
  params.sessionId=v['session-id']??'cli-bound-session';let input:any={};
  if(command==='screenshot'){if(v.output&&positionals[1])throw Error('Choose positional screenshot path or --output');method='snapshot';input={screenshot:true,compact:true};}
  else if(command==='snapshot')input={screenshot:!!v.image,compact:!v.full,...(v.since?{since:v.since}:{})};
  else if(command==='recover')input={timeoutMs:number('timeout',10000)};
  else if(command==='act'||command==='batch'){input=await fromFile();}
  else if(command==='wait')input={selector:selector(),state:v.state??'visible',timeoutMs:number('timeout',10000)};
  else if(['click','fill','clear','back','swipe','open-url'].includes(command)){
   if(v.state&&!v.expect)throw Error('--state requires --expect');
   const timeoutMs=number('timeout',15000),targetTimeout=Math.min(timeoutMs,30000);let step:any;
   if(command==='click')step={kind:'tap',selector:selector(),timeoutMs:targetTimeout};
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
 return{...base,binding,output:command==='screenshot'?path.resolve(v.output??positionals[1]??'screenshot.png'):undefined,method,params:validateDeviceCall(method,params)};
}

export interface CommandResult {version:1;command:string;status:string;sessionId?:string;requestId?:string;sessionName?:string;result?:unknown;error?:{code:string;message:string};next?:string}
export function commandResult(command:DeviceCommand,result:any):{output:CommandResult;exitCode:number}{
 const status=result?.status??'completed';const sessionId=result?.sessionId??command.params?.sessionId??(command.command==='open'?result?.id:undefined);
 const output:CommandResult={version:1,command:command.command,status,sessionId,sessionName:command.binding?.name,requestId:command.params?.requestId,result};
 if(status==='unknown')output.next='Inspect history and recover the session; never repeat the action blindly.';
 return{output,exitCode:status==='unknown'?3:['rejected','cancelled'].includes(status)?2:0};
}
export function commandError(command:string,error:any,connected=false):{output:CommandResult;exitCode:number}{
 const code=error.code??(error instanceof z.ZodError?'INVALID_ARGUMENT':connected?'DEVICE_ERROR':'INVALID_ARGUMENT');
 const uncertain=error.dispatched===true||['TRANSPORT_TIMEOUT','TRANSPORT_CLOSED','RECEIPT_UNAVAILABLE','PROTOCOL_ERROR'].includes(code);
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
