import {fileURLToPath} from 'node:url';
import {OwnedNativeProcess,type DeviceOwnership} from '@vilox/device/integration';
import type {WorkerRequest} from './worker-client.js';
import type {ReporterWorkerRequest} from './report.js';

const preloadRejected=(message:string)=>Object.assign(new Error(message),{code:'TEST_INPUT_CHANGED'});
/** NODE_OPTIONS uses double-quoted tokens, not shell splitting. */
function nodeOptions(value:string){
 const tokens:string[]=[];let token='',quoted=false,started=false;
 for(let index=0;index<value.length;index++){
  const char=value[index]!;
  if(char==='\0')throw preloadRejected('NODE_OPTIONS contains an invalid null byte');
  if(char==='"'){quoted=!quoted;started=true;continue;}
  if(char==='\\'&&quoted){if(++index>=value.length)throw preloadRejected('NODE_OPTIONS has an incomplete quoted escape');token+=value[index];started=true;continue;}
  if(/\s/.test(char)&&!quoted){if(started){tokens.push(token);token='';started=false;}continue;}
  token+=char;started=true;
 }
 if(quoted)throw preloadRejected('NODE_OPTIONS has an unterminated quoted option');
 if(started)tokens.push(token);return tokens;
}
function imports(args:string[]){
 const ordinary:string[]=[],preloads:string[]=[];
 for(let index=0;index<args.length;index++){
  const value=args[index]!,name=value.split('=',1)[0]!;
  if(name==='--require'||name==='-r'||/^-r[^-]/.test(value)||name==='--loader'||name==='--experimental-loader')throw preloadRejected('Code workers cannot freeze --require or legacy loader preloads; use a file-backed --import after the Vilox recorder');
  if(name==='--import'){
   const specifier=value.includes('=')?value.slice(value.indexOf('=')+1):args[++index];
   if(!specifier||specifier.startsWith('--'))throw preloadRejected('--import requires an explicit preload module');preloads.push('--import',specifier);
  }else ordinary.push(value);
 }
 return{ordinary,preloads};
}
/** Entry/test flags belong to the caller. Preserve runtime flags and ESM imports. */
function workerRuntimeArgs(args:string[]){
 const valueFlags=new Set(['--input-type','--eval','-e','--print','-p','--test-concurrency','--test-name-pattern','--test-skip-pattern','--test-reporter','--test-reporter-destination','--test-shard','--test-timeout','--test-isolation','--test-coverage-include','--test-coverage-exclude','--test-coverage-lines','--test-coverage-branches','--test-coverage-functions','--watch-path']);
 const switches=new Set(['--test','--test-only','--test-force-exit','--test-update-snapshots','--experimental-test-coverage','--watch','--watch-preserve-output']);
 const result:string[]=[];
 for(let index=0;index<args.length;index++){
  const value=args[index]!,name=value.split('=',1)[0]!;
  if(valueFlags.has(name)){if(!value.includes('='))index++;continue;}
  if(switches.has(name))continue;
  if(name.startsWith('--test-'))throw preloadRejected('Unsupported inherited test-runner flag: '+name);
  result.push(value);
 }
 return result;
}

export function codeProcessBootstrap(execArgv=process.execArgv,environment:NodeJS.ProcessEnv=process.env){
 const configured=imports(nodeOptions(environment.NODE_OPTIONS??'')),inherited=imports(workerRuntimeArgs(execArgv)),env={...environment};
 if(configured.ordinary.length)env.NODE_OPTIONS=configured.ordinary.map(value=>'"'+value.replaceAll('\\','\\\\').replaceAll('"','\\"')+'"').join(' ');else delete env.NODE_OPTIONS;
 return{args:['--import',new URL('./bootstrap.js',import.meta.url).href,...configured.preloads,...inherited.preloads,...inherited.ordinary],env};
}

/** Process isolation prevents a test's native abort/exit from killing the device owner. */
export async function startCodeProcess(request:WorkerRequest|ReporterWorkerRequest,ownership?:DeviceOwnership,entry:'worker'|'reporter-worker'='worker'){
 const launch=codeProcessBootstrap();
 const owned=await OwnedNativeProcess.start(process.execPath,[...launch.args,fileURLToPath(new URL(`./${entry}.js`,import.meta.url))],{stdio:['ignore','pipe','pipe','ipc'],serialization:'advanced',env:{...launch.env,...(process.versions.electron?{ELECTRON_RUN_AS_NODE:'1'}:{})}},ownership,'code_worker_'+crypto.randomUUID().replaceAll('-',''));
 return{owned,child:owned.child,start:()=>owned.child.send!({type:'init',request})};
}
