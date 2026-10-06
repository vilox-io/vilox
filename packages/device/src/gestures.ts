import {z} from 'zod';
import {ActionSchema,type Device,type Key,type Element,type Observation} from './contracts.js';
import {ActionRejectedError} from './errors.js';
import {resolveFresh} from './target.js';
import {targetRect} from './viewport.js';

export const androidKeys:Record<Key,string>={Enter:'66',Backspace:'67',Tab:'61',Escape:'111',ArrowLeft:'21',ArrowRight:'22',ArrowUp:'19',ArrowDown:'20'};
export const harmonyKeys:Record<Key,string>={Enter:'2054',Backspace:'2055',Tab:'2049',Escape:'2070',ArrowLeft:'2014',ArrowRight:'2015',ArrowUp:'2012',ArrowDown:'2013'};
export const iosKeys:Partial<Record<Key,string>>={Enter:'\n',Backspace:'\b',Tab:'\t'};
export function gestureTarget(elementId:string,previous:Observation,fresh:Observation){
 const original=previous.elements.find(element=>element.id===elementId);if(!original)throw new ActionRejectedError('Unknown gesture target');
 const element=resolveFresh(original,previous,fresh),rect=targetRect(element,fresh);if(!rect)throw new ActionRejectedError('Gesture target is occluded');
 return{element,rect,x:(rect[0]+rect[2])/2,y:(rect[1]+rect[3])/2};
}
export function pinchPoints(rect:Element['bounds'],scale:number){
 const x=(rect[0]+rect[2])/2,y=(rect[1]+rect[3])/2,radius=(rect[2]-rect[0])*.4;
 if(radius<10)throw new ActionRejectedError('Pinch target is too small');
 const start=radius/Math.max(1,scale),end=start*scale;
 return{center:{x,y},radius,start,end};
}
export function describeActions(device:Device){return ActionSchema.options.map(schema=>{
 const type=schema.shape.type.value,unsupported=device.platform==='harmony'&&type==='pinch'||device.platform==='ios'&&['back','background','type'].includes(type)||device.platform==='harmony'&&type==='background';
 return{type,availability:unsupported?'unsupported':device.status==='device'?'available':device.status==='driver_unavailable'?'requires_setup':'unavailable',conditions:type==='press'&&device.platform==='ios'?['Enter, Backspace and Tab require an observed keyboard; other keys are unsupported']:type==='long_press'&&device.platform==='harmony'?['UiTest CLI provides a fixed 1500 ms long press']:unsupported?['The current native backend does not expose this gesture']:[],inputSchema:z.toJSONSchema(schema,{io:'input'})};
 });}
