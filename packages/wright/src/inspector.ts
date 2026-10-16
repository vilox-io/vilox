import {z} from 'zod';
import type {Action,Element,Observation} from '@vilox/device/protocol';
import {suggestLocator,locateObservation,LocatorSchema,type LocatorExpression} from './locator.js';

const ElementCommandBase={elementId:z.string().min(1)};
export const InspectorCommandSchema=z.discriminatedUnion('type',[
  z.object({type:z.literal('tap'),...ElementCommandBase}).strict(),
  z.object({type:z.literal('double_tap'),...ElementCommandBase}).strict(),
  z.object({type:z.literal('long_press'),...ElementCommandBase,durationMs:z.number().int().min(300).max(3000).default(1500)}).strict(),
  z.object({type:z.literal('fill'),...ElementCommandBase,text:z.string().max(4000)}).strict(),
  z.object({type:z.literal('expect_visible'),...ElementCommandBase,visible:z.boolean().default(true)}).strict(),
  z.object({type:z.literal('expect_enabled'),...ElementCommandBase,enabled:z.boolean().default(true)}).strict(),
  z.object({type:z.literal('expect_checked'),...ElementCommandBase,checked:z.boolean().default(true)}).strict(),
  z.object({type:z.literal('expect_text'),...ElementCommandBase,text:z.string(),negated:z.boolean().default(false)}).strict(),
  z.object({type:z.literal('back')}).strict(),
  z.object({type:z.literal('swipe'),direction:z.enum(['up','down'])}).strict(),
  z.object({type:z.literal('wait'),milliseconds:z.number().int().min(0).max(10000)}).strict(),
  z.object({type:z.literal('open_url'),url:z.string().max(4096).regex(/^[A-Za-z][A-Za-z0-9+.-]*:/)}).strict(),
  z.object({type:z.literal('observe')}).strict(),
]);
export type InspectorCommand=z.infer<typeof InspectorCommandSchema>;

const ProgramTarget={selector:LocatorSchema};
export const InspectorProgramStepSchema=z.discriminatedUnion('type',[
  z.object({type:z.literal('tap'),...ProgramTarget}).strict(),
  z.object({type:z.literal('double_tap'),...ProgramTarget}).strict(),
  z.object({type:z.literal('long_press'),...ProgramTarget,durationMs:z.number().int().min(300).max(3000).default(1500)}).strict(),
  z.object({type:z.literal('fill'),...ProgramTarget,text:z.string().max(4000)}).strict(),
  z.object({type:z.literal('expect_visible'),...ProgramTarget,visible:z.boolean().default(true)}).strict(),
  z.object({type:z.literal('expect_enabled'),...ProgramTarget,enabled:z.boolean().default(true)}).strict(),
  z.object({type:z.literal('expect_checked'),...ProgramTarget,checked:z.boolean().default(true)}).strict(),
  z.object({type:z.literal('expect_text'),...ProgramTarget,text:z.string(),negated:z.boolean().default(false)}).strict(),
  ...InspectorCommandSchema.options.filter(option=>!('elementId'in option.shape)),
]);
export type InspectorProgramStep=z.infer<typeof InspectorProgramStepSchema>;

export interface InspectorCandidate {
  elementId:string;
  role?:string;
  text:string;
  description:string;
  resourceId:string;
  className:string;
  bounds:[number,number,number,number];
  clickable:boolean;
  editable?:boolean;
  visible?:boolean;
  locator:LocatorExpression;
  locatorCode:string;
}

function literal(value:string|{pattern:string;flags:string}){return typeof value==='string'?JSON.stringify(value):`new RegExp(${JSON.stringify(value.pattern)}, ${JSON.stringify(value.flags)})`;}
function objectCode(value:unknown){return JSON.stringify(value);}
function isIdentity(locator:LocatorExpression):locator is Exclude<LocatorExpression,{kind:string}>{return !('kind' in locator);}

export function locatorCode(locator:LocatorExpression):string{
  if(isIdentity(locator)){
    const keys=Object.keys(locator).filter(key=>(locator as Record<string,unknown>)[key]!==undefined);
    if(keys.length===1&&locator.resourceId)return`screen.getByTestId(${literal(locator.resourceId)})`;
    if(keys.length===1&&locator.text)return`screen.getByText(${literal(locator.text)})`;
    if(keys.length===1&&locator.description)return`screen.getByLabel(${literal(locator.description)})`;
    if(keys.length===1&&locator.placeholder)return`screen.getByPlaceholder(${literal(locator.placeholder)})`;
    if(keys.length===1&&locator.role)return`screen.getByRole(${literal(locator.role)})`;
  }
  return`screen.locator(${objectCode(locator)})`;
}

