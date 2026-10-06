import type {BoundDeviceOperation} from '@vela/device/integration';
import {AsyncLocalStorage} from 'node:async_hooks';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {CaseSchema,type Check,type Project,type StepAction,type TestCase,type Observation} from '../contracts.js';
import {CodeExecutionError,withAbort,type TestRuntime} from '../execution.js';
import {FixturePool,WorkerFixtures,type WorkerInfo,type FixtureDefinition,type FixtureDefinitions,type FixtureRegistry} from './fixtures.js';
import {digest,id} from '../identity.js';
import {locateObservation,locatorNeedsCompleteTree,suggestLocator,serializeText,type TextMatcher,type LocatorExpression} from '../locator.js';
import {z} from 'zod';
import {ValueExpectation,type ValueExpectContext} from './value-expect.js';
import {isReadOnlyDeviceOperation,targetRect,cropPng} from '@vela/device/integration';
import {ScreenshotOptionsSchema,type ScreenshotOptions} from '../screenshot.js';
import {GroundedTargetSchema,type GroundedTarget} from '../grounding.js';

export interface TestOptions {fixtures?:string[];id?:string;tags?:string[];dependsOn?:string[];platform?:Project['platform'];profileData?:unknown;skip?:string;only?:boolean}
export interface AgentOptions {strategy?:'direct'|'planned';allowUnchangedRepeat?:boolean;maxModelCalls?:number;constraints?:string[];maxDecisions?:number;cache?:'strict'|'fallback'|'off'}
export interface TestFixtures {workerInfo:WorkerInfo;screen:Screen;agent:AgentFixture;device:DeviceFixture;network:NetworkFixture;vars:Readonly<Record<string,string>>;signal:AbortSignal;testInfo:TestInfo}
export type TestBody<Fixtures=TestFixtures>=(fixtures:Fixtures)=>void|Promise<void>;
interface Hook {body:TestBody<any>;fixtures:FixtureRegistry}
interface Suite {title?:string;before:Hook[];after:Hook[]}
export interface TestDefinition {requestedFixtures:readonly string[];testCase:TestCase;titlePath:string[];selection:{skip?:string;only?:boolean};body:TestBody<any>;scopes:Suite[];fixtures:FixtureRegistry}
export interface TestInfo {id:string;title:string;source:TestCase['source'];attach(name:string,attachment:{contentType:string;body:string|Uint8Array}):Promise<void>}
interface ExecutionContext {runtime:TestRuntime;lifecycle:{phase:'test'|'teardown'|'finished'};parentId?:string;readOnly?:boolean;track?<T>(task:Promise<T>):Promise<T>}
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
function current(){const scope=collection.getStore();if(!scope)throw new Error('Tests and hooks can only be declared while collecting a Vela test file');return scope;}
export async function collectDefinitions(root:string,load:()=>Promise<void>):Promise<TestDefinition[]>{
  const scope:Collection={root,definitions:[],scopes:[{before:[],after:[]}]};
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
    const testCase=CaseSchema.parse({id,title,goal:titlePath.join(' › '),mode:'code',source,tags:options.tags,dependsOn:options.dependsOn,platform:options.platform,profileData:options.profileData,steps:[],checks:[]});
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
  const assertionErrors:unknown[]=[];
  execution.getStore()!.track=<T>(task:Promise<T>)=>{pending.add(task);void task.then(()=>pending.delete(task),error=>{pending.delete(task);assertionErrors.push(error);});return task;};
  const admit=<T>(operation:()=>Promise<T>)=>{
    signal.throwIfAborted();const task=operation();pending.add(task);
    void task.then(()=>pending.delete(task),()=>pending.delete(task));return task;
  };
  const live:TestRuntime={...runtime,signal,
    action:(title,action)=>{if(execution.getStore()?.readOnly)throw new Error('expect.poll callbacks cannot perform device actions');return admit(()=>runtime.action(title,action));},
    check:(check,options)=>admit(()=>runtime.check(check,options)),
    ...(runtime.assertValue?{assertValue:(input:Parameters<NonNullable<TestRuntime['assertValue']>>[0])=>admit(()=>runtime.assertValue!(input))}:{}),
    observe:options=>admit(()=>runtime.observe(options)),
    ...(runtime.query?{query:(request:Parameters<NonNullable<TestRuntime['query']>>[0])=>admit(()=>runtime.query!(request))}:{}),
    ...(runtime.locate?{locate:(request:Parameters<NonNullable<TestRuntime['locate']>>[0])=>admit(()=>runtime.locate!(request))}:{}),
    ...(runtime.watch?{watch:(request:Parameters<NonNullable<TestRuntime['watch']>>[0])=>admit(()=>runtime.watch!(request))}:{}),
    ...(runtime.screenshot?{screenshot:(request:Parameters<NonNullable<TestRuntime['screenshot']>>[0])=>admit(()=>runtime.screenshot!(request))}:{}),
    ...(runtime.deviceOperation?{deviceOperation:(request:BoundDeviceOperation)=>{if(execution.getStore()?.readOnly&&!isReadOnlyDeviceOperation(request))throw new Error('expect.poll callbacks cannot mutate device state');return admit(()=>runtime.deviceOperation!(request));}}:{}),
  };
  execution.getStore()!.runtime=live;
  const testInfo:TestInfo={id:definition.testCase.id,title:definition.testCase.title,source:definition.testCase.source,attach:(name,attachment)=>{if(!runtime.attach)throw new Error('Attachments are unavailable in this execution host');return runtime.attach(name,attachment);}};
  const builtins:TestFixtures={workerInfo:workers.info,testInfo,screen:new Screen(live),device:new DeviceFixture(live),network:new NetworkFixture(live),agent:new AgentFixture(live),vars:Object.freeze({...variables}),signal};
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
  if(errors.length||cleanupErrors.length||assertionErrors.length)throw new CodeExecutionError([...errors,...assertionErrors,...cleanupErrors].map(error=>error instanceof Error?error.message:String(error)).join('; '),cleanupErrors.length?'failed':'complete');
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
  tap(options:{timeoutMs?:number}={}){return this.runtime.action('Tap locator',{type:'tap',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  doubleTap(options:{timeoutMs?:number}={}){return this.runtime.action('Double tap locator',{type:'double_tap',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  longPress(options:{timeoutMs?:number;durationMs?:number}={}){return this.runtime.action('Long press locator',{type:'long_press',selector:this.expression,timeoutMs:options.timeoutMs??5000,durationMs:options.durationMs??1500});}
  fill(text:string,options:{timeoutMs?:number}={}){return this.runtime.action('Fill locator',{type:'fill',selector:this.expression,timeoutMs:options.timeoutMs??5000,text});}
  clear(options:{timeoutMs?:number}={}){return this.fill('',options);}
  setChecked(checked:boolean,options:{timeoutMs?:number}={}){return this.runtime.action('Set checked state',{type:'set_checked',selector:this.expression,checked,timeoutMs:options.timeoutMs??5000});}
  check(options:{timeoutMs?:number}={}){return this.setChecked(true,options);}
  uncheck(options:{timeoutMs?:number}={}){return this.setChecked(false,options);}
  pinch(scale:number,options:{timeoutMs?:number;durationMs?:number}={}){return this.runtime.action('Pinch locator',{type:'pinch',selector:this.expression,scale,durationMs:options.durationMs??500,timeoutMs:options.timeoutMs??5000});}
  dragTo(target:Locator,options:{timeoutMs?:number;durationMs?:number}={}){if(target.runtime!==this.runtime)throw new Error('Drag destination belongs to another test');return this.runtime.action('Drag locator',{type:'drag',selector:this.expression,target:target.expression,durationMs:options.durationMs??700,timeoutMs:options.timeoutMs??5000});}
  fillSecret(secretName:string,options:{timeoutMs?:number}={}){return this.runtime.action('Fill secret',{type:'fill_secret',selector:this.expression,timeoutMs:options.timeoutMs??5000,secretName});}
  waitFor(options:{timeoutMs?:number;state?:'attached'|'visible'|'hidden'|'detached'}={}){return this.runtime.action('Wait for locator',{type:'wait_for',selector:this.expression,state:options.state??'visible',timeoutMs:options.timeoutMs??5000});}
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
  async screenshot(){const observation=await this.observation(true),elements=locateObservation(observation,this.expression);if(elements.length!==1||!observation.screenshot)throw new Error('Element screenshot needs one target and available pixels');const rect=targetRect({...elements[0]!,enabled:true},observation);if(!rect)throw new Error('Screenshot target is not visible');return cropPng(Buffer.from(observation.screenshot,'base64'),{x:rect[0]/observation.width,y:rect[1]/observation.height,width:(rect[2]-rect[0])/observation.width,height:(rect[3]-rect[1])/observation.height}).png;}
  _check(description:string,property:NonNullable<Check['locatorProperty']>,expected:unknown,operator:Check['operator']='equals',timeoutMs=5000,soft=false){return this.runtime.check({kind:'ui_locator',description,elementSelector:this.expression,locatorProperty:property,expected,operator,timeoutMs,target:'',direction:'response',field:'',textSource:'either'},{soft});}
}
function textExpression(field:'text'|'description'|'placeholder',value:string|RegExp,options:{exact?:boolean}):LocatorExpression{return typeof value==='string'&&options.exact===false?{[field+'Contains']:serializeText(value)}:{[field]:serializeText(value)};}
function roleExpression(role:string,name?:string|RegExp):LocatorExpression{return name!==undefined?{kind:'and',locators:[{role},{kind:'or',locators:[{text:serializeText(name)},{description:serializeText(name)}]}]}:{role};}
function testIdExpression(testId:string):LocatorExpression{return{kind:'or',locators:[{resourceId:testId},{description:testId}]};}
export class Screen{
  constructor(private readonly runtime:TestRuntime){}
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
  async locate(instruction:string){if(!this.runtime.locate)throw new Error('Visual locating requires an insight model');return new VisualTarget(this.runtime,GroundedTargetSchema.parse(await this.runtime.locate({instruction})));}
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
  act(goal:string,options:AgentOptions={}){return this.runtime.action(`Agent: ${goal}`,{type:'agent',goal,constraints:options.constraints??[],maxDecisions:options.maxDecisions??12,strategy:options.strategy??'direct',allowUnchangedRepeat:options.allowUnchangedRepeat??false,maxModelCalls:options.maxModelCalls??24,cache:options.cache??'fallback'});}}
export class VisualTarget{
 constructor(private readonly runtime:TestRuntime,private readonly target:GroundedTarget){}
 get bounds(){return Object.freeze({...this.target.bounds});}
 get observationId(){return this.target.observationId;}
 tap(){const {bounds,reference,imageHash}=this.target;return this.runtime.action('Tap grounded visual target',{type:'tap_image',reference,imageHash,region:bounds,x:bounds.x+bounds.width/2,y:bounds.y+bounds.height/2,searchRadiusPx:0});}
}
class NetworkFixture {
 constructor(private runtime:TestRuntime){}
 expectResponse(endpoint:string,field:string,expected:unknown){return this.field(endpoint,field,expected,'response');}
 expectRequest(endpoint:string,field:string,expected:unknown){return this.field(endpoint,field,expected,'request');}
 private field(endpoint:string,field:string,expected:unknown,direction:'request'|'response'){return this.runtime.check({kind:'network_field',description:`Network ${direction} ${endpoint} ${field}`,target:endpoint,field,expected,direction,operator:'equals',textSource:'either'});}
 expectCount(endpoint:string,count:number,operator:'equals'|'gte'|'lte'='equals'){return this.runtime.check({kind:'network_count',description:`Network count ${endpoint}`,target:endpoint,field:'',expected:count,direction:'response',operator,textSource:'either'});}
 expectMock(ruleId:string,count=1){return this.runtime.check({kind:'mock_hit',description:`Mock hit ${ruleId}`,target:ruleId,ruleId,field:'',expected:count,direction:'response',operator:'gte',textSource:'either'});}
}
class DeviceFixture{constructor(private runtime:TestRuntime){}background(milliseconds:number){return this.runtime.action('Background and resume App',{type:'background',milliseconds});}execute(request:BoundDeviceOperation){if(!this.runtime.deviceOperation)throw new Error('Native device operations are unavailable in this test host');return this.runtime.deviceOperation(request);}press(key:import('@vela/device/protocol').Key){return this.runtime.action('Press key',{type:'press',key});}openUrl(url:string){return this.runtime.action('Open URL',{type:'open_url',url});}back(){return this.runtime.action('Back',{type:'back'});}wait(milliseconds:number){return this.runtime.action('Wait',{type:'wait',milliseconds});}swipe(direction:'up'|'down'){return this.runtime.action(`Swipe ${direction}`,{type:'swipe',fromX:.5,fromY:direction==='up'?.75:.25,toX:.5,toY:direction==='up'?.25:.75,durationMs:350});}observe(){return this.runtime.observe({scope:'device'});}}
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
function expectation(actual:Locator):LocatorExpectation;
function expectation(actual:Screen):ScreenExpectation;
function expectation(actual:unknown):ValueExpectation;
function expectation(actual:unknown){return actual instanceof Screen?new ScreenExpectation(actual):actual instanceof Locator?new LocatorExpectation(actual):new ValueExpectation(actual,valueContext);}
function soft(actual:Locator):LocatorExpectation;
function soft(actual:Screen):ScreenExpectation;
function soft(actual:unknown):ValueExpectation;
function soft(actual:unknown){return actual instanceof Screen?new ScreenExpectation(actual,true):actual instanceof Locator?new LocatorExpectation(actual,false,true):new ValueExpectation(actual,valueContext,{soft:true});}
class ScreenExpectation{constructor(private screen:Screen,private soft=false){}toHaveScreenshot(baseline:string,options:ScreenshotOptions={}){return this.screen._screenshot(baseline,options,this.soft);}}
export const expect=Object.assign(expectation,{
 soft,
 poll:(read:()=>unknown|Promise<unknown>,options:{timeoutMs?:number;intervalMs?:number;soft?:boolean}={})=>{
  const timeoutMs=options.timeoutMs??5000,intervalMs=options.intervalMs??100;
  if(!Number.isInteger(timeoutMs)||timeoutMs<1||timeoutMs>120000||!Number.isInteger(intervalMs)||intervalMs<10||intervalMs>timeoutMs)throw new Error('Invalid assertion polling budget');
  return new ValueExpectation(read,valueContext,{soft:options.soft,poll:{timeoutMs,intervalMs}});
 },
});
