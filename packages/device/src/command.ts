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
 webview:{options:[...sessionOptions,'request','target','expected-url','selector','value','root-path'],usage:'webview list|inspect|click|fill [--session NAME] [--target ID] [--expected-url URL --selector CSS] [--value TEXT] [--root-path JSON] (debuggable Android App WebView)'},
 'logs-cancel':{options:[...sessionOptions,'capture-id'],usage:'logs-cancel --capture-id logs_HEX [--session NAME]'},
 logs:{options:[...sessionOptions,'request','mode','capture-id','duration','seconds','timeout','max-bytes','max-entries'],usage:'logs [--session NAME] [--mode recent|follow; follow requires --capture-id ID --duration 1000..120000 --timeout MS] [--seconds 10] [--timeout 5000] [--max-bytes 65536] [--max-entries 200] (selected App main process only)'},
 files:{options:[...sessionOptions,'request','path','timeout','max-bytes','max-entries','mutation-id','parents','recursive','accept-unknown','transfer-id','offset','source-id','source-file','mode','publication','bytes','sha256'],usage:'files prepare|release|list|read|mkdir|remove|pending|outcome|ack|pull|pull-pending|pull-outcome|pull-ack|pull-chunk|pull-remove|push|push-pending|push-outcome|push-ack|push-cleanup|source-import|source-status|source-remove [--source-id ID --source-file HOST_FILE; push requires --source-id ID --bytes DECIMAL --sha256 HEX --mode create|replace --publication atomic|direct --transfer-id ID --path RELATIVE --timeout MS] [--path RELATIVE_PATH] [--mutation-id ID --timeout MS --parents true|false or --recursive true|false; ack requires --accept-unknown true] [--transfer-id ID; pull requires --path RELATIVE_PATH --timeout MS; pull-chunk requires --offset DECIMAL --max-bytes 1..65536; pull-ack requires --accept-unknown true] [--session NAME] [--timeout MS] [--max-bytes 65536] [--max-entries 200] (Android/Harmony Simulator requires explicit prepare; iOS Simulator needs no App staging)'},
 recover:{options:[...sessionOptions,'request','timeout'],usage:'recover [--session NAME] [--timeout MS]'},cancel:{options:[...sessionOptions],usage:'cancel [--session NAME]'},
 close:{options:[...sessionOptions],usage:'close [--session NAME]'},history:{options:[...sessionOptions],usage:'history [--session NAME]'},
 daemon:{options:[],usage:'daemon start|stop'},mcp:{options:[],usage:'mcp'},help:{options:[],usage:'help [COMMAND]'},
};
const globalOptions=['home','format','json','help'];
const stringOptions=[...new Set([...globalOptions,...Object.values(commands).flatMap(c=>c.options)])].filter(x=>!['help','image','full','json'].includes(x));
export interface SessionBinding {name:string;owner:string}
export interface DeviceCommand {binding?:SessionBinding;daemonAction?:'start'|'stop';output?:string;sourceFile?:string;command:string;root:string;format:'json'|'text';method?:string;params?:Record<string,any>;help?:string}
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
 if(positionals.length>(['help','open','screenshot','daemon','webview','files'].includes(command)?2:1))throw Error('Unexpected positional arguments');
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
  else if(command==='logs-cancel'){method='logs_cancel';params.captureId=required('capture-id');}
  else if(command==='logs')input={mode:v.mode??'recent',...(v['capture-id']?{captureId:v['capture-id']}:{}),...(v.duration?{durationMs:number('duration',NaN)}:{}),seconds:number('seconds',10),timeoutMs:number('timeout',5000),maxBytes:number('max-bytes',65536),maxEntries:number('max-entries',200)};
  else if(command==='files'){
   const mode=positionals[1],mutationKeys=['mutation-id','parents','recursive','accept-unknown'];
   const uploadKeys=['source-id','source-file','mode','publication','bytes','sha256'];
   const uploadModes=['push','push-pending','push-outcome','push-ack','push-cleanup','source-import','source-status','source-remove'];
   if(uploadModes.includes(mode??'')){
    const allowed=mode==='push'?['source-id','mode','publication','bytes','sha256','transfer-id','path','timeout']:mode==='push-pending'?[]:['push-outcome','push-cleanup'].includes(mode??'')?['transfer-id']:mode==='push-ack'?['transfer-id','accept-unknown']:mode==='source-import'?['source-id','source-file']:['source-id'];
    if([...commands.files!.options].filter(k=>!sessionOptions.includes(k)&&k!=='request').some(k=>v[k]!==undefined&&!allowed.includes(k)))throw Error('Option does not belong to this upload/source mode');
    if(mode==='push'){required('timeout');method='files_push';input={request:{operation:'push',sourceId:required('source-id'),bytes:required('bytes'),sha256:required('sha256'),mode:required('mode'),publication:required('publication'),transferId:required('transfer-id'),path:required('path'),timeoutMs:number('timeout',NaN)}};}
    else if(mode==='push-pending'){method='files_push_pending';input={};}
    else if(mode==='push-outcome'){method='files_push_outcome';input={transferId:required('transfer-id')};}
    else if(mode==='push-cleanup'){method='files_push_cleanup';input={transferId:required('transfer-id')};}
    else if(mode==='push-ack'){method='files_push_ack';input={transferId:required('transfer-id'),acceptUnknown:required('accept-unknown')==='true'};}
    else{method=mode==='source-remove'?'files_source_remove':'files_source_status';input={sourceId:required('source-id')};if(mode==='source-import'){required('source-file');if(v.request!==undefined)throw Error('Source import has multiple receipts; use its stable --source-id instead of --request');}}
   }else{
    if(uploadKeys.some(k=>v[k]!==undefined))throw Error('Upload source options do not belong to this file mode');

   const pullModes=['pull','pull-pending','pull-outcome','pull-ack','pull-chunk','pull-remove'];
   if(!pullModes.includes(mode??'')&&['transfer-id','offset'].some(key=>v[key]!==undefined))throw Error('Transfer options do not belong to this file mode');
   if(pullModes.includes(mode??'')){
    const common=['transfer-id'],allowed=mode==='pull'?[...common,'path','timeout']:mode==='pull-chunk'?[...common,'offset','max-bytes']:mode==='pull-ack'?[...common,'accept-unknown']:mode==='pull-pending'?[]:common;
    if(['path','timeout','max-bytes','max-entries',...mutationKeys,'transfer-id','offset'].some(key=>v[key]!==undefined&&!allowed.includes(key)))throw Error('Option does not belong to this complete pull mode');
    if(mode==='pull'){required('timeout');method='files_pull';input={request:{transferId:required('transfer-id'),operation:'pull',path:required('path'),timeoutMs:number('timeout',NaN)}};}
    else if(mode==='pull-pending'){method='files_pull_pending';input={};}
    else if(mode==='pull-chunk'){required('max-bytes');method='files_pull_chunk';input={transferId:required('transfer-id'),offset:required('offset'),maxBytes:number('max-bytes',NaN)};}
    else if(mode==='pull-ack'){method='files_pull_ack';input={transferId:required('transfer-id'),acceptUnknown:required('accept-unknown')==='true'?true:required('accept-unknown')==='false'?false:undefined};}
    else{method=mode==='pull-outcome'?'files_pull_outcome':'files_pull_remove';input={transferId:required('transfer-id')};}
   }else if(['mkdir','remove','pending','outcome','ack'].includes(mode??'')){
    if(['max-bytes','max-entries'].some(key=>v[key]!==undefined))throw Error('File mutation/inspection does not accept read bounds');
    const boolean=(key:string)=>{const value=required(key);if(!['true','false'].includes(value))throw Error('--'+key+' requires explicit true or false');return value==='true';};
    if(mode==='pending'){if(['path','timeout',...mutationKeys].some(key=>v[key]!==undefined))throw Error('pending does not accept mutation options');method='files_pending';input={};}
    else if(mode==='outcome'){if(['path','timeout','parents','recursive','accept-unknown'].some(key=>v[key]!==undefined))throw Error('outcome does not accept mutation options');method='files_outcome';input={mutationId:required('mutation-id')};}
    else if(mode==='ack'){if(['path','timeout','parents','recursive'].some(key=>v[key]!==undefined))throw Error('ack does not accept file mutation options');method='files_ack';input={mutationId:required('mutation-id'),acceptUnknown:boolean('accept-unknown')};}
    else{if(v['accept-unknown']!==undefined||v[mode==='mkdir'?'recursive':'parents']!==undefined)throw Error('Option does not belong to this mutation');required('timeout');method='files_mutate';input={request:{operation:mode,mutationId:required('mutation-id'),path:required('path'),timeoutMs:number('timeout',NaN),...(mode==='mkdir'?{parents:boolean('parents')}:{recursive:boolean('recursive')})}};}
   }else if(['prepare','release'].includes(mode??'')){
    if(mutationKeys.some(key=>v[key]!==undefined))throw Error('Tool lifecycle does not accept mutation options');
    if(['path','max-bytes','max-entries'].some(key=>v[key]!==undefined)||positionals[1]==='release'&&v.timeout!==undefined)throw Error('File tool lifecycle does not accept read bounds or paths');
    method=positionals[1]==='prepare'?'files_prepare':'files_release';input=positionals[1]==='prepare'?{timeoutMs:number('timeout',15000)}:{};
   }else{
    if(mutationKeys.some(key=>v[key]!==undefined))throw Error('Readonly files does not accept mutation options');
    if(positionals[1]==='read'&&v['max-entries']!==undefined)throw Error('--max-entries is only valid for directory listing');
    input={request:{operation:positionals[1],path:required('path'),timeoutMs:number('timeout',5000),maxBytes:number('max-bytes',65536),...(positionals[1]==='list'?{maxEntries:number('max-entries',200)}:{})}};
   }
   }
  }
  else if(command==='recover')input={timeoutMs:number('timeout',10000)};
  else if(command==='webview')input={action:Object.fromEntries(Object.entries({type:positionals[1],targetId:v.target,expectedUrl:v['expected-url'],selector:v.selector,text:v.value,rootPath:v['root-path']===undefined?undefined:JSON.parse(v['root-path'])}).filter(([,value])=>value!==undefined))};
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
 return{...base,binding,sourceFile:command==='files'&&positionals[1]==='source-import'?path.resolve(v['source-file']):undefined,output:command==='screenshot'?path.resolve(v.output??positionals[1]??'screenshot.png'):undefined,method,params:validateDeviceCall(method,params)};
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
 if(['webview','files'].includes(output.command)&&value)lines.push(JSON.stringify(value,null,2));
 else if(observation?.elements){
  lines.push(`snapshot: ${observation.id} | ${observation.appId} | ${observation.source??'unavailable'} | ${observation.elements.length}/${observation.totalElements} nodes`);
  if(observation.treeError)lines.push('tree error: '+observation.treeError);
  for(const e of observation.elements.slice(0,60))lines.push(`${e.ref} ${e.role??e.className} ${JSON.stringify(e.text||e.description||e.resourceId)}${e.enabled===false?' [disabled]':''}`);
  if(observation.elements.length>60)lines.push('… use --format json for all returned nodes');
  if(observation.screenshot)lines.push('image: '+observation.screenshot.path);
 }else if(value)lines.push(JSON.stringify(value,null,2));
 return lines.filter(Boolean).join('\n');
}
