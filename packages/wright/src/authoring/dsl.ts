import {CaseSchema,type Check,type Project,type StepAction,type TestCase} from '../contracts.js';
import {digest} from '../identity.js';
import type {LocatorExpression} from '../locator.js';
import {fileURLToPath} from 'node:url';

export interface TestOptions {id?:string;tags?:string[];dependsOn?:string[];platform?:Project['platform'];profileData?:unknown}
export interface AgentOptions {constraints?:string[];maxDecisions?:number;cache?:'strict'|'fallback'|'off'}
export interface TestFixtures {screen:Screen;agent:AgentFixture;device:DeviceFixture;vars:Readonly<Record<string,string>>}
export type TestBody=(fixtures:TestFixtures)=>void|Promise<void>;
interface Definition {titlePath:string[];title:string;options:TestOptions;body:TestBody;before:TestBody[];after:TestBody[];source?:{file:string;line:number;column:number}}
interface Suite {title?:string;before:TestBody[];after:TestBody[]}
const definitions:Definition[]=[];const suites:Suite[]=[{before:[],after:[]}];

function sourceLocation(){
  for(const line of new Error().stack?.split('\n').slice(2)??[]){const match=/\(?((?:file:\/\/)?[^()]+):(\d+):(\d+)\)?$/.exec(line.trim());if(!match)continue;const raw=match[1]!.trim().replace(/^at\s+/,'');const file=raw.startsWith('file://')?fileURLToPath(new URL(raw)):decodeURIComponent(raw.replace(/[?#].*$/,''));if(file.includes('/packages/wright/')&&file.includes('/authoring/'))continue;if(file.startsWith('node:'))continue;return{file,line:Number(match[2]),column:Number(match[3])};}
}
function register(title:string,options:TestOptions,body:TestBody){
  const path=suites.flatMap(suite=>suite.title?[suite.title]:[]),before=suites.flatMap(suite=>suite.before),after=[...suites].reverse().flatMap(suite=>suite.after);
  definitions.push({titlePath:[...path,title],title,options,body,before,after,source:sourceLocation()});
}
export function test(title:string,body:TestBody):void;
export function test(title:string,options:TestOptions,body:TestBody):void;
export function test(title:string,optionsOrBody:TestOptions|TestBody,body?:TestBody){register(title,typeof optionsOrBody==='function'?{}:optionsOrBody,typeof optionsOrBody==='function'?optionsOrBody:body!);}
export function describe(title:string,body:()=>void){suites.push({title,before:[],after:[]});try{body();}finally{suites.pop();}}
export function beforeEach(body:TestBody){suites.at(-1)!.before.push(body);}
export function afterEach(body:TestBody){suites.at(-1)!.after.push(body);}
export function defineFlow<Params>(body:(fixtures:TestFixtures,params:Params)=>void|Promise<void>){return body;}

class PlanBuilder{
  readonly steps:{id:string;title:string;action:StepAction}[]=[];readonly checks:Check[]=[];private sequence=0;
  readonly screen=new Screen(this);readonly agent=new AgentFixture(this);readonly device=new DeviceFixture(this);
  constructor(readonly variables:Readonly<Record<string,string>>){}
  step(title:string,action:StepAction){const id=`step_${++this.sequence}`;this.steps.push({id,title,action});return id;}
  check(description:string,check:Omit<Check,'id'|'description'|'sourceIds'|'phase'|'afterStepId'>){const id=`check_${this.checks.length+1}`,after=this.steps.at(-1)?.id;this.checks.push({...check,id,description,sourceIds:[],...(after?{phase:'after_step',afterStepId:after}:{phase:'final'})} as Check);}
  fixtures():TestFixtures{return{screen:this.screen,agent:this.agent,device:this.device,vars:this.variables};}
}

export class Locator{
  constructor(protected readonly builder:PlanBuilder,readonly expression:LocatorExpression){}
  private child(expression:LocatorExpression){return new Locator(this.builder,{kind:'descendant',ancestor:this.expression,locator:expression});}
  getByRole(role:string,options:{name?:string}={}){const roleLocator:LocatorExpression={role};return this.child(options.name?{kind:'and',locators:[roleLocator,{kind:'or',locators:[{text:options.name},{description:options.name}]}]}:roleLocator);}
  getByText(text:string,options:{exact?:boolean}={}){return this.child(options.exact===false?{textContains:text}:{text});}
  getByLabel(label:string){return this.child({description:label});}
  getByTestId(testId:string){return this.child({kind:'or',locators:[{resourceId:testId},{description:testId}]});}
  getByPlaceholder(placeholder:string){return this.child({placeholder});}
  filter(options:{hasText?:string;hasNotText?:string;has?:Locator;hasNot?:Locator}){return new Locator(this.builder,{kind:'filter',locator:this.expression,hasText:options.hasText,hasNotText:options.hasNotText,has:options.has?.expression,hasNot:options.hasNot?.expression});}
  and(other:Locator){return new Locator(this.builder,{kind:'and',locators:[this.expression,other.expression]});}
  or(other:Locator){return new Locator(this.builder,{kind:'or',locators:[this.expression,other.expression]});}
  nth(index:number){return new Locator(this.builder,{kind:'nth',locator:this.expression,index});}
  first(){return this.nth(0);}last(){return this.nth(-1);}
  async tap(options:{timeoutMs?:number}={}){this.builder.step('Tap locator',{type:'tap',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  async doubleTap(options:{timeoutMs?:number}={}){this.builder.step('Double tap locator',{type:'double_tap',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  async longPress(options:{timeoutMs?:number;durationMs?:number}={}){this.builder.step('Long press locator',{type:'long_press',selector:this.expression,timeoutMs:options.timeoutMs??5000,durationMs:options.durationMs??700});}
  async fill(text:string,options:{timeoutMs?:number}={}){this.builder.step('Fill locator',{type:'fill',selector:this.expression,timeoutMs:options.timeoutMs??5000,text});}
  async fillSecret(secretName:string,options:{timeoutMs?:number}={}){this.builder.step('Fill secret',{type:'fill_secret',selector:this.expression,timeoutMs:options.timeoutMs??5000,secretName});}
  async waitFor(options:{timeoutMs?:number}={}){this.builder.step('Wait for locator',{type:'wait_for',selector:this.expression,timeoutMs:options.timeoutMs??5000});}
  async scrollIntoViewIfNeeded(options:{timeoutMs?:number;maxSwipes?:number;direction?:'up'|'down'}={}){this.builder.step('Scroll locator into view',{type:'scroll_to',selector:this.expression,timeoutMs:options.timeoutMs??10000,maxSwipes:options.maxSwipes??10,direction:options.direction??'up'});}
  _check(description:string,property:NonNullable<Check['locatorProperty']>,expected:unknown,operator:Check['operator']='equals',timeoutMs=5000){this.builder.check(description,{kind:'ui_locator',elementSelector:this.expression,locatorProperty:property,expected,operator,timeoutMs,target:'',direction:'response',field:'',textSource:'either'});}
}

export class Screen{
  constructor(private readonly builder:PlanBuilder){}
  private root(expression:LocatorExpression){return new Locator(this.builder,expression);}
  locator(expression:LocatorExpression){return this.root(expression);}
  getByRole(role:string,options:{name?:string}={}){const base:LocatorExpression={role};return this.root(options.name?{kind:'and',locators:[base,{kind:'or',locators:[{text:options.name},{description:options.name}]}]}:base);}
  getByText(text:string,options:{exact?:boolean}={}){return this.root(options.exact===false?{textContains:text}:{text});}
  getByLabel(label:string){return this.root({description:label});}
  getByTestId(testId:string){return this.root({kind:'or',locators:[{resourceId:testId},{description:testId}]});}
  getByPlaceholder(placeholder:string){return this.root({placeholder});}
}
class AgentFixture{constructor(private builder:PlanBuilder){}async act(goal:string,options:AgentOptions={}){this.builder.step(`Agent: ${goal}`,{type:'agent',goal,constraints:options.constraints??[],maxDecisions:options.maxDecisions??12,cache:options.cache??'fallback'});}}
class DeviceFixture{constructor(private builder:PlanBuilder){}async openUrl(url:string){this.builder.step('Open URL',{type:'open_url',url});}async back(){this.builder.step('Back',{type:'back'});}async wait(milliseconds:number){this.builder.step('Wait',{type:'wait',milliseconds});}async swipe(direction:'up'|'down'){this.builder.step(`Swipe ${direction}`,{type:'swipe',fromX:.5,fromY:direction==='up'?.75:.25,toX:.5,toY:direction==='up'?.25:.75,durationMs:350});}async observe(){this.builder.step('Observe',{type:'observe',screenshot:true,tree:true});}}

interface ExpectOptions{timeoutMs?:number}
class LocatorExpectation{constructor(private locator:Locator,private negated=false){}get not(){return new LocatorExpectation(this.locator,!this.negated);}async toBeVisible(options:ExpectOptions={}){this.locator._check('Locator visibility','visible',!this.negated,'equals',options.timeoutMs);}async toBeEnabled(options:ExpectOptions={}){this.locator._check('Locator enabled state','enabled',!this.negated,'equals',options.timeoutMs);}async toBeChecked(options:ExpectOptions={}){this.locator._check('Locator checked state','checked',!this.negated,'equals',options.timeoutMs);}async toBeFocused(options:ExpectOptions={}){this.locator._check('Locator focused state','focused',!this.negated,'equals',options.timeoutMs);}async toHaveText(text:string,options:ExpectOptions={}){this.locator._check('Locator text','text',text,this.negated?'absent':'equals',options.timeoutMs);}async toHaveValue(value:string,options:ExpectOptions={}){this.locator._check('Locator value','value',value,this.negated?'absent':'equals',options.timeoutMs);}async toHaveCount(count:number,options:ExpectOptions={}){this.locator._check('Locator count','count',count,this.negated?'absent':'equals',options.timeoutMs);}async toExist(options:ExpectOptions={}){this.locator._check('Locator presence','present',!this.negated,'equals',options.timeoutMs);}}
export function expect(locator:Locator){return new LocatorExpectation(locator);}
function definitionId(definition:Definition){return definition.options.id??`case_${digest({titlePath:definition.titlePath,source:definition.source}).slice(0,16)}`;}

export async function collectCases(variables:Readonly<Record<string,string>>={}):Promise<TestCase[]>{
  const cases:TestCase[]=[];
  for(const definition of definitions){const builder=new PlanBuilder(variables),fixtures=builder.fixtures();for(const hook of definition.before)await hook(fixtures);await definition.body(fixtures);for(const hook of definition.after)await hook(fixtures);if(!builder.steps.length)builder.step('Observe',{type:'observe',screenshot:true,tree:true});if(!builder.checks.length)throw new Error(`Test ${definition.titlePath.join(' › ')} has no expectation`);cases.push(CaseSchema.parse({id:definitionId(definition),title:definition.title,goal:definition.titlePath.join(' › '),platform:definition.options.platform,profileData:definition.options.profileData,tags:definition.options.tags??[],dependsOn:definition.options.dependsOn??[],source:definition.source,preconditions:[],constraints:[],steps:builder.steps,checks:builder.checks,sourceIds:[],unresolved:[]}));}
  return cases;
}
export function resetTests(){definitions.length=0;suites.splice(1);suites[0]!.before.length=0;suites[0]!.after.length=0;}
export function listDefinitions(){return definitions.map(definition=>({id:definitionId(definition),titlePath:definition.titlePath,options:definition.options,source:definition.source}));}
