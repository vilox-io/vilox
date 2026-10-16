import type {Element} from './contracts.js';

/** Official UiTest operations on phones and simulators. */
export interface HarmonyControl {
  readonly source:'harmony-uitest-cli';
  ready():Promise<void>;
  /** Window/process metadata only; this channel must not traverse a UI tree. */
  context?():Promise<{appId:string;windowId:number;displayId:number;pid:number;width:number;height:number;orientation:number}>;
  tree(options?:{unfiltered?:boolean}):Promise<unknown>;
  screenshot():Promise<Buffer>;
  click(appId:string,x:number,y:number,width:number,height:number):Promise<void>;
  doubleClick(appId:string,x:number,y:number,width:number,height:number):Promise<void>;
  longClick(appId:string,x:number,y:number,durationMs:number,width:number,height:number):Promise<void>;
  swipe(appId:string,x:number,y:number,x2:number,y2:number,durationMs:number,width:number,height:number):Promise<void>;
  back(appId:string):Promise<void>;
  inputText(target:Element,x:number,y:number,text:string):Promise<void>;
  close():Promise<void>;
}
