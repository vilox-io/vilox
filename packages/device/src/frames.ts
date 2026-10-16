export interface DeviceFrame {
  readonly sequence:number;
  /** Host receipt time; the native stream does not expose a device capture clock. */
  readonly receivedAt:string;
  readonly mimeType:'image/jpeg'|'image/png';
  readonly bytes:Buffer;
}

export interface FrameRequest {
  /** Resolve after this sequence; omission waits for a frame received after the call. */
  afterSequence?:number;
  timeoutMs?:number;
  signal?:AbortSignal;
}

export interface DeviceFrameSource {
  readonly deviceId:string;
  readonly source:string;
  readonly mode:'continuous'|'snapshot';
  latest():DeviceFrame|undefined;
  /** Passive continuous waits can reject with FrameWaitTimeoutError; no frame
   * was produced and the existing source remains available for a later read. */
  next(request?:FrameRequest):Promise<DeviceFrame>;
  /** Optional native barrier: capture starts after this request, rather than only arriving later. */
  captureFresh?(request?:Pick<FrameRequest,'timeoutMs'|'signal'>):Promise<DeviceFrame>;
  /** Frames overwritten before delivery to any consumer, if the source counts them. */
  droppedFrames?():number;
  /** Per-consumer sequence gaps. This is delivery quality, not native capture completeness. */
  quality?():FrameDeliveryQuality;
  close():Promise<void>;
}

export interface FrameDeliveryQuality {
  deliveredFrames:number;
  skippedFrames:number;
  lastSequence?:number;
  sourceDroppedFrames?:number;
}

/** A passive continuous read settled without a new frame. This is not capture,
 * transport, cancellation or cleanup proof, and never supplies cached pixels. */
export class FrameWaitTimeoutError extends Error {
  readonly code='FRAME_WAIT_TIMEOUT';
  readonly diagnostic:{deviceId:string;source:string;afterSequence:number;timeoutMs:number};
  constructor(deviceId:string,source:string,afterSequence:number,timeoutMs:number){
    super(`No new frame arrived from ${source} within ${timeoutMs} ms`);
    this.name='FrameWaitTimeoutError';this.diagnostic={deviceId,source,afterSequence,timeoutMs};
  }
}

/** Consumers share one native source; closing a timeline must not stop an active recording. */
export class FrameSourcePool {
 private source?:DeviceFrameSource;private opening?:Promise<DeviceFrameSource>;private epoch=0;
 private closing?:Promise<void>;private closeFailed=false;
 private readonly leases=new Set<{closed:boolean;cleanupPending:boolean}>();
 async open(factory:()=>Promise<DeviceFrameSource>|DeviceFrameSource):Promise<DeviceFrameSource>{
  if(this.closing||this.closeFailed)throw new Error('Frame source cleanup is not complete');
  const epoch=this.epoch;
  const pending=this.opening??=Promise.resolve().then(factory);
  let source:DeviceFrameSource;try{source=await pending;}catch(error){if(this.opening===pending)this.opening=undefined;throw error;}
  if(epoch!==this.epoch){await this.closing;throw new Error('Frame source closed during startup');}
  this.source=source;const lease={closed:false,cleanupPending:false};this.leases.add(lease);
  let lastSequence:number|undefined,deliveredFrames=0,skippedFrames=0;
  const delivered=(frame:DeviceFrame)=>{
   if(!Number.isSafeInteger(frame.sequence)||frame.sequence<1||!Number.isFinite(Date.parse(frame.receivedAt))||lastSequence!==undefined&&frame.sequence<lastSequence)throw new Error('Frame source returned invalid or regressing delivery identity');
   if(lastSequence===undefined||frame.sequence>lastSequence){if(lastSequence!==undefined)skippedFrames+=frame.sequence-lastSequence-1;lastSequence=frame.sequence;deliveredFrames++;}return frame;
  };
  const next=async(request?:FrameRequest)=>{if(lease.closed)throw new Error('Frame source lease closed');const frame=await source.next(request);if(lease.closed)throw new Error('Frame source lease closed');return delivered(frame);};
  return{deviceId:source.deviceId,source:source.source,mode:source.mode,latest:()=>{if(lease.closed)return;const frame=source.latest();return frame?delivered(frame):undefined;},next,quality:()=>({deliveredFrames,skippedFrames,lastSequence,...(source.droppedFrames?{sourceDroppedFrames:source.droppedFrames()}: {})}),...(source.droppedFrames?{droppedFrames:()=>source.droppedFrames!()}:{}),...(source.captureFresh?{captureFresh:async(request?:Pick<FrameRequest,'timeoutMs'|'signal'>)=>{if(lease.closed)throw new Error('Frame source lease closed');const frame=await source.captureFresh!(request);if(lease.closed)throw new Error('Frame source lease closed');return delivered(frame);}}:{}),close:async()=>{if(lease.closed){if(!lease.cleanupPending)return;if(this.source!==source){lease.cleanupPending=false;return;}}lease.closed=true;this.leases.delete(lease);if(!this.leases.size){lease.cleanupPending=true;await this.close();lease.cleanupPending=false;}}};
 }
 close(){if(this.closing)return this.closing;const closing=this.finishClose();this.closing=closing;void closing.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;this.closeFailed=true;});return closing;}
 private async finishClose(){this.epoch++;for(const lease of this.leases)lease.closed=true;this.leases.clear();const source=this.source??await this.opening?.catch(()=>undefined);await source?.close();this.source=undefined;this.opening=undefined;this.closeFailed=false;}
}

