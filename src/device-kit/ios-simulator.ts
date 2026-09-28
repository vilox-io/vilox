import {registerPreview} from './preview.js';
import {targetRect} from './viewport.js';
import {roleFor} from './roles.js';
import {sameTargetRegion} from './pixels.js';
import {createConnection,type Socket} from 'node:net';
import {resolveFresh} from './locator.js';
import {spawn,type ChildProcess} from 'node:child_process';
import {promisify} from 'node:util';
import {execFile} from 'node:child_process';
import {closeSync,existsSync,openSync} from 'node:fs';
import {access,mkdir,mkdtemp,readFile,readdir,rm,stat} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {fileURLToPath} from 'node:url';
import {randomUUID} from 'node:crypto';
import {ActionSchema,type Action,type Device,type Element,type Observation,type CaptureSink} from './contracts.js';
import {ActionRejectedError,type Driver} from './driver.js';
import {id} from './identity.js';

const exec=promisify(execFile);
const sleep=(ms:number)=>new Promise(resolve=>setTimeout(resolve,ms));
const runnerBundle='dev.mtest.bridge.tests.xctrunner';
const bridges=new Map<string,Promise<IosBridge>>();

function productsRoot(){
  if(process.env.MTEST_IOS_HELPER_PRODUCTS)return process.env.MTEST_IOS_HELPER_PRODUCTS;
  const here=path.dirname(fileURLToPath(import.meta.url));
  const candidates=['../../bin/ios-helper/Products','../../../bin/ios-helper/Products'].map(relative=>path.resolve(here,relative));
  return candidates.find(candidate=>existsSync(candidate))??candidates[0]!;
}
export async function iosHelperAvailable(){
  try{
    const root=productsRoot(),runFile=(await readdir(root)).find(name=>name.endsWith('.xctestrun'));
    if(!runFile)return false;
    await Promise.all([runFile,'Debug-iphonesimulator/MTestBridgeHost.app','Debug-iphonesimulator/MTestBridgeUITests-Runner.app'].map(name=>access(path.join(root,name))));
    return true;
  }catch{return false;}
}

async function simctl(args:string[],timeout=15000){const result=await exec('xcrun',['simctl',...args],{timeout,maxBuffer:4*1024*1024});return result.stdout.trim();}
export async function iosSimulatorAppInstalled(deviceId:string,bundleId:string){
  if(!/^[A-Za-z0-9.-]+$/.test(bundleId))throw new Error('iOS Bundle ID 无效');
  try{await simctl(['get_app_container',deviceId,bundleId,'app']);return true;}catch{return false;}
}

interface BridgeResponse {ok:boolean;error?:string;bundleId?:string;width?:number;height?:number;tree?:unknown;screenshot?:string;treeComplete?:boolean}
interface BridgeLike {reconnect?:()=>Promise<void>;request(command:string,payload?:Record<string,unknown>,timeoutMs?:number):Promise<BridgeResponse>}

