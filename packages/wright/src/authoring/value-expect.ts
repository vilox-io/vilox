import {isDeepStrictEqual,inspect} from 'node:util';
import type {ZodType} from 'zod';
import {setTimeout as pause} from 'node:timers/promises';
import {withAbort,type TestRuntime,type AuthoredAssertion} from '../execution.js';

export interface ValueExpectContext {runtime:TestRuntime;readOnly<T>(work:()=>T|Promise<T>):Promise<T>;track<T>(task:Promise<T>):Promise<T>}
type Options={soft?:boolean;poll?:{timeoutMs:number;intervalMs:number}};
const describe=(value:unknown)=>inspect(value,{depth:6,maxArrayLength:100,maxStringLength:2000,breakLength:100,customInspect:false,getters:false}).slice(0,16000);
function subset(actual:unknown,expected:unknown,seen=new WeakMap<object,WeakSet<object>>()):boolean{
 if(expected===null||typeof expected!=='object')return isDeepStrictEqual(actual,expected);
 if(actual===null||typeof actual!=='object')return false;
 if(Array.isArray(expected)){if(!Array.isArray(actual)||actual.length!==expected.length)return false;}
 else if(Object.getPrototypeOf(expected)!==Object.prototype&&Object.getPrototypeOf(expected)!==null)return isDeepStrictEqual(actual,expected);
 const matched=seen.get(expected)??new WeakSet<object>();if(matched.has(actual))return true;matched.add(actual);seen.set(expected,matched);
 return Reflect.ownKeys(expected).filter(key=>Object.prototype.propertyIsEnumerable.call(expected,key)).every(key=>Object.hasOwn(actual,key)&&subset(Reflect.get(actual,key),Reflect.get(expected,key),seen));
}

/** Comparisons execute in the source-bound worker; the host records and aggregates them. */
export class ValueExpectation {
 constructor(private actual:unknown,private context:()=>ValueExpectContext,private options:Options={},private negated=false){}
 get not(){return new ValueExpectation(this.actual,this.context,this.options,!this.negated);}
 private match(name:string,expected:unknown,compare:(actual:unknown)=>boolean){return this.context().track(this.evaluate(name,expected,compare));}
 private async evaluate(name:string,expected:unknown,compare:(actual:unknown)=>boolean){
  const context=this.context(),runtime=context.runtime;
  if(!runtime.assertValue)throw new Error('This execution host does not expose authored assertions');
  const poll=this.options.poll,end=Math.min(runtime.deadline,Date.now()+(poll?.timeoutMs??0));
  let actual=this.actual,passed=false,attempts=0,reason:string|undefined,verdict:AuthoredAssertion['verdict']='failed';
  for(;;){
   runtime.signal.throwIfAborted();
   if(poll){
    if(typeof this.actual!=='function')throw new Error('expect.poll requires a read callback');
    const bounded=AbortSignal.any([runtime.signal,AbortSignal.timeout(Math.max(1,end-Date.now()))]);
    try{
     actual=await withAbort(context.readOnly(this.actual as ()=>unknown),bounded);
    }catch(error){reason=(error instanceof Error?error.message:String(error)).slice(0,4000);verdict='inconclusive';break;}
    if(Date.now()>end){reason='Value read completed after the polling deadline';verdict='inconclusive';break;}
   }
   attempts++;try{passed=compare(actual)!==this.negated;}catch(error){reason=(error instanceof Error?error.message:String(error)).slice(0,4000);verdict='inconclusive';break;}
   if(passed){verdict='passed';break;}
   if(!poll||Date.now()>=end)break;
   await pause(Math.min(poll.intervalMs,Math.max(1,end-Date.now())),undefined,{signal:runtime.signal});
  }
  await runtime.assertValue({description:`Value ${this.negated?'not ':''}${name}`,verdict,actual:describe(actual),expected:describe(expected),reason:reason??`${attempts} authored comparison(s): ${passed?'matched':'did not match'}`,soft:this.options.soft===true});
 }
 toBe(expected:unknown){return this.match('toBe',expected,actual=>Object.is(actual,expected));}
 toEqual(expected:unknown){return this.match('toEqual',expected,actual=>isDeepStrictEqual(actual,expected));}
 toMatchObject(expected:object){return this.match('toMatchObject',expected,actual=>subset(actual,expected));}
 toBeTruthy(){return this.match('toBeTruthy',true,actual=>Boolean(actual));}
 toBeFalsy(){return this.match('toBeFalsy',false,actual=>!actual);}
 toBeNull(){return this.match('toBeNull',null,actual=>actual===null);}
 toBeUndefined(){return this.match('toBeUndefined',undefined,actual=>actual===undefined);}
 toBeDefined(){return this.match('toBeDefined','defined',actual=>actual!==undefined);}
 toHaveLength(expected:number){return this.match('toHaveLength',expected,actual=>(typeof actual==='string'||Array.isArray(actual))&&actual.length===expected);}
 toHaveProperty(path:string|readonly(string|number)[],...expected:[]|[unknown]){
  const keys=typeof path==='string'?path.split('.'):[...path];if(!keys.length||keys.some(key=>key===''))throw new Error('Property path must contain non-empty keys');
  return this.match('toHaveProperty',{path:keys,expected},actual=>{let value=actual;for(const key of keys){if(value===null||value===undefined||!(key in Object(value)))return false;value=Reflect.get(Object(value),key);}return!expected.length||isDeepStrictEqual(value,expected[0]);});
 }
 toMatchSchema<T>(schema:ZodType<T>){
  let output:T|undefined;
  return this.context().track(this.evaluate('toMatchSchema','supplied Zod schema',actual=>{const result=schema.safeParse(actual);output=result.success?result.data:undefined;return result.success;}).then(()=>this.negated?undefined:output));
 }
 toContain(expected:unknown){return this.match('toContain',expected,actual=>typeof actual==='string'?typeof expected==='string'&&actual.includes(expected):Array.isArray(actual)&&actual.includes(expected));}
 toContainEqual(expected:unknown){return this.match('toContainEqual',expected,actual=>Array.isArray(actual)&&actual.some(value=>isDeepStrictEqual(value,expected)));}
 toMatch(expected:string|RegExp){return this.match('toMatch',expected,actual=>typeof actual==='string'&&(typeof expected==='string'?actual.includes(expected):new RegExp(expected.source,expected.flags).test(actual)));}
 toBeGreaterThan(expected:number){return this.match('toBeGreaterThan',expected,actual=>typeof actual==='number'&&actual>expected);}
 toBeGreaterThanOrEqual(expected:number){return this.match('toBeGreaterThanOrEqual',expected,actual=>typeof actual==='number'&&actual>=expected);}
 toBeLessThan(expected:number){return this.match('toBeLessThan',expected,actual=>typeof actual==='number'&&actual<expected);}
 toBeLessThanOrEqual(expected:number){return this.match('toBeLessThanOrEqual',expected,actual=>typeof actual==='number'&&actual<=expected);}
 toBeCloseTo(expected:number,digits=2){if(!Number.isInteger(digits)||digits<0)throw new Error('Precision must be a non-negative integer');return this.match('toBeCloseTo',{expected,digits},actual=>typeof actual==='number'&&(actual===expected||Number.isFinite(actual)&&Number.isFinite(expected)&&Math.abs(actual-expected)<.5*10**-digits));}
}
