import type {BoundDeviceOperation} from '@vilox/device/integration';
import {AsyncLocalStorage} from 'node:async_hooks';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {DEFAULT_ACTION_TIMEOUT_MS,JsonValue,CaseSchema,type Check,type Project,type StepAction,type TestCase,type Observation,type Element} from '../contracts.js';
import {AgentToolDescriptorsSchema,CodeExecutionError,withAbort,type TestRuntime,type AgentToolDescriptor,type RuntimeAgentTools} from '../execution.js';
import {FixtureCleanupError,FixturePool,WorkerFixtures,type WorkerInfo,type FixtureDefinition,type FixtureDefinitions,type FixtureRegistry} from './fixtures.js';
import {digest,id} from '../identity.js';
import {locateObservation,locatorNeedsCompleteTree,suggestLocator,serializeText,type TextMatcher,type LocatorExpression} from '../locator.js';
import {z} from 'zod';
import {DomPage,DomLocator,DomExpectation} from './dom.js';
import {ValueExpectation,type ValueExpectContext} from './value-expect.js';
import {isReadOnlyDeviceOperation,targetRect,cropPng} from '@vilox/device/integration';
import {ScreenshotOptionsSchema,type ScreenshotOptions} from '../screenshot.js';
import {GroundedTargetSchema,type GroundedTarget} from '../grounding.js';
import {ScreenTextLocateRequestSchema,ScreenTextResultSchema,GroundedScreenTextTargetSchema,type ScreenTextQuery,type ScreenTextLocateRequest,type GroundedScreenTextTarget} from '../screen-text.js';
import {ScreenTextConditionsRequestSchema,ScreenTextConditionsResultSchema,type ScreenTextConditionsRequest} from '../screen-text-conditions.js';
import {ObservationSessionRequestSchema,ObservationSessionResultSchema,type ObservationSessionRequest} from '../observation-session.js';