class IosBridge implements BridgeLike {
  private broken=false;private hadError=false;
  private socket?:Socket;private buffer="";private pending=new Map<string,{resolve:(value:BridgeResponse)=>void;reject:(error:Error)=>void}>();
  constructor(readonly deviceId:string,readonly child:ChildProcess,readonly folder:string,readonly diagnostics:string,readonly runnerPid:number,readonly port:number,private token:string){}
  private async waitForExit(){
    if(this.child.exitCode===null&&this.child.signalCode===null)await Promise.race([new Promise<void>(resolve=>this.child.once('exit',()=>resolve())),sleep(2500)]);
    return this.child.exitCode!==null||this.child.signalCode!==null;
  }
  private async cleanup(){if(await this.waitForExit()&&!this.broken&&!this.hadError)await rm(path.dirname(this.diagnostics),{recursive:true,force:true}).catch(()=>{});}
  async request(command:string,payload:Record<string,unknown>={},timeoutMs=30000):Promise<BridgeResponse>{
    if(this.broken||this.child.exitCode!==null||this.child.signalCode!==null)throw new Error('iOS 测试 Runner 已退出，停止向未知状态的设备发送动作');
    if(!this.socket){
      const socket=createConnection({host:'127.0.0.1',port:this.port});this.socket=socket;socket.setEncoding('utf8');
      const failed=(error:Error)=>{if(this.socket!==socket)return;this.broken=true;for(const item of this.pending.values())item.reject(error);this.pending.clear();};
      socket.on('error',failed);socket.on('close',()=>failed(new Error('iOS Runner connection closed; action outcome unknown')));
      socket.on('data',chunk=>{
        if(this.socket!==socket)return;
        this.buffer+=chunk.toString();if(this.buffer.length>48*1024*1024){socket.destroy(new Error('iOS response too large'));return;}
        let newline;while((newline=this.buffer.indexOf('\n'))>=0){const line=this.buffer.slice(0,newline);this.buffer=this.buffer.slice(newline+1);try{const value=JSON.parse(line);const item=this.pending.get(value.id);if(item){this.pending.delete(value.id);item.resolve(value);}}catch{socket.destroy(new Error('Invalid iOS response'));}}
      });
    }
    const requestId=randomUUID();
    let timer:ReturnType<typeof setTimeout>|undefined;
    try{
      const value=await new Promise<BridgeResponse>((resolve,reject)=>{
        this.pending.set(requestId,{resolve,reject});
        timer=setTimeout(()=>{this.pending.delete(requestId);this.broken=true;this.socket?.destroy();this.child.kill('SIGTERM');bridges.delete(this.deviceId);reject(new Error('iOS command timed out; action outcome unknown, no replay'));},timeoutMs);
        this.socket!.write(JSON.stringify({...payload,protocol:1,id:requestId,token:this.token,command,deadline:Date.now()+timeoutMs})+'\n');
      });
      if(!value.ok)throw new Error(`iOS Runner ${command}: ${value.error??'unknown'}`);
      return value;
    }catch(error){this.hadError=true;throw error;}finally{if(timer)clearTimeout(timer);this.pending.delete(requestId);}
  }

  async reconnect(){
    if(this.child.exitCode!==null||this.child.signalCode!==null)throw new Error('iOS Runner 已退出，请创建新运行；不会重启目标 App 或重放动作');
    if(this.pending.size)throw new Error('iOS command still in flight');
    const old=this.socket;this.socket=undefined;old?.destroy();this.buffer='';this.broken=false;
  }

  async close(){
    if(this.child.exitCode===null&&!this.broken)await this.request('shutdown',{},1500).catch(()=>{});
    if(this.child.exitCode===null)this.child.kill('SIGTERM');
    this.socket?.destroy();await this.cleanup();
  }
}

async function startBridge(deviceId:string):Promise<IosBridge>{
  const root=productsRoot(),runFile=(await readdir(root)).find(name=>name.endsWith('.xctestrun'));
  if(!runFile)throw new Error('缺少 MTest 自有 iOS Runner；请先执行 npm run build:ios-helper');
  const work=await mkdtemp(path.join(os.tmpdir(),'mtest-ios-'));
  const diagnostics=path.join(work,'xcodebuild.log'),fd=openSync(diagnostics,'a',0o600);
  const started=Date.now();
  const child=spawn('xcodebuild',['test-without-building','-xctestrun',path.join(root,runFile),'-destination',`platform=iOS Simulator,id=${deviceId}`,'-only-testing:MTestBridgeUITests/BridgeUITests/testBridge','-parallel-testing-enabled','NO','-test-timeouts-enabled','NO','-resultBundlePath',path.join(work,'test.xcresult')],{stdio:['ignore',fd,fd]});
  let spawnError:Error|undefined;child.on('error',error=>{spawnError=error;});
  closeSync(fd);
  const deadline=Date.now()+120000;
  while(Date.now()<deadline){
    if(spawnError||child.exitCode!==null||child.signalCode!==null)break;
    try{
      const folder=path.join(await simctl(['get_app_container',deviceId,runnerBundle,'data'],2500),'Documents/mtest-bridge');
      const ready=path.join(folder,'ready.json'),info=JSON.parse(await readFile(ready,'utf8'));
      if(info.protocol===1&&Number.isSafeInteger(info.pid)&&info.pid>0&&Number.isInteger(info.port)&&info.port>0&&info.port<65536&&typeof info.token==='string'&&(await stat(ready)).mtimeMs>=started)return new IosBridge(deviceId,child,folder,diagnostics,info.pid,info.port,info.token);
    }catch{}
    await sleep(250);
  }
  if(child.exitCode===null)child.kill('SIGTERM');
  const tail=(await readFile(diagnostics,'utf8').catch(()=>'')).slice(-1800);
  throw new Error('MTest iOS Runner 未就绪：'+(spawnError?.message??tail));
}

