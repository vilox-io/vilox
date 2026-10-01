import {spawn,type ChildProcess} from 'node:child_process';
import {createHash,randomBytes,randomInt} from 'node:crypto';
import {readFile,lstat} from 'node:fs/promises';
import {createConnection,createServer,type Socket} from 'node:net';
import {StringDecoder} from 'node:string_decoder';
import {unzipSync} from 'fflate';
import {hdc,hdcPath} from './harmony-transport.js';
import {nativeAsset} from './native-assets.js';
import {captureHarmonyArtifact} from './harmony-official.js';
import {ActionRejectedError} from './errors.js';
import type {Element} from './contracts.js';
import type {Selector} from './locator.js';
import type {HarmonyControl} from './harmony-control.js';

interface RunnerReply {id:number;ok:boolean;protocol?:number;found?:boolean;bounds?:{left:number;top:number;right:number;bottom:number};text?:string;error?:string}
interface RunnerManifest {protocol:number;kind:string;bundleName:string;versionCode:number;files:Record<string,{bytes:number;sha256:string}>}
const bundle='dev.vela.run';
const files=['entry-main.hap','entry-test.hap'] as const;

function hapIdentity(bytes:Buffer,module:string){
  let metadata:any;
  try{
    const entry=unzipSync(bytes)['module.json'];
    if(!entry)throw Error('module.json missing');
    metadata=JSON.parse(Buffer.from(entry).toString('utf8'));
  }
  catch{throw Error(`Vela Run ${module} is not a valid HAP`);}
  if(metadata.app?.bundleName!==bundle||metadata.module?.name!==module)throw Error(`Vela Run ${module} identity mismatch`);
}

/** Verify the pair as one release; never mix a host HAP and test HAP from different builds. */
export async function harmonyRunnerAssets(kind:'simulator'|'physical'){
  const root=nativeAsset('harmony-runner',kind),manifest=JSON.parse(await readFile(root+'/manifest.json','utf8')) as RunnerManifest;
  if(manifest.protocol!==1||manifest.kind!==kind||manifest.bundleName!==bundle||!Number.isSafeInteger(manifest.versionCode)||manifest.versionCode<1||
     Object.keys(manifest.files??{}).sort().join(',')!==[...files].sort().join(','))throw Error('Vela Run HAP manifest is invalid');
  const paths:Record<string,string>={};
  for(const [index,name] of files.entries()){
    const item=manifest.files[name],file=root+'/'+name,stat=await lstat(file);
    if(stat.isSymbolicLink()||!stat.isFile())throw Error(`Vela Run ${name} is not a regular HAP`);
    const bytes=await readFile(file);
    if(bytes.length!==item?.bytes||createHash('sha256').update(bytes).digest('hex')!==item.sha256)throw Error(`Vela Run ${name} checksum mismatch`);
    hapIdentity(bytes,index===0?'entry':'entry_test');paths[name]=file;
  }
  return{bundle,versionCode:manifest.versionCode,main:paths[files[0]]!,test:paths[files[1]]!};
}

async function freePort(){
  const server=createServer();
  await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});
  const port=(server.address() as import('node:net').AddressInfo).port;
  await new Promise<void>(resolve=>server.close(()=>resolve()));
  return port;
}

