import {WebViewInspection,type WebViewAction} from '@vela/device/integration';
import {setTimeout as pause} from 'node:timers/promises';
import type {TestRuntime} from '../execution.js';
import type {PlannedWebViewAction} from '../contracts.js';

type RootPath=NonNullable<Extract<WebViewAction,{type:'inspect'}>['rootPath']>;
type Inspection=ReturnType<typeof WebViewInspection.parse>;
const cssString=(value:string)=>'"'+value.replace(/["\\\n\r\f]/g,char=>'\\'+char.codePointAt(0)!.toString(16)+' ')+'"';

/** A DOM page is bound to an App-owned target URL and a native CDP document epoch. */
export class DomPage {
 private constructor(readonly runtime:TestRuntime,readonly url:string,readonly rootPath:RootPath,private readonly documentId:string,private readonly contextId:string){}
 static async connect(runtime:TestRuntime,url:string,rootPath:RootPath=[],expectedDocumentId?:string){
  if(!runtime.webview)throw new Error('DOM is unavailable in this execution host');
  const result=WebViewInspection.parse(await runtime.webview({type:'inspect',timeoutMs:5000,targetUrl:url,expectedUrl:url,rootPath,expectedDocumentId}));
  return new DomPage(runtime,url,rootPath,result.documentId,result.contextId);
 }
 locator(selector:string){if(!selector.trim()||selector.length>1000)throw new Error('Invalid DOM CSS selector');return new DomLocator(this,selector);}
 getByTestId(id:string){return this.locator(`[data-testid=${cssString(id)}]`);}
 async frame(selector:string,expectedUrl:string){await this.inspect();return DomPage.connect(this.runtime,this.url,[...this.rootPath,{kind:'frame',selector,expectedUrl}],this.documentId);}
 async shadow(selector:string){await this.inspect();return DomPage.connect(this.runtime,this.url,[...this.rootPath,{kind:'shadow',selector}],this.documentId);}
 /** Navigation requires a new explicit binding; old locators never silently follow another document. */
 async refresh(){return DomPage.connect(this.runtime,this.url,this.rootPath);}
 async inspect(selector?:string):Promise<Inspection>{return WebViewInspection.parse(await this.call({type:'inspect',selector}));}
 async mutate(type:'click'|'fill',selector:string,options:{text?:string;timeoutMs?:number}){await this.call({type,selector,...options});}
 private call(input:object){return this.runtime.webview!({...input,targetUrl:this.url,expectedUrl:this.url,rootPath:this.rootPath,expectedDocumentId:this.documentId,expectedContextId:this.contextId} as PlannedWebViewAction);}
}

export class DomLocator {
 constructor(readonly page:DomPage,readonly selector:string){}
 locator(selector:string){return this.page.locator(`:is(${this.selector}) :is(${selector})`);}
 click(options:{timeoutMs?:number}={}){return this.page.mutate('click',this.selector,options);}
 tap(options:{timeoutMs?:number}={}){return this.click(options);}
 fill(text:string,options:{timeoutMs?:number}={}){return this.page.mutate('fill',this.selector,{...options,text});}
 clear(options:{timeoutMs?:number}={}){return this.fill('',options);}
 async read(){const result=await this.page.inspect(this.selector);if(!result.complete)throw new Error('Truncated DOM results cannot establish exact matches or absence');return result.elements;}
 async count(){return(await this.read()).length;}
 async textContent(){const elements=await this.read();if(elements.length!==1||!elements[0]!.textComplete)throw new Error('DOM text requires one complete, readable element');return elements[0]!.text;}
 async inputValue(){const elements=await this.read();if(elements.length!==1||!elements[0]!.valueAvailable||elements[0]!.value===undefined)throw new Error('DOM input requires one readable value');return elements[0]!.value;}
}

export class DomExpectation {
 constructor(private readonly locator:DomLocator,private readonly track:<T>(task:Promise<T>)=>Promise<T>,private readonly negated=false,private readonly soft=false){}
 get not(){return new DomExpectation(this.locator,this.track,!this.negated,this.soft);}
 private check(property:'visible'|'enabled'|'text'|'value'|'count'|'present',expected:unknown,options:{timeoutMs?:number}={}){
  return this.track((async()=>{
   const runtime=this.locator.page.runtime,timeoutMs=options.timeoutMs??5000;if(!Number.isInteger(timeoutMs)||timeoutMs<0||timeoutMs>30000)throw new Error('Invalid DOM assertion timeout');
   const end=Math.min(runtime.deadline,Date.now()+timeoutMs);let actual:unknown,pass=false;
   for(;;){
    runtime.signal.throwIfAborted();const elements=await this.locator.read(),e=elements.length===1?elements[0]:undefined;
    actual=property==='count'?elements.length:property==='present'?elements.length>0:property==='visible'?elements.length>1?undefined:Boolean(e?.visible):property==='enabled'?e?.enabled:property==='text'?e?.textComplete?e.text:undefined:e?.valueAvailable?e.value:undefined;
    const matches=expected instanceof RegExp?typeof actual==='string'&&new RegExp(expected.source,expected.flags.replace(/[gy]/g,'')).test(actual):actual===expected;
    pass=actual!==undefined&&(this.negated?!matches:matches)&&Date.now()<runtime.deadline&&(timeoutMs===0||Date.now()<=end);if(pass||Date.now()>=end)break;await pause(Math.min(100,end-Date.now()),undefined,{signal:runtime.signal});
   }
   if(!runtime.assertValue)throw new Error('DOM assertions require an evidence owner');
   await runtime.assertValue({description:`DOM ${property}: ${this.locator.selector}`,verdict:pass?'passed':actual===undefined?'inconclusive':'failed',actual:String(actual),expected:(this.negated?'not ':'')+String(expected),reason:pass?'Bound document independently confirmed the expectation':'DOM expectation did not become true within its budget',soft:this.soft});
  })());
 }
 toBeVisible(options={}){return this.check('visible',true,options);}
 toBeEnabled(options={}){return this.check('enabled',true,options);}
 toHaveText(text:string|RegExp,options={}){return this.check('text',text,options);}
 toHaveValue(value:string|RegExp,options={}){return this.check('value',value,options);}
 toHaveCount(count:number,options={}){return this.check('count',count,options);}
 toExist(options={}){return this.check('present',true,options);}
}
