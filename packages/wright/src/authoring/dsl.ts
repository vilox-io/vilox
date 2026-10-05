import type {BoundDeviceOperation} from '@vela/device/integration';
import {AsyncLocalStorage} from 'node:async_hooks';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {CaseSchema,type Check,type Project,type StepAction,type TestCase,type Observation} from '../contracts.js';
import {CodeExecutionError,withAbort,type TestRuntime} from '../execution.js';
import {FixturePool,WorkerFixtures,type WorkerInfo,type FixtureDefinition,type FixtureDefinitions,type FixtureRegistry} from './fixtures.js';
import {digest,id} from '../identity.js';
import {locateObservation,type LocatorExpression} from '../locator.js';
import {z} from 'zod';

export interface TestOptions {fixtures?:string[];id?:string;tags?:string[];dependsOn?:string[];platform?:Project['platform'];profileData?:unknown}
export interface AgentOptions {strategy?:'direct'|'planned';allowUnchangedRepeat?:boolean;maxModelCalls?:number;constraints?:string[];maxDecisions?:number;cache?:'strict'|'fallback'|'off'}
export interface TestFixtures {workerInfo:WorkerInfo;screen:Screen;agent:AgentFixture;device:DeviceFixture;vars:Readonly<Record<string,string>>;signal:AbortSignal;testInfo:TestInfo}
export type TestBody<Fixtures=TestFixtures>=(fixtures:Fixtures)=>void|Promise<void>;
interface Hook {body:TestBody<any>;fixtures:FixtureRegistry}
interface Suite {title?:string;before:Hook[];after:Hook[]}
export interface TestDefinition {requestedFixtures:readonly string[];testCase:TestCase;titlePath:string[];body:TestBody<any>;scopes:Suite[];fixtures:FixtureRegistry}
export interface TestInfo {id:string;title:string;source:TestCase['source'];attach(name:string,attachment:{contentType:string;body:string|Uint8Array}):Promise<void>}
interface ExecutionContext {runtime:TestRuntime;lifecycle:{phase:'test'|'teardown'|'finished'};parentId?:string}
const execution=new AsyncLocalStorage<ExecutionContext>();
async function testStep<T>(title:string,body:()=>T|Promise<T>):Promise<T>{
  const context=execution.getStore();if(!context?.runtime.event)throw new Error('test.step requires an active instrumented test');
  if(!title||title.length>500)throw new Error('Step title is invalid');
  if(context.lifecycle.phase!=='teardown')context.runtime.signal.throwIfAborted();
  const stepId=id('user_step'),event={id:stepId,parentId:context.parentId,title};
  await context.runtime.event({...event,phase:'started'});
  try{const result=await execution.run({...context,parentId:stepId},async()=>body());await context.runtime.event({...event,phase:'completed'});return result;}
  catch(error){await context.runtime.event({...event,phase:'failed',error:error instanceof Error?error.message:String(error)});throw error;}
}
export interface TestType<Fixtures> {
  (title:string,body:TestBody<Fixtures>):void;
  (title:string,options:TestOptions,body:TestBody<Fixtures>):void;
  step<T>(title:string,body:()=>T|Promise<T>):Promise<T>;
  extend<Added extends object>(fixtures:FixtureDefinitions<Added,Fixtures & Added>):TestType<Fixtures & Added>;
  beforeEach(body:TestBody<Fixtures>):void;
  afterEach(body:TestBody<Fixtures>):void;
}
interface Collection {root:string;definitions:TestDefinition[];scopes:Suite[]}
const collection=new AsyncLocalStorage<Collection>();