async function bridgeFor(deviceId:string){
  let pending=bridges.get(deviceId);
  if(!pending){pending=startBridge(deviceId).catch(error=>{bridges.delete(deviceId);throw error;});bridges.set(deviceId,pending);}
  return pending;
}
export async function closeIosBridges(){
  const active=[...bridges.values()];bridges.clear();
  await Promise.allSettled(active.map(async pending=>(await pending).close()));
}

function elements(tree:unknown):Element[]{
  const result:Element[]=[];
  const visit=(node:any,parentId?:string)=>{
    if(!node||typeof node!=='object')return;
    const frame=node.frame;let childParent=parentId;
    if(frame&&[frame.x,frame.y,frame.width,frame.height].every(Number.isFinite)&&frame.width>0&&frame.height>0){
      childParent=String(result.length);
      const type=String(node.type??''),label=String(node.label??''),value=String(node.value??'');
      result.push({password:type==='SecureTextField',role:roleFor(type),parentId,enabled:typeof node.enabled==='boolean'?node.enabled:undefined,selected:typeof node.selected==='boolean'?node.selected:undefined,visible:typeof node.visible==='boolean'?node.visible:undefined,id:String(result.length),text:type==='StaticText'?label:value,description:label,placeholder:node.placeholder,resourceId:String(node.identifier??''),className:type,clickable:/^(Button|Cell|Link|Tab|Switch|TextField|SearchField|Image)$/.test(type),bounds:[frame.x,frame.y,frame.x+frame.width,frame.y+frame.height]});
    }
    if(Array.isArray(node.children))node.children.forEach((child:any)=>visit(child,childParent));
  };
  visit(tree);return result;
}

