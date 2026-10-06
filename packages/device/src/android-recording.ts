import {chmod,mkdir,stat} from 'node:fs/promises';
import path from 'node:path';
import {id} from './identity.js';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import type {CaptureSink,Device} from './contracts.js';
import type {Recording,RecordingResult} from './recording.js';

interface Transport {adb(args:string[],timeout?:number):Promise<Buffer>;shell(args:string[],timeout?:number):Promise<Buffer>}
interface Segment {owner:OwnedNativeProcess;remote:string;pid?:string;exit?:number;stderr:string;startedAt:number}
const quote=(s:string)=>"'"+s.replaceAll("'","'\\''")+"'";
export class AndroidRecording implements Recording {
 private readonly key=id('video');private readonly paths:string[]=[];private readonly warnings:string[]=[];
 private current?:Segment;private stopping=false;private uncertainStart=false;private task?:Promise<void>;private stopWork?:Promise<RecordingResult>;private result?:RecordingResult;private failure?:unknown;
 private wake!:()=>void;private readonly stopSignal=new Promise<void>(resolve=>{this.wake=resolve;});
 private ready!:()=>void;private rejectReady!:(error:unknown)=>void;private readonly readySignal=new Promise<void>((resolve,reject)=>{this.ready=resolve;this.rejectReady=reject;});
 constructor(private device:Device,private transport:Transport,private adb:()=>Promise<string>,private sink:CaptureSink,private runId:string,private ownership?:DeviceOwnership){}
 async start(){if(this.task||this.stopping)throw new Error('Recording cannot be restarted');this.task=this.run();void this.task.catch(error=>{this.failure=error;this.rejectReady(error);});await this.readySignal;}
 quiesce(){this.stopping=true;this.wake();}
 private async run(){
  let index=0,lastEnd=0;
  while(!this.stopping){
   const remote=`/sdcard/vela-${this.key}-${index}.mp4`,script=`screenrecord --time-limit 180 --bit-rate 2000000 ${quote(remote)} & vela_record_pid=$!; echo VELA_PID=$vela_record_pid; wait $vela_record_pid; vela_record_exit=$?; echo VELA_EXIT=$vela_record_exit; exit $vela_record_exit`;
   const executable=await this.adb();
   this.uncertainStart=true;
   const owner=await OwnedNativeProcess.start(executable,['-s',this.device.id,'shell',script],{stdio:['ignore','pipe','pipe']},this.ownership,`recording_${this.key}_${index}`);
   const segment:Segment={owner,remote,stderr:'',startedAt:Date.now()};this.current=segment;this.uncertainStart=false;
   let output='';owner.child.stdout!.on('data',chunk=>{output=(output+chunk.toString()).slice(-2048);segment.pid=/VELA_PID=(\d+)/.exec(output)?.[1];const exited=/VELA_EXIT=(\d+)/.exec(output);if(exited)segment.exit=Number(exited[1]);});
   owner.child.stderr!.on('data',chunk=>{segment.stderr=(segment.stderr+chunk.toString()).slice(-2048);});
   const deadline=Date.now()+3000;while(!segment.pid){if(Date.now()>=deadline||owner.child.exitCode!==null)throw new Error('Android recording did not return its owned PID');await new Promise(resolve=>setTimeout(resolve,20));}
   if(lastEnd&&segment.startedAt-lastEnd>2000)this.warnings.push('A recording segment gap exceeded two seconds');
   await this.sink.event(this.runId,'capture_started',{source:'android-screenrecord',mode:'native',segment:index,segmentLimitSeconds:180,remote});this.ready();
   const ended=await Promise.race([owner.wait(185000),this.stopSignal.then(()=>false)]);
   if(!ended)await this.stopNative(segment);
   if(!await owner.wait(5000)||segment.exit===undefined)throw new Error('Android recorder exit is unconfirmed');
   lastEnd=Date.now();await owner.stop();await this.archive(segment,index++);this.current=undefined;
   if(!this.stopping&&lastEnd-segment.startedAt<170000)throw new Error('Android recorder ended before its segment limit: '+segment.stderr);
  }
 }
 private async stopNative(segment:Segment){
  if(segment.exit!==undefined)return;
  if(!segment.pid)throw new Error('Native recording PID is unknown; ownership retained');
  const evidence=(await this.transport.shell(['sh','-c',`if [ -e /proc/${segment.pid} ]; then cat /proc/${segment.pid}/cmdline; else printf VELA_EXITED; fi`])).toString();
  if(evidence==='VELA_EXITED'){if(!await segment.owner.wait(5000))throw new Error('Recorder transport has not completed');return;}
  const command=evidence.split('\0');if(!command[0]?.endsWith('screenrecord')||!command.includes(segment.remote))throw new Error('Recorder PID belongs to another command; preserved');
  await this.transport.shell(['kill','-INT',segment.pid]);
 }
 private async archive(segment:Segment,index:number){
  const relative=`artifacts/${this.runId}/${this.key}-${index}.mp4`,local=this.sink.file(relative);await mkdir(path.dirname(local),{recursive:true,mode:0o700});
  try{await this.transport.adb(['pull',segment.remote,local],45000);await chmod(local,0o600);if((await stat(local)).size<32)throw new Error('Video is empty');this.paths.push(relative);await this.transport.shell(['rm','-f',segment.remote]);}
  catch(error){this.warnings.push(error instanceof Error?error.message:String(error));}
 }
 stop(){if(this.result)return Promise.resolve(this.result);if(this.stopWork)return this.stopWork;const task=this.finish();this.stopWork=task;void task.finally(()=>{this.stopWork=undefined;}).catch(()=>{});return task;}
 private async finish():Promise<RecordingResult>{
  this.quiesce();await this.task?.catch(()=>{});
  if(this.uncertainStart)throw new Error('Native recording startup outcome is unknown');
  if(this.current){await this.stopNative(this.current);if(!await this.current.owner.wait(5000)||this.current.exit===undefined)throw new Error('Native recorder cleanup is unconfirmed');await this.current.owner.stop();await this.archive(this.current,this.paths.length);this.current=undefined;}
  const reason=[this.failure instanceof Error?this.failure.message:undefined,...this.warnings].filter(Boolean).join('; ');
  const result:RecordingResult={artifacts:this.paths,source:'android-screenrecord',mode:'native',completeness:this.paths.length&&!reason?'complete':'partial',...(reason?{reason}:{})};
  await this.sink.event(this.runId,'video_coverage',{...result,segments:this.paths.length});this.result=result;return result;
 }
}