export interface GroupOptions {timeoutMs?:number;retries?:number;mode?:'serial'|'parallel'}
export interface TestOptions {timeoutMs?:number;retries?:number;fixtures?:string[];id?:string;tags?:string[];dependsOn?:string[];platform?:Project['platform'];profileData?:unknown;skip?:string;only?:boolean}
export interface AgentOptions {strategy?:'direct'|'planned';allowUnchangedRepeat?:boolean;maxModelCalls?:number;constraints?:string[];maxDecisions?:number;cache?:'strict'|'fallback'|'semantic'|'off';tools?:readonly RegisteredAction<any,any>[]}
export interface TestFixtures {workerInfo:WorkerInfo;screen:Screen;agent:AgentFixture;device:DeviceFixture;network:NetworkFixture;vars:Readonly<Record<string,string>>;signal:AbortSignal;testInfo:TestInfo}
export type TestBody<Fixtures=TestFixtures>=(fixtures:Fixtures)=>void|Promise<void>;
interface Hook {body:TestBody<any>;fixtures:FixtureRegistry}
interface Suite {id:string;title?:string;options:GroupOptions;before:Hook[];after:Hook[];beforeAll:Hook[];afterAll:Hook[]}
export interface TestDefinition {requestedFixtures:readonly string[];testCase:TestCase;titlePath:string[];selection:{skip?:string;only?:boolean};body:TestBody<any>;scopes:Suite[];fixtures:FixtureRegistry}
export interface TestInfo {id:string;title:string;source:TestCase['source'];attach(name:string,attachment:{contentType:string;body:string|Uint8Array}):Promise<void>}
interface ExecutionContext {runtime:TestRuntime;fixtures?:TestFixtures;lifecycle:{phase:'test'|'teardown'|'finished'};parentId?:string;readOnly?:boolean;track?<T>(task:Promise<T>):Promise<T>}
const execution=new AsyncLocalStorage<ExecutionContext>();
function testStep<T>(title:string,body:()=>T|Promise<T>):Promise<T>{
  const context=execution.getStore();if(!context?.runtime.event||!context.track)throw new Error('test.step requires an active instrumented test');
  if(!title||title.length>500)throw new Error('Step title is invalid');
  if(context.lifecycle.phase!=='teardown')context.runtime.signal.throwIfAborted();
  const stepId=id('user_step'),event={id:stepId,parentId:context.parentId,title};
  // Ownership starts before the first await. A floating step cannot outlive its
  // test or lose a failure merely because the body ignored/caught its promise.
  return context.track((async()=>{
    await context.runtime.event!({...event,phase:'started'});
    try{const result=await execution.run({...context,parentId:stepId},async()=>body());await context.runtime.event!({...event,phase:'completed'});return result;}
    catch(error){await context.runtime.event!({...event,phase:'failed',error:error instanceof Error?error.message:String(error)});throw error;}
  })());
}
export interface TestType<Fixtures> {
  (title:string,body:TestBody<Fixtures>):void;
  (title:string,options:TestOptions,body:TestBody<Fixtures>):void;
  step<T>(title:string,body:()=>T|Promise<T>):Promise<T>;
  extend<Added extends object>(fixtures:FixtureDefinitions<Added,Fixtures & Added>):TestType<Fixtures & Added>;
  beforeAll(body:TestBody<Omit<Fixtures,keyof TestFixtures>&Pick<TestFixtures,'vars'|'workerInfo'>>):void;
  afterAll(body:TestBody<Omit<Fixtures,keyof TestFixtures>&Pick<TestFixtures,'vars'|'workerInfo'>>):void;
  beforeEach(body:TestBody<Fixtures>):void;
  afterEach(body:TestBody<Fixtures>):void;
  only(title:string,body:TestBody<Fixtures>):void;
  skip(title:string,reason:string,body?:TestBody<Fixtures>):void;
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
function current(){const scope=collection.getStore();if(!scope)throw new Error('Tests and hooks can only be declared while collecting a Vilox test file');return scope;}
export async function collectDefinitions(root:string,load:()=>Promise<void>):Promise<TestDefinition[]>{
  const scope:Collection={root,definitions:[],scopes:[{id:'root',options:{},before:[],after:[],beforeAll:[],afterAll:[]}]};
  await collection.run(scope,load);
  const ids=new Set<string>();
  for(const definition of scope.definitions){if(ids.has(definition.testCase.id))throw new Error(`Duplicate test ID: ${definition.testCase.id}`);ids.add(definition.testCase.id);}
  return scope.definitions;
}
const builtinNames=new Set(['screen','agent','device','network','vars','signal','testInfo','workerInfo']);
function createTest<Fixtures>(registry:FixtureRegistry):TestType<Fixtures>{
  const declare=((title:string,optionsOrBody:TestOptions|TestBody<Fixtures>,body?:TestBody<Fixtures>)=>{
    const scope=current(),options=typeof optionsOrBody==='function'?{}:optionsOrBody,callback=typeof optionsOrBody==='function'?optionsOrBody:body;
    if(typeof callback!=='function')throw new Error('Test body must be a function');
    const source=sourceLocation(),titlePath=[...scope.scopes.flatMap(s=>s.title?[s.title]:[]),title];
    const id=options.id??`case_${digest({file:path.relative(scope.root,source.file).split(path.sep).join('/'),titlePath}).slice(0,16)}`;
    const inherited=Object.assign({},...scope.scopes.map(s=>s.options),options),serial=scope.scopes.find(s=>s.options.mode==='serial');
    const testCase=CaseSchema.parse({id,title,execution:{timeoutMs:inherited.timeoutMs,retries:inherited.retries,serialGroup:serial?.id,parallel:!serial&&inherited.mode==='parallel'},goal:titlePath.join(' › '),mode:'code',source,tags:options.tags,dependsOn:options.dependsOn,platform:options.platform,profileData:options.profileData,steps:[],checks:[]});
    if(options.skip!==undefined&&(!options.skip.trim()||options.skip.length>1000))throw new Error('Skipped tests need a reason of at most 1000 characters');
    scope.definitions.push({requestedFixtures:options.fixtures??[],testCase,titlePath,selection:{skip:options.skip,only:options.only},body:callback,scopes:[...scope.scopes],fixtures:registry});
  }) as TestType<Fixtures>;
  declare.step=testStep;
  declare.only=(title,body)=>declare(title,{only:true},body);
  declare.skip=(title,reason,body)=>declare(title,{skip:reason},body??(()=>{}));
  declare.extend=<Added extends object>(definitions:FixtureDefinitions<Added,Fixtures & Added>)=>{
    const extended=new Map(registry);
    for(const [name,definition] of Object.entries(definitions) as [string,FixtureDefinition<unknown,Fixtures & Added>][] ){
      if(builtinNames.has(name)||extended.has(name))throw new Error(`Fixture ${name} is already defined`);
      if(!definition||!Array.isArray(definition.deps)||typeof definition.setup!=='function')throw new Error(`Invalid fixture definition: ${name}`);
      if(definition.scope!==undefined&&!['test','worker','suite'].includes(definition.scope)||definition.auto!==undefined&&typeof definition.auto!=='boolean'||definition.deps.some(dep=>typeof dep!=='string')||new Set(definition.deps).size!==definition.deps.length)throw new Error(`Invalid fixture scope or dependencies: ${name}`);
      extended.set(name,{deps:[...definition.deps],setup:definition.setup,auto:definition.auto,scope:definition.scope});
    }
    return createTest<Fixtures & Added>(extended);
  };
  declare.beforeAll=body=>{current().scopes.at(-1)!.beforeAll.push({body,fixtures:registry});};
  declare.afterAll=body=>{current().scopes.at(-1)!.afterAll.push({body,fixtures:registry});};
  declare.beforeEach=body=>{current().scopes.at(-1)!.before.push({body,fixtures:registry});};
  declare.afterEach=body=>{current().scopes.at(-1)!.after.push({body,fixtures:registry});};
  return declare;
}
export const test=createTest<TestFixtures>(new Map());
export function describe(title:string,body:()=>void):void;
export function describe(title:string,options:GroupOptions,body:()=>void):void;
export function describe(title:string,optionsOrBody:GroupOptions|(()=>void),body?:()=>void){
 const scope=current(),options=typeof optionsOrBody==='function'?{}:z.object({timeoutMs:z.number().int().min(1000).max(3600000).optional(),retries:z.number().int().min(0).max(5).optional(),mode:z.enum(['serial','parallel']).optional()}).strict().parse(optionsOrBody),callback=typeof optionsOrBody==='function'?optionsOrBody:body;
 if(!callback)throw new Error('describe requires a callback');
 if(options.mode==='parallel'&&scope.scopes.some(s=>s.options.mode==='serial'))throw new Error('A parallel group cannot split an enclosing serial group');
 const source=sourceLocation(),groupId='group_'+digest({file:path.relative(scope.root,source.file),line:source.line,titlePath:[...scope.scopes.flatMap(s=>s.title?[s.title]:[]),title]}).slice(0,16);
 scope.scopes.push({id:groupId,title,options,before:[],after:[],beforeAll:[],afterAll:[]});try{const result:unknown=callback();if(result&&typeof (result as any).then==='function')throw new Error('describe must be synchronous');}finally{scope.scopes.pop();}
}
export const beforeAll=test.beforeAll;
export const afterAll=test.afterAll;
export const beforeEach=test.beforeEach;
export const afterEach=test.afterEach;
export function defineFlow<Params>(body:(fixtures:TestFixtures,params:Params)=>void|Promise<void>){return body;}

export interface ActionDefinition<Input,Result> {name:string;description?:string;effect?:AgentToolDescriptor['effect'];parameters:z.ZodType<Input>;result:z.ZodType<Result>;call(input:Input,fixtures:Readonly<TestFixtures>):Promise<Result>}
export type RegisteredAction<Input,Result>=(input:Input)=>Promise<Result>;

export interface CollectedListItem {key:string;text:string;description:string;resourceId:string;role?:string;className:string;bounds:[number,number,number,number]}
export interface ListCollectionResult {
 items:CollectedListItem[];
 pages:{page:number;observationId:string;rowsSeen:number;treeComplete:boolean;newItems:number;overlapItems:number;progress:'initial'|'verified'|'unverified'|'none'}[];
 stopReason:'end_marker'|'page_budget'|'no_progress'|'context_changed'|'incomplete_tree';
 startMarkerSeen:boolean;endMarkerSeen:boolean;
 /**
  * Verifies visible, readable, uniquely keyed native rows between the caller's start
  * marker on the initial page and end marker, within one unchanged scroll container.
  * Every page must have a complete tree and ordered overlap with anchors moving in
  * the requested direction. It does not prove business totals or dataset immutability.
  */
 coverageVerified:boolean;limitations:string[];
}
export interface ListCollectionOptions {
 container:Locator;
 /** Marks the beginning of the intended range; it must be visible on the initial page. */
 start?:Locator;
 /** Marks the end of the intended range, after its last visible row. */
 end?:Locator;
 maxPages?:number;direction?:'up'|'down'|'left'|'right';timeoutMs?:number;key?:(item:Omit<CollectedListItem,'key'>)=>string;
}
interface CollectionRow {key:string;item:Omit<CollectedListItem,'key'>;element:Element}
function collectionLineage(element:Element,byId:Map<string,Element>):Element[]|undefined{
 const nodes:Element[]=[],seen=new Set<string>();let node:Element|undefined=element;
 while(node){if(seen.has(node.id))return;seen.add(node.id);nodes.push(node);if(!node.parentId)return nodes;node=byId.get(node.parentId);}
}
function collectionRowContent(row:CollectionRow){const {role,className,resourceId,text,description}=row.item;return JSON.stringify([role??'',className,resourceId,text,description]);}
const registeredActions=new WeakMap<Function,AgentToolDescriptor>();
/** A registered action can only receive the active Wright ports, never a native Driver. */
export function defineAction<Input,Result>(definition:ActionDefinition<Input,Result>){
 definition=Object.freeze({...definition});
 if(!/^[A-Za-z][A-Za-z0-9_.-]{0,79}$/.test(definition.name)||typeof definition.call!=='function')throw new Error('Invalid registered action');
 const inputSchema=z.toJSONSchema(definition.parameters),outputSchema=z.toJSONSchema(definition.result);
 if(JSON.stringify([inputSchema,outputSchema]).length>32768)throw new Error('Registered action schemas exceed 32 KiB');
 const invoke:RegisteredAction<Input,Result>=(input:Input):Promise<Result>=>{
  const context=execution.getStore();if(!context?.fixtures||!context.runtime.registeredActionEvent||!context.track)throw new Error('Registered actions require an active evidence-owned test');
  if(context.readOnly)throw new Error('expect.poll cannot execute registered actions');
  return context.track((async()=>{
   context.runtime.signal.throwIfAborted();const parsed=definition.parameters.parse(input),actionId=id('registered_action');JsonValue.parse(parsed);if(JSON.stringify(parsed).length>32768)throw new Error('Registered action input exceeds 32 KiB');
   await context.runtime.registeredActionEvent!({phase:'started',id:actionId,name:definition.name,input:parsed as any,inputSchema,outputSchema});
   try{context.runtime.signal.throwIfAborted();const result=definition.result.parse(await definition.call(parsed,context.fixtures!));JsonValue.parse(result);if(JSON.stringify(result).length>32768)throw new Error('Registered action result exceeds 32 KiB');await context.runtime.registeredActionEvent!({phase:'completed',id:actionId,result:result as any});return result;}
   catch(error){await context.runtime.registeredActionEvent!({phase:'failed',id:actionId,error:String(error).slice(0,4000)});throw error;}
  })());
 };
 if(definition.description!==undefined&&definition.effect!==undefined)registeredActions.set(invoke,{name:definition.name,description:definition.description,effect:definition.effect,parameters:inputSchema,result:outputSchema});
 return invoke;
}

/** Suite resources belong to a top-level group in this worker attempt, never to a device epoch. */
export class SuiteLifecycle {
 private closed=false;
 private closing:Promise<unknown[]>|undefined;
 private fenced:unknown[]|undefined;
 private readonly resources=new Map<Suite,{registry:FixtureRegistry;pool:FixturePool;values:Record<string,unknown>}>();
 private readonly entered=new Map<Suite,{fixtures:Record<string,unknown>}>();
 private readonly setupHooks=new Map<Promise<unknown>,string>();
 async enter(definition:TestDefinition,workers:WorkerFixtures,variables:Readonly<Record<string,string>>,runtime:TestRuntime,signal:AbortSignal){
  signal.throwIfAborted();if(this.closed)throw new Error('Suite lifecycle has closed');
  const registry=new Map([...definition.fixtures].filter(([,d])=>d.scope==='suite')),owner=definition.scopes.find(scope=>[...scope.beforeAll,...scope.afterAll].some(hook=>[...hook.fixtures].some(([name,d])=>d.scope==='suite'&&registry.get(name)===d)))??definition.scopes[1]??definition.scopes[0]!;
  for(const [name,d] of registry)for(const dep of d.deps)if(!registry.has(dep)&&definition.fixtures.get(dep)?.scope!=='worker'&&!['vars','workerInfo'].includes(dep))throw new Error(`Suite fixture ${name} cannot depend on test-scoped ${dep}`);
  let resource=this.resources.get(owner);
  if(resource&&([...registry].some(([name,d])=>resource!.registry.get(name)!==d)||resource.registry.size!==registry.size))throw new Error('Suite fixture definitions changed within the same group');
  const shared=await workers.setup(definition.fixtures,definition.requestedFixtures,variables);
  signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');
  if(!resource){const pool=new FixturePool(registry,{vars:Object.freeze({...variables}),workerInfo:workers.info,...shared});resource={registry,pool,values:{}};this.resources.set(owner,resource);}
  const required=new Set<string>(),visited=new Set<string>();
  const visit=(name:string)=>{if(visited.has(name))return;visited.add(name);const fixture=definition.fixtures.get(name);if(!fixture)return;if(fixture.scope==='suite')required.add(name);for(const dep of fixture.deps)visit(dep);};
  for(const [name,fixture] of definition.fixtures)if(fixture.auto!==false)visit(name);for(const name of definition.requestedFixtures)visit(name);
  resource.pool.supply(shared);
  resource.values=await resource.pool.setup([...required]);
  signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');
  const fixtures=new Proxy(Object.freeze({...resource.values,...shared,vars:Object.freeze({...variables}),workerInfo:workers.info}),{get:(target,key)=>{if(typeof key==='string'&&!Object.hasOwn(target,key))throw new Error(`Suite hooks cannot access test-scoped fixture ${key}`);return Reflect.get(target,key);}});
  for(const suite of definition.scopes){
   signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');
   const entered=this.entered.get(suite);if(entered){entered.fixtures=fixtures;continue;}
   this.entered.set(suite,{fixtures});
   for(const hook of suite.beforeAll){
    signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');
    const hookId=id('suite_hook'),title=`beforeAll ${suite.title??'file'}`;
    for(const [name,fixture] of hook.fixtures)if(definition.fixtures.get(name)!==fixture)throw new Error(`Suite hook fixture ${name} does not belong to this test's fixture set`);
    // Own admission, callback and final audit before the first asynchronous
    // boundary. Cancelling enter() cannot settle the hook's authored continuation.
    const task=Promise.resolve().then(async()=>{
      signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');
      await runtime.event?.({id:hookId,title,phase:'started'});
      try{signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');await hook.body(fixtures);await runtime.event?.({id:hookId,title,phase:'completed'});}
      catch(error){await runtime.event?.({id:hookId,title,phase:'failed',error:String(error)});throw error;}
    });
    this.setupHooks.set(task,title);void task.then(()=>this.setupHooks.delete(task),()=>this.setupHooks.delete(task));
    await withAbort(task,signal);
   }
  }
  signal.throwIfAborted();if(this.closed)throw new Error('Suite setup was interrupted');
  return Object.fromEntries([...registry.keys()].filter(name=>Object.hasOwn(resource!.values,name)).map(name=>[name,resource!.values[name]]));
 }
 close(signal:AbortSignal,runtime?:TestRuntime):Promise<unknown[]>{
  if(this.closing)return this.closing;
  this.closed=true;
  // Install one close owner before its first callback or asynchronous boundary.
  // Other callers share its result; a later budget cannot erase an unknown fence.
  return this.closing=Promise.resolve().then(()=>this.closeOwned(signal,runtime));
 }
 private async closeOwned(signal:AbortSignal,runtime?:TestRuntime){
  if(this.fenced)return this.fenced;
  const errors:unknown[]=[];
  for(const [task,title] of this.setupHooks){
   try{await withAbort(task,signal);}
   catch(error){
    // A settled setup failure already belongs to enter(). An unsettled hook
    // can still use every suite/worker prerequisite, so no teardown is admitted.
    if(this.setupHooks.has(task)){this.fenced=[new FixtureCleanupError(title,String(error),'unknown')];return this.fenced;}
   }
  }
  for(const [suite,state] of [...this.entered].reverse()){
   for(const hook of suite.afterAll){
    const hookId=id('suite_hook');let task:Promise<unknown>|undefined,settled=false;
    try{signal.throwIfAborted();await runtime?.event?.({id:hookId,title:`afterAll ${suite.title??'file'}`,phase:'started'});task=Promise.resolve().then(()=>hook.body(state.fixtures));void task.then(()=>{settled=true;},()=>{settled=true;});await withAbort(task,signal);await runtime?.event?.({id:hookId,title:`afterAll ${suite.title??'file'}`,phase:'completed'});}
    catch(error){const failure=settled?error:new FixtureCleanupError(`afterAll ${suite.title??'file'}`,String(error),'unknown');errors.push(failure);await runtime?.event?.({id:hookId,title:`afterAll ${suite.title??'file'}`,phase:'failed',error:String(error)});if(!settled){this.fenced=errors;return errors;}}
   }
   const resource=this.resources.get(suite);if(resource){const closed=await resource.pool.close(signal);errors.push(...closed);if(unknownCleanup(closed)){this.fenced=errors;return errors;}this.resources.delete(suite);}
  }
  // Setup can fail before the first hook is entered. Its already acquired resources still close.
  for(const resource of [...this.resources.values()].reverse()){const closed=await resource.pool.close(signal);errors.push(...closed);if(unknownCleanup(closed)){this.fenced=errors;return errors;}}
  this.resources.clear();this.entered.clear();return errors;
 }
}
function unknownCleanup(errors:readonly unknown[]){return errors.some(error=>error instanceof FixtureCleanupError&&error.cleanup==='unknown'||error instanceof CodeExecutionError&&error.cleanup==='unknown');}

export async function executeDefinition(definition:TestDefinition,runtime:TestRuntime,variables:Readonly<Record<string,string>>={},teardownTimeoutMs=5000,workerFixtures?:WorkerFixtures,suiteScopes?:SuiteLifecycle){
  const workers=workerFixtures??new WorkerFixtures(),suites=suiteScopes??new SuiteLifecycle();let failure:unknown;
  try{await execution.run({runtime,lifecycle:{phase:'test'}},()=>executeWithFixtures(definition,runtime,variables,teardownTimeoutMs,workers,suites));}catch(error){failure=error;}
  if(!suiteScopes&&!unknownCleanup([failure])){const errors=await suites.close(AbortSignal.timeout(teardownTimeoutMs),runtime);if(errors.length)failure=new CodeExecutionError([failure,...errors].filter(Boolean).map(error=>error instanceof Error?error.message:String(error)).join('; '),unknownCleanup(errors)?'unknown':'failed');}
  if(!workerFixtures&&!unknownCleanup([failure])){const errors=await workers.close(AbortSignal.timeout(teardownTimeoutMs));if(errors.length)failure=new CodeExecutionError([failure,...errors].filter(Boolean).map(error=>error instanceof Error?error.message:String(error)).join('; '),unknownCleanup(errors)?'unknown':'failed');}
  if(failure)throw failure;
}
async function executeWithFixtures(definition:TestDefinition,runtime:TestRuntime,variables:Readonly<Record<string,string>>,teardownTimeoutMs:number,workers:WorkerFixtures,suites:SuiteLifecycle){
  const deadline=new AbortController(),ended=new AbortController();
  const timer=setTimeout(()=>deadline.abort(new Error('Test deadline reached')),Math.max(0,runtime.deadline-Date.now()));
  const signal=AbortSignal.any([runtime.signal,deadline.signal,ended.signal]);
  const lifecycle=execution.getStore()!.lifecycle;
  let cleanupSignal:AbortSignal|undefined;
  const pending=new Set<Promise<unknown>>();
  const authoredErrors:unknown[]=[];
  const own=<T>(task:Promise<T>,failures?:unknown[])=>{pending.add(task);void task.then(()=>pending.delete(task),error=>{pending.delete(task);failures?.push(error);});return task;};
  const drain=async(signal:AbortSignal)=>{while(pending.size)await withAbort(Promise.allSettled([...pending]),signal);};
  execution.getStore()!.track=<T>(task:Promise<T>)=>own(task,authoredErrors);
  const admit=<T>(operation:()=>Promise<T>,audit=false)=>{
    if(!audit)signal.throwIfAborted();return own(operation());
  };
  const live:TestRuntime={...runtime,signal,
    action:(title,action,tools)=>{if(execution.getStore()?.readOnly)throw new Error('expect.poll callbacks cannot perform device actions');return admit(()=>runtime.action(title,action,tools));},
    check:(check,options)=>admit(()=>runtime.check(check,options)),
    ...(runtime.assertValue?{assertValue:(input:Parameters<NonNullable<TestRuntime['assertValue']>>[0])=>admit(()=>runtime.assertValue!(input))}:{}),
    observe:options=>admit(()=>runtime.observe(options)),
    ...(runtime.snapshot?{snapshot:(request:ObservationSessionRequest)=>admit(()=>runtime.snapshot!(request))}:{}),
    ...(runtime.query?{query:(request:Parameters<NonNullable<TestRuntime['query']>>[0])=>admit(()=>runtime.query!(request))}:{}),
    ...(runtime.locate?{locate:(request:Parameters<NonNullable<TestRuntime['locate']>>[0])=>admit(()=>runtime.locate!(request))}:{}),
    ...(runtime.screenText?{screenText:(request:Parameters<NonNullable<TestRuntime['screenText']>>[0])=>admit(()=>runtime.screenText!(request))}:{}),
    ...(runtime.screenTextConditions?{screenTextConditions:(request:ScreenTextConditionsRequest)=>admit(()=>runtime.screenTextConditions!(request))}:{}),
    ...(runtime.locateScreenText?{locateScreenText:(request:Parameters<NonNullable<TestRuntime['locateScreenText']>>[0])=>admit(()=>runtime.locateScreenText!(request))}:{}),
    ...(runtime.screenTextInput?{screenTextInput:(request:Parameters<NonNullable<TestRuntime['screenTextInput']>>[0])=>{if(execution.getStore()?.readOnly)throw new Error('expect.poll callbacks cannot perform screen text input');return admit(()=>runtime.screenTextInput!(request));}}:{}),
    ...(runtime.watch?{watch:(request:Parameters<NonNullable<TestRuntime['watch']>>[0])=>admit(()=>runtime.watch!(request))}:{}),
    ...(runtime.screenshot?{screenshot:(request:Parameters<NonNullable<TestRuntime['screenshot']>>[0])=>admit(()=>runtime.screenshot!(request))}:{}),
    ...(runtime.registeredActionEvent?{registeredActionEvent:(event:import('../execution.js').RegisteredActionEvent)=>admit(()=>runtime.registeredActionEvent!(event),event.phase!=='started')}:{}),
    ...(runtime.webview?{webview:(request:import('../contracts.js').PlannedWebViewAction)=>{if(execution.getStore()?.readOnly&&['click','fill'].includes(request.type))throw new Error('expect.poll callbacks cannot mutate DOM state');return admit(()=>runtime.webview!(request));}}:{}),
    ...(runtime.deviceOperation?{deviceOperation:(request:BoundDeviceOperation)=>{if(execution.getStore()?.readOnly&&!isReadOnlyDeviceOperation(request))throw new Error('expect.poll callbacks cannot mutate device state');return admit(()=>runtime.deviceOperation!(request));}}:{}),
  };
  execution.getStore()!.runtime=live;
  const attachmentAdmission=()=>{
    if(lifecycle.phase==='finished'||ended.signal.aborted)throw new Error('Attachment owner has ended');
    if(lifecycle.phase==='teardown'){if(!cleanupSignal||cleanupSignal.aborted)throw new Error('Attachment cleanup budget has ended');}
    else signal.throwIfAborted();
  };
  const testInfo:TestInfo={id:definition.testCase.id,title:definition.testCase.title,source:definition.testCase.source,attach:(name,attachment)=>{
    try{attachmentAdmission();if(!runtime.attach)throw new Error('Attachments are unavailable in this execution host');}
    catch(error){return Promise.reject(error);}
    // Bind this attempt's lifecycle, not a later AsyncLocalStorage epoch. Own
    // both admission and persistence, retaining floated/caught async failures.
    return own(Promise.resolve().then(()=>{attachmentAdmission();return runtime.attach!(name,attachment);}),authoredErrors);
  }};
  const builtins:TestFixtures={workerInfo:workers.info,testInfo,screen:new Screen(live),device:new DeviceFixture(live),network:new NetworkFixture(live),agent:new AgentFixture(live),vars:Object.freeze({...variables}),signal};
  let pool:FixturePool|undefined;const errors:unknown[]=[],cleanupErrors:unknown[]=[];
  const entered:Suite[]=[];let fixtures:Record<string,unknown>|undefined,cleanupUnknown=false;
  try{
    signal.throwIfAborted();
    for(const suite of definition.scopes)for(const hook of [...suite.before,...suite.after])for(const [name,fixture] of hook.fixtures){
      if(definition.fixtures.get(name)!==fixture)throw new Error(`Hook fixture ${name} does not belong to this test's fixture set`);
    }
    const shared=await withAbort(workers.setup(definition.fixtures,definition.requestedFixtures,variables),signal);
    const suiteValues=await withAbort(suites.enter(definition,workers,variables,runtime,signal),signal);
    pool=new FixturePool(definition.fixtures,{...builtins,...shared,...suiteValues});
    fixtures=await withAbort(pool.setup(definition.requestedFixtures),signal);
    execution.getStore()!.fixtures=fixtures as unknown as TestFixtures;
    for(const suite of definition.scopes){entered.push(suite);for(const hook of suite.before)await withAbort(own(Promise.resolve().then(()=>{signal.throwIfAborted();return hook.body(fixtures);})),signal);}
    await withAbort(own(Promise.resolve().then(()=>{signal.throwIfAborted();return definition.body(fixtures);})),signal);
  }catch(error){errors.push(error);}
  finally{
    clearTimeout(timer);execution.getStore()!.lifecycle.phase='teardown';
    const cleanup=new AbortController(),cleanupTimer=setTimeout(()=>cleanup.abort(new Error('Test teardown deadline reached')),teardownTimeoutMs);
    cleanupSignal=cleanup.signal;
    cleanup.signal.addEventListener('abort',()=>ended.abort(cleanup.signal.reason),{once:true});
    try{
      // A fixture must not release business resources while its native action is in flight.
      await drain(cleanup.signal);
      if(fixtures)for(const suite of entered.reverse())for(const hook of suite.after){
        try{cleanup.signal.throwIfAborted();await withAbort(own(Promise.resolve().then(()=>hook.body(fixtures))),cleanup.signal);}catch(error){cleanupErrors.push(error);}
        // Hooks may admit new tasks after the body's first drain. Their work and
        // named steps settle before any fixture it can reference begins teardown.
        await drain(cleanup.signal);
      }
      if(pool){const closed=await pool.close(cleanup.signal);cleanupErrors.push(...closed);cleanupUnknown=unknownCleanup(closed);}
      await drain(cleanup.signal);
    }catch(error){cleanupErrors.push(error);cleanupUnknown=pending.size>0||cleanupUnknown;}
    finally{clearTimeout(cleanupTimer);execution.getStore()!.lifecycle.phase='finished';ended.abort(new Error('Test attempt ended'));}
  }
  if(errors.length||cleanupErrors.length||authoredErrors.length)throw new CodeExecutionError([...errors,...authoredErrors,...cleanupErrors].map(error=>error instanceof Error?error.message:String(error)).join('; '),cleanupUnknown?'unknown':cleanupErrors.length?'failed':'complete');
}

export class Locator{
  constructor(private readonly runtime:TestRuntime,readonly expression:LocatorExpression){}
  private child(expression:LocatorExpression){return new Locator(this.runtime,{kind:'descendant',ancestor:this.expression,locator:expression});}
  getByRole(role:string,options:{name?:string|RegExp}={}){return this.child(roleExpression(role,options.name));}
  getByText(text:string|RegExp,options:{exact?:boolean}={}){return this.child(textExpression('text',text,options));}
  getByLabel(label:string|RegExp,options:{exact?:boolean}={}){return this.child(textExpression('description',label,options));}
  getByTestId(testId:string){return this.child(testIdExpression(testId));}
  getByPlaceholder(placeholder:string|RegExp,options:{exact?:boolean}={}){return this.child(textExpression('placeholder',placeholder,options));}
  private sameRuntime(other?:Locator){if(other&&other.runtime!==this.runtime)throw new Error('Locator belongs to another test runtime');}
  filter(options:{hasText?:string|RegExp;hasNotText?:string|RegExp;has?:Locator;hasNot?:Locator}){this.sameRuntime(options.has);this.sameRuntime(options.hasNot);return new Locator(this.runtime,{kind:'filter',locator:this.expression,hasText:options.hasText===undefined?undefined:serializeText(options.hasText),hasNotText:options.hasNotText===undefined?undefined:serializeText(options.hasNotText),has:options.has?.expression,hasNot:options.hasNot?.expression});}
  and(other:Locator){this.sameRuntime(other);return new Locator(this.runtime,{kind:'and',locators:[this.expression,other.expression]});}
  or(other:Locator){this.sameRuntime(other);return new Locator(this.runtime,{kind:'or',locators:[this.expression,other.expression]});}
  nth(index:number){return new Locator(this.runtime,{kind:'nth',locator:this.expression,index});}
  first(){return this.nth(0);}last(){return this.nth(-1);}
  tap(options:{timeoutMs?:number;visualFallback?:import('../contracts.js').VisualFallback;ocrFallback?:import('../screen-text.js').ScreenTextLocateRequest&{nativeTimeoutMs:number}}={}){return this.runtime.action('Tap locator',{type:'tap',selector:this.expression,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS,...(options.visualFallback?{visualFallback:options.visualFallback}:{}),...(options.ocrFallback?{ocrFallback:options.ocrFallback}:{})});}
  doubleTap(options:{timeoutMs?:number}={}){return this.runtime.action('Double tap locator',{type:'double_tap',selector:this.expression,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS});}
  longPress(options:{timeoutMs?:number;durationMs?:number}={}){return this.runtime.action('Long press locator',{type:'long_press',selector:this.expression,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS,durationMs:options.durationMs??1500});}
  fill(text:string,options:{timeoutMs?:number;visualFallback?:import('../contracts.js').VisualFallback;ocrFallback?:import('../screen-text.js').ScreenTextLocateRequest&{nativeTimeoutMs:number}}={}){return this.runtime.action('Fill locator',{type:'fill',selector:this.expression,timeoutMs:options.timeoutMs??300000,text,...(options.visualFallback?{visualFallback:options.visualFallback}:{}),...(options.ocrFallback?{ocrFallback:options.ocrFallback}:{})});}
  clear(options:{timeoutMs?:number}={}){return this.fill('',options);}
  setChecked(checked:boolean,options:{timeoutMs?:number}={}){return this.runtime.action('Set checked state',{type:'set_checked',selector:this.expression,checked,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS});}
  check(options:{timeoutMs?:number}={}){return this.setChecked(true,options);}
  uncheck(options:{timeoutMs?:number}={}){return this.setChecked(false,options);}
  pinch(scale:number,options:{timeoutMs?:number;durationMs?:number}={}){return this.runtime.action('Pinch locator',{type:'pinch',selector:this.expression,scale,durationMs:options.durationMs??500,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS});}
  dragTo(target:Locator,options:{timeoutMs?:number;durationMs?:number}={}){if(target.runtime!==this.runtime)throw new Error('Drag destination belongs to another test');return this.runtime.action('Drag locator',{type:'drag',selector:this.expression,target:target.expression,durationMs:options.durationMs??700,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS});}
  fillSecret(secretName:string,options:{timeoutMs?:number}={}){return this.runtime.action('Fill secret',{type:'fill_secret',selector:this.expression,timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS,secretName});}
  waitFor(options:{timeoutMs?:number;state?:'attached'|'visible'|'hidden'|'detached';failOn?:{id:string;description:string;locator:Locator}[]}={}){for(const condition of options.failOn??[])if(condition.locator.runtime!==this.runtime)throw new Error('Wait failure locator belongs to another test');return this.runtime.action('Wait for locator',{type:'wait_for',selector:this.expression,state:options.state??'visible',timeoutMs:options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS,failOn:options.failOn?.map(({id,description,locator})=>({id,description,selector:locator.expression}))});}
  scrollIntoViewIfNeeded(options:{timeoutMs?:number;maxSwipes?:number;direction?:'up'|'down'|'left'|'right';container?:Locator}={}){if(options.container&&options.container.runtime!==this.runtime)throw new Error('Scroll container belongs to another test runtime');return this.runtime.action('Scroll locator into view',{type:'scroll_to',selector:this.expression,container:options.container?.expression,timeoutMs:options.timeoutMs??10000,maxSwipes:options.maxSwipes??10,direction:options.direction??'up'});}
  private observation(screenshot=false,complete=false){return this.runtime.observe({screenshot,completeTree:complete||locatorNeedsCompleteTree(this.expression)});}
  async count(){const observation=await this.observation();return locateObservation(observation,this.expression).length;}
  async textContent(){const observation=await this.observation(),matches=locateObservation(observation,this.expression);if(observation.treeError||matches.length!==1||matches[0]!.textAvailable===false)throw new Error('Text requires one readable element');return matches[0]!.text;}
  private async read(){let observation=await this.observation(),matches=locateObservation(observation,this.expression);if(!matches.length&&observation.treeComplete!==true){observation=await this.observation(false,true);matches=locateObservation(observation,this.expression);}if(matches.length>1)throw new Error('Locator is ambiguous');if(!matches.length&&observation.treeComplete!==true)throw new Error('Incomplete observation cannot prove Locator absence');return{observation,element:matches[0]};}
  async isVisible(){const {observation,element}=await this.read();return Boolean(element&&targetRect({...element,enabled:true},observation));}
  async isEnabled(){const {element}=await this.read();if(!element||element.enabled===undefined)throw new Error('Enabled state is unavailable');return element.enabled;}
  async isChecked(){const {element}=await this.read();if(!element||element.checked===undefined)throw new Error('Checked state is unavailable');return element.checked;}
  async isFocused(){const {element}=await this.read();if(!element||element.focused===undefined)throw new Error('Focus state is unavailable');return element.focused;}
  async isSelected(){const {element}=await this.read();if(!element||element.selected===undefined)throw new Error('Selected state is unavailable');return element.selected;}
  async exists(){return Boolean((await this.read()).element);}
  async inputValue(){const {element}=await this.read();if(!element||!(element.editable===true||element.role==='textbox')||element.password||element.textAvailable===false)throw new Error('Readable input value is unavailable');return element.text;}
  async boundingBox(){const {observation,element}=await this.read(),rect=element&&targetRect({...element,enabled:true},observation);return rect?{x:rect[0],y:rect[1],width:rect[2]-rect[0],height:rect[3]-rect[1]}:null;}
  async all(){const observation=await this.observation();return locateObservation(observation,this.expression).map(element=>{const selector=suggestLocator(element,observation.elements);if(!selector)throw new Error('A matched element has no stable Locator');return new Locator(this.runtime,selector);});}
  async allTextContents(){const observation=await this.observation(),elements=locateObservation(observation,this.expression);if(elements.some(element=>element.textAvailable===false))throw new Error('Matched text is unavailable or protected');return elements.map(element=>element.text);}
  async collect(options:ListCollectionOptions):Promise<ListCollectionResult>{
    this.sameRuntime(options.container);this.sameRuntime(options.start);this.sameRuntime(options.end);const maxPages=options.maxPages??6,direction=options.direction??'up',timeoutMs=options.timeoutMs??DEFAULT_ACTION_TIMEOUT_MS;
    if(!Number.isInteger(maxPages)||maxPages<1||maxPages>20)throw new Error('List collection maxPages must be from 1 to 20');
    if(!Number.isInteger(timeoutMs)||timeoutMs<100||timeoutMs>30000)throw new Error('List collection timeoutMs must be from 100 to 30000');
    if(!['up','down','left','right'].includes(direction))throw new Error('List collection direction is invalid');
    const axis=direction==='up'||direction==='down'?1:0,cross=axis===1?0:1,order=direction==='up'||direction==='left'?1:-1;
    const coordinate=(element:Element)=>(element.bounds[axis]!+element.bounds[axis+2]!)/2*order;
    const items=new Map<string,CollectedListItem>(),pages:ListCollectionResult['pages']=[],seenPages=new Set<string>(),limitations=new Set<string>();
    let context:string|undefined,previous:CollectionRow[]|undefined,stopReason:ListCollectionResult['stopReason']='page_budget',startMarkerSeen=false,endMarkerSeen=false,complete=true;
    if(!options.start){complete=false;limitations.add('No start marker was supplied; the beginning of the intended range is unproved.');}
    for(let page=1;page<=maxPages;page++){
      const observation=await this.runtime.observe({completeTree:true}),byId=new Map(observation.elements.map(element=>[element.id,element]));
      if(observation.treeError||observation.treeErrorCode||byId.size!==observation.elements.length||observation.treeComplete!==true&&[this,options.container,options.start,options.end].some(locator=>locator&&locatorNeedsCompleteTree(locator.expression))){
        pages.push({page,observationId:observation.id,rowsSeen:0,treeComplete:false,newItems:0,overlapItems:0,progress:previous?'unverified':'initial'});
        complete=false;stopReason='incomplete_tree';limitations.add('The native tree was unavailable, inconsistent or insufficient for the requested Locators.');break;
      }
      // Resolve the actual scroll surface before reading either boundary. Native IDs
      // belong to this observation; scope is established by ancestry, never geometry alone.
      const containers=locateObservation(observation,options.container.expression);
      if(containers.length!==1){
        if(observation.treeComplete!==true){complete=false;stopReason='incomplete_tree';limitations.add('An incomplete native tree could not establish one scroll container.');break;}
        if(!pages.length)throw new Error('List collection requires one explicit scroll container');
        complete=false;stopReason='context_changed';limitations.add('The scroll container became missing or ambiguous; collection stopped before another gesture.');break;
      }
      const container=containers[0]!,lineage=collectionLineage(container,byId),containerRect=targetRect(container,observation);
      if(!lineage){complete=false;stopReason='incomplete_tree';limitations.add('The scroll container has incomplete or cyclic native ancestry.');break;}
      if(container.scrollable!==true||container.visible!==true||!containerRect){
        if(!pages.length)throw new Error('List collection requires a visible platform-confirmed scroll container');
        complete=false;stopReason='context_changed';limitations.add('The scroll container is no longer visible and scrollable.');break;
      }
      const currentContext=JSON.stringify([observation.deviceId,observation.appId,observation.width,observation.height,observation.rotation,observation.treeScope,observation.treeSource,observation.visibilityModel,
        lineage.map(node=>[node.nativeId,node.role,node.className,node.resourceId,node.text,node.description,node.paneTitle,node.packageName,node.windowId,node.windowType,node.windowLayer,node.zIndex]),container.bounds]);
      if(context!==undefined&&context!==currentContext){stopReason='context_changed';complete=false;limitations.add('The App, native scope, window, container identity, ancestry or geometry changed.');break;}context=currentContext;
      let ancestryComplete=true;
      const scoped=(expression:LocatorExpression)=>locateObservation(observation,expression).filter(element=>{
        const parents=collectionLineage(element,byId);if(!parents){ancestryComplete=false;return false;}
        const containerIndex=parents.findIndex(node=>node.id===container.id);if(containerIndex<1||parents.slice(1,containerIndex).some(node=>node.scrollable===true))return false;
        const window=parents.find(node=>node.windowId!==undefined)?.windowId,containerWindow=lineage.find(node=>node.windowId!==undefined)?.windowId;
        if(window!==undefined&&containerWindow!==undefined&&window!==containerWindow)return false;
        return Boolean(targetRect({...element,enabled:true},observation));
      });
      const rows=scoped(this.expression),before=items.size,entries:CollectionRow[]=[],keys=new Set<string>();
      for(const element of rows){
        if(element.password||element.textAvailable===false){limitations.add('Protected or unreadable row text was omitted.');complete=false;continue;}
        const item=Object.freeze({text:element.text,description:element.description,resourceId:element.resourceId,role:element.role,className:element.className,bounds:[...element.bounds] as [number,number,number,number]});
        const key=options.key?.(item)??JSON.stringify([item.role??'',item.className,item.resourceId,item.text,item.description]);
        if(typeof key!=='string'||!key||key.length>512)throw new Error('List collection keys must be nonempty strings of at most 512 characters');
        if(keys.has(key)){complete=false;limitations.add('Multiple rows share a semantic key on one page; their identity and multiplicity are unproved.');}keys.add(key);
        if(element.visible!==true){complete=false;limitations.add('At least one row lacked an explicit native visibility state.');}
        entries.push({key,item,element});
        if(!items.has(key))items.set(key,{key,...item});
      }
      entries.sort((a,b)=>coordinate(a.element)-coordinate(b.element)||a.element.bounds[cross]!-b.element.bounds[cross]!);
      const boundary=(locator:Locator|undefined,name:string)=>{
        const markers=locator?scoped(locator.expression).filter(element=>element.visible===true):[];
        if(markers.length>1)throw new Error(`List ${name} marker is ambiguous within the scroll container`);return markers[0];
      };
      const start=page===1?boundary(options.start,'start'):undefined,end=boundary(options.end,'end');
      if(page===1&&options.start){
        startMarkerSeen=Boolean(start);
        if(!start||entries[0]&&coordinate(start)>coordinate(entries[0].element)+2){complete=false;limitations.add('A visible scoped start marker before the initial rows was not established.');}
      }
      if(end){endMarkerSeen=true;if(entries.length&&coordinate(end)<coordinate(entries.at(-1)!.element)-2){complete=false;limitations.add('The end marker appeared before the last scoped row; the range boundary is unproved.');}}
      let overlapItems=0,progress:ListCollectionResult['pages'][number]['progress']=previous?'unverified':'initial',changedRow=false;
      if(previous){
        const old=new Map(previous.map(row=>[row.key,row])),common=entries.filter(row=>old.has(row.key));overlapItems=common.length;
        changedRow=common.some(row=>collectionRowContent(row)!==collectionRowContent(old.get(row.key)!));
        let overlap=0;
        for(let size=1;size<=Math.min(previous.length,entries.length);size++)if(previous.slice(-size).every((row,index)=>row.key===entries[index]!.key))overlap=size;
        const moving=common.every(row=>{
          const a=old.get(row.key)!.element.bounds,b=row.element.bounds;
          return(a[axis]!-b[axis]!)*order>2&&Math.abs(b[cross]!-a[cross]!)<=3&&Math.abs((b[2]-b[0])-(a[2]-a[0]))<=2&&Math.abs((b[3]-b[1])-(a[3]-a[1]))<=2;
        });
        if(overlap>0&&overlap===common.length&&moving&&!changedRow)progress='verified';
        else{complete=false;limitations.add('At least one page transition lacked ordered overlapping rows moving in the requested direction; skipped or changing rows are possible.');}
      }
      const signature=JSON.stringify(entries.map(row=>[row.key,collectionRowContent(row),row.element.bounds.map(value=>Math.round(value))]));
      if(seenPages.has(signature)){progress='none';complete=false;}
      pages.push({page,observationId:observation.id,rowsSeen:rows.length,treeComplete:observation.treeComplete===true,newItems:items.size-before,overlapItems,progress});
      if(observation.treeComplete!==true||!ancestryComplete){complete=false;stopReason='incomplete_tree';limitations.add('At least one page had an incomplete native tree or ancestry; range coverage is unproved.');break;}
      if(changedRow){complete=false;stopReason='context_changed';limitations.add('A previously observed row changed under the same semantic key.');break;}
      if(progress==='none'){stopReason='no_progress';limitations.add('A repeated page does not prove an empty list or its end.');break;}
      if(end){stopReason='end_marker';break;}
      seenPages.add(signature);previous=entries;
      if(page===maxPages)break;
      await this.runtime.action('Collect next list page',{type:'scroll',selector:options.container.expression,direction,distance:.64,durationMs:350,timeoutMs});
    }
    limitations.add('Coverage applies only to the caller-marked native row range; business totals, screenshot-only fields and dataset immutability require separate checks.');
    return{items:[...items.values()],pages,stopReason,startMarkerSeen,endMarkerSeen,coverageVerified:startMarkerSeen&&endMarkerSeen&&complete&&pages.every(page=>page.treeComplete),limitations:[...limitations]};
  }
  async screenshot(){const observation=await this.observation(true),elements=locateObservation(observation,this.expression);if(elements.length!==1||!observation.screenshot)throw new Error('Element screenshot needs one target and available pixels');const rect=targetRect({...elements[0]!,enabled:true},observation);if(!rect)throw new Error('Screenshot target is not visible');return cropPng(Buffer.from(observation.screenshot,'base64'),{x:rect[0]/observation.width,y:rect[1]/observation.height,width:(rect[2]-rect[0])/observation.width,height:(rect[3]-rect[1])/observation.height}).png;}
  _check(description:string,property:NonNullable<Check['locatorProperty']>,expected:unknown,operator:Check['operator']='equals',timeoutMs=5000,soft=false){return this.runtime.check({kind:'ui_locator',description,elementSelector:this.expression,locatorProperty:property,expected,operator,timeoutMs,target:'',direction:'response',field:'',textSource:'either'},{soft});}
}
function textExpression(field:'text'|'description'|'placeholder',value:string|RegExp,options:{exact?:boolean}):LocatorExpression{return typeof value==='string'&&options.exact===false?{[field+'Contains']:serializeText(value)}:{[field]:serializeText(value)};}
function roleExpression(role:string,name?:string|RegExp):LocatorExpression{return name!==undefined?{kind:'and',locators:[{role},{kind:'or',locators:[{text:serializeText(name)},{description:serializeText(name)}]}]}:{role};}
function testIdExpression(testId:string):LocatorExpression{return{kind:'or',locators:[{resourceId:testId},{description:testId}]};}
export class Screen{
  webview(options:{url:string}){return DomPage.connect(this.runtime,options.url);}
  constructor(private readonly runtime:TestRuntime){}
  /** Frozen read-only evidence. Each call opens a new single-capture session. */
  async snapshot(input:ObservationSessionRequest){
    if(!this.runtime.snapshot)throw new Error('Observation sessions are unavailable in this execution host');
    const request=ObservationSessionRequestSchema.parse(input),value=ObservationSessionResultSchema.parse(await this.runtime.snapshot(request));
    if(digest(value.request)!==digest(request))throw new Error('Observation session response differs from its declared request');
    return value;
  }
  text(query:ScreenTextQuery,options:{config:ScreenTextLocateRequest['config']}){return new ScreenTextTarget(this.runtime,ScreenTextLocateRequestSchema.parse({query,config:options.config}));}
  texts(queries:ScreenTextQuery[],options:{config:ScreenTextLocateRequest['config']}){return new ScreenTextConditions(this.runtime,ScreenTextConditionsRequestSchema.parse({queries,config:options.config}));}
  locator(expression:LocatorExpression){return new Locator(this.runtime,expression);}
  getByRole(role:string,options:{name?:string|RegExp}={}){return this.locator(roleExpression(role,options.name));}
  getByText(text:string|RegExp,options:{exact?:boolean}={}){return this.locator(textExpression('text',text,options));}
  getByLabel(label:string|RegExp,options:{exact?:boolean}={}){return this.locator(textExpression('description',label,options));}
  getByTestId(testId:string){return this.locator(testIdExpression(testId));}
  getByPlaceholder(placeholder:string|RegExp,options:{exact?:boolean}={}){return this.locator(textExpression('placeholder',placeholder,options));}
  _screenshot(baseline:string,options:ScreenshotOptions,soft:boolean){
    const task=(async()=>{if(!this.runtime.loadBaseline||!this.runtime.screenshot)throw new Error('Screenshot assertions require the frozen code worker');const input=await this.runtime.loadBaseline(baseline);await this.runtime.screenshot({name:baseline,...input,options:ScreenshotOptionsSchema.parse(options),soft});})();
    return valueContext().track(task);
  }
}
class AgentFixture{constructor(private runtime:TestRuntime){}
  check(expectation:string){return this.runtime.check({kind:'visual',description:expectation,expected:expectation,operator:'equals',target:'',direction:'response',field:'',textSource:'either'});}
  async locate(instruction:string,options:{deep?:boolean;maxModelCalls?:number}={}){if(!this.runtime.locate)throw new Error('Visual locating requires an insight model');return new VisualTarget(this.runtime,GroundedTargetSchema.parse(await this.runtime.locate({instruction,...options})));}
  async tap(instruction:string){const target=await this.locate(instruction);await target.tap();}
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
  act(goal:string,options:AgentOptions={}){
   let tools:RuntimeAgentTools|undefined;
   if(options.tools!==undefined){
    if(options.cache!=='off')throw new Error('Agent tools require explicit cache: off; arbitrary tool side effects cannot be replayed');
    const context=execution.getStore();if(!context?.fixtures)throw new Error('Agent tools require an active test');
    const definitions=AgentToolDescriptorsSchema.parse(options.tools.map(tool=>{const metadata=registeredActions.get(tool);if(!metadata)throw new Error('Agent tools must be defined actions with a description and effect');return metadata;}));
    const handlers=new Map(definitions.map((definition,index)=>[definition.name,options.tools![index]!]));
    tools={definitions,invoke:async(name,input)=>{const handler=handlers.get(name);if(!handler)throw new Error('Unregistered agent tool');return execution.run(context,()=>handler(input));}};
   }
   return this.runtime.action(`Agent: ${goal}`,{type:'agent',goal,constraints:options.constraints??[],maxDecisions:options.maxDecisions??12,strategy:options.strategy??'direct',allowUnchangedRepeat:options.allowUnchangedRepeat??false,maxModelCalls:options.maxModelCalls??24,cache:options.cache??'fallback'},tools);
  }}
export class VisualTarget{
 constructor(private readonly runtime:TestRuntime,private readonly target:GroundedTarget){}
 get bounds(){return Object.freeze({...this.target.bounds});}
 get observationId(){return this.target.observationId;}
 tap(){const {bounds,reference,imageHash}=this.target;return this.runtime.action('Tap grounded visual target',{type:'tap_image',reference,imageHash,region:bounds,x:bounds.x+bounds.width/2,y:bounds.y+bounds.height/2,searchRadiusPx:0});}
}
/** Separate visual text API; it never reports native count or absence. */
export class ScreenTextTarget{
 constructor(private readonly runtime:TestRuntime,private readonly request:ScreenTextLocateRequest){}
 async read(){if(!this.runtime.screenText)throw new Error('Screen text provider is unavailable');return ScreenTextResultSchema.parse(await this.runtime.screenText({config:this.request.config}));}
 async locate(){if(!this.runtime.locateScreenText)throw new Error('Screen text grounding is unavailable');return new GroundedTextTarget(this.runtime,GroundedScreenTextTargetSchema.parse(await this.runtime.locateScreenText(this.request)));}
 async tap(){return(await this.locate()).tap();}
 async fill(text:string){return(await this.locate()).fill(text);}
 waitFor(options:{timeoutMs:number;pollIntervalMs:number}){return new ScreenTextConditions(this.runtime,{queries:[this.request.query],config:this.request.config}).waitFor(options);}
 present(options:{timeoutMs?:number;pollIntervalMs?:number;soft?:boolean}={}){return this.runtime.check({kind:'screen_text_present',description:'Positive visible screen text',screenText:this.request,expected:true,operator:'equals',timeoutMs:options.timeoutMs,pollIntervalMs:options.pollIntervalMs,target:'',direction:'response',field:'',textSource:'either'},{soft:options.soft});}
}
export class ScreenTextConditions{
 constructor(private readonly runtime:TestRuntime,private readonly request:ScreenTextConditionsRequest){}
 private async conditions(wait?:ScreenTextConditionsRequest['wait']){if(!this.runtime.screenTextConditions)throw new Error('Screen text condition provider is unavailable');return ScreenTextConditionsResultSchema.parse(await this.runtime.screenTextConditions(ScreenTextConditionsRequestSchema.parse({...this.request,wait})));}
 read(){return this.conditions();}
 waitFor(options:{timeoutMs:number;pollIntervalMs:number}){return this.conditions(options);}
}
export class GroundedTextTarget{
 constructor(private readonly runtime:TestRuntime,private readonly target:GroundedScreenTextTarget){}
 get evidence(){return structuredClone(this.target);}
 tap(){if(!this.runtime.screenTextInput)throw new Error('Screen text input is unavailable');return this.runtime.screenTextInput({type:'tap',target:this.target});}
 fill(text:string){if(!this.runtime.screenTextInput)throw new Error('Screen text input is unavailable');return this.runtime.screenTextInput({type:'fill',target:this.target,text});}
}
class NetworkFixture {
 constructor(private runtime:TestRuntime){}
 expectResponse(endpoint:string,field:string,expected:unknown){return this.field(endpoint,field,expected,'response');}
 expectRequest(endpoint:string,field:string,expected:unknown){return this.field(endpoint,field,expected,'request');}
 private field(endpoint:string,field:string,expected:unknown,direction:'request'|'response'){return this.runtime.check({kind:'network_field',description:`Network ${direction} ${endpoint} ${field}`,target:endpoint,field,expected,direction,operator:'equals',textSource:'either'});}
 expectCount(endpoint:string,count:number,operator:'equals'|'gte'|'lte'='equals',options:{timeoutMs?:number;intervalMs?:number}={}){return this.runtime.check({kind:'network_count',description:`Network count ${endpoint}`,target:endpoint,field:'',expected:count,direction:'response',operator,textSource:'either',timeoutMs:options.timeoutMs,pollIntervalMs:options.intervalMs});}
 expectMock(ruleId:string,count=1,options:{timeoutMs?:number;intervalMs?:number}={}){return this.runtime.check({kind:'mock_hit',description:`Mock hit ${ruleId}`,target:ruleId,ruleId,field:'',expected:count,direction:'response',operator:'gte',textSource:'either',timeoutMs:options.timeoutMs,pollIntervalMs:options.intervalMs});}
 expectEvents(endpoint:string,field:string,count:number,options:{operator:'equals'|'gte'|'lte';filters?:Check['eventFilters'];fields?:Check['eventFields'];conditions?:Check['eventConditions'];jsonFields?:Check['eventJsonFields'];fieldMode?:Check['eventFieldMode'];timeoutMs?:number;intervalMs?:number}){return this.runtime.check({kind:'event_count',description:`Network events ${endpoint} ${field}`,target:endpoint,field,expected:count,direction:'request',operator:options.operator,textSource:'either',eventFilters:options.filters,eventFields:options.fields,eventConditions:options.conditions,eventJsonFields:options.jsonFields,eventFieldMode:options.fieldMode,timeoutMs:options.timeoutMs,pollIntervalMs:options.intervalMs});}
}
class DeviceFixture{constructor(private runtime:TestRuntime){}background(milliseconds:number){return this.runtime.action('Background and resume App',{type:'background',milliseconds});}execute(request:BoundDeviceOperation){if(!this.runtime.deviceOperation)throw new Error('Native device operations are unavailable in this test host');return this.runtime.deviceOperation(request);}press(key:import('@vilox/device/protocol').Key){return this.runtime.action('Press key',{type:'press',key});}openUrl(url:string,options:{androidActivity?:string}={}){return this.runtime.action('Open URL',{type:'open_url',url,...options});}back(){return this.runtime.action('Back',{type:'back'});}wait(milliseconds:number){return this.runtime.action('Wait',{type:'wait',milliseconds});}swipe(direction:'up'|'down'){return this.runtime.action(`Swipe ${direction}`,{type:'swipe',fromX:.5,fromY:direction==='up'?.75:.25,toX:.5,toY:direction==='up'?.25:.75,durationMs:350});}observe(){return this.runtime.observe({scope:'device'});}}
interface ExpectOptions{timeoutMs?:number}
class LocatorExpectation{
 constructor(private locator:Locator,private negated=false,private soft=false){}
 get not(){return new LocatorExpectation(this.locator,!this.negated,this.soft);}
 private check(description:string,property:NonNullable<Check['locatorProperty']>,expected:unknown,operator:Check['operator'],options:ExpectOptions){return this.locator._check(description,property,expected,operator,options.timeoutMs,this.soft);}
 toBeVisible(o:ExpectOptions={}){return this.check('Locator visibility','visible',!this.negated,'equals',o);}
 toBeEnabled(o:ExpectOptions={}){return this.check('Locator enabled state','enabled',!this.negated,'equals',o);}
 toBeChecked(o:ExpectOptions={}){return this.check('Locator checked state','checked',!this.negated,'equals',o);}
 toBeFocused(o:ExpectOptions={}){return this.check('Locator focused state','focused',!this.negated,'equals',o);}
  toBeSelected(o:ExpectOptions={}){return this.check('Locator selected state','selected',!this.negated,'equals',o);}
  toBeEditable(o:ExpectOptions={}){return this.check('Locator editable state','editable',!this.negated,'equals',o);}
  toHaveText(text:string|RegExp,o:ExpectOptions={}){return this.check('Locator text','text',typeof text==='string'?text:serializeText(text),this.negated?'absent':'equals',o);}
  toHaveValue(value:string|RegExp,o:ExpectOptions={}){return this.check('Locator value','value',typeof value==='string'?value:serializeText(value),this.negated?'absent':'equals',o);}
 toHaveCount(count:number,o:ExpectOptions={}){return this.check('Locator count','count',count,this.negated?'absent':'equals',o);}
 toExist(o:ExpectOptions={}){return this.check('Locator presence','present',!this.negated,'equals',o);}
}
function valueContext():ValueExpectContext{
 const context=execution.getStore();if(!context)throw new Error('Authored assertions require an active test');
 if(!context.track)throw new Error('Authored assertions require the test lifecycle owner');
 return{runtime:context.runtime,readOnly:async work=>execution.run({...context,readOnly:true},work),track:context.track};
}
function expectation(actual:DomLocator):DomExpectation;
function expectation(actual:Locator):LocatorExpectation;
function expectation(actual:Screen):ScreenExpectation;
function expectation(actual:unknown):ValueExpectation;
function expectation(actual:unknown){return actual instanceof DomLocator?new DomExpectation(actual,valueContext().track):actual instanceof Screen?new ScreenExpectation(actual):actual instanceof Locator?new LocatorExpectation(actual):new ValueExpectation(actual,valueContext);}
function soft(actual:DomLocator):DomExpectation;
function soft(actual:Locator):LocatorExpectation;
function soft(actual:Screen):ScreenExpectation;
function soft(actual:unknown):ValueExpectation;
function soft(actual:unknown){return actual instanceof DomLocator?new DomExpectation(actual,valueContext().track,false,true):actual instanceof Screen?new ScreenExpectation(actual,true):actual instanceof Locator?new LocatorExpectation(actual,false,true):new ValueExpectation(actual,valueContext,{soft:true});}
class ScreenExpectation{constructor(private screen:Screen,private soft=false){}toHaveScreenshot(baseline:string,options:ScreenshotOptions={}){return this.screen._screenshot(baseline,options,this.soft);}}
export const expect=Object.assign(expectation,{
 soft,
 poll:(read:()=>unknown|Promise<unknown>,options:{timeoutMs?:number;intervalMs?:number;soft?:boolean}={})=>{
  const timeoutMs=options.timeoutMs??5000,intervalMs=options.intervalMs??100;
  if(!Number.isInteger(timeoutMs)||timeoutMs<1||timeoutMs>120000||!Number.isInteger(intervalMs)||intervalMs<10||intervalMs>timeoutMs)throw new Error('Invalid assertion polling budget');
  return new ValueExpectation(read,valueContext,{soft:options.soft,poll:{timeoutMs,intervalMs}});
 },
});
