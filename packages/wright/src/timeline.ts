import {setTimeout as pause} from 'node:timers/promises';
import {ActionRejectedError,type DeviceFrame,type Driver} from '@vela/device/integration';

export interface TimelineCaptureOptions {durationMs:number;intervalMs:number;maxFrames:number;deadline:number}
export interface CapturedTimeline {source:string;mode:'continuous'|'snapshot';startedAt:string;endedAt:string;frames:DeviceFrame[]}

/** Samples an owned platform frame source without weakening its close semantics. */
export async function captureTimeline(driver:Driver,options:TimelineCaptureOptions,signal:AbortSignal):Promise<CapturedTimeline>{
  if(!driver.openFrameSource)throw new ActionRejectedError(`Temporal observation is unavailable for ${driver.device.platform}`);
  signal.throwIfAborted();
  if(Date.now()+options.durationMs+500>=options.deadline)throw new ActionRejectedError('The test deadline has no room for the requested temporal observation');
  let source:Awaited<ReturnType<NonNullable<Driver['openFrameSource']>>>|undefined,failure:unknown,result:CapturedTimeline|undefined;
  try{
    source=await driver.openFrameSource();signal.throwIfAborted();
    let frame=source.latest()??await source.next({timeoutMs:5000,signal});
    const started=Date.parse(frame.receivedAt);if(!Number.isFinite(started))throw new ActionRejectedError('Frame source returned an invalid receipt time');
    const end=started+options.durationMs,frames:DeviceFrame[]=[frame];let bytes=frame.bytes.length,nextAt=started+options.intervalMs;
    if(bytes>8*1024*1024)throw new ActionRejectedError('Temporal observation exceeds the 8 MiB model evidence budget');
    while(frames.length<options.maxFrames&&nextAt<end){
      const delay=nextAt-Date.now();if(delay>0)await pause(delay,undefined,{signal});signal.throwIfAborted();
      const latest=source.latest();
      if(latest&&latest.sequence>frame.sequence)frame=latest;
      else{
        const remaining=end-Date.now();if(remaining<=0)break;
        frame=await source.next({afterSequence:frame.sequence,timeoutMs:source.mode==='snapshot'?5000:Math.min(5000,Math.max(1,remaining)),signal});
      }
      if(frame.sequence!==frames.at(-1)!.sequence){frames.push(frame);bytes+=frame.bytes.length;if(bytes>8*1024*1024)throw new ActionRejectedError('Temporal observation exceeds the 8 MiB model evidence budget');}
      nextAt+=options.intervalMs;
    }
    if(frames.length<2)throw new ActionRejectedError('Temporal observation produced fewer than two fresh frames');
    result={source:source.source,mode:source.mode,startedAt:new Date(started).toISOString(),endedAt:new Date().toISOString(),frames};
  }catch(error){failure=error;}
  finally{if(source)try{await source.close();}catch(error){failure=failure?new AggregateError([failure,error],'Temporal observation and cleanup failed'):error;}}
  if(failure)throw failure;return result!;
}