interface SnapshotFrameSourceDependencies {
  now?:()=>number;
  onClose?:()=>void;
}

/** Serializes trusted one-shot screenshots behind the same freshness contract. */
export class SnapshotFrameSource implements DeviceFrameSource {
  readonly mode='snapshot' as const;
  private readonly now:()=>number;
  private readonly onClose?:()=>void;
  private current?:DeviceFrame;
  private sequence=0;
  private closing=false;
  private tail:Promise<void>=Promise.resolve();
  private closePromise?:Promise<void>;

  constructor(readonly deviceId:string,readonly source:string,private readonly capture:()=>Promise<{bytes:Buffer;mimeType:'image/png'|'image/jpeg'}>,dependencies:SnapshotFrameSourceDependencies={}){
    if(!source)throw new Error('Snapshot frame source identity is required');this.now=dependencies.now??Date.now;this.onClose=dependencies.onClose;
  }

  latest(){return this.closing?undefined:this.current;}

  next(request:FrameRequest={}):Promise<DeviceFrame>{
    if(this.closing)return Promise.reject(new Error('Snapshot frame source is closed'));
    if(request.signal?.aborted)return Promise.reject(request.signal.reason??new Error('Frame request aborted'));
    const after=request.afterSequence??this.sequence;
    if(!Number.isSafeInteger(after)||after<0||after>this.sequence)return Promise.reject(new Error('Frame sequence does not belong to this source'));
    const timeoutMs=request.timeoutMs??3000;
    if(!Number.isSafeInteger(timeoutMs)||timeoutMs<1||timeoutMs>30000)return Promise.reject(new Error('Frame timeout must be from 1 to 30000 ms'));
    if(this.current&&this.current.sequence>after)return Promise.resolve(this.current);
    const deadline=performance.now()+timeoutMs;
    const operation=this.tail.then(async()=>{
      if(this.closing)throw new Error('Snapshot frame source is closed');
      request.signal?.throwIfAborted();
      if(performance.now()>=deadline)throw new Error('Snapshot capture deadline reached in queue');
      if(this.current&&this.current.sequence>after)return this.current;
      const captured=await this.capture();
      if(captured.mimeType==='image/png'&&(captured.bytes.length<24||captured.bytes.toString('hex',0,8)!=='89504e470d0a1a0a')||captured.mimeType==='image/jpeg'&&(captured.bytes.length<4||captured.bytes[0]!==0xff||captured.bytes[1]!==0xd8||captured.bytes.at(-2)!==0xff||captured.bytes.at(-1)!==0xd9))throw new Error('Snapshot frame bytes do not match their declared image type');
      if(performance.now()>deadline)throw new Error(`Snapshot capture exceeded ${timeoutMs} ms`);
      request.signal?.throwIfAborted();
      if(this.closing)throw new Error('Snapshot frame source is closed');
      return this.current={sequence:++this.sequence,receivedAt:new Date(this.now()).toISOString(),mimeType:captured.mimeType,bytes:captured.bytes};
    });
    this.tail=operation.then(()=>undefined,()=>undefined);return operation;
  }

