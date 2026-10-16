import {createHash,randomUUID} from 'node:crypto';
import {readFile,lstat} from 'node:fs/promises';
import {lstatSync,readFileSync} from 'node:fs';
import {spawn} from 'node:child_process';
import {performance} from 'node:perf_hooks';
import os from 'node:os';
import path from 'node:path';
import {z} from 'zod';
import {OwnedNativeProcess,type NativeProcessOwnership,type NativeSpawn} from './native-process.js';
import {nativeAssetsRoot,nativeAssetsIdentity} from './native-assets.js';
import {decodePng} from './pixels.js';
import {ScreenTextCaptureSchema,ScreenTextConfigSchema,type ScreenTextProvider,type ScreenTextRequest,type ScreenTextResult,type ScreenTextIssue} from './screen-text.js';
const sha=(bytes:Buffer|string)=>createHash('sha256').update(bytes).digest('hex');
const limits={imageBytes:16*1024*1024,outputBytes:1024*1024,stderrBytes:16384};
const hash=z.string().regex(/^[a-f0-9]{64}$/);
const line=z.object({text:z.string().min(1).max(8192),confidence:z.number().finite().min(0).max(1),geometry:z.enum(['full','clipped-to-image']),readonlyOnly:z.boolean(),rawBounds:z.object({x:z.number().finite(),y:z.number().finite(),width:z.number().finite().positive(),height:z.number().finite().positive()}).strict(),bounds:z.object({x:z.number().finite().nonnegative(),y:z.number().finite().nonnegative(),width:z.number().finite().positive(),height:z.number().finite().positive()}).strict()}).strict();
const response=z.object({protocolVersion:z.literal(1),status:z.literal('completed'),computeDevice:z.literal('cpu').optional(),hostVersion:z.string().regex(/^\d+\.\d+\.\d+$/),revision:z.number().int().positive(),config:ScreenTextConfigSchema,imageHash:hash,pixelWidth:z.number().int().positive().max(16384),pixelHeight:z.number().int().positive().max(16384),lines:z.array(line).max(2048)}).strict();
const failure=z.object({protocolVersion:z.literal(1),status:z.literal('failed'),code:z.enum(['INPUT_LIMIT','INPUT_INVALID','CONFIG_INVALID','REVISION_UNSUPPORTED','CAPABILITY_UNAVAILABLE','LANGUAGE_UNSUPPORTED','IMAGE_INVALID','RECOGNITION_FAILED','COMPUTE_UNAVAILABLE','LINE_LIMIT','TEXT_LIMIT','GEOMETRY_INVALID','OUTPUT_LIMIT'])}).strict();
const manifestSchema=z.object({schema:z.literal(1),kind:z.literal('vilox-host-screen-text'),protocolVersion:z.literal(1),provider:z.literal('apple-vision'),platform:z.literal('darwin'),arch:z.enum(['arm64','x64']),minimumMacOS:z.literal('13.0'),file:z.literal('vilox-screen-text'),sha256:hash,bytes:z.number().int().positive().max(64*1024*1024),architecture:z.enum(['arm64','x86_64']),sourceFiles:z.object({'host-ocr/main.swift':hash,'scripts/build-host-ocr.mjs':hash}).strict()}).strict();
export class ScreenTextError extends Error {
 constructor(readonly issue:ScreenTextIssue){super(issue.code);this.name='ScreenTextError';}
}
function problem(code:string,stage:ScreenTextIssue['stage'],nextAction:string){return new ScreenTextError({code,stage,nextAction});}
function validLineGeometry(row:z.infer<typeof line>,width:number,height:number){
 const raw=row.rawBounds;if(Math.abs(raw.x)>width||Math.abs(raw.y)>height||raw.width>width*2||raw.height>height*2)return false;
 const x=Math.max(0,raw.x),y=Math.max(0,raw.y),w=Math.min(width,raw.x+raw.width)-x,h=Math.min(height,raw.y+raw.height)-y;
 const clipped=raw.x<0||raw.y<0||raw.x+raw.width>width||raw.y+raw.height>height;
 return w>0&&h>0&&row.readonlyOnly===clipped&&row.geometry===(clipped?'clipped-to-image':'full')&&Math.abs(row.bounds.x-x)<=0.000001&&Math.abs(row.bounds.y-y)<=0.000001&&Math.abs(row.bounds.width-w)<=0.000001&&Math.abs(row.bounds.height-h)<=0.000001;
}
function canonical(config:ScreenTextRequest['config']){return JSON.stringify({languageCorrection:config.languageCorrection,languages:config.languages,minimumTextHeight:config.minimumTextHeight,provider:config.provider,recognitionLevel:config.recognitionLevel,revision:config.revision});}
export type ScreenTextProcessOwnership=NativeProcessOwnership & {retainProcess:NonNullable<NativeProcessOwnership['retainProcess']>};
export interface LocalScreenTextOptions {assetsRoot?:string;ownership?:ScreenTextProcessOwnership;spawn?:NativeSpawn;host?:{platform:string;arch:string;release:string};cleanupGraceMs?:number}
/** Host-only OCR. Inputs must already be authorized pixels from a current device-screen observation. */
export class LocalScreenTextProvider implements ScreenTextProvider {
 constructor(private readonly options:LocalScreenTextOptions={}){}
 async recognize(input:ScreenTextRequest):Promise<ScreenTextResult>{
  const {deadline,signal}=input,ownership=this.options.ownership;
  const started=performance.now(),wallStarted=Date.now(),budget=deadline-wallStarted,expires=started+Math.max(0,budget),expired=()=>performance.now()>=expires;
  const host=this.options.host??{platform:process.platform,arch:process.arch,release:os.release()};
  let config:ScreenTextRequest['config'],capture:ScreenTextRequest['capture'];
  try{config=ScreenTextConfigSchema.parse(input.config);capture=ScreenTextCaptureSchema.parse(input.capture);}catch{throw problem('SCREEN_TEXT_INPUT_INVALID','input','Provide an explicit supported OCR configuration and device-screen capture binding.');}
  if(!Number.isFinite(deadline)||budget>2147483647||!Buffer.isBuffer(input.png)||!input.png.length||input.png.length>limits.imageBytes)throw problem('SCREEN_TEXT_INPUT_LIMIT','input','Use one original bounded PNG and an absolute deadline.');
  const png=Buffer.from(input.png);
  let geometry:ReturnType<typeof decodePng>;
  try{geometry=decodePng(png);}catch{throw problem('SCREEN_TEXT_IMAGE_INVALID','input','Capture a fresh supported PNG from the selected device screen.');}
  const imageHash=sha(png),configHash=sha('vilox.screen-text.config.v1\n'+canonical(config));
  const timing={totalMs:0,validationMs:performance.now()-started,assetsMs:0,recognitionMs:0,cleanupMs:0};
  const base:ScreenTextResult={protocolVersion:1,resultId:'screen_text_'+randomUUID(),scope:'screen_text',source:'apple-vision',status:'failed',imageHash,configHash,config,capture,pixelWidth:geometry.width,pixelHeight:geometry.height,host,lines:[],truncated:false,timings:timing,limitations:['OCR is visual text evidence, not native semantics or complete-tree coverage.','Zero recognized lines do not prove text absence.','Confidence is a provider estimate; no business verdict is implied.','Clipped-to-image text is readonly evidence; it cannot authorize input or full content claims.']};
  const finish=(value:Partial<ScreenTextResult>)=>Object.assign(base,value,{timings:{...timing,totalMs:performance.now()-started}});
  if(host.platform!=='darwin'||!['arm64','x64'].includes(host.arch))return finish({status:'unavailable',issue:{code:'SCREEN_TEXT_HOST_UNSUPPORTED',stage:'host',nextAction:'Use a supported macOS host with a shipped Apple Vision helper.'}});
  if(!/^\d+\.\d+\.\d+$/.test(host.release)||Number(host.release.split('.')[0])<22)return finish({status:'unavailable',issue:{code:'SCREEN_TEXT_OS_UNSUPPORTED',stage:'host',nextAction:'Use macOS 13 or newer with a supported Apple Vision helper.'}});
  if(!ownership)return finish({issue:{code:'SCREEN_TEXT_OWNERSHIP_REQUIRED',stage:'host',nextAction:'Bind the provider to the current session NativeProcessOwnership before starting host OCR.'}});
  if(typeof ownership.retainProcess!=='function')return finish({issue:{code:'SCREEN_TEXT_RETENTION_REQUIRED',stage:'host',nextAction:'Register the original host ChildProcess cleanup with the current session before starting OCR.'}});
  if(ownership.deviceId&&ownership.deviceId!==capture.deviceId)return finish({issue:{code:'SCREEN_TEXT_OWNERSHIP_MISMATCH',stage:'input',nextAction:'Use the selected device session ownership and its own capture evidence.'}});
  if(signal?.aborted||expired())return finish({issue:{code:signal?.aborted?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_DEADLINE',stage:'input',nextAction:'Request a fresh observation with a new bounded budget.'}});
  const root=this.options.assetsRoot??nativeAssetsRoot(),directory=path.join(root,'host-ocr','darwin-'+host.arch),file=path.join(directory,'vilox-screen-text');
  let helperStamp:string,helperSha:string;
  const measure=async()=>{const stat=await lstat(file,{bigint:true});if(!stat.isFile()||stat.isSymbolicLink()||stat.size>64n*1024n*1024n||(stat.mode&0o111n)===0n)throw Error('asset');const data=await readFile(file);const after=await lstat(file,{bigint:true});const stamp=[stat.dev,stat.ino,stat.size,stat.mtimeNs,stat.ctimeNs,stat.mode].join(':');if(stamp!==[after.dev,after.ino,after.size,after.mtimeNs,after.ctimeNs,after.mode].join(':'))throw Error('changed');return{stamp,sha256:sha(data),bytes:data.length};};
  const assetStarted=performance.now();
  try{
   const identity=await nativeAssetsIdentity(root),manifest=manifestSchema.parse(JSON.parse(await readFile(path.join(directory,'manifest.json'),'utf8'))),measured=await measure();
   if(manifest.arch!==host.arch||manifest.architecture!==(host.arch==='x64'?'x86_64':'arm64')||measured.sha256!==manifest.sha256||measured.bytes!==manifest.bytes)throw Error('identity');
   timing.assetsMs=performance.now()-assetStarted;helperStamp=measured.stamp;helperSha=measured.sha256;base.helperSha256=helperSha;base.assetsDigest=identity.digest;
  }catch{timing.assetsMs=performance.now()-assetStarted;return finish({status:'unavailable',issue:{code:'SCREEN_TEXT_ASSET_INVALID',stage:'asset',nextAction:'Build and stage the host OCR asset with its current verified inventory; do not compile during a device request.'}});}
  if(signal?.aborted||expired())return finish({issue:{code:signal?.aborted?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_DEADLINE',stage:'input',nextAction:'Request a fresh observation with a new bounded budget.'}});
  const recognizeStarted=performance.now();
  const envelope=Buffer.from(JSON.stringify({protocolVersion:1,operation:'recognize',config,pngBase64:png.toString('base64')}));
  let owned:OwnedNativeProcess|undefined,timer:ReturnType<typeof setTimeout>|undefined,output=Buffer.alloc(0),stderrSize=0,exitCode:number|null=null;
  let settle:(error?:ScreenTextError)=>void=()=>{};
  const completion=new Promise<void>((resolve,reject)=>{settle=error=>error?reject(error):resolve();});void completion.catch(()=>{});
  const abort=()=>settle(problem('SCREEN_TEXT_CANCELLED','recognition','Request a fresh observation after cancellation.'));
  signal?.addEventListener('abort',abort,{once:true});
  timer=setTimeout(()=>settle(problem('SCREEN_TEXT_DEADLINE','recognition','Request a fresh observation with sufficient remaining budget.')),Math.max(0,expires-performance.now()));
  let result:Partial<ScreenTextResult>;
  try{
   owned=await OwnedNativeProcess.start(file,[],{stdio:['pipe','pipe','pipe']},ownership,'screen-text-'+randomUUID(),child=>{
    child.stdout?.on('data',(chunk:Buffer)=>{if(output.length+chunk.length>limits.outputBytes)settle(problem('SCREEN_TEXT_OUTPUT_LIMIT','recognition','Use a smaller screenshot or recognition region in a supported future API.'));else output=Buffer.concat([output,chunk]);});
    child.stderr?.on('data',(chunk:Buffer)=>{stderrSize+=chunk.length;if(stderrSize>limits.stderrBytes)settle(problem('SCREEN_TEXT_STDERR_LIMIT','recognition','Inspect the host OCR installation; output is withheld.'));});
    child.once('error',()=>settle(problem('SCREEN_TEXT_SPAWN_FAILED','host','Repair the shipped host OCR executable.')));
    child.once('close',code=>{exitCode=code;settle();});
    child.stdin?.on('error',()=>settle(problem('SCREEN_TEXT_INPUT_WRITE_FAILED','recognition','Capture a fresh frame after checking the host OCR helper.')));
   },[],(command,args,options)=>{if(signal?.aborted||expired())throw problem(signal?.aborted?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_DEADLINE','recognition','Request a fresh observation with a new budget.');const current=lstatSync(file,{bigint:true}),stamp=[current.dev,current.ino,current.size,current.mtimeNs,current.ctimeNs,current.mode].join(':');if(stamp!==helperStamp||sha(readFileSync(file))!==helperSha)throw problem('SCREEN_TEXT_ASSET_CHANGED','asset','Restage the verified helper before recognition.');if(signal?.aborted||expired())throw problem(signal?.aborted?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_DEADLINE','recognition','Request a fresh observation with a new budget.');return(this.options.spawn??spawn)(command,args,options);});
   if(signal?.aborted)throw problem('SCREEN_TEXT_CANCELLED','recognition','Request a fresh observation after cancellation.');
   if(expired())throw problem('SCREEN_TEXT_DEADLINE','recognition','Request a fresh observation with a new budget.');
   owned.child.stdin?.end(envelope);
   await completion;
   if(signal?.aborted||expired())throw problem('SCREEN_TEXT_LATE_RESULT','recognition','Discard late text and capture a fresh observation.');
   let decoded:unknown;try{decoded=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(output));}catch{throw problem('SCREEN_TEXT_OUTPUT_INVALID','recognition','Repair the host OCR helper protocol; no text was accepted.');}
   const rejected=failure.safeParse(decoded);
   if(rejected.success)throw problem(rejected.data.code,'recognition',rejected.data.code==='LANGUAGE_UNSUPPORTED'||rejected.data.code==='REVISION_UNSUPPORTED'?'Choose an explicitly supported Apple Vision language/revision.':'Check the host OCR configuration and capture a fresh frame.');
   const parsed=response.safeParse(decoded);
   if(exitCode!==0||!parsed.success)throw problem('SCREEN_TEXT_OUTPUT_INVALID','recognition','Repair the host OCR helper protocol; no text was accepted.');
   const value=parsed.data;
   if(value.imageHash!==imageHash||canonical(value.config)!==canonical(config)||value.revision!==config.revision||value.pixelWidth!==geometry.width||value.pixelHeight!==geometry.height||value.lines.some(row=>Buffer.byteLength(row.text)>8192||!validLineGeometry(row,geometry.width,geometry.height)))throw problem('SCREEN_TEXT_IDENTITY_INVALID','recognition','Discard text and capture a fresh frame with the verified helper.');
   result={status:'completed',engine:{revision:value.revision,hostVersion:value.hostVersion,...(value.computeDevice?{computeDevice:value.computeDevice}:{})},lines:value.lines.map((row,index)=>({...row,id:base.resultId+'_'+index}))};
  }catch(error){result={status:'failed',issue:error instanceof ScreenTextError?error.issue:error instanceof AggregateError?{code:'SCREEN_TEXT_CLEANUP_UNCONFIRMED',stage:'cleanup',nextAction:'Retain the host OCR ownership record and resolve its cleanup before subsequent input.'}:{code:'SCREEN_TEXT_HOST_FAILED',stage:'host',nextAction:'Check the shipped OCR helper and its ownership journal; no text was accepted.'}};}
  finally{timing.recognitionMs=performance.now()-recognizeStarted;clearTimeout(timer);signal?.removeEventListener('abort',abort);}
  const cleanupStarted=performance.now();
  if(owned)try{await owned.stop('SIGTERM',this.options.cleanupGraceMs??3000,this.options.cleanupGraceMs??2000);}catch{timing.cleanupMs=performance.now()-cleanupStarted;return finish({status:'failed',issue:{code:'SCREEN_TEXT_CLEANUP_UNCONFIRMED',stage:'cleanup',nextAction:'Retain the host OCR ownership record and resolve its cleanup before subsequent input.'}});}
  timing.cleanupMs=performance.now()-cleanupStarted;
  try{const after=await measure();if(after.sha256!==helperSha||after.stamp!==helperStamp)throw Error('changed');}catch{return finish({issue:{code:'SCREEN_TEXT_ASSET_CHANGED',stage:'asset',nextAction:'Discard text and restage the verified host OCR executable.'}});}
  if(result!.status==='completed'&&(signal?.aborted||expired()))return finish({status:'failed',issue:{code:signal?.aborted?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_LATE_RESULT',stage:'recognition',nextAction:'Discard late text and capture a fresh observation.'}});
  return finish(result!);
 }
}
