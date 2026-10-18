import {setTimeout as pause} from 'node:timers/promises';
import {ActionRejectedError,type DeviceFrame,type Driver} from '@vilox/device/integration';

export interface TimelineCaptureOptions {durationMs:number;intervalMs:number;maxFrames:number;deadline:number}
export interface CapturedTimeline {source:string;mode:'continuous'|'snapshot';startedAt:string;endedAt:string;frames:DeviceFrame[];delivery?:import('@vilox/device/integration').FrameDeliveryQuality;sampling:'declared-interval'}

/** Samples an owned platform frame source without weakening its close semantics. */
export async function captureTimeline(driver:Driver,options:TimelineCaptureOptions,signal:AbortSignal):Promise<CapturedTimeline>{
  if(!driver.openFrameSource)throw new ActionRejectedError(`Temporal observation is unavailable for ${driver.device.platform}`);
  signal.throwIfAborted();
  if(Date.now()+options.durationMs+500>=options.deadline)throw new ActionRejectedError('The test deadline has no room for the requested temporal observation');
  let source:Awaited<ReturnType<NonNullable<Driver['openFrameSource']>>>|undefined,failure:unknown,result:CapturedTimeline|undefined;
  try{
    source=await driver.openFrameSource();signal.throwIfAborted();
    if(source.deviceId!==driver.device.id)throw new ActionRejectedError('Frame source belongs to a different device');
    let frame=source.latest()??await source.next({timeoutMs:5000,signal});
    const started=Date.parse(frame.receivedAt);if(!Number.isFinite(started))throw new ActionRejectedError('Frame source returned an invalid receipt time');
    const startedMonotonic=performance.now(),end=startedMonotonic+options.durationMs,frames:DeviceFrame[]=[frame];let bytes=frame.bytes.length;
    // Distribute the bounded evidence budget across the whole requested window.
    const sampleCount=Math.min(options.maxFrames,Math.floor(options.durationMs/options.intervalMs)+1),spacing=options.durationMs/(sampleCount-1);
    if(bytes>8*1024*1024)throw new ActionRejectedError('Temporal observation exceeds the 8 MiB model evidence budget');
    for(let index=1;index<sampleCount;index++){
      const due=startedMonotonic+index*spacing;
      while(performance.now()<due)await pause(Math.ceil(due-performance.now()),undefined,{signal});
      signal.throwIfAborted();
      const remaining=options.deadline-Date.now();if(remaining<=0)throw new ActionRejectedError('Temporal observation deadline reached');
      // A frame received between sample slots is still new to this timeline.
      const afterSequence=frame.sequence;
      frame=await source.next({afterSequence,timeoutMs:Math.min(5000,remaining),signal});
      if(frame.sequence<=frames.at(-1)!.sequence||!Number.isFinite(Date.parse(frame.receivedAt)))throw new ActionRejectedError('Frame source did not return a fresh sequenced frame');
      frames.push(frame);bytes+=frame.bytes.length;if(bytes>8*1024*1024)throw new ActionRejectedError('Temporal observation exceeds the 8 MiB model evidence budget');
      if(performance.now()>=end)break;
    }
    if(frames.length<2)throw new ActionRejectedError('Temporal observation produced fewer than two fresh frames');
    result={source:source.source,mode:source.mode,startedAt:new Date(started).toISOString(),endedAt:new Date().toISOString(),frames,delivery:source.quality?.(),sampling:'declared-interval'};
  }catch(error){failure=signal.aborted?signal.reason??error:error;}
  finally{if(source)try{await source.close();}catch(error){failure=failure?new AggregateError([failure,error],'Temporal observation and cleanup failed'):error;}}
  if(failure)throw failure;return result!;
}
