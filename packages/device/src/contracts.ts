import type {ObservationCoverage} from './observation-contract.js';
import {z} from 'zod';
import {DeviceConnectionSchema} from './connection-contract.js';
export {DeviceConnectionSchema} from './connection-contract.js';
export {ScreenTextConfigSchema,type ScreenTextConfig} from './screen-text.js';

export const AndroidActivitySchema=z.string().max(512).regex(/^(?:\.[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*|[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)+)(?![\s\S])/,'Use a qualified or dot-relative Android activity class, without a package/component separator or arguments');

export const Platform=z.enum(['android','ios','harmony']);
export const DeviceSchema=z.object({
  id:z.string(),platform:Platform,name:z.string(),
  kind:z.enum(['physical','simulator']),status:z.string(),
  model:z.string().optional(),osVersion:z.string().optional(),
  wdaUrl:z.string().url().optional(),
  transportId:z.string().optional(),
  connection:DeviceConnectionSchema.optional(),
}).superRefine((device,context)=>{if(device.connection&&(device.connection.deviceId!==device.id||device.connection.platform!==device.platform||device.transportId!==undefined&&device.transportId!==device.connection.target))context.addIssue({code:'custom',message:'Device and selected connection identity differ'});});
export type Device=z.infer<typeof DeviceSchema>;
export const KeySchema=z.enum(['Enter','Backspace','Tab','Escape','ArrowLeft','ArrowRight','ArrowUp','ArrowDown']);
export type Key=z.infer<typeof KeySchema>;
export const ScrollDirectionSchema=z.enum(['up','down','left','right']);
export const ImageRegionSchema=z.object({x:z.number().min(0).max(1),y:z.number().min(0).max(1),width:z.number().positive().max(1),height:z.number().positive().max(1)}).strict().refine(region=>region.x+region.width<=1&&region.y+region.height<=1,'Image region must stay inside the screenshot');

// Explicit false means native text was unavailable or redacted, not proven empty.
export interface Element {maxTextLength?:number;checkable?:boolean;windowId?:number;windowLayer?:number;zIndex?:number;stateDescription?:string;hint?:string;errorText?:string;paneTitle?:string;heading?:boolean;rawBounds?:[number,number,number,number];drawingOrder?:number;windowType?:number;password?:boolean;placeholder?:string;nativeId?:string;parentId?:string;enabled?:boolean;visible?:boolean;selected?:boolean;checked?:boolean;focused?:boolean;editable?:boolean;role?:string;packageName?:string;scrollable?:boolean;id:string;text:string;textAvailable?:boolean;description:string;resourceId:string;className:string;clickable:boolean;bounds:[number,number,number,number]}
export interface Observation {coverage?:ObservationCoverage;visibilityModel?:'per-node'|'ancestor-clipped';treeComplete?:boolean;treeScope?:string;captureStartedAt?:string;captureEndedAt?:string;screenshotWidth?:number;screenshotHeight?:number;rotation?:number;rotationSource?:'ios-xctest-orientation'|'harmony-window-orientation';id:string;deviceId:string;at:string;width:number;height:number;appId:string;screenshot?:string;tree:string;treeFormat?:'xml'|'json';treeSource?:string;deviceSnapshotId?:string;deviceCapturedAtMs?:number;timings?:Record<string,number>;warnings?:string[];elements:Element[];treeError?:string;treeErrorCode?:string}

/** Wire validation mirrors the native Element contract; missing state stays unknown. */
const coordinate=z.number().finite(),bounds=z.tuple([coordinate,coordinate,coordinate,coordinate]);
export const ElementSchema:z.ZodType<Element>=z.object({
 id:z.string(),text:z.string(),description:z.string(),resourceId:z.string(),className:z.string(),clickable:z.boolean(),bounds,
 maxTextLength:coordinate.optional(),checkable:z.boolean().optional(),windowId:coordinate.optional(),windowLayer:coordinate.optional(),zIndex:coordinate.optional(),
 stateDescription:z.string().optional(),hint:z.string().optional(),errorText:z.string().optional(),paneTitle:z.string().optional(),heading:z.boolean().optional(),rawBounds:bounds.optional(),drawingOrder:coordinate.optional(),windowType:coordinate.optional(),password:z.boolean().optional(),placeholder:z.string().optional(),nativeId:z.string().optional(),parentId:z.string().optional(),enabled:z.boolean().optional(),visible:z.boolean().optional(),selected:z.boolean().optional(),checked:z.boolean().optional(),focused:z.boolean().optional(),editable:z.boolean().optional(),role:z.string().optional(),packageName:z.string().optional(),scrollable:z.boolean().optional(),textAvailable:z.boolean().optional(),
}).strict();

export const ActionSchema=z.discriminatedUnion('type',[
  z.object({type:z.literal('open_url'),observationId:z.string(),url:z.string().max(4096).regex(/^[A-Za-z][A-Za-z0-9+.-]*:/),androidActivity:AndroidActivitySchema.optional()}).strict(),
  z.object({type:z.literal('tap'),observationId:z.string(),elementId:z.string()}),
  z.object({type:z.literal('tap_point'),observationId:z.string(),x:z.number().min(0).max(1),y:z.number().min(0).max(1),region:ImageRegionSchema.optional()}).superRefine((action,context)=>{if(action.region&&(action.x<action.region.x||action.y<action.region.y||action.x>action.region.x+action.region.width||action.y>action.region.y+action.region.height))context.addIssue({code:'custom',message:'Tap must stay inside the verified image region'});}),
  z.object({type:z.literal('swipe'),observationId:z.string(),fromX:z.number().min(0).max(1),fromY:z.number().min(0).max(1),toX:z.number().min(0).max(1),toY:z.number().min(0).max(1),durationMs:z.number().int().min(100).max(3000)}),
  z.object({type:z.literal('scroll'),observationId:z.string(),elementId:z.string(),direction:ScrollDirectionSchema,distance:z.number().min(.01).max(.8).optional(),durationMs:z.number().int().min(100).max(3000)}),
  z.object({type:z.literal('press'),observationId:z.string(),key:KeySchema}),
  z.object({type:z.literal('drag'),observationId:z.string(),elementId:z.string(),targetId:z.string(),durationMs:z.number().int().min(100).max(3000).default(700)}),
  z.object({type:z.literal('pinch'),observationId:z.string(),elementId:z.string(),scale:z.number().min(.25).max(4).refine(value=>value!==1),durationMs:z.number().int().min(100).max(2000).default(500)}),
  z.object({type:z.literal('fill'),observationId:z.string(),elementId:z.string(),text:z.string().max(4000),sensitive:z.literal(true).optional(),finalTextLength:z.number().int().min(0).max(10000).optional()}).refine(action=>action.finalTextLength===undefined||action.finalTextLength>=action.text.length,'Final text length cannot be shorter than the input payload'),
  z.object({type:z.literal('append'),observationId:z.string(),elementId:z.string(),text:z.string().min(1).max(4000),finalTextLength:z.number().int().min(0).max(10000).optional()}).refine(action=>action.finalTextLength===undefined||action.finalTextLength>=action.text.length,'Final text length cannot be shorter than the input payload'),
  z.object({type:z.literal('long_press'),observationId:z.string(),elementId:z.string(),durationMs:z.number().int().min(300).max(3000).default(1500)}),
  z.object({type:z.literal('double_tap'),observationId:z.string(),elementId:z.string()}),
  z.object({type:z.literal('type'),observationId:z.string(),text:z.string().max(4000)}),
  z.object({type:z.literal('background'),observationId:z.string(),milliseconds:z.number().int().min(0).max(30000)}),
  z.object({type:z.literal('back'),observationId:z.string()}),
  z.object({type:z.literal('wait'),milliseconds:z.number().min(0).max(10000)}),
  z.object({type:z.literal('switch_context'),observationId:z.string(),appId:z.string().regex(/^[A-Za-z0-9_.-]+$/)}),
  z.object({type:z.literal('observe')}),
]);
export type Action=z.infer<typeof ActionSchema>;

// The device layer knows how to capture, but Vilox owns artifact storage and verdicts.
export interface CaptureSink {
  file(...parts:string[]):string;
  event(runId:string,type:string,data:unknown):Promise<unknown>;
  blob(runId:string,name:string,data:string|Uint8Array):Promise<string>;
}
