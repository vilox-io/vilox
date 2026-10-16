import {WebViewInspection,WebViewSelector as SelectorSchema,type WebViewSelector,type WebViewAction} from '@vilox/device/integration';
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
 getByPlaceholder(value:string){return this.locator(`[placeholder=${cssString(value)}]`);}
 getByTitle(value:string){return this.locator(`[title=${cssString(value)}]`);}
 getByAltText(value:string){return this.locator(`[alt=${cssString(value)}]`);}
 getByText(value:string|RegExp,options:{exact?:boolean}={}){return this.locator('*').text(value,options.exact??true,true);}
 getByRole(role:string,options:{name?:string|RegExp;exact?:boolean;includeHidden?:boolean}={}){return this.locator('*').role(role,options);}
 getByLabel(name:string|RegExp,options:{exact?:boolean}={}){return this.locator('*').label(name,options.exact??true);}
 async frame(selector:string,expectedUrl:string){await this.inspect();return DomPage.connect(this.runtime,this.url,[...this.rootPath,{kind:'frame',selector,expectedUrl}],this.documentId);}
 async shadow(selector:string){await this.inspect();return DomPage.connect(this.runtime,this.url,[...this.rootPath,{kind:'shadow',selector}],this.documentId);}
 /** Navigation requires a new explicit binding; old locators never silently follow another document. */
 async refresh(){return DomPage.connect(this.runtime,this.url,this.rootPath);}
 async inspect(selector?:WebViewSelector):Promise<Inspection>{return WebViewInspection.parse(await this.call({type:'inspect',selector}));}
 async mutate(type:'click'|'fill',selector:WebViewSelector,options:{text?:string;timeoutMs?:number}){await this.call({type,selector,...options});}
 private call(input:object){return this.runtime.webview!({...input,targetUrl:this.url,expectedUrl:this.url,rootPath:this.rootPath,expectedDocumentId:this.documentId,expectedContextId:this.contextId} as PlannedWebViewAction);}
}

export class DomLocator {
 constructor(readonly page:DomPage,readonly selector:WebViewSelector){}
 private derive(step:Extract<WebViewSelector,object>['steps'][number]){return new DomLocator(this.page,SelectorSchema.parse({steps:[...(typeof this.selector==='string'?[{kind:'css',value:this.selector}]:this.selector.steps),step]}));}
 locator(selector:string){return this.derive({kind:'css',value:selector});}
 text(value:string|RegExp,exact:boolean,smallest=false){return this.derive({kind:'text',value:typeof value==='string'?value:{source:value.source,flags:value.flags.replace(/[gy]/g,'')},exact,smallest});}
 role(role:string,options:{name?:string|RegExp;exact?:boolean;includeHidden?:boolean}){return this.derive({kind:'role',role,name:options.name instanceof RegExp?{source:options.name.source,flags:options.name.flags.replace(/[gy]/g,'')}:options.name,exact:options.exact??true,includeHidden:options.includeHidden??false});}
 label(name:string|RegExp,exact:boolean){return this.derive({kind:'label',name:name instanceof RegExp?{source:name.source,flags:name.flags.replace(/[gy]/g,'')}:name,exact});}
 filter(options:{hasText:string|RegExp}){return this.text(options.hasText,false);}
 nth(index:number){if(!Number.isInteger(index)||index<0)throw new Error('DOM index must be a nonnegative integer');return this.derive({kind:'nth',index});}
 first(){return this.nth(0);}
 last(){return this.derive({kind:'nth',index:-1});}
 getByTestId(id:string){return this.locator(`[data-testid=${cssString(id)}]`);}
 getByText(value:string|RegExp,options:{exact?:boolean}={}){return this.locator('*').text(value,options.exact??true,true);}
 getByRole(role:string,options:{name?:string|RegExp;exact?:boolean;includeHidden?:boolean}={}){return this.locator('*').role(role,options);}
 getByLabel(name:string|RegExp,options:{exact?:boolean}={}){return this.locator('*').label(name,options.exact??true);}
 click(options:{timeoutMs?:number}={}){return this.page.mutate('click',this.selector,options);}
 tap(options:{timeoutMs?:number}={}){return this.click(options);}
 fill(text:string,options:{timeoutMs?:number}={}){return this.page.mutate('fill',this.selector,{...options,text});}
 clear(options:{timeoutMs?:number}={}){return this.fill('',options);}
 async read(){const result=await this.page.inspect(this.selector);if(!result.complete)throw new Error('Truncated DOM results cannot establish exact matches or absence');return result.elements;}
 async count(){return(await this.read()).length;}
 async textContent(){const elements=await this.read();if(elements.length!==1||!elements[0]!.textComplete)throw new Error('DOM text requires one complete, readable element');return elements[0]!.text;}
 async inputValue(){const elements=await this.read();if(elements.length!==1||!elements[0]!.valueAvailable||elements[0]!.value===undefined)throw new Error('DOM input requires one readable value');return elements[0]!.value;}
 private async state(property:'visible'|'enabled'|'editable'|'checked'|'focused'){const elements=await this.read();if(elements.length===0&&property==='visible')return false;if(elements.length!==1||elements[0]![property]===undefined)throw new Error('DOM state requires one element with known state');return elements[0]![property]!;}
 isVisible(){return this.state('visible');}
 isEnabled(){return this.state('enabled');}
 isEditable(){return this.state('editable');}
 isChecked(){return this.state('checked');}
 isFocused(){return this.state('focused');}
 async waitFor(options:{state?:'visible'|'hidden'|'attached'|'detached';timeoutMs?:number}={}){
  const state=options.state??'visible',timeout=options.timeoutMs??5000,runtime=this.page.runtime;
  if(!['visible','hidden','attached','detached'].includes(state))throw new Error('Invalid DOM wait state');
  if(!Number.isInteger(timeout)||timeout<0||timeout>30000)throw new Error('Invalid DOM wait timeout');
  const end=Math.min(runtime.deadline,Date.now()+timeout);
  for(;;){runtime.signal.throwIfAborted();const elements=await this.read();if((state==='visible'||state==='hidden')&&elements.length>1)throw new Error('DOM visibility requires a unique target');
   const visible=Boolean(elements[0]?.visible),done=state==='attached'?elements.length>0:state==='detached'?elements.length===0:state==='visible'?visible:!visible;
   if(done&&Date.now()<runtime.deadline&&(timeout===0||Date.now()<=end))return;
   if(Date.now()>=end)throw new Error('DOM wait did not reach the requested state');await pause(Math.min(100,end-Date.now()),undefined,{signal:runtime.signal});
  }
 }
}