function sourceLocation(){
  const own=fileURLToPath(import.meta.url);
  for(const line of new Error().stack?.split('\n').slice(2)??[]){
    const match=/(?:\(|at\s+)(file:\/\/[^()]+|\/[^()]+):(\d+):(\d+)\)?$/.exec(line.trim());
    if(!match)continue;
    const file=match[1]!.startsWith('file:')?fileURLToPath(new URL(match[1]!)):match[1]!;
    if(file===own)continue;
    return{file,line:Number(match[2]),column:Number(match[3])};
  }
  throw new Error('Cannot determine the test source location');
}
function current(){const scope=collection.getStore();if(!scope)throw new Error('Tests and hooks can only be declared while collecting a Vela test file');return scope;}
export async function collectDefinitions(root:string,load:()=>Promise<void>):Promise<TestDefinition[]>{
  const scope:Collection={root,definitions:[],scopes:[{before:[],after:[]}]};
  await collection.run(scope,load);
  const ids=new Set<string>();
  for(const definition of scope.definitions){if(ids.has(definition.testCase.id))throw new Error(`Duplicate test ID: ${definition.testCase.id}`);ids.add(definition.testCase.id);}
  return scope.definitions;
}
const builtinNames=new Set(['screen','agent','device','vars','signal','testInfo','workerInfo']);
function createTest<Fixtures>(registry:FixtureRegistry):TestType<Fixtures>{
  const declare=((title:string,optionsOrBody:TestOptions|TestBody<Fixtures>,body?:TestBody<Fixtures>)=>{
    const scope=current(),options=typeof optionsOrBody==='function'?{}:optionsOrBody,callback=typeof optionsOrBody==='function'?optionsOrBody:body;
    if(typeof callback!=='function')throw new Error('Test body must be a function');
    const source=sourceLocation(),titlePath=[...scope.scopes.flatMap(s=>s.title?[s.title]:[]),title];
    const id=options.id??`case_${digest({file:path.relative(scope.root,source.file).split(path.sep).join('/'),titlePath}).slice(0,16)}`;
    const testCase=CaseSchema.parse({id,title,goal:titlePath.join(' › '),mode:'code',source,tags:options.tags,dependsOn:options.dependsOn,platform:options.platform,profileData:options.profileData,steps:[],checks:[]});
    scope.definitions.push({requestedFixtures:options.fixtures??[],testCase,titlePath,body:callback,scopes:[...scope.scopes],fixtures:registry});
  }) as TestType<Fixtures>;
  declare.step=testStep;
  declare.extend=<Added extends object>(definitions:FixtureDefinitions<Added,Fixtures & Added>)=>{
    const extended=new Map(registry);
    for(const [name,definition] of Object.entries(definitions) as [string,FixtureDefinition<unknown,Fixtures & Added>][] ){
      if(builtinNames.has(name)||extended.has(name))throw new Error(`Fixture ${name} is already defined`);
      if(!definition||!Array.isArray(definition.deps)||typeof definition.setup!=='function')throw new Error(`Invalid fixture definition: ${name}`);
      if(definition.scope!==undefined&&!['test','worker'].includes(definition.scope)||definition.auto!==undefined&&typeof definition.auto!=='boolean'||definition.deps.some(dep=>typeof dep!=='string')||new Set(definition.deps).size!==definition.deps.length)throw new Error(`Invalid fixture scope or dependencies: ${name}`);
      extended.set(name,{deps:[...definition.deps],setup:definition.setup,auto:definition.auto,scope:definition.scope});
    }
    return createTest<Fixtures & Added>(extended);
  };
  declare.beforeEach=body=>{current().scopes.at(-1)!.before.push({body,fixtures:registry});};
  declare.afterEach=body=>{current().scopes.at(-1)!.after.push({body,fixtures:registry});};
  return declare;
}
export const test=createTest<TestFixtures>(new Map());
export function describe(title:string,body:()=>void){const scope=current();scope.scopes.push({title,before:[],after:[]});try{const result:unknown=body();if(result&&typeof (result as any).then==='function')throw new Error('describe must be synchronous');}finally{scope.scopes.pop();}}
export const beforeEach=test.beforeEach;
export const afterEach=test.afterEach;
export function defineFlow<Params>(body:(fixtures:TestFixtures,params:Params)=>void|Promise<void>){return body;}

