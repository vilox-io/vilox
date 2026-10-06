import type {Element} from './contracts.js';

/** Official UiTest operations on phones and simulators. */
export interface HarmonyControl {
  readonly source:'harmony-uitest-cli';
  ready():Promise<void>;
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
