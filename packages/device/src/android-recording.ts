import {deviceTransport} from './device-connection.js';
import {chmod,mkdir,stat} from 'node:fs/promises';
import path from 'node:path';
import {id} from './identity.js';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import type {CaptureSink,Device} from './contracts.js';
import type {Recording,RecordingResult} from './recording.js';

interface Transport {adb(args:string[],timeout?:number):Promise<Buffer>;shell(args:string[],timeout?:number):Promise<Buffer>}
interface Segment {owner:OwnedNativeProcess;remote:string;index:number;pid?:string;starttime?:string;exit?:number;stderr:string;startedAt:number}

// Extract /proc stat field 22 (starttime, clock ticks since boot). The `comm`
// field may contain spaces or parentheses, so we split from the last `) ` and
// index into the trailing numeric fields rather than tokenising the whole line.
function statStarttime(stat:string){
 const close=stat.lastIndexOf(') ');if(close<0)return undefined;
 const fields=stat.slice(close+2).split(/\s+/);if(fields.length<20)return undefined;
 const value=fields[19];return value&&/^\d+$/.test(value)?value:undefined;
}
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
   const remote=`/sdcard/vilox-${this.key}-${index}.mp4`,script=`screenrecord --time-limit 180 --bit-rate 2000000 ${quote(remote)} & vilox_record_pid=$!; echo VILOX_PID=$vilox_record_pid; wait $vilox_record_pid; vilox_record_exit=$?; echo VILOX_EXIT=$vilox_record_exit; exit $vilox_record_exit`;
   const executable=await this.adb();
   this.uncertainStart=true;
   const owner=await OwnedNativeProcess.start(executable,['-s',deviceTransport(this.device),'shell',script],{stdio:['ignore','pipe','pipe']},this.ownership,`recording_${this.key}_${index}`);
   const segment:Segment={owner,remote,index,stderr:'',startedAt:Date.now()};this.current=segment;this.uncertainStart=false;
   let output='';owner.child.stdout!.on('data',chunk=>{output=(output+chunk.toString()).slice(-2048);segment.pid=/VILOX_PID=(\d+)/.exec(output)?.[1];const exited=/VILOX_EXIT=(\d+)/.exec(output);if(exited)segment.exit=Number(exited[1]);});
   owner.child.stderr!.on('data',chunk=>{segment.stderr=(segment.stderr+chunk.toString()).slice(-2048);});
   const deadline=Date.now()+3000;while(!segment.pid){if(Date.now()>=deadline||owner.child.exitCode!==null)throw new Error('Android recording did not return its owned PID');await new Promise(resolve=>setTimeout(resolve,20));}
   // Bind the recorder PID to its /proc stat starttime. Android recycles PIDs
   // aggressively; without this, a later `kill -INT <pid>` could reach an
   // unrelated process that was assigned the same number after screenrecord
   // exited. starttime is monotonic clock ticks since boot, so an identity
   // mismatch is unambiguous evidence the recorder is gone.
   const stat=(await this.transport.shell(['sh','-c',`if [ -e /proc/${segment.pid}/stat ]; then cat /proc/${segment.pid}/stat; fi`])).toString();
   const starttime=statStarttime(stat);
   if(!starttime)throw new Error('Android recorder /proc stat is unreadable; ownership unverified');
   segment.starttime=starttime;
   // A continuation gap is silent video loss: screenrecord exited and the next
   // segment had not started capturing yet. Record the wall-clock span on the
   // event itself so a consumer can correlate the gap with a video offset
   // instead of scraping the host log. `startedAt` is the segment's own start,
   // so the gap runs from the previous segment's end to it.
   const gapMs=lastEnd?segment.startedAt-lastEnd:0;
   if(gapMs>2000)this.warnings.push(`A recording segment gap of ${gapMs} ms preceded segment ${index}`);
   await this.sink.event(this.runId,'capture_started',{source:'android-screenrecord',mode:'native',segment:index,segmentLimitSeconds:180,remote,startedAt:new Date(segment.startedAt).toISOString(),...(gapMs>0?{gapMs,gapStart:new Date(lastEnd).toISOString(),gapEnd:new Date(segment.startedAt).toISOString()}:{})});this.ready();
   const ended=await Promise.race([owner.wait(185000),this.stopSignal.then(()=>false)]);
   if(!ended)await this.stopNative(segment);
   if(!await owner.wait(5000)||segment.exit===undefined)throw new Error('Android recorder exit is unconfirmed');
   lastEnd=Date.now();await owner.stop();await this.archive(segment);index++;this.current=undefined;
   if(!this.stopping&&lastEnd-segment.startedAt<170000)throw new Error('Android recorder ended before its segment limit: '+segment.stderr);
  }
 }
 private async stopNative(segment:Segment){
  if(segment.exit!==undefined)return;
  if(!segment.pid||!segment.starttime)throw new Error('Native recording PID identity is unknown; ownership retained');
  // Read /proc stat and cmdline in one shell to defeat PID reuse: a reused PID
  // under a different starttime, or a cmdline that is not screenrecord against
  // the exact remote file we spawned, means the recorder is already gone and
  // signalling would hit an unrelated process.
  const evidence=(await this.transport.shell(['sh','-c',`if [ -e /proc/${segment.pid}/stat ]; then cat /proc/${segment.pid}/stat; printf VILOX_SEP; cat /proc/${segment.pid}/cmdline; else printf VILOX_EXITED; fi`])).toString();
  if(evidence==='VILOX_EXITED'){if(!await segment.owner.wait(5000))throw new Error('Recorder transport has not completed');return;}
  const [stat,cmdline]=evidence.split('VILOX_SEP');if(!stat||cmdline===undefined)throw new Error('Recorder /proc evidence is incomplete; preserved');
  if(statStarttime(stat)!==segment.starttime)throw new Error('Recorder PID was reused by another process; preserved');
  const command=cmdline.split('\0');if(!command[0]?.endsWith('screenrecord')||!command.includes(segment.remote))throw new Error('Recorder PID belongs to another command; preserved');
  await this.transport.shell(['kill','-INT',segment.pid]);
 }
 private async archive(segment:Segment){
  // Name by the segment's own monotonic index, never by paths.length: an earlier
  // segment whose archive failed advances index without pushing a path, so
  // paths.length lags the true segment count and would alias this file onto an
  // already-archived segment's name — overwriting a referenced video and pushing
  // a duplicate path.
  const relative=`artifacts/${this.runId}/${this.key}-${segment.index}.mp4`,local=this.sink.file(relative);await mkdir(path.dirname(local),{recursive:true,mode:0o700});
  try{await this.transport.adb(['pull',segment.remote,local],45000);await chmod(local,0o600);if((await stat(local)).size<32)throw new Error('Video is empty');this.paths.push(relative);await this.transport.shell(['rm','-f',segment.remote]);}
  catch(error){this.warnings.push(error instanceof Error?error.message:String(error));}
 }
 stop(){if(this.result)return Promise.resolve(this.result);if(this.stopWork)return this.stopWork;const task=this.finish();this.stopWork=task;void task.finally(()=>{this.stopWork=undefined;}).catch(()=>{});return task;}
 private async finish():Promise<RecordingResult>{
  this.quiesce();await this.task?.catch(()=>{});
  if(this.uncertainStart)throw new Error('Native recording startup outcome is unknown');
  if(this.current){await this.stopNative(this.current);if(!await this.current.owner.wait(5000)||this.current.exit===undefined)throw new Error('Native recorder cleanup is unconfirmed');await this.current.owner.stop();await this.archive(this.current);this.current=undefined;}
  const reason=[this.failure instanceof Error?this.failure.message:undefined,...this.warnings].filter(Boolean).join('; ');
  const result:RecordingResult={artifacts:this.paths,source:'android-screenrecord',mode:'native',completeness:this.paths.length&&!reason?'complete':'partial',...(reason?{reason}:{})};
  await this.sink.event(this.runId,'video_coverage',{...result,segments:this.paths.length});this.result=result;return result;
 }
}
