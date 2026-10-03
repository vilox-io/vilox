import {z} from 'zod';
import {BatchStepsSchema,BatchVisualTargetsSchema,SelectorSchema,VisualAnchorRequest,type BatchStep} from '../../batch.js';
import {digest} from '../../store.js';

const timeoutMs=z.number().int().min(0).max(10000).default(3000);
const tap=z.object({type:z.literal('tap'),selector:SelectorSchema,timeoutMs}).strict();
const tapAnchor=z.object({type:z.literal('tap_visual'),anchorId:z.string().min(1)}).strict();
const wait=z.object({type:z.literal('wait_for'),selector:SelectorSchema,timeoutMs}).strict();
const waitAnchor=z.object({type:z.literal('wait_for_visual'),anchorId:z.string().min(1),timeoutMs}).strict();
export const BlueLinkCycleSchema=z.object({
 scene:z.enum(['comment_blue_link_ad','blue_link_ad']),
 link:z.union([tap,tapAnchor,z.object({type:z.literal('tap_visual'),target:VisualAnchorRequest}).strict()]),
 close:z.union([z.object({type:z.literal('back')}).strict(),tap,tapAnchor]),
 readiness:z.object({
  opened:z.union([wait,waitAnchor]),
  returned:z.union([wait,waitAnchor,z.object({type:z.literal('wait_for_visual'),target:VisualAnchorRequest,timeoutMs}).strict()]),
  reopened:z.union([wait,waitAnchor]),
 }).strict(),
 checks:z.object({opened:z.string().min(1),returned:z.string().min(1),reopened:z.string().min(1)}).strict(),
}).strict().superRefine((cycle,context)=>{
 if(new Set(Object.values(cycle.checks)).size!==3)context.addIssue({code:'custom',path:['checks'],message:'Opened, returned and reopened require distinct frozen check IDs'});
 const link=cycle.link,returned=cycle.readiness.returned;
 const same=link.type==='tap'&&returned.type==='wait_for'&&digest(link.selector)===digest(returned.selector)
  ||link.type==='tap_visual'&&returned.type==='wait_for_visual'&&(
   'anchorId'in link&&'anchorId'in returned&&link.anchorId===returned.anchorId
   ||'target'in link&&'target'in returned&&link.target.observationId===returned.target.observationId&&link.target.x===returned.target.x&&link.target.y===returned.target.y
   ||'target'in link&&'anchorId'in returned&&returned.anchorId==='blue_link'
   ||'anchorId'in link&&'target'in returned&&link.anchorId==='returned_page');
 if(same)context.addIssue({code:'custom',path:['readiness','returned'],message:'Return readiness must identify the restored page separately from the blue link'});
});

/** Fixed execution shape; all targets, readiness and frozen expectations stay caller-bound. */
export function blueLinkCycle(input:unknown){
 const cycle=BlueLinkCycleSchema.parse(input),targets:z.infer<typeof BatchVisualTargetsSchema>=[];
 const link:BatchStep='target'in cycle.link?(targets.push({name:'blue_link',...cycle.link.target}),{type:'tap_visual',anchorId:'blue_link'}):cycle.link;
 const returned:BatchStep='target'in cycle.readiness.returned?(targets.push({name:'returned_page',...cycle.readiness.returned.target}),{type:'wait_for_visual',anchorId:'returned_page',timeoutMs:cycle.readiness.returned.timeoutMs}):cycle.readiness.returned;
 const steps=BatchStepsSchema.parse([
  link,cycle.readiness.opened,{type:'check',checkId:cycle.checks.opened},
  cycle.close,returned,{type:'check',checkId:cycle.checks.returned},
  link,cycle.readiness.reopened,{type:'check',checkId:cycle.checks.reopened},
  cycle.close,returned,
 ]);
 return{steps,visualTargets:targets.length?BatchVisualTargetsSchema.parse(targets):undefined,recipe:{id:cycle.scene,version:1,checks:cycle.checks}};
}
