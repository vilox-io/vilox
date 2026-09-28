import {nativeAsset} from './native-assets.js';
import {execFile,spawn,type ChildProcess} from 'node:child_process';
import {promisify} from 'node:util';import {createServer} from 'node:net';
import {mkdtemp,readFile,writeFile,access,mkdir,chmod} from 'node:fs/promises';
import {existsSync,openSync,closeSync} from 'node:fs';import path from 'node:path';import os from 'node:os';import {randomUUID,createHash} from 'node:crypto';import {fileURLToPath} from 'node:url';
import {roleFor} from './roles.js';
import type {Device,Element,Observation,Action,CaptureSink} from './contracts.js';import type {Driver} from './driver.js';import {ActionRejectedError} from './errors.js';import {resolveFresh,selectElements,type Selector} from './locator.js';import {sameTargetRegion} from './pixels.js';import {id} from './identity.js';import {IosSimulatorDriver} from './ios-simulator.js';
const exec=promisify(execFile),sleep=(ms:number)=>new Promise(r=>setTimeout(r,ms));
function products(device:Pick<Device,'kind'>){return path.join(process.env.MTEST_IOS_WDA_ROOT??nativeAsset('ios-wda'),device.kind);}
export async function wdaAvailable(kind:Device['kind']){try{const root=products({kind}),m=JSON.parse(await readFile(path.join(root,'manifest.json'),'utf8'));await access(path.join(root,'Products',m.xctestrun));return true;}catch{return false;}}
export function physicalIosDevices(data:any,available:boolean):Device[]{return(data?.result?.devices??[]).filter((d:any)=>d.hardwareProperties?.reality==='physical'&&d.hardwareProperties?.platform==='iOS'&&d.hardwareProperties?.udid).map((d:any)=>({id:d.hardwareProperties.udid,name:d.deviceProperties?.name??'iPhone',platform:'ios',kind:'physical',status:d.connectionProperties?.tunnelState==='connected'&&d.connectionProperties?.pairingState==='paired'?(available?'device':'driver_unavailable'):'offline'}));}
export async function discoverPhysicalIos(){const data=JSON.parse((await exec('xcrun',['devicectl','list','devices','--json-output','-'],{timeout:15000,maxBuffer:4*1024*1024})).stdout);let available=await wdaAvailable('physical');try{await exec('iproxy',['--version'],{timeout:2000});}catch{available=false;}return physicalIosDevices(data,available);}
const bool=(x:any)=>x===true||x===1||x==='1';
export function wdaElements(tree:any):Element[]{const out:Element[]=[];function visit(n:any,parentId?:string){if(!n||typeof n!=='object')return;const r=n.rect;let parent=parentId;if(r&&[r.x,r.y,r.width,r.height].every(Number.isFinite)&&r.width>0&&r.height>0){const type=String(n.type??'').replace(/^XCUIElementType/,'');parent=String(out.length);const password=type==='SecureTextField';out.push({id:parent,parentId,role:roleFor(type),className:type,resourceId:n.rawIdentifier??'',description:password?'':n.label??'',text:password?'':String(type==='StaticText'?n.label??'':Object.hasOwn(n,'rawValue')?n.rawValue??'':n.value??''),password,placeholder:n.placeholderValue,enabled:bool(n.isEnabled),visible:bool(n.isVisible),focused:bool(n.isFocused),editable:['TextField','TextView','SearchField'].includes(type),scrollable:['ScrollView','Table','CollectionView'].includes(type),clickable:['Button','Cell','Link','Tab','Switch','TextField','TextView','SearchField','Image'].includes(type),bounds:[r.x,r.y,r.x+r.width,r.y+r.height]});}for(const c of n.children??[])visit(c,parent);}visit(tree);return out;}
export interface WdaTransport {call(method:string,route:string,body?:unknown):Promise<any>;close():Promise<void>}
class ManagedWda implements WdaTransport{
 constructor(private url:string,private token:string,private runner:ChildProcess,private forward:ChildProcess|undefined,readonly diagnostics:string){}
 async call(method:string,route:string,body?:unknown){if(this.runner.exitCode!==null||this.runner.signalCode!==null)throw Error('iOS runner exited; no replay');let response:Response;try{response=await fetch(this.url+route,{method,headers:{'Content-Type':'application/json','X-MTest-Token':this.token},...(body!==undefined?{body:JSON.stringify(body)}:{}),signal:AbortSignal.timeout(25000)});}catch{throw Error('iOS transport outcome unknown; no automatic replay');}const raw=await response.text();let data:any;try{data=JSON.parse(raw);}catch{throw Error(`iOS HTTP ${response.status}: invalid response`);}if(!response.ok||data.value?.error)throw Error('iOS '+(data.value?.error??response.status)+': '+(data.value?.message??'request failed'));return data;}
 async close(){try{await fetch(this.url+'/wda/shutdown',{headers:{'X-MTest-Token':this.token},signal:AbortSignal.timeout(2000)});}catch{}
  for(const process of [this.runner,this.forward]){if(!process||process.exitCode!==null||process.signalCode!==null)continue;process.kill('SIGTERM');await Promise.race([new Promise<void>(r=>process.once('exit',()=>r())),sleep(3000)]);if(process.exitCode===null&&process.signalCode===null)throw Error('iOS owned process still running; device lease retained');}
 }
}
async function freePort(){return await new Promise<number>((resolve,reject)=>{const server=createServer();server.once('error',reject);server.listen(0,'127.0.0.1',()=>{const p=(server.address() as import('node:net').AddressInfo).port;server.close(()=>resolve(p));});});}
async function installationInfo(device:Device,app:string){
 const info=JSON.parse((await exec('plutil',['-convert','json','-o','-',path.join(app,'Info.plist')])).stdout);
 const hash=createHash('sha256').update(await readFile(path.join(app,'_CodeSignature/CodeResources'))).update(await readFile(path.join(app,'embedded.mobileprovision'))).digest('hex');
 const apps=JSON.parse((await exec('xcrun',['devicectl','device','info','apps','--device',device.id,'--json-output','-'],{timeout:15000,maxBuffer:4*1024*1024})).stdout);
 return{bundleId:info.CFBundleIdentifier,hash,url:apps.result?.apps?.find((a:any)=>a.bundleIdentifier===info.CFBundleIdentifier)?.url};
}
function installationFile(device:Device){return path.join(process.env.MTEST_IOS_INSTALL_STATE??path.join(os.homedir(),'.mtest/ios-runner-installations'),createHash('sha256').update(device.id).digest('hex')+'.json');}
/** Records a runner installed and verified by an explicit preparation workflow. */
export async function recordIosInstallation(device:Device,app:string){const info=await installationInfo(device,app);if(!info.url)throw Error('Runner is not installed');const file=installationFile(device);await mkdir(path.dirname(file),{recursive:true,mode:0o700});await writeFile(file,JSON.stringify(info),{mode:0o600});return{bundleId:info.bundleId,recorded:true};}
async function preparePhysicalRunner(device:Device,app:string){const actual=await installationInfo(device,app);const saved=await readFile(installationFile(device),'utf8').then(x=>JSON.parse(x)).catch(()=>undefined);
 if(saved&&actual.url&&saved.url===actual.url&&saved.hash===actual.hash&&saved.bundleId===actual.bundleId)return actual.bundleId;
 await exec('xcrun',['devicectl','device','install','app','--device',device.id,app],{timeout:90000,maxBuffer:2*1024*1024});await recordIosInstallation(device,app);return actual.bundleId;
}
export async function startWda(device:Device):Promise<WdaTransport>{
 const root=products(device),manifest=JSON.parse(await readFile(path.join(root,'manifest.json'),'utf8')),work=await mkdtemp(path.join(os.tmpdir(),'mtest-wda-'));await chmod(work,0o700);
 const port=await freePort(),token=randomUUID()+randomUUID(),source=path.join(root,'Products',manifest.xctestrun);
 const run=JSON.parse((await exec('plutil',['-convert','json','-o','-',source])).stdout);
 const rewrite=(value:any):any=>typeof value==='string'?value.replaceAll('__TESTROOT__',path.join(root,'Products')):Array.isArray(value)?value.map(rewrite):value&&typeof value==='object'?Object.fromEntries(Object.entries(value).map(([k,v])=>[k,rewrite(v)])):value;
 const config=rewrite(run);let targets=0;const setEnv=(v:any)=>{if(!v||typeof v!=='object')return;if(v.TestBundlePath){v.EnvironmentVariables={...v.EnvironmentVariables,USE_PORT:String(port),USE_IP:'127.0.0.1',MTEST_WDA_TOKEN:token};targets++;}Object.values(v).forEach(x=>{if(x&&typeof x==='object')setEnv(x)});};setEnv(config);if(!targets)throw Error('No XCTest target found in WDA build');
 if(device.kind==='physical'){
   const prepare=async(v:any):Promise<void>=>{if(!v||typeof v!=='object')return;if(v.TestBundlePath){
     const app=v.TestHostPath,bundlePath=v.TestBundlePath;
     if(typeof app!=='string'||typeof bundlePath!=='string')throw Error('Missing physical test products');
     const bundleId=await preparePhysicalRunner(device,app);
     v.UseDestinationArtifacts=true;v.TestHostBundleIdentifier=bundleId;v.UITargetAppBundleIdentifier=bundleId;
     v.TestBundleDestinationRelativePath=bundlePath.startsWith('__TESTHOST__')?bundlePath:'__TESTHOST__/PlugIns/'+path.basename(bundlePath);
     delete v.TestBundlePath;delete v.TestHostPath;delete v.UITargetAppPath;delete v.DependentProductPaths;
     return;
   }for(const child of Object.values(v))if(child&&typeof child==='object')await prepare(child);};await prepare(config);
 }
 const local=path.join(work,'run.xctestrun');await writeFile(local,JSON.stringify(config),{mode:0o600});await exec('plutil',['-convert','xml1',local]);
 const diagnostics=path.join(work,'xcodebuild.log'),fd=openSync(diagnostics,'a',0o600),runner=spawn('xcodebuild',['test-without-building','-xctestrun',local,'-destination',`platform=${device.kind==='physical'?'iOS':'iOS Simulator'},id=${device.id}`,'-only-testing:WebDriverAgentRunner/UITestingUITests/testRunner','-parallel-testing-enabled','NO','-test-timeouts-enabled','NO','-resultBundlePath',path.join(work,'test.xcresult')],{stdio:['ignore',fd,fd]});closeSync(fd);
 let error:Error|undefined;runner.on('error',e=>{error=e;});let forward:ChildProcess|undefined;
 if(device.kind==='physical'){forward=spawn('iproxy',['-u',device.id,'-l','-s','127.0.0.1',`${port}:${port}`],{stdio:'ignore'});forward.on('error',e=>{error=e;});}
 const transport=new ManagedWda(`http://127.0.0.1:${port}`,token,runner,forward,diagnostics);
 try{const deadline=Date.now()+90000;while(Date.now()<deadline){if(error||runner.exitCode!==null||runner.signalCode!==null||forward?.exitCode!=null)break;try{const r=await fetch(`http://127.0.0.1:${port}/status`,{headers:{'X-MTest-Token':token},signal:AbortSignal.timeout(1500)});const json:any=await r.json();if(r.ok&&json.value?.ready===true)return transport;}catch{}await sleep(300);}throw Error('iOS runner not ready: '+(error?.message??(await readFile(diagnostics,'utf8')).slice(-2000)));}catch(e){await transport.close();throw e;}
}
const quoted=(s:string)=>'"'+s.replaceAll('\\','\\\\').replaceAll('"','\\"').replaceAll('\n','\\n')+'"';
export class IosDriver implements Driver{
 readonly validatesCurrentContext=true as const;
 private transport?:WdaTransport;private session='';private appId='';
 constructor(readonly device:Device,private factory:(device:Device)=>Promise<WdaTransport>=startWda){}
 private async call(method:string,route:string,body?:unknown){if(!this.transport)throw Error('iOS session not opened');return(await this.transport.call(method,route,body)).value;}
 private route(suffix:string){if(!this.session)throw Error('iOS session missing');return'/session/'+encodeURIComponent(this.session)+suffix;}
 async launch(appId:string,coldStart=false){this.transport??=await this.factory(this.device);if((await this.transport.call('GET','/wda/locked')).value===true)throw new ActionRejectedError('iPhone 已锁屏，请由持有人解锁后继续');const r=await this.transport.call('POST','/session',{capabilities:{alwaysMatch:{bundleId:appId,forceAppLaunch:coldStart,shouldTerminateApp:false,waitForIdleTimeout:2}}});this.session=r.sessionId??r.value?.sessionId;if(!this.session)throw Error('iOS session not established');this.appId=appId;await this.call('POST',this.route('/appium/settings'),{settings:{respectSystemAlerts:true}});}
 async observe(options:{screenshot?:boolean;tree?:boolean}={}):Promise<Observation>{const started=performance.now();if(await this.call('GET','/wda/locked')===true)throw new ActionRejectedError('iPhone 已锁屏，请由持有人解锁后继续');const active=await this.call('GET',this.route('/wda/activeAppInfo'));const before=options.tree===false?undefined:await this.call('GET',this.route('/source?format=json&excluded_attributes=accessible,nativeAccessibilityElement,traits,minValue,maxValue,frame,nativeFrame'));const size=before?.rect?.width>0&&before?.rect?.height>0?before.rect:await this.call('GET',this.route('/window/size'));let screenshot:string|undefined=options.screenshot===false?undefined:await this.call('GET',this.route('/screenshot'));const warnings:string[]=[];let tree=before;if(screenshot&&before){tree=await this.call('GET',this.route('/source?format=json&excluded_attributes=accessible,nativeAccessibilityElement,traits,minValue,maxValue,frame,nativeFrame'));if(JSON.stringify(tree)!==JSON.stringify(before)){screenshot=undefined;warnings.push('UI changed during screenshot capture; image discarded');}}
  const finalApp=await this.call('GET',this.route('/wda/activeAppInfo'));if(finalApp.bundleId!==active.bundleId)throw Error('Foreground changed during observation');const png=screenshot?Buffer.from(screenshot,'base64'):undefined;
  return{visibilityModel:'per-node',id:id('obs'),deviceId:this.device.id,appId:active.bundleId,at:new Date().toISOString(),width:size.width,height:size.height,tree:JSON.stringify(tree??{}),treeFormat:'json',treeSource:'mtest-wda',treeComplete:false,treeScope:'target-app-xctest-snapshot',elements:tree?wdaElements(tree):[],screenshot,screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),warnings,timings:{totalMs:performance.now()-started}};
 }
 private async find(target:Element){const type='XCUIElementType'+target.className;const terms=[`type == ${quoted(type)}`,`label == ${quoted(target.description)}`];if(target.resourceId)terms.push(`name == ${quoted(target.resourceId)}`);const candidates=await this.call('POST',this.route('/elements'),{using:'predicate string',value:terms.join(' AND ')});const matched:string[]=[];
  for(const candidate of candidates){const uuid=candidate['element-6066-11e4-a52e-4f735466cecf']??candidate.ELEMENT;if(!uuid)continue;const r=await this.call('GET',this.route(`/element/${uuid}/rect`));if([r.x,r.y,r.x+r.width,r.y+r.height].every((n,i)=>Math.abs(n-target.bounds[i]!)<4))matched.push(uuid);}
  if(matched.length!==1)throw new ActionRejectedError('iOS target changed or ambiguous');return matched[0]!;
 }
 private stableInputSelector(target:Element,obs:Observation,provided?:Selector):Selector{
  const selector:Selector={...provided,className:target.className,...(target.resourceId?{resourceId:target.resourceId}:{})};
  delete selector.text;delete selector.description;
  const matches=selectElements(obs.elements,selector);if(matches.length!==1||matches[0]!.id!==target.id)throw new ActionRejectedError('Input requires a stable unique locator or container scope before mutation');return selector;
 }
 private async confirm(selector:Selector,expected:string){
  const deadline=Date.now()+7000;
  do{const observation=await this.observe({screenshot:false});if(observation.appId!==this.appId)throw Error('iOS system interruption during text confirmation; observe before any further action');const matches=selectElements(observation.elements,selector);
   if(matches.length!==1||!matches[0]!.editable||matches[0]!.enabled===false)throw Error('Input target changed during confirmation; no replay');
   if(matches[0]!.text===expected)return matches[0]!;
   await sleep(80);
  }while(Date.now()<deadline);throw Error('iOS text readback mismatch; no replay');
 }

 async act(action:Action,obs:Observation){if(action.type==='observe')return;if(action.type==='wait'){await sleep(action.milliseconds);return;}if(action.type==='switch_context'){const current=await this.call('GET',this.route('/wda/activeAppInfo'));if(current.bundleId!==action.appId)throw new ActionRejectedError('Requested App is not foreground');this.appId=action.appId;return;}
  if(action.type==='back'||action.type==='background')throw new ActionRejectedError('iOS requires an explicit page navigation control');
  if(action.observationId!==obs.id||obs.deviceId!==this.device.id||Date.now()-Date.parse(obs.at)>30000)throw new ActionRejectedError('Stale iOS observation');const fresh=await this.observe({screenshot:false});if(fresh.appId!==obs.appId||fresh.width!==obs.width||fresh.height!==obs.height)throw new ActionRejectedError('App or display geometry changed');
  if(['tap','fill','long_press','double_tap'].includes(action.type)){
   if(!('elementId'in action))throw new ActionRejectedError('Missing target');const original=obs.elements.find(e=>e.id===action.elementId);if(!original)throw new ActionRejectedError('Unknown target');const target=resolveFresh(original,obs,fresh),uuid=await this.find(target);const base=`/element/${uuid}`;
   if(action.type==='fill'){if(!target.editable||target.password)throw new ActionRejectedError('Not an editable target');const selector=this.stableInputSelector(target,fresh,action.selector);await this.call('POST',this.route(base+'/clear'),{});const cleared=await this.confirm(selector,'');if(action.text){const currentUuid=await this.find(cleared);await this.call('POST',this.route(`/element/${currentUuid}/value`),{text:action.text});await this.confirm(selector,action.text);}}
   else if(action.type==='tap')await this.call('POST',this.route(base+'/click'),{});
   else await this.call('POST',this.route(`/wda/element/${uuid}/${action.type==='double_tap'?'doubleTap':'touchAndHold'}`),action.type==='long_press'?{duration:action.durationMs/1000}:{});
  }else if(action.type==='swipe'){
   // WDA's dragfromtoforduration holds first, then drags at XCTest's speed.
   // A W3C pointer move makes durationMs the actual motion duration instead.
   const point=(x:number,y:number)=>({x:Math.min(fresh.width-1,Math.round(x*fresh.width)),y:Math.min(fresh.height-1,Math.round(y*fresh.height))});
   await this.call('POST',this.route('/actions'),{actions:[{type:'pointer',id:'mtest-touch',parameters:{pointerType:'touch'},actions:[
    {type:'pointerMove',duration:0,origin:'viewport',...point(action.fromX,action.fromY)},
    {type:'pointerDown',button:0},
    {type:'pointerMove',duration:action.durationMs,origin:'viewport',...point(action.toX,action.toY)},
    {type:'pointerUp',button:0},
   ]}]});
  }
  else if(action.type==='open_url'){await this.call('POST',this.route('/url'),{url:action.url,bundleId:obs.appId});}
  else if(action.type==='tap_point'){if(!obs.screenshot)throw new ActionRejectedError('Pixel action requires screenshot');const visual=await this.observe({screenshot:true,tree:false});if(!visual.screenshot||visual.appId!==obs.appId||visual.width!==obs.width||visual.height!==obs.height||!sameTargetRegion(Buffer.from(obs.screenshot,'base64'),Buffer.from(visual.screenshot,'base64'),action.x,action.y))throw new ActionRejectedError('Pixel target changed');await this.call('POST',this.route('/wda/tap'),{x:action.x*visual.width,y:action.y*visual.height});}
  else throw new ActionRejectedError('Unsupported iOS action');
 }
 async reconnect(appId:string){if(!this.transport||!this.session)throw Error('iOS runner unavailable; open a new session');await this.transport.call('GET','/status');this.appId=appId;}
 async close(){if(!this.transport)return;await this.transport.close();this.transport=undefined;this.session='';}
 async startCapture(store:CaptureSink,runId:string){if(this.device.kind==='physical')throw new ActionRejectedError('iOS physical recording is not enabled');return new IosSimulatorDriver(this.device).startCapture(store,runId);}
}