export async function executeDefinition(definition:TestDefinition,runtime:TestRuntime,variables:Readonly<Record<string,string>>={},teardownTimeoutMs=5000,workerFixtures?:WorkerFixtures){
  const workers=workerFixtures??new WorkerFixtures();let failure:unknown;
  try{await execution.run({runtime,lifecycle:{phase:'test'}},()=>executeWithFixtures(definition,runtime,variables,teardownTimeoutMs,workers));}catch(error){failure=error;}
  if(!workerFixtures){const errors=await workers.close(AbortSignal.timeout(teardownTimeoutMs));if(errors.length)failure=new CodeExecutionError([failure,...errors].filter(Boolean).map(error=>error instanceof Error?error.message:String(error)).join('; '),'failed');}
  if(failure)throw failure;
}
async function executeWithFixtures(definition:TestDefinition,runtime:TestRuntime,variables:Readonly<Record<string,string>>,teardownTimeoutMs:number,workers:WorkerFixtures){
  const deadline=new AbortController(),ended=new AbortController();
  const timer=setTimeout(()=>deadline.abort(new Error('Test deadline reached')),Math.max(0,runtime.deadline-Date.now()));
  const signal=AbortSignal.any([runtime.signal,deadline.signal,ended.signal]);
  const pending=new Set<Promise<unknown>>();
  const admit=<T>(operation:()=>Promise<T>)=>{
    signal.throwIfAborted();const task=operation();pending.add(task);
    void task.then(()=>pending.delete(task),()=>pending.delete(task));return task;
  };
  const live:TestRuntime={...runtime,signal,
    action:(title,action)=>admit(()=>runtime.action(title,action)),
    check:check=>admit(()=>runtime.check(check)),
    observe:()=>admit(()=>runtime.observe()),
    ...(runtime.query?{query:(request:Parameters<NonNullable<TestRuntime['query']>>[0])=>admit(()=>runtime.query!(request))}:{}),
    ...(runtime.watch?{watch:(request:Parameters<NonNullable<TestRuntime['watch']>>[0])=>admit(()=>runtime.watch!(request))}:{}),
    ...(runtime.deviceOperation?{deviceOperation:(request:BoundDeviceOperation)=>admit(()=>runtime.deviceOperation!(request))}:{}),
  };
  execution.getStore()!.runtime=live;
  const testInfo:TestInfo={id:definition.testCase.id,title:definition.testCase.title,source:definition.testCase.source,attach:(name,attachment)=>{if(!runtime.attach)throw new Error('Attachments are unavailable in this execution host');return runtime.attach(name,attachment);}};
  const builtins:TestFixtures={workerInfo:workers.info,testInfo,screen:new Screen(live),device:new DeviceFixture(live),agent:new AgentFixture(live),vars:Object.freeze({...variables}),signal};
  let pool:FixturePool|undefined;const errors:unknown[]=[],cleanupErrors:unknown[]=[];
  const entered:Suite[]=[];let fixtures:Record<string,unknown>|undefined;
  try{
    signal.throwIfAborted();
    for(const suite of definition.scopes)for(const hook of [...suite.before,...suite.after])for(const [name,fixture] of hook.fixtures){
      if(definition.fixtures.get(name)!==fixture)throw new Error(`Hook fixture ${name} does not belong to this test's fixture set`);
    }
    const shared=await withAbort(workers.setup(definition.fixtures,definition.requestedFixtures,variables),signal);
    pool=new FixturePool(definition.fixtures,{...builtins,...shared});
    fixtures=await withAbort(pool.setup(definition.requestedFixtures),signal);
    for(const suite of definition.scopes){entered.push(suite);for(const hook of suite.before)await withAbort(Promise.resolve().then(()=>{signal.throwIfAborted();return hook.body(fixtures);}),signal);}
    await withAbort(Promise.resolve().then(()=>{signal.throwIfAborted();return definition.body(fixtures);}),signal);
  }catch(error){errors.push(error);}
  finally{
    clearTimeout(timer);execution.getStore()!.lifecycle.phase='teardown';
    const cleanup=new AbortController(),cleanupTimer=setTimeout(()=>cleanup.abort(new Error('Test teardown deadline reached')),teardownTimeoutMs);
    cleanup.signal.addEventListener('abort',()=>ended.abort(cleanup.signal.reason),{once:true});
    try{
      // A fixture must not release business resources while its native action is in flight.
      await withAbort(Promise.allSettled([...pending]),cleanup.signal);
      if(fixtures)for(const suite of entered.reverse())for(const hook of suite.after){
        try{cleanup.signal.throwIfAborted();await withAbort(Promise.resolve().then(()=>hook.body(fixtures)),cleanup.signal);}catch(error){cleanupErrors.push(error);}
      }
      if(pool)cleanupErrors.push(...await pool.close(cleanup.signal));
      await withAbort(Promise.allSettled([...pending]),cleanup.signal);
    }catch(error){cleanupErrors.push(error);}
    finally{clearTimeout(cleanupTimer);execution.getStore()!.lifecycle.phase='finished';ended.abort(new Error('Test attempt ended'));}
  }
  if(errors.length||cleanupErrors.length)throw new CodeExecutionError([...errors,...cleanupErrors].map(error=>error instanceof Error?error.message:String(error)).join('; '),cleanupErrors.length?'failed':'complete');
}