  close(){return this.closePromise??=this.closeNow();}
  private async closeNow(){this.closing=true;await this.tail;this.current=undefined;this.onClose?.();}
}

const headerEnd=Buffer.from('\r\n\r\n');
const maxHeaderBytes=64*1024;
const maxFrameBytes=16*1024*1024;

/** Incremental multipart parser for WDA's Content-Length framed JPEG stream. */
export class MjpegMultipartDecoder {
  private pending=Buffer.alloc(0);

  push(chunk:Uint8Array){
    if(chunk.byteLength===0)return[];
    this.pending=Buffer.concat([this.pending,Buffer.from(chunk)]);
    const frames:Buffer[]=[];
    while(true){
      while(this.pending.length>=2&&this.pending[0]===13&&this.pending[1]===10)this.pending=this.pending.subarray(2);
      const end=this.pending.indexOf(headerEnd);
      if(end<0){
        if(this.pending.length>maxHeaderBytes)throw new Error('MJPEG part header exceeds the supported limit');
        break;
      }
      if(end>maxHeaderBytes)throw new Error('MJPEG part header exceeds the supported limit');
      const header=this.pending.toString('ascii',0,end),match=/^Content-Length:\s*(\d+)\s*$/im.exec(header);
      if(!match)throw new Error('MJPEG part has no valid Content-Length');
      const length=Number(match[1]);
      if(!Number.isSafeInteger(length)||length<4||length>maxFrameBytes)throw new Error('MJPEG frame length is invalid');
      const start=end+headerEnd.length,frameEnd=start+length;
      if(this.pending.length<frameEnd)break;
      const frame=this.pending.subarray(start,frameEnd);
      if(frame[0]!==0xff||frame[1]!==0xd8||frame.at(-2)!==0xff||frame.at(-1)!==0xd9)throw new Error('MJPEG part is not a complete JPEG frame');
      frames.push(Buffer.from(frame));
      this.pending=this.pending.subarray(frameEnd);
    }
    return frames;
  }
}

interface MjpegDependencies {
  fetch?:typeof fetch;
  now?:()=>number;
  onClose?:()=>void;
}

/** A single-owner, loopback-only WDA frame stream with freshness guarantees. */
export class MjpegFrameSource implements DeviceFrameSource {
  readonly source='ios-wda-mjpeg';
  readonly mode='continuous' as const;
  private readonly request:typeof fetch;
  private readonly now:()=>number;
  private readonly onClose?:()=>void;
  private controller?:AbortController;
  private runPromise?:Promise<void>;
  private closePromise?:Promise<void>;
  private current?:DeviceFrame;
  private sequence=0;
  private dropped=0;
  private delivered=false;
  private closed=false;
  private lastError?:unknown;
  private readonly changed=new Set<()=>void>();

  constructor(readonly deviceId:string,private readonly url:string,private readonly token:string,dependencies:MjpegDependencies={}){
    if(!token||/[\r\n]/.test(token))throw new Error('MJPEG requires a valid session token');
    const parsed=new URL(url);
    if(parsed.protocol!=='http:'||parsed.hostname!=='127.0.0.1'||!parsed.port||parsed.username||parsed.password||parsed.hash)throw new Error('MJPEG source must use an explicit loopback HTTP port');
    this.request=dependencies.fetch??fetch;
    this.now=dependencies.now??Date.now;
    this.onClose=dependencies.onClose;
  }

  latest(){if(this.closed)return undefined;if(this.current)this.delivered=true;return this.current;}

  /** Frames overwritten before any consumer observed them. `publish` keeps one
   * slot, so a slow reader silently skips past a sequence rather than growing
   * memory; without this counter that loss is invisible to the run. */
  droppedFrames(){return this.dropped;}