export function inspectObservation(observation:Observation):InspectorCandidate[]{
  const counts=new Map<string,number>();
  for(const element of observation.elements)for(const key of ['resourceId','description','text'] as const)if(element[key]){const identity=`${key}\0${element[key]}`;counts.set(identity,(counts.get(identity)??0)+1);}
  const candidates:InspectorCandidate[]=[];
  for(const element of observation.elements){
    let locator:LocatorExpression|undefined;
    for(const key of ['resourceId','description','text'] as const)if(element[key]&&counts.get(`${key}\0${element[key]}`)===1){locator={[key]:element[key]};break;}
    locator??=suggestLocator(element,observation.elements);
    if(!locator)continue;
    candidates.push({
      elementId:element.id,role:element.role,text:element.text,description:element.description,
      resourceId:element.resourceId,className:element.className,bounds:element.bounds,clickable:element.clickable,
      editable:element.editable,visible:element.visible,locator,locatorCode:locatorCode(locator),
    });
  }
  return candidates;
}

export interface CompiledInspectorCommand {
  kind:'action'|'expectation'|'observe';
  code:string;
  action?:Action;
  locator?:LocatorExpression;
  element?:Element;
}

function selected(command:Extract<InspectorCommand,{elementId:string}>,observation:Observation,selector?:LocatorExpression){
  if(selector){
    const locator=LocatorSchema.parse(selector);
    if(observation.treeErrorCode)throw new Error('Inspector UI tree is unavailable');
    const matches=locateObservation(observation,locator);
    if(matches.length>1)throw new Error('Inspector selector is ambiguous');
    const element=matches[0];
    if(!element&&!(command.type==='expect_visible'&&!command.visible&&observation.treeComplete===true))throw new Error('Inspector selector requires an observed target; absence needs a complete tree and a hidden expectation');
    return{element,locator,code:locatorCode(locator)};
  }
  const element=observation.elements.find(candidate=>candidate.id===command.elementId);
  if(!element)throw new Error(`Element ${command.elementId} is not part of observation ${observation.id}`);
  const locator=suggestLocator(element,observation.elements);
  if(!locator)throw new Error(`Element ${command.elementId} has no stable semantic locator`);
  return{element,locator,code:locatorCode(locator)};
}

export function compileInspectorCommand(input:unknown,observation:Observation,options:{selector?:LocatorExpression}={}):CompiledInspectorCommand{
  const command=InspectorCommandSchema.parse(input);
  if('elementId'in command){
    const target=selected(command,observation,options.selector),base={locator:target.locator,element:target.element};
    switch(command.type){
      case'tap':return{...base,kind:'action',code:`await ${target.code}.tap();`,action:{type:'tap',observationId:observation.id,elementId:target.element!.id}};
      case'double_tap':return{...base,kind:'action',code:`await ${target.code}.doubleTap();`,action:{type:'double_tap',observationId:observation.id,elementId:target.element!.id}};
      case'long_press':return{...base,kind:'action',code:`await ${target.code}.longPress({durationMs:${command.durationMs}});`,action:{type:'long_press',observationId:observation.id,elementId:target.element!.id,durationMs:command.durationMs}};
      case'fill':return{...base,kind:'action',code:`await ${target.code}.fill(${literal(command.text)});`,action:{type:'fill',observationId:observation.id,elementId:target.element!.id,text:command.text}};
      case'expect_visible':return{...base,kind:'expectation',code:`await expect(${target.code})${command.visible?'':'.not'}.toBeVisible();`};
      case'expect_enabled':return{...base,kind:'expectation',code:`await expect(${target.code})${command.enabled?'':'.not'}.toBeEnabled();`};
      case'expect_checked':return{...base,kind:'expectation',code:`await expect(${target.code})${command.checked?'':'.not'}.toBeChecked();`};
      case'expect_text':return{...base,kind:'expectation',code:`await expect(${target.code})${command.negated?'.not':''}.toHaveText(${literal(command.text)});`};
    }
  }
  switch(command.type){
    case'back':return{kind:'action',code:'await device.back();',action:{type:'back',observationId:observation.id}};
    case'swipe':return{kind:'action',code:`await device.swipe(${literal(command.direction)});`,action:{type:'swipe',observationId:observation.id,fromX:.5,fromY:command.direction==='up'?.75:.25,toX:.5,toY:command.direction==='up'?.25:.75,durationMs:350}};
    case'wait':return{kind:'action',code:`await device.wait(${command.milliseconds});`,action:{type:'wait',milliseconds:command.milliseconds}};
    case'open_url':return{kind:'action',code:`await device.openUrl(${literal(command.url)});`,action:{type:'open_url',observationId:observation.id,url:command.url}};
    case'observe':return{kind:'observe',code:'await device.observe();'};
  }
}

export function renderInspectorTest(title:string,lines:readonly string[]){
  const body=lines.length?lines:['// Add recorded actions and at least one explicit expectation.'];
  const expectation=lines.some(line=>line.startsWith('await expect('));
  return[
    "import {expect, test} from '@vilox/wright';",
    '',
    `test(${literal(title)}, async ({screen, device}) => {`,
    ...body.map(line=>`  ${line}`),
    ...(!expectation&&lines.length?['  // Add an explicit expectation before using this as a regression test.']:[]),
    '});',
    '',
  ].join('\n');
}
