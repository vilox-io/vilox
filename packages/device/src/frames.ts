export interface DeviceFrame {
  readonly sequence:number;
  /** Host receipt time; the native stream does not expose a device capture clock. */
  readonly receivedAt:string;
  readonly mimeType:'image/jpeg'|'image/png';
  readonly bytes:Buffer;
}

export interface FrameRequest {
  /** Resolve only with a frame newer than this source-local sequence. */
  afterSequence?:number;
  timeoutMs?:number;
  signal?:AbortSignal;
}

export interface DeviceFrameSource {
  readonly deviceId:string;
  readonly source:string;
  latest():DeviceFrame|undefined;
  next(request?:FrameRequest):Promise<DeviceFrame>;
  close():Promise<void>;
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
  reconnectDelayMs?:number;
  onClose?:()=>void;
}

/** A single-owner, loopback-only WDA frame stream with freshness guarantees. */
export class MjpegFrameSource implements DeviceFrameSource {
  readonly source='ios-wda-mjpeg';
  private readonly request:typeof fetch;
  private readonly now:()=>number;
  private readonly reconnectDelayMs:number;
  private readonly onClose?:()=>void;
  private controller?:AbortController;
  private runPromise?:Promise<void>;
  private closePromise?:Promise<void>;
  private current?:DeviceFrame;
  private sequence=0;
  private closed=false;
  private lastError?:unknown;
  private readonly changed=new Set<()=>void>();

  constructor(readonly deviceId:string,private readonly url:string,dependencies:MjpegDependencies={}){
    const parsed=new URL(url);
    if(parsed.protocol!=='http:'||parsed.hostname!=='127.0.0.1'||!parsed.port||parsed.username||parsed.password||parsed.hash)throw new Error('MJPEG source must use an explicit loopback HTTP port');
    this.request=dependencies.fetch??fetch;
    this.now=dependencies.now??Date.now;
    this.reconnectDelayMs=dependencies.reconnectDelayMs??250;
    this.onClose=dependencies.onClose;
  }

  latest(){return this.closed?undefined:this.current;}

  next(request:FrameRequest={}):Promise<DeviceFrame>{
    if(this.closed)return Promise.reject(new Error('MJPEG frame source is closed'));
    if(request.signal?.aborted)return Promise.reject(request.signal.reason??new Error('Frame request aborted'));
    const after=request.afterSequence??0;
    if(!Number.isSafeInteger(after)||after<0)return Promise.reject(new Error('Frame sequence must be a non-negative integer'));
    const timeoutMs=request.timeoutMs??3000;
    if(!Number.isSafeInteger(timeoutMs)||timeoutMs<1||timeoutMs>30000)return Promise.reject(new Error('Frame timeout must be from 1 to 30000 ms'));
    this.start();
    if(this.current&&this.current.sequence>after)return Promise.resolve(this.current);
    return new Promise<DeviceFrame>((resolve,reject)=>{
      let settled=false;
      const finish=(error?:unknown,frame?:DeviceFrame)=>{
        if(settled)return;settled=true;clearTimeout(timer);this.changed.delete(check);request.signal?.removeEventListener('abort',aborted);
        if(error)reject(error);else resolve(frame!);
      };
      const check=()=>{if(this.closed)finish(new Error('MJPEG frame source is closed'));else if(this.current&&this.current.sequence>after)finish(undefined,this.current);};
      const aborted=()=>finish(request.signal?.reason??new Error('Frame request aborted'));
      const timer=setTimeout(()=>finish(new Error(`No fresh MJPEG frame arrived within ${timeoutMs} ms${this.lastError?'; stream reconnecting':''}`)),timeoutMs);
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
    this.current={sequence:++this.sequence,receivedAt:new Date(this.now()).toISOString(),mimeType:'image/jpeg',bytes};
    for(const notify of [...this.changed])notify();
  }

  private async run(signal:AbortSignal){
    while(!this.closed&&!signal.aborted){
      try{
        const response=await this.request(this.url,{signal,cache:'no-store'});
        if(!response.ok||!response.body||!/^multipart\/x-mixed-replace\b/i.test(response.headers.get('content-type')??''))throw new Error('MJPEG listener returned an invalid stream response');
        const decoder=new MjpegMultipartDecoder();
        for await(const chunk of response.body as unknown as AsyncIterable<Uint8Array>){
          if(this.closed||signal.aborted)break;
          for(const frame of decoder.push(chunk))this.publish(frame);
        }
        if(!this.closed&&!signal.aborted)this.lastError=new Error('MJPEG stream ended');
      }catch(error){if(this.closed||signal.aborted)break;this.lastError=error;}
      if(!this.closed&&!signal.aborted)await new Promise<void>(resolve=>{let timer:ReturnType<typeof setTimeout>;const done=()=>{clearTimeout(timer);signal.removeEventListener('abort',aborted);resolve();};const aborted=()=>done();timer=setTimeout(done,this.reconnectDelayMs);signal.addEventListener('abort',aborted,{once:true});});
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
