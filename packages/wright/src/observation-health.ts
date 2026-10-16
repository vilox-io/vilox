import {z} from 'zod';
import type {Observation} from './contracts.js';

export const ObservationHealthSchema=z.object({
 status:z.enum(['healthy','degraded','unavailable']),
 nodeCount:z.number().int().nonnegative(),
 visibleNodeCount:z.number().int().nonnegative(),
 interactiveNodeCount:z.number().int().nonnegative(),
 textNodeCount:z.number().int().nonnegative(),
 maxDepth:z.number().int().nonnegative(),
 duplicateNativeIds:z.number().int().nonnegative(),
 treeComplete:z.boolean(),
 screenshotAvailable:z.boolean(),
 reasons:z.array(z.string().min(1).max(4000)).max(16),
 nextActions:z.array(z.string().min(1).max(4000)).max(8),
}).strict();
export type ObservationHealth=z.infer<typeof ObservationHealthSchema>;

/**
 * Describe the current observation's usefulness to an Agent. This is a
 * diagnostic projection, not a verdict and never authorizes input by itself.
 * Duplicate native identities and incomplete scopes are surfaced explicitly so
 * the Agent can choose a narrower/fresh observation instead of guessing.
 */
export function assessObservationHealth(observation:Observation):ObservationHealth{
 const nodes=observation.elements,visible=nodes.filter(node=>node.visible!==false),interactive=visible.filter(node=>node.clickable||node.editable||node.scrollable),text=visible.filter(node=>Boolean(node.text||node.description||node.hint||node.placeholder||node.stateDescription));
 const byNative=new Map<string,number>();for(const node of nodes)if(node.nativeId)byNative.set(node.nativeId,(byNative.get(node.nativeId)??0)+1);
 const duplicateNativeIds=[...byNative.values()].filter(count=>count>1).length;
 const ids=new Set(nodes.map(node=>node.id)),byId=new Map(nodes.map(node=>[node.id,node]));let maxDepth=0;
 for(const node of nodes){let depth=0,parent=node.parentId,seen=new Set<string>();while(parent&&depth<128){if(seen.has(parent)||!ids.has(parent)){depth=128;break;}seen.add(parent);depth++;parent=byId.get(parent)?.parentId;}maxDepth=Math.max(maxDepth,depth);}
 const reasons:string[]=[],nextActions:string[]=[];
 if(observation.treeError||observation.treeErrorCode||!observation.tree){reasons.push('native_tree_unavailable');nextActions.push('Request a fresh native observation and inspect the Driver diagnostic before any input.');}
 else if(observation.treeComplete!==true){reasons.push('native_tree_incomplete');nextActions.push('Request completeTree or a narrower explicit subtree; do not infer absence or exact counts.');}
 if(duplicateNativeIds){reasons.push('duplicate_native_identity');nextActions.push('Narrow the locator or recapture a stable observation; do not choose the first matching node.');}
 if(!nodes.length&&!observation.treeError)reasons.push('empty_observation');
 if(!visible.length&&nodes.length)reasons.push('no_visible_nodes');
 if(nodes.length&&visible.length&&interactive.length===0&&text.length===0&&observation.screenshot){reasons.push('sparse_native_tree');nextActions.push('Use screen text/OCR against this current screenshot before attempting coordinate fallback.');}
 const status=observation.treeError||observation.treeErrorCode||!observation.tree?'unavailable':reasons.length?'degraded':'healthy';
 if(status==='healthy'&&!nextActions.length)nextActions.push('Use the current observation refs; reobserve after every mutation.');
 return ObservationHealthSchema.parse({status,nodeCount:nodes.length,visibleNodeCount:visible.length,interactiveNodeCount:interactive.length,textNodeCount:text.length,maxDepth,duplicateNativeIds,treeComplete:observation.treeComplete===true,screenshotAvailable:Boolean(observation.screenshot),reasons,nextActions});
}
