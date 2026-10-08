import {ActionRejectedError} from '@vela/device/integration';
import {EvidenceBundleSchema,type EvidenceBundle,type NetworkObservation,type Observation} from './contracts.js';
import type {ArtifactStore} from './runtime-ports.js';
import type {ModelObservation} from './observation.js';
import type {ModelTimelineFrame} from './model.js';
import type {CapturedTimeline} from './timeline.js';
import {SecretLedger} from './secrecy.js';
import {bytesHash,id} from './identity.js';

export class EvidenceCollector {
  readonly observationIds: string[] = [];
  readonly screenshots:Record<string,{path:string;sha256:string}>={};
  readonly actionEventIds: string[] = [];
  readonly artifacts: string[] = [];
  readonly warnings: string[] = [];
  private screenshotCount = 0;
  readonly secrets=new SecretLedger();

  constructor(private readonly store: ArtifactStore, readonly attemptId: string) {}

  async readImage(reference:string){if(!this.store.readArtifact)throw new ActionRejectedError('This artifact store cannot read image anchors');return Buffer.from(await this.store.readArtifact(reference));}
  async imageArtifact(name:string,bytes:Buffer){
    if(!this.secrets.pixelsAllowed)throw new ActionRejectedError('Image evidence is unavailable after secret input');
    const file=await this.store.blob(this.attemptId,id(name)+'.png',bytes);this.artifacts.push(file);return file;
  }

  async attachment(caseId:string,name:string,input:{contentType:string;body:string|Uint8Array}){
    if(!name||name.length>200||!input.contentType||input.contentType.length>100)throw new Error('Attachment metadata is invalid');
    const text=input.contentType.startsWith('text/')||['application/json','application/xml'].includes(input.contentType);
    if(!text&&!this.secrets.pixelsAllowed)throw new ActionRejectedError('Binary attachments are unavailable after secret input');
    const bytes=Buffer.from(input.body);if(bytes.length>16*1024*1024)throw new Error('Attachment exceeds 16 MiB');
    const body=text?Buffer.from(this.secrets.text(bytes.toString('utf8'))):bytes;
    const extension=input.contentType==='image/png'?'.png':input.contentType==='application/json'?'.json':text?'.txt':'.bin';
    const file=await this.store.blob(this.attemptId,id('attachment')+extension,body);this.artifacts.push(file);
    await this.action('test_attachment',{caseId,name,contentType:input.contentType,path:file,bytes:body.length});
  }

  async visualFocus(observationId:string,frame:ModelObservation){
    if(!frame.screenshot||!frame.imageHash||!frame.visualFrame)throw new ActionRejectedError('Focused visual evidence is incomplete');
    const file=await this.store.blob(this.attemptId,`${id('visual_focus')}.png`,Buffer.from(frame.screenshot,'base64'));this.artifacts.push(file);
    await this.action('visual_focus',{observationId,imageHash:frame.imageHash,sourceImageHash:frame.visualFrame.sourceImageHash,rect:frame.visualFrame.rect,depth:frame.visualFrame.depth,path:file});
  }

  async timeline(caseId:string,capture:CapturedTimeline):Promise<ModelTimelineFrame[]>{
    if(!this.secrets.pixelsAllowed)throw new ActionRejectedError('Temporal pixel evidence is unavailable after secret input');
    const paths=new Map<string,string>(),frames:ModelTimelineFrame[]=[],evidence:Record<string,unknown>[]=[];
    for(const frame of capture.frames){
      const imageHash=bytesHash(frame.bytes),extension=frame.mimeType==='image/jpeg'?'.jpg':'.png';let path=paths.get(imageHash);
      if(!path){path=await this.store.blob(this.attemptId,`${id('timeline_frame')}${extension}`,frame.bytes);paths.set(imageHash,path);this.artifacts.push(path);this.screenshotCount++;}
      frames.push({sequence:frame.sequence,receivedAt:frame.receivedAt,mimeType:frame.mimeType,imageHash,screenshot:frame.bytes.toString('base64')});
      evidence.push({sequence:frame.sequence,receivedAt:frame.receivedAt,mimeType:frame.mimeType,imageHash,path});
    }
    await this.action('temporal_observation',{caseId,source:capture.source,mode:capture.mode,startedAt:capture.startedAt,endedAt:capture.endedAt,frameCount:frames.length,uniqueImages:paths.size,frames:evidence});
    return frames;
  }

  async observation(observation: Observation) {
    const artifactRefs: Record<string, string> = {};
    if (observation.screenshot && this.secrets.pixelsAllowed) {
      const path = await this.store.blob(this.attemptId, `${observation.id}.png`, Buffer.from(observation.screenshot, 'base64'));
      this.artifacts.push(path);
      artifactRefs.screenshot = path;this.screenshots[observation.id]={path,sha256:bytesHash(Buffer.from(observation.screenshot,'base64'))};
      this.screenshotCount++;
    }
    if (observation.tree) {
      const extension = observation.treeFormat === 'json' ? 'json' : 'xml';
      const path = await this.store.blob(this.attemptId, `${observation.id}.${extension}`, this.secrets.text(observation.tree));
      this.artifacts.push(path);
      artifactRefs.tree = path;
    }
    const event = await this.store.event(this.attemptId, 'observation', this.secrets.eventData({
      id: observation.id,
      at: observation.at,
      appId: observation.appId,
      width: observation.width,
      height: observation.height,
      treeComplete: observation.treeComplete,
      treeSource: observation.treeSource,
      treeError: observation.treeError,
      timings: observation.timings,
      warnings: observation.warnings,
      artifacts: artifactRefs,
    }));
    this.observationIds.push(observation.id);
    for (const warning of observation.warnings ?? []) this.warnings.push(this.secrets.text(warning));
    return observation;
  }

  async action(type: string, data: unknown) {
    const event = await this.store.event(this.attemptId, type, this.secrets.eventData(data));
    this.actionEventIds.push(event.id);
    return event;
  }

  addArtifacts(paths: string[]) { this.artifacts.push(...paths); }
  warn(message: string) { this.warnings.push(this.secrets.text(message)); }
  async record<T>(kind:string,key:string):Promise<T|undefined>{try{return await this.store.get<T>(kind,key);}catch(error:any){if(error?.code==='ENOENT')return undefined;throw error;}}
  putRecord(kind:string,key:string,value:unknown){return this.store.put(kind,key,this.secrets.redact(value));}

  bundle(network: NetworkObservation | undefined, video: EvidenceBundle['completeness']['video'], networkRequested = false, networkSupported = true): EvidenceBundle {
    const networkStatus: EvidenceBundle['completeness']['network'] = networkRequested && !networkSupported ? 'unsupported' : !network ? (networkRequested ? 'partial' : 'not_requested')
      : network.archiveError || network.droppedFlows || network.inflight || network.observedRequestsComplete === false ? 'partial' : 'complete';
    return EvidenceBundleSchema.parse({
      id: id('evidence'),
      attemptId: this.attemptId,
      observationIds: [...new Set(this.observationIds)],
      actionEventIds: [...new Set(this.actionEventIds)],
      networkFlowIds: network?.flows.map(flow => flow.id) ?? [],
      artifacts: [...new Set(this.artifacts)],
      completeness: {device: this.observationIds.length > 0, screenshots: this.screenshotCount > 0, network: networkStatus, video},
      warnings: [...new Set(this.warnings)],
      createdAt: new Date().toISOString(),
    });
  }
}