export class DomExpectation {
 constructor(private readonly locator:DomLocator,private readonly track:<T>(task:Promise<T>)=>Promise<T>,private readonly negated=false,private readonly soft=false){}
 get not(){return new DomExpectation(this.locator,this.track,!this.negated,this.soft);}
 private check(property:'visible'|'enabled'|'editable'|'checked'|'focused'|'text'|'value'|'count'|'present',expected:unknown,options:{timeoutMs?:number}={}){
  return this.track((async()=>{
   const runtime=this.locator.page.runtime,timeoutMs=options.timeoutMs??5000;if(!Number.isInteger(timeoutMs)||timeoutMs<0||timeoutMs>30000)throw new Error('Invalid DOM assertion timeout');
   const end=Math.min(runtime.deadline,Date.now()+timeoutMs);let actual:unknown,pass=false;
   for(;;){
    runtime.signal.throwIfAborted();const elements=await this.locator.read(),e=elements.length===1?elements[0]:undefined;
    actual=property==='count'?elements.length:property==='present'?elements.length>0:property==='visible'?elements.length>1?undefined:Boolean(e?.visible):['enabled','editable','checked','focused'].includes(property)?e?.[property as 'enabled'|'editable'|'checked'|'focused']:property==='text'?Array.isArray(expected)?elements.every(e=>e.textComplete)?elements.map(e=>e.text):undefined:e?.textComplete?e.text:undefined:e?.valueAvailable?e.value:undefined;
    const match=(a:unknown,b:unknown):boolean=>b instanceof RegExp?typeof a==='string'&&new RegExp(b.source,b.flags.replace(/[gy]/g,'')).test(a):Array.isArray(b)?Array.isArray(a)&&a.length===b.length&&b.every((item,i)=>match(a[i],item)):a===b;
    const matches=match(actual,expected);
    pass=actual!==undefined&&(this.negated?!matches:matches)&&Date.now()<runtime.deadline&&(timeoutMs===0||Date.now()<=end);if(pass||Date.now()>=end)break;await pause(Math.min(100,end-Date.now()),undefined,{signal:runtime.signal});
   }
   if(!runtime.assertValue)throw new Error('DOM assertions require an evidence owner');
   await runtime.assertValue({description:`DOM ${property}: ${typeof this.locator.selector==='string'?this.locator.selector:JSON.stringify(this.locator.selector)}`.slice(0,1000),verdict:pass?'passed':actual===undefined?'inconclusive':'failed',actual:String(actual).slice(0,16000),expected:((this.negated?'not ':'')+String(expected)).slice(0,16000),reason:pass?'Bound document independently confirmed the expectation':'DOM expectation did not become true within its budget',soft:this.soft});
  })());
 }
 toBeVisible(options={}){return this.check('visible',true,options);}
 toBeHidden(options={}){return this.check('visible',false,options);}
 toBeEnabled(options={}){return this.check('enabled',true,options);}
 toBeDisabled(options={}){return this.check('enabled',false,options);}
 toBeEditable(options={}){return this.check('editable',true,options);}
 toBeChecked(options={}){return this.check('checked',true,options);}
 toBeFocused(options={}){return this.check('focused',true,options);}
 toHaveText(text:string|RegExp|readonly (string|RegExp)[],options={}){return this.check('text',text,options);}
 toHaveValue(value:string|RegExp,options={}){return this.check('value',value,options);}
 toHaveCount(count:number,options={}){return this.check('count',count,options);}
 toExist(options={}){return this.check('present',true,options);}
}