  next(request:FrameRequest={}):Promise<DeviceFrame>{
    if(this.closed)return Promise.reject(new Error('MJPEG frame source is closed'));
    if(request.signal?.aborted)return Promise.reject(request.signal.reason??new Error('Frame request aborted'));
    if(this.lastError)return Promise.reject(this.lastError);
    const after=request.afterSequence??this.sequence;
    if(!Number.isSafeInteger(after)||after<0||after>this.sequence)return Promise.reject(new Error('Frame sequence does not belong to this source'));
    const timeoutMs=request.timeoutMs??3000;
    if(!Number.isSafeInteger(timeoutMs)||timeoutMs<1||timeoutMs>30000)return Promise.reject(new Error('Frame timeout must be from 1 to 30000 ms'));
    this.start();
    if(this.current&&this.current.sequence>after){this.delivered=true;return Promise.resolve(this.current);}
    // Bound concurrent readers for parity with the Harmony screen source. An
    // unbounded waiter set turns a leaked consumer into an unbounded listener
    // list on a long-lived device stream.
    if(this.changed.size>=8)return Promise.reject(new Error('Too many concurrent MJPEG frame readers'));
    return new Promise<DeviceFrame>((resolve,reject)=>{
      let settled=false;
      const finish=(error?:unknown,frame?:DeviceFrame)=>{
        if(settled)return;settled=true;clearTimeout(timer);this.changed.delete(check);request.signal?.removeEventListener('abort',aborted);
        if(error)reject(error);else{this.delivered=true;resolve(frame!);}
      };
      const check=()=>{if(this.closed)finish(new Error('MJPEG frame source is closed'));else if(this.lastError)finish(this.lastError);else if(this.current&&this.current.sequence>after)finish(undefined,this.current);};
      const aborted=()=>finish(request.signal?.reason??new Error('Frame request aborted'));
      const timer=setTimeout(()=>finish(new FrameWaitTimeoutError(this.deviceId,this.source,after,timeoutMs)),timeoutMs);
      this.changed.add(check);request.signal?.addEventListener('abort',aborted,{once:true});
      if(request.signal?.aborted)aborted();else check();
    });
  }

  private start(){
    if(this.runPromise)return;
    this.controller=new AbortController();
    this.runPromise=this.run(this.controller.signal);
  }

  private publish(bytes:Buffer){
    this.lastError=undefined;
    // Count a frame as dropped only when it replaces one nobody has read yet.
    // An acknowledged frame (current already consumed via latest/next) is not
    // loss, so this tracks overwrite-before-observation, not raw frame rate.
    if(this.current&&!this.delivered)this.dropped++;
    this.delivered=false;
    this.current={sequence:++this.sequence,receivedAt:new Date(this.now()).toISOString(),mimeType:'image/jpeg',bytes};
    for(const notify of [...this.changed])notify();
  }

  private async run(signal:AbortSignal){
    try{
        const response=await this.request(this.url,{signal,cache:'no-store',redirect:'error',headers:{'X-Vilox-Token':this.token}});
        if(!response.ok||!response.body||!/^multipart\/x-mixed-replace\b/i.test(response.headers.get('content-type')??'')){
          await response.body?.cancel();throw new Error('MJPEG listener returned an invalid stream response');
        }
        const decoder=new MjpegMultipartDecoder();
        for await(const chunk of response.body as unknown as AsyncIterable<Uint8Array>){
          if(this.closed||signal.aborted)break;
          for(const frame of decoder.push(chunk))this.publish(frame);
        }
        if(!this.closed&&!signal.aborted)throw new Error('MJPEG stream ended');
    }catch(error){
      if(!this.closed){
        this.current=undefined;this.lastError=new Error('MJPEG stream failed; open a new frame source',{cause:error});
        for(const notify of [...this.changed])notify();
      }
    }
  }

  close(){
    return this.closePromise??=this.closeNow();
  }

  private async closeNow(){
    this.closed=true;this.current=undefined;this.controller?.abort();
    for(const notify of [...this.changed])notify();
    await this.runPromise;
    this.changed.clear();this.onClose?.();
  }
}
