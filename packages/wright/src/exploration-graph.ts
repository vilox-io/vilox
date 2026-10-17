import type {ExplorationAction,ExplorationGraph,ExplorationGraphEdge,ExplorationGraphFailure,ExplorationGraphNode,Observation} from './contracts.js';
import {ExplorationGraphSchema} from './contracts.js';
import {observationFingerprint} from './agent.js';
import {id} from './identity.js';

export interface MutableExplorationGraph {
  nodes:Map<string,ExplorationGraphNode>;
  edges:ExplorationGraphEdge[];
  failures:ExplorationGraphFailure[];
  depths:Map<string,number>;
  maxDepth:number;
}

export function createExplorationGraph():MutableExplorationGraph{return{nodes:new Map(),edges:[],failures:[],depths:new Map(),maxDepth:0};}

export function recordExplorationObservation(graph:MutableExplorationGraph,observation:Observation):string{
  const fingerprint=observationFingerprint(observation),nodeId=`state_${fingerprint.slice(0,24)}`,existing=graph.nodes.get(nodeId);
  if(existing){existing.visitCount++;existing.treeComplete=existing.treeComplete&&observation.treeComplete===true;existing.screenshotAvailable=existing.screenshotAvailable||Boolean(observation.screenshot);return nodeId;}
  graph.nodes.set(nodeId,{id:nodeId,fingerprint,observationId:observation.id,appId:observation.appId,treeComplete:observation.treeComplete===true,screenshotAvailable:Boolean(observation.screenshot),visitCount:1});
  if(graph.nodes.size===1)graph.depths.set(nodeId,0);return nodeId;
}

export function recordExplorationEdge(graph:MutableExplorationGraph,input:{fromNodeId:string;toNodeId:string;stepId:string;action:ExplorationAction;rationale:string;durationMs:number}):void{
  const fromDepth=graph.depths.get(input.fromNodeId)??0;
  if(input.toNodeId!==input.fromNodeId&&!graph.depths.has(input.toNodeId)){const nextDepth=Math.min(256,fromDepth+1);graph.depths.set(input.toNodeId,nextDepth);graph.maxDepth=Math.max(graph.maxDepth,nextDepth);}
  graph.edges.push({id:id('explore_edge'),...input,durationMs:Math.max(0,Math.floor(input.durationMs)),outcome:'completed'});
}

export function recordExplorationFailure(graph:MutableExplorationGraph,failure:ExplorationGraphFailure):void{if(graph.failures.length<128)graph.failures.push(failure);}

export function finalizeExplorationGraph(graph:MutableExplorationGraph,observationCount:number):ExplorationGraph{
  const nodes=[...graph.nodes.values()],edges=graph.edges.slice(0,500),failures=graph.failures.slice(0,128);
  return ExplorationGraphSchema.parse({nodes,edges,failures,coverage:{uniqueStates:nodes.length,transitions:edges.length,observations:observationCount,revisitedStates:nodes.filter(node=>node.visitCount>1).length,selfLoops:edges.filter(edge=>edge.fromNodeId===edge.toNodeId).length,maxDepth:graph.maxDepth,blocked:failures.filter(failure=>failure.kind==='blocked'||failure.kind==='deadline').length,unknown:failures.filter(failure=>failure.kind==='unknown').length}});
}