/** One in-flight JSON-line RPC. On a lost response, the channel is poisoned and no action is replayed. */
export class HarmonyRunnerWire {
  private pending?:{id:number;resolve:(reply:RunnerReply)=>void;reject:(error:Error)=>void;timer:NodeJS.Timeout};
  private decoder=new StringDecoder('utf8');private partial='';private dead=false;private nextId=0;
  constructor(private socket:Socket,private token:string){
    socket.on('data',bytes=>this.receive(Buffer.isBuffer(bytes)?bytes:Buffer.from(bytes)));
    socket.on('error',error=>this.fail(error));
    socket.on('close',()=>this.fail(Error('Vela Run connection closed; action outcome may be unknown')));
  }
  get unavailable(){return this.dead;}
  private fail(error:Error){
    if(this.dead)return;this.dead=true;this.socket.destroy();
    if(this.pending){clearTimeout(this.pending.timer);this.pending.reject(error);this.pending=undefined;}
  }
  private receive(bytes:Buffer){
    if(this.dead)return;
    this.partial+=this.decoder.write(bytes);
    if(Buffer.byteLength(this.partial)>65536){this.fail(Error('Vela Run response exceeds 64 KB'));return;}
    let end=this.partial.indexOf('\n');
    while(end>=0){
      const line=this.partial.slice(0,end);this.partial=this.partial.slice(end+1);
      const pending=this.pending;
      if(!pending){this.fail(Error('Unsolicited Vela Run response'));return;}
      this.pending=undefined;clearTimeout(pending.timer);
      let reply:RunnerReply;
      try{reply=JSON.parse(line) as RunnerReply;}
      catch{pending.reject(Error('Invalid Vela Run JSON response'));this.fail(Error('Invalid Vela Run JSON response'));return;}
      if(!reply||reply.id!==pending.id||typeof reply.ok!=='boolean'){
        pending.reject(Error('Vela Run response identity mismatch'));this.fail(Error('Vela Run response identity mismatch'));return;
      }
      if(!reply.ok)pending.reject(Error('Vela Run: '+String(reply.error??'request failed')));
      else pending.resolve(reply);
      end=this.partial.indexOf('\n');
    }
  }
  request(op:string,fields:Record<string,unknown>={},timeout=15000):Promise<RunnerReply>{
    if(this.dead)return Promise.reject(Error('Vela Run channel unavailable; explicit recovery required'));
    if(this.pending)return Promise.reject(Error('Concurrent Vela Run request rejected'));
    const id=++this.nextId,line=JSON.stringify({id,token:this.token,op,...fields})+'\n';
    if(Buffer.byteLength(line)>32768)return Promise.reject(Error('Vela Run request exceeds 32 KB'));
    return new Promise((resolve,reject)=>{
      const timer=setTimeout(()=>this.fail(Error('Vela Run response timed out; outcome unknown, no replay')),timeout);
      this.pending={id,resolve,reject,timer};this.socket.write(line);
    });
  }
  close(){this.fail(Error('Vela Run channel closed'));}
}

export class HarmonyRunnerTransport {
  private starting?:Promise<void>;private wire?:HarmonyRunnerWire;private runner?:ChildProcess;
  private localPort?:number;private remotePort?:number;private token=randomBytes(32).toString('hex');private closing?:Promise<void>;
  constructor(readonly serial:string,readonly kind:'simulator'|'physical'){}
  async start(){
    if(this.wire&&!this.wire.unavailable)return;
    if(this.wire?.unavailable)throw Error('Vela Run session failed; explicit recovery required');
    if(!this.starting)this.starting=this.prepare();
    try{await this.starting;}finally{this.starting=undefined;}
  }
  private async ready(runner:ChildProcess){
    await new Promise<void>((resolve,reject)=>{
      let output='',settled=false;
      const finish=(error?:Error)=>{if(settled)return;settled=true;clearTimeout(timer);runner.off('exit',exited);runner.off('error',failed);runner.stdout?.off('data',capture);runner.stderr?.off('data',capture);error?reject(error):resolve();};
      const capture=(chunk:Buffer)=>{
        output=(output+chunk.toString('utf8')).slice(-4096);
        if(output.includes('VELA_BRIDGE_READY '+this.remotePort))finish();
      };
      const exited=(code:number|null)=>finish(Error(`Vela Run test process exited before readiness (${code}): ${output.slice(-400)}`));
      const failed=(error:Error)=>finish(error);
      const timer=setTimeout(()=>finish(Error('Vela Run test process did not become ready: '+output.slice(-400))),30000);
      runner.on('exit',exited);runner.on('error',failed);runner.stdout?.on('data',capture);runner.stderr?.on('data',capture);
    });
  }
  private async prepare(){
    try{
      const asset=await harmonyRunnerAssets(this.kind);
      await hdc(this.serial,['install','-r',asset.main],30000);
      await hdc(this.serial,['install','-r',asset.test],30000);
      this.remotePort=randomInt(20000,60000);
      const args=['-t',this.serial,'shell','aa','test','-b',asset.bundle,'-m','entry_test','-s','unittest','/ets/testrunner/OpenHarmonyTestRunner',
        '-s','class','VelaBridge#serve','-s','token',this.token,'-s','port',String(this.remotePort),'-s','timeout','86400000'];
      this.runner=spawn(await hdcPath(),args,{stdio:['ignore','pipe','pipe']});
      await this.ready(this.runner);
      this.localPort=await freePort();
      await hdc(this.serial,['fport',`tcp:${this.localPort}`,`tcp:${this.remotePort}`],5000);
      const socket=createConnection({host:'127.0.0.1',port:this.localPort});
      await new Promise<void>((resolve,reject)=>{
        const timer=setTimeout(()=>{socket.destroy();reject(Error('Vela Run local connection timed out'));},5000);
        socket.once('error',error=>{clearTimeout(timer);reject(error)});
        socket.once('connect',()=>{clearTimeout(timer);resolve();});
      });
      socket.setNoDelay(true);this.wire=new HarmonyRunnerWire(socket,this.token);
      const health=await this.wire.request('health',{},5000);
      if(health.protocol!==1)throw Error('Unsupported Vela Run protocol');
    }catch(error){
      this.wire?.close();this.wire=undefined;
      if(this.localPort&&this.remotePort)await hdc(this.serial,['fport','rm',`tcp:${this.localPort}`,`tcp:${this.remotePort}`],5000).catch(()=>{});
      this.runner?.kill('SIGTERM');
      this.localPort=undefined;this.remotePort=undefined;
      throw error;
    }
  }
  async request(op:string,fields:Record<string,unknown>={},timeout=15000){await this.start();return this.wire!.request(op,fields,timeout);}
  close(){
    if(!this.closing)this.closing=this.finish();
    return this.closing.finally(()=>{this.closing=undefined;});
  }
  private async finish(){
    if(this.starting)await this.starting.catch(()=>{});
    if(!this.runner){this.wire?.close();this.wire=undefined;return;}
    if(this.wire&&!this.wire.unavailable){
      await this.wire.request('stop',{},5000);
    }
    this.wire?.close();this.wire=undefined;
    if(this.runner.exitCode===null){
      await new Promise<void>((resolve,reject)=>{
        const timer=setTimeout(()=>reject(Error('Vela Run test process is still active; retain device lease')),5000);
        this.runner!.once('exit',()=>{clearTimeout(timer);resolve();});
      });
    }
    if(this.localPort&&this.remotePort)await hdc(this.serial,['fport','rm',`tcp:${this.localPort}`,`tcp:${this.remotePort}`],5000);
    this.localPort=undefined;this.remotePort=undefined;this.runner=undefined;
  }
}