export class Locator{
  constructor(private readonly runtime:TestRuntime,readonly expression:LocatorExpression){}
  private child(expression:LocatorExpression){return new Locator(this.runtime,{kind:'descendant',ancestor:this.expression,locator:expression});}
  getByRole(role:string,options:{name?:string}={}){return this.child(roleExpression(role,options.name));}
  getByText(text:string,options:{exact?:boolean}={}){return this.child(options.exact===false?{textContains:text}:{text});}
  getByLabel(label:string){return this.child({description:label});}
  getByTestId(testId:string){return this.child(testIdExpression(testId));}
  getByPlaceholder(placeholder:string){return this.child({placeholder});}
  filter(options:{hasText?:string;hasNotText?:string;has?:Locator;hasNot?:Locator}){return new Locator(this.runtime,{kind:'filter',locator:this.expression,hasText:options.hasText,hasNotText:options.hasNotText,has:options.has?.expression,hasNot:options.hasNot?.expression});}
  and(other:Locator){return new Locator(this.runtime,{kind:'and',locators:[this.expression,other.expression]});}
  or(other:Locator){return new Locator(this.runtime,{kind:'or',locators:[this.expression,other.expression]});}
  nth(index:number){return new Locator(this.runtime,{kind:'nth',locator:this.expression,index});}
  first(){return this.nth(0);}last(){return this.nth(-1);}
  tap(options:{timeoutMs?:number}={}){return this.runtime.action('Tap locator',{type:'tap',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  doubleTap(options:{timeoutMs?:number}={}){return this.runtime.action('Double tap locator',{type:'double_tap',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  longPress(options:{timeoutMs?:number;durationMs?:number}={}){return this.runtime.action('Long press locator',{type:'long_press',selector:this.expression,timeoutMs:options.timeoutMs??5000,durationMs:options.durationMs??700});}
  fill(text:string,options:{timeoutMs?:number}={}){return this.runtime.action('Fill locator',{type:'fill',selector:this.expression,timeoutMs:options.timeoutMs??5000,text});}
  fillSecret(secretName:string,options:{timeoutMs?:number}={}){return this.runtime.action('Fill secret',{type:'fill_secret',selector:this.expression,timeoutMs:options.timeoutMs??5000,secretName});}
  waitFor(options:{timeoutMs?:number}={}){return this.runtime.action('Wait for locator',{type:'wait_for',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  scrollIntoViewIfNeeded(options:{timeoutMs?:number;maxSwipes?:number;direction?:'up'|'down';container?:Locator}={}){if(options.container&&options.container.runtime!==this.runtime)throw new Error('Scroll container belongs to another test runtime');return this.runtime.action('Scroll locator into view',{type:'scroll_to',selector:this.expression,container:options.container?.expression,timeoutMs:options.timeoutMs??10000,maxSwipes:options.maxSwipes??10,direction:options.direction??'up'});}
  async count(){const observation=await this.runtime.observe();if(observation.treeError||observation.treeComplete!==true)throw new Error('Exact count requires a complete UI scope');return locateObservation(observation,this.expression).length;}
  async textContent(){const observation=await this.runtime.observe(),matches=locateObservation(observation,this.expression);if(observation.treeError||matches.length!==1||matches[0]!.textAvailable===false)throw new Error('Text requires one readable element');return matches[0]!.text;}
  _check(description:string,property:NonNullable<Check['locatorProperty']>,expected:unknown,operator:Check['operator']='equals',timeoutMs=5000){return this.runtime.check({kind:'ui_locator',description,elementSelector:this.expression,locatorProperty:property,expected,operator,timeoutMs,target:'',direction:'response',field:'',textSource:'either'});}
}
function roleExpression(role:string,name?:string):LocatorExpression{return name?{kind:'and',locators:[{role},{kind:'or',locators:[{text:name},{description:name}]}]}:{role};}
function testIdExpression(testId:string):LocatorExpression{return{kind:'or',locators:[{resourceId:testId},{description:testId}]};}
export class Screen{
  constructor(private readonly runtime:TestRuntime){}
  locator(expression:LocatorExpression){return new Locator(this.runtime,expression);}
  getByRole(role:string,options:{name?:string}={}){return this.locator(roleExpression(role,options.name));}
  getByText(text:string,options:{exact?:boolean}={}){return this.locator(options.exact===false?{textContains:text}:{text});}
  getByLabel(label:string){return this.locator({description:label});}
  getByTestId(testId:string){return this.locator(testIdExpression(testId));}
  getByPlaceholder(placeholder:string){return this.locator({placeholder});}
}
class AgentFixture{constructor(private runtime:TestRuntime){}
  check(expectation:string){return this.runtime.check({kind:'visual',description:expectation,expected:expectation,operator:'equals',target:'',direction:'response',field:'',textSource:'either'});}
  waitFor(expectation:string,options:{timeoutMs?:number;intervalMs?:number}={}){return this.runtime.check({kind:'visual',description:expectation,expected:expectation,operator:'equals',target:'',direction:'response',field:'',textSource:'either',timeoutMs:options.timeoutMs??15000,pollIntervalMs:options.intervalMs??3000});}
  async query<T>(instruction:string,schema:z.ZodType<T>){
    if(!this.runtime.query)throw new Error('Observation query requires an insight model');if(!instruction.trim()||instruction.length>4000)throw new Error('Observation query instruction is invalid');
    const jsonSchema=z.toJSONSchema(schema,{io:'output'}) as Record<string,unknown>;if(JSON.stringify(jsonSchema).length>32768)throw new Error('Observation query schema exceeds 32 KiB');
    return schema.parse(await this.runtime.query({instruction,schema:jsonSchema}));
  }
  async watch<T>(instruction:string,schema:z.ZodType<T>,options:{durationMs?:number;intervalMs?:number;maxFrames?:number}={}){
    if(!this.runtime.watch)throw new Error('Temporal observation requires an insight model');if(!instruction.trim()||instruction.length>4000)throw new Error('Temporal observation instruction is invalid');
    const jsonSchema=z.toJSONSchema(schema,{io:'output'}) as Record<string,unknown>;if(JSON.stringify(jsonSchema).length>32768)throw new Error('Temporal observation schema exceeds 32 KiB');
    return schema.parse(await this.runtime.watch({instruction,schema:jsonSchema,durationMs:options.durationMs??2500,intervalMs:options.intervalMs??500,maxFrames:options.maxFrames??6}));
  }
  act(goal:string,options:AgentOptions={}){return this.runtime.action(`Agent: ${goal}`,{type:'agent',goal,constraints:options.constraints??[],maxDecisions:options.maxDecisions??12,strategy:options.strategy??'direct',allowUnchangedRepeat:options.allowUnchangedRepeat??false,maxModelCalls:options.maxModelCalls??24,cache:options.cache??'fallback'});}}
class DeviceFixture{constructor(private runtime:TestRuntime){}execute(request:BoundDeviceOperation){if(!this.runtime.deviceOperation)throw new Error('Native device operations are unavailable in this test host');return this.runtime.deviceOperation(request);}openUrl(url:string){return this.runtime.action('Open URL',{type:'open_url',url});}back(){return this.runtime.action('Back',{type:'back'});}wait(milliseconds:number){return this.runtime.action('Wait',{type:'wait',milliseconds});}swipe(direction:'up'|'down'){return this.runtime.action(`Swipe ${direction}`,{type:'swipe',fromX:.5,fromY:direction==='up'?.75:.25,toX:.5,toY:direction==='up'?.25:.75,durationMs:350});}observe(){return this.runtime.observe();}}
interface ExpectOptions{timeoutMs?:number}
class LocatorExpectation{constructor(private locator:Locator,private negated=false){}get not(){return new LocatorExpectation(this.locator,!this.negated);}toBeVisible(o:ExpectOptions={}){return this.locator._check('Locator visibility','visible',!this.negated,'equals',o.timeoutMs);}toBeEnabled(o:ExpectOptions={}){return this.locator._check('Locator enabled state','enabled',!this.negated,'equals',o.timeoutMs);}toBeChecked(o:ExpectOptions={}){return this.locator._check('Locator checked state','checked',!this.negated,'equals',o.timeoutMs);}toBeFocused(o:ExpectOptions={}){return this.locator._check('Locator focused state','focused',!this.negated,'equals',o.timeoutMs);}toHaveText(text:string,o:ExpectOptions={}){return this.locator._check('Locator text','text',text,this.negated?'absent':'equals',o.timeoutMs);}toHaveValue(value:string,o:ExpectOptions={}){return this.locator._check('Locator value','value',value,this.negated?'absent':'equals',o.timeoutMs);}toHaveCount(count:number,o:ExpectOptions={}){return this.locator._check('Locator count','count',count,this.negated?'absent':'equals',o.timeoutMs);}toExist(o:ExpectOptions={}){return this.locator._check('Locator presence','present',!this.negated,'equals',o.timeoutMs);}}
export function expect(locator:Locator){return new LocatorExpectation(locator);}
