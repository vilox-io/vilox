/** Per-attempt secret exposure policy shared by evidence, model input and reports. */
export class SecretLedger {
  private readonly values=new Set<string>();
  private pattern?:RegExp;
  private exposed=false;
  get pixelsAllowed(){return !this.exposed;}
  register(value:string){if(value&&!this.values.has(value)){this.values.add(value);this.pattern=undefined;}}
  protect(value:string){this.exposed=true;this.register(value);}
  text(input:string){
    if(!this.values.size)return input;
    // One pass prevents a short secret from redacting the replacement marker
    // produced by another secret, and handles literal regex characters.
    this.pattern??=new RegExp([...new Set([...this.values].flatMap(value=>[value,JSON.stringify(value).slice(1,-1)]))].sort((a,b)=>b.length-a.length).map(value=>value.replace(/[.*+?^${}()|[\]\\]/g,'\\$&')).join('|'),'g');
    return input.replace(this.pattern,'[REDACTED]');
  }
  canPersist(value:unknown){return JSON.stringify(value)===JSON.stringify(this.redact(value));}
  check<T extends {checkId:string;verdict:string;evidenceIds:string[];observedAt?:string}>(value:T):T{
    return{...this.redact(value),checkId:value.checkId,verdict:value.verdict,evidenceIds:value.evidenceIds,observedAt:value.observedAt};
  }
  eventData<T>(input:T):T{
    const clean=this.redact(input);
    if(!input||!clean||typeof input!=='object'||typeof clean!=='object')return clean;
    const before=input as Record<string,any>,after=clean as Record<string,any>;
    for(const key of ['id','caseId','stepId','caseStepId','parentId','observationId','traceId','attemptId','appId','phase','status','role','contentType','path','imageHash'])if(Object.hasOwn(before,key))after[key]=before[key];
    if(before.artifacts)after.artifacts=before.artifacts;
    if(before.result?.checkId&&Array.isArray(before.result.evidenceIds))after.result=this.check(before.result);
    if(before.action&&after.action)for(const key of ['type','observationId','elementId','imageHash'])if(Object.hasOwn(before.action,key))after.action[key]=before.action[key];
    return clean;
  }
  modelInput<T extends {observation:{screenshot?:string};timeline?:{frames:Array<{screenshot?:string;sequence:number;receivedAt:string;mimeType:string;imageHash:string}>}}>(input:T):T{
    const {screenshot,...observation}=input.observation;
    const frameScreens=input.timeline?.frames.map(frame=>frame.screenshot);
    const timeline=input.timeline?{...input.timeline,frames:input.timeline.frames.map(({screenshot:_,...frame})=>frame)}:undefined;
    const result=this.redact({...input,observation,...(timeline?{timeline}:{})}) as T;
    const original=input.observation as Record<string,unknown>,clean=result.observation as Record<string,unknown>;
    const originalProject=(input as {project?:Record<string,unknown>}).project,cleanProject=(result as {project?:Record<string,unknown>}).project;
    if(originalProject&&cleanProject)for(const key of ['id','appId','platform','profileId'])if(Object.hasOwn(originalProject,key))cleanProject[key]=originalProject[key];
    for(const key of ['id','appId','deviceId','imageHash'])if(Object.hasOwn(original,key))clean[key]=original[key];
    if(Array.isArray(original.elements)&&Array.isArray(clean.elements))for(let index=0;index<original.elements.length;index++){const before=original.elements[index],after=clean.elements[index];if(before&&after)for(const key of ['id','parentId','nativeId'])if(Object.hasOwn(before,key))after[key]=before[key];}
    if(this.pixelsAllowed&&screenshot)result.observation.screenshot=screenshot;
    if(input.timeline&&result.timeline)for(let index=0;index<input.timeline.frames.length;index++){
      const before=input.timeline.frames[index]!,after=result.timeline.frames[index]!;
      for(const key of ['sequence','receivedAt','mimeType','imageHash'] as const)(after as Record<string,unknown>)[key]=(before as Record<string,unknown>)[key];
      if(this.pixelsAllowed&&frameScreens?.[index])after.screenshot=frameScreens[index];
    }
    return result;
  }
  redact<T>(input:T):T{
    if(typeof input==='string')return this.text(input) as T;
    if(Array.isArray(input))return input.map(item=>this.redact(item)) as T;
    // Property names are protocol structure, not user text. Redacting them corrupts
    // fields such as observation/verdict whenever a short secret overlaps a name.
    if(input&&typeof input==='object')return Object.fromEntries(Object.entries(input).map(([key,value])=>[key,this.redact(value)])) as T;
    return input;
  }
}
