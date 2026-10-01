import type {DeviceSessionClient} from '@vela/device';
import {SelectorSchema,type Selector} from '@vela/device/selectors';
import {executeCase} from './execute.js';
import type {CaseResult} from './contract.js';

/** Test-facing locators keep ownership and fresh-target validation in the device SDK. */
export class Locator {
 readonly selector:Selector;
 constructor(readonly session:DeviceSessionClient,selector:Selector){this.selector=SelectorSchema.parse(selector);}
 click(options:{timeoutMs?:number;requestId?:string}={}){return this.session.locator(this.selector).tap(options);}
 fill(value:string,options:{timeoutMs?:number;requestId?:string}={}){return this.session.locator(this.selector).fill(value,options);}
}
export function createPage(session:DeviceSessionClient){
 return{
  locator:(selector:Selector)=>new Locator(session,selector),
  getByText:(text:string,within?:Selector['within'])=>new Locator(session,{text,within}),
  getById:(resourceId:string,within?:Selector['within'])=>new Locator(session,{resourceId,within}),
  getByRole:(role:NonNullable<Selector['role']>,within?:Selector['within'])=>new Locator(session,{role,within}),
 };
}
export class AssertionError extends Error {
 constructor(readonly result:CaseResult){super(`${result.verdict}: ${result.error??'UI assertion did not pass'}`);this.name='VelaAssertionError';}
}
export interface AssertionOptions {source:string;description?:string;timeoutMs?:number;stableMs?:number}
/** Model completion and dispatched actions are never accepted as assertion evidence. */
export function expect(locator:Locator){
 const check=async(state:'visible'|'absent'|'enabled'|'disabled'|'checked'|'unchecked',options:AssertionOptions)=>{
  const result=await executeCase(locator.session,{
   id:'ui-assertion',title:options.description??`Expected ${state}`,steps:[],
   checks:[{id:'state',description:options.description??`Expected ${state}`,source:options.source,
    condition:{selector:locator.selector,state,timeoutMs:options.timeoutMs,stableMs:options.stableMs}}],
  });
  if(result.verdict!=='passed')throw new AssertionError(result);
  return result.checks[0]!;
 };
 return{
  toBeVisible:(options:AssertionOptions)=>check('visible',options),
  toBeAbsent:(options:AssertionOptions)=>check('absent',options),
  toBeEnabled:(options:AssertionOptions)=>check('enabled',options),
  toBeDisabled:(options:AssertionOptions)=>check('disabled',options),
  toBeChecked:(options:AssertionOptions)=>check('checked',options),
  toBeUnchecked:(options:AssertionOptions)=>check('unchecked',options),
 };
}