export class IosSimulatorDriver implements Driver {
  private appId='';
  constructor(readonly device:Device,private getBridge:()=>Promise<BridgeLike>=()=>bridgeFor(device.id)){
    if(device.platform!=='ios'||device.kind!=='simulator')throw new Error('仅 iOS 模拟器可使用 MTest 自有 Runner');
  }
  async reconnect(appId:string){
    const existing=bridges.get(this.device.id);if(!existing)throw new Error('iOS Runner 已失效，请创建新运行；不会自动启动新 Runner');
    const bridge=await existing;
    await bridge.reconnect();this.appId=appId;
  }
  async appIdentity(appId:string){
    if(!/^[A-Za-z0-9.-]+$/.test(appId))throw new Error('Invalid bundle ID');
    const folder=await simctl(['get_app_container',this.device.id,appId,'app']);
    const result=await exec('plutil',['-convert','json','-o','-',path.join(folder,'Info.plist')],{timeout:5000,maxBuffer:1024*1024});
    const info=JSON.parse(result.stdout);return{appId,bundleId:info.CFBundleIdentifier,version:info.CFBundleShortVersionString,build:info.CFBundleVersion};
  }
  async launch(appId:string,coldStart=false){
    if(!/^[A-Za-z0-9.-]+$/.test(appId))throw new Error('iOS Bundle ID 无效');
    await (await this.getBridge()).request('launch',{bundleId:appId,coldStart},60000);
    this.appId=appId;
  }
  async observe(options:{screenshot?:boolean;tree?:boolean}={}):Promise<Observation>{
    if(!this.appId)throw new Error('iOS 目标 App 尚未启动');
    const started=performance.now();
    const data=await (await this.getBridge()).request('snapshot',{bundleId:this.appId,screenshot:options.screenshot!==false,tree:options.tree!==false},30000);
    if(![this.appId,'com.apple.springboard'].includes(data.bundleId??'')||!Number.isFinite(data.width)||!Number.isFinite(data.height)||!data.width||!data.height)throw new Error('iOS Runner 返回了不匹配的 App 或屏幕');
    if(options.tree!==false&&(!data.tree||typeof data.tree!=='object'))throw new Error('iOS Runner 未返回请求的界面树');
    if(options.screenshot!==false&&!data.screenshot)throw new Error('iOS Runner 未返回请求的截图');
    const png=data.screenshot?Buffer.from(data.screenshot,'base64'):undefined;
    if(png&&(png.length<24||png.toString('hex',0,8)!=='89504e470d0a1a0a'))throw new Error('iOS 截图不是有效 PNG');
    return{treeComplete:options.tree!==false&&data.treeComplete===true,treeScope:'target-app-accessibility',captureStartedAt:new Date(Date.now()-(performance.now()-started)).toISOString(),captureEndedAt:new Date().toISOString(),screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),id:id('obs'),deviceId:this.device.id,at:new Date().toISOString(),appId:data.bundleId!,width:data.width,height:data.height,screenshot:data.screenshot,tree:JSON.stringify(data.tree??{}),treeFormat:'json',treeSource:'mtest-xctest',elements:elements(data.tree),timings:{totalMs:Math.round(performance.now()-started)}};
  }
  async act(input:Action,observed:Observation){
    const action=ActionSchema.parse(input);
    if(action.type==='observe')return;
    if(action.type==='wait'){await sleep(action.milliseconds);return;}
    if(action.observationId!==observed.id||observed.deviceId!==this.device.id)throw new ActionRejectedError('Stale or foreign iOS observation');
    if(Date.now()-Date.parse(observed.at)>30000)throw new ActionRejectedError('iOS observation expired; observe again');
    if(action.type==='open_url')throw new ActionRejectedError('Legacy diagnostic Runner does not support URL navigation');
    if(action.type==='background')throw new ActionRejectedError('iOS 后台生命周期操作尚未接通');
    const bridge=await this.getBridge();
    if(action.type==='switch_context'){const previous=this.appId;this.appId=action.appId;try{await this.observe({screenshot:false});return;}catch(e){this.appId=previous;throw e;}}
    if(action.type==='tap'||action.type==='fill'||action.type==='long_press'||action.type==='double_tap'){
      const target=observed.elements.find(e=>e.id===action.elementId);if(!target)throw new ActionRejectedError('Unknown iOS element');
      const fresh=await this.observe({screenshot:false});
      const chosen=resolveFresh(target,observed,fresh);
      const [x1,y1,x2,y2]=targetRect(chosen,fresh)!;
      if(action.type==='fill'){
        if(!chosen.resourceId||fresh.elements.filter(e=>e.resourceId===chosen.resourceId).length!==1)throw new ActionRejectedError('iOS fill needs a unique accessibility identifier');
        const payload={bundleId:observed.appId,identifier:chosen.resourceId,bounds:chosen.bounds,text:action.text};
        const confirm=async(expected:string)=>{const deadline=Date.now()+5000;do{const current=await this.observe({screenshot:false});const matches=current.elements.filter(e=>e.resourceId===chosen.resourceId);if(matches.length!==1)throw new Error('Fill target changed');if(matches[0]!.text===expected||(!expected&&matches[0]!.text===matches[0]!.placeholder))return;await sleep(100);}while(Date.now()<deadline);throw new Error('iOS text not confirmed; action is not replayed')};
        await bridge.request('clear',payload);await confirm('');
        if(action.text){await bridge.request('fill_text',payload);await confirm(action.text)}
        return;
      }
      await bridge.request(action.type,{bundleId:observed.appId,x:(x1+x2)/2,y:(y1+y2)/2,identifier:chosen.resourceId,bounds:chosen.bounds,...('text'in action?{text:action.text}:{}),...('durationMs'in action?{duration:action.durationMs/1000}:{})});
    }else if(action.type==='tap_point'){
      if(!observed.screenshot)throw new ActionRejectedError('iOS pixel target needs a screenshot');
      const fresh=await this.observe({screenshot:true,tree:false});
      if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height||!fresh.screenshot||!sameTargetRegion(Buffer.from(observed.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),action.x,action.y))throw new ActionRejectedError('iOS screen changed; observe again');
      await bridge.request('tap',{bundleId:observed.appId,x:Math.min(observed.width-1,action.x*observed.width),y:Math.min(observed.height-1,action.y*observed.height)});
    }else if(action.type==='swipe')await bridge.request('swipe',{bundleId:observed.appId,x1:Math.min(observed.width-1,action.fromX*observed.width),y1:Math.min(observed.height-1,action.fromY*observed.height),x2:Math.min(observed.width-1,action.toX*observed.width),y2:Math.min(observed.height-1,action.toY*observed.height),duration:action.durationMs/1000});
    else if(action.type==='type')await bridge.request('type',{bundleId:observed.appId,text:action.text});
    else if(action.type==='back')throw new ActionRejectedError('iOS 没有统一返回键，请观察并点击页面返回控件');
  }
  async startCapture(store:CaptureSink,runId:string){
    const relative=`runs/${runId}/${id('recording')}.mp4`,local=store.file(relative);
    await mkdir(path.dirname(local),{recursive:true,mode:0o700});
    const previewFolder=await mkdtemp(path.join(os.tmpdir(),'mtest-preview-')),previewFile=path.join(previewFolder,'frame.jpg');
    let unregister:()=>Promise<void>;
    try{unregister=registerPreview(this.device.id,runId,async()=>{try{await exec('xcrun',['simctl','io',this.device.id,'screenshot','--type=jpeg',previewFile],{timeout:5000,maxBuffer:64000});return await readFile(previewFile);}finally{await rm(previewFile,{force:true});}});}catch(e){await rm(previewFolder,{recursive:true,force:true});throw e;}
    const video=spawn('xcrun',['simctl','io',this.device.id,'recordVideo','--codec=h264','--force',local],{stdio:['ignore','ignore','pipe']});
    let error='';video.on('error',e=>{error=e.message});video.stderr?.on('data',chunk=>{error=(error+chunk.toString()).slice(-1000);});
    try{await store.event(runId,'capture_started',{source:'simctl',recordingLimitSeconds:null});}catch(e){await unregister();await rm(previewFolder,{recursive:true,force:true});video.kill('SIGTERM');throw e;}
    return async()=>{
      await unregister();await rm(previewFolder,{recursive:true,force:true});
      if(video.exitCode===null)video.kill('SIGINT');
      if(video.exitCode===null)await Promise.race([new Promise<void>(resolve=>video.once('exit',()=>resolve())),sleep(5000)]);
      if(video.exitCode===null&&video.signalCode===null){video.kill('SIGKILL');await store.event(runId,'capture_warning',{message:'Recording did not close within deadline',evidenceMissing:'video_end'});return[];}
      try{const size=(await stat(local)).size;if(size<32)throw new Error('empty recording');await store.event(runId,'video_coverage',{path:relative,bytes:size});return[relative];}
      catch(e){await store.event(runId,'capture_warning',{message:error||String(e),evidenceMissing:'video'});return[];}
    };
  }
}
