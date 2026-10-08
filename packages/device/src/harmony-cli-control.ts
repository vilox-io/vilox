import type {DeviceOwnership} from './native-process.js';
import {HarmonyArtifactCapture} from './harmony-official.js';
import {harmonyShell} from './harmony-transport.js';
import {ActionRejectedError} from './errors.js';
import type {Element} from './contracts.js';
import type {HarmonyControl} from './harmony-control.js';

type Shell=typeof harmonyShell;
type Capture=(serial:string,kind:'json'|'png',options?:{unfiltered?:boolean})=>Promise<Buffer>;

/** Documented UiTest commands; no installed Vela package or test process. */
export class HarmonyCliControl implements HarmonyControl {
  readonly source='harmony-uitest-cli' as const;
  private focusedTextSupported?:boolean;
  private readonly artifacts:{capture(kind:'json'|'png',options?:{unfiltered?:boolean}):Promise<Buffer>;close():Promise<void>};
  constructor(private serial:string,private shell:Shell=harmonyShell,capture?:Capture,ownership?:DeviceOwnership){
    this.artifacts=capture?{capture:(kind,options)=>capture(serial,kind,options),close:async()=>{}}:new HarmonyArtifactCapture(serial,{shell},ownership);
  }
  async ready(){
    const version=(await this.shell(this.serial,['uitest','--version'],5000)).trim();
    if(!/^\d+\.\d+\.\d+\.\d+$/.test(version))throw Error('Harmony UiTest CLI is unavailable: '+version.slice(0,160));
    // The official release history introduces focus-only `text` in 5.1.1.1.
    // Focused input is the required contract; no coordinate input fallback.
    const parts=version.split('.').map(Number),minimum=[5,1,1,1],first=parts.findIndex((part,index)=>part!==minimum[index]);
    if(parts.some(part=>!Number.isSafeInteger(part)))throw Error('Harmony UiTest CLI is unavailable: '+version.slice(0,160));
    this.focusedTextSupported=first<0||parts[first]!>minimum[first]!;
  }
  async tree(options:{unfiltered?:boolean}={}){return JSON.parse((await this.artifacts.capture('json',options)).toString('utf8'));}
  screenshot(){return this.artifacts.capture('png');}
  private async input(args:string[]){
    const output=await this.shell(this.serial,['uitest','uiInput',...args],15000);
    if(/^\s*(?:\[Fail\]|Error:|Failed\b|Missing parameter\b)/im.test(output))throw Error('Harmony UiTest input failed: '+output.slice(0,300));
  }
  private point(x:number,y:number,width:number,height:number){
    if(![x,y,width,height].every(Number.isSafeInteger)||width<=0||height<=0||x<0||y<0||x>=width||y>=height)
      throw new ActionRejectedError('Harmony point is outside the observed display');
  }
  async click(_appId:string,x:number,y:number,width:number,height:number){this.point(x,y,width,height);await this.input(['click',String(x),String(y)]);}
  async doubleClick(_appId:string,x:number,y:number,width:number,height:number){this.point(x,y,width,height);await this.input(['doubleClick',String(x),String(y)]);}
  async longClick(_appId:string,x:number,y:number,durationMs:number,width:number,height:number){
    this.point(x,y,width,height);
    if(durationMs!==1500)throw new ActionRejectedError('Harmony UiTest CLI longClick has a fixed 1500 ms duration');
    await this.input(['longClick',String(x),String(y)]);
  }
  async swipe(_appId:string,x:number,y:number,x2:number,y2:number,durationMs:number,width:number,height:number){
    this.point(x,y,width,height);this.point(x2,y2,width,height);
    const speed=Math.round(Math.hypot(x2-x,y2-y)*1000/durationMs);
    if(!Number.isSafeInteger(speed)||speed<200||speed>40000)throw new ActionRejectedError('Requested Harmony swipe duration is unsupported for this distance');
    await this.input(['swipe',String(x),String(y),String(x2),String(y2),String(speed)]);
  }
  async back(_appId:string){await this.input(['keyEvent','Back']);}
  private async focusedField(target:Element,expectedText?:string){
    const deadline=Date.now()+2000;
    while(true){
      const raw:any=await this.tree(),found:Array<{attrs:any;bundle:string}>=[];
      const visit=(node:any,bundle:string,focusedWindow:boolean)=>{
        const attrs=node?.attributes??{},current=attrs.bundleName||bundle;
        const inWindow=attrs.bundleName?current===target.packageName&&attrs.focused==='true':focusedWindow;
        if(inWindow&&attrs.id===target.resourceId&&attrs.type===target.className)found.push({attrs,bundle:current});
        for(const child of node?.children??[])visit(child,current,inWindow);
      };
      visit(raw,'',false);
      if(found.length>1||found[0]?.attrs.enabled==='false')throw new ActionRejectedError('Harmony input field is ambiguous or disabled in the focused App window');
      if(found.length===0){if(Date.now()>=deadline)throw new ActionRejectedError('Harmony focused App window did not settle before typing');await new Promise(resolve=>setTimeout(resolve,80));continue;}
      const attrs=found[0]!.attrs,match=/^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$/.exec(String(attrs.bounds??''));
      if(!match||Number(match[3])<=Number(match[1])||Number(match[4])<=Number(match[2])||attrs.visible==='false')throw new ActionRejectedError('Harmony focused field has no visible bounds');
      if(!attrs.hashcode||attrs.hashcode!==target.nativeId)throw new ActionRejectedError('Harmony input field identity changed after focus');
      if(attrs.focused==='true'&&(expectedText===undefined||attrs.text===expectedText))return attrs;
      if(Date.now()>=deadline)throw new ActionRejectedError('Harmony input focus or clearing did not settle before the deadline');
      // UiTest can acknowledge the click before ArkUI commits focus. Observe only;
      // never re-click, clear twice, or type while ownership is uncertain.
      await new Promise(resolve=>setTimeout(resolve,80));
    }
  }
  async inputText(target:Element,x:number,y:number,text:string){
    if(!target.resourceId||!target.packageName||!target.nativeId)throw new ActionRejectedError('Harmony CLI input requires stable field and native IDs');
    if(this.focusedTextSupported===undefined)await this.ready();
    if(!this.focusedTextSupported)throw new ActionRejectedError('Focused input requires UiTest 5.1.1.1 or newer');
    // Coordinate focus is followed by native identity and bounds checks.
    // Clearing requires another check; the driver verifies the final value.
    await this.input(['click',String(x),String(y)]);
    try{
      const focused=await this.focusedField(target);
      if(typeof focused.text!=='string')throw new ActionRejectedError('Harmony native input value is unavailable');
      if(focused.text!==target.text)throw new ActionRejectedError('Harmony input value changed before typing');
      if(focused.text!==''){
        await this.input(['keyEvent','2072','2017']); // Ctrl+A
        await this.input(['keyEvent','2055']); // Delete
        const cleared=await this.focusedField(target,'');
        if(typeof cleared.text!=='string'||cleared.text!=='')throw new ActionRejectedError('Harmony input field did not prove empty; text was not entered');
      }
      // Official `text` writes to the verified focused field. Coordinate
      // `inputText` would click it again and wait another fixed 500 ms.
      if(text)await this.input(['text',text]);
    }catch(error){
      // Even the focus click was dispatched. A later guard failure cannot be
      // reported as a pre-dispatch rejection or safely replayed by the caller.
      if(error instanceof ActionRejectedError)throw new Error(error.message+'; input preparation was dispatched, no replay',{cause:error});
      throw error;
    }
  }
  close(){return this.artifacts.close();}
}