/** Full hierarchy stays on documented UiTest; precise actions use the installed TestKit HAP. */
export class HarmonyHapControl implements HarmonyControl {
  readonly source='harmony-testkit' as const;
  private runner:HarmonyRunnerTransport;
  constructor(private serial:string,kind:'simulator'|'physical'){this.runner=new HarmonyRunnerTransport(serial,kind);}
  ready(){return this.runner.start();}
  async tree(){return JSON.parse((await captureHarmonyArtifact(this.serial,'json')).toString('utf8'));}
  screenshot(){return captureHarmonyArtifact(this.serial,'png');}
  private async action(op:string,bundle:string,fields:Record<string,unknown>={}){await this.runner.request(op,{bundle,...fields});}
  click(appId:string,x:number,y:number,width:number,height:number){return this.action('tapPoint',appId,{x,y,expectedWidth:width,expectedHeight:height});}
  doubleClick(appId:string,x:number,y:number,width:number,height:number){return this.action('doubleTapPoint',appId,{x,y,expectedWidth:width,expectedHeight:height});}
  longClick(appId:string,x:number,y:number,durationMs:number,width:number,height:number){
    if(durationMs<1500)throw new ActionRejectedError('Harmony TestKit requires at least 1500 ms for long press');
    return this.action('longPressPoint',appId,{x,y,durationMs,expectedWidth:width,expectedHeight:height});
  }
  swipe(appId:string,x:number,y:number,x2:number,y2:number,durationMs:number,width:number,height:number){return this.action('swipe',appId,{x,y,x2,y2,durationMs,expectedWidth:width,expectedHeight:height});}
  back(appId:string){return this.action('back',appId);}
  async inputText(target:Element,_x:number,_y:number,text:string){
    const by=target.resourceId?'id':target.text?'text':'type';
    const value=target.resourceId||target.text||target.className;
    if(!target.packageName||!value)throw new ActionRejectedError('Harmony input target has no native identity');
    await this.action('fill',target.packageName,{by,value,expectedBounds:{left:target.bounds[0],top:target.bounds[1],right:target.bounds[2],bottom:target.bounds[3]},text});
  }
  async absent(appId:string,query:Selector){
    if(query.within||query.role)return false;
    const identities=Object.entries({id:query.resourceId,text:query.text,description:query.description,type:query.className}).filter(([,value])=>value!==undefined);
    if(identities.length!==1)return false;
    const [by,value]=identities[0]!;
    const response=await this.runner.request('query',{bundle:appId,by,value});
    return response.found===false;
  }
  close(){return this.runner.close();}
}
