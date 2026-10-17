import type {ExplorationTrace} from './contracts.js';

export interface ExplorationReport {
  summary:{id:string;projectId:string;appId:string;platform:string;status:string;goal:string;uniqueStates:number;transitions:number;observations:number;revisitedStates:number;selfLoops:number;maxDepth:number;blocked:number;unknown:number;stepCount:number;cleanup:string};
  graph:NonNullable<ExplorationTrace['graph']>;
  tree:string;
  failureReview:NonNullable<ExplorationTrace['graph']>['failures'];
}

export function explorationReport(trace:ExplorationTrace):ExplorationReport{
 const graph=trace.graph??{nodes:[],edges:[],failures:[],coverage:{uniqueStates:0,transitions:0,observations:trace.observationIds.length,revisitedStates:0,selfLoops:0,maxDepth:0,blocked:trace.status==='blocked'?1:0,unknown:trace.status==='unknown'?1:0}};
 const byId=new Map(graph.nodes.map(node=>[node.id,node])),lines=[`Exploration ${trace.id} [${trace.status}]`,trace.goal,`States: ${graph.coverage.uniqueStates}; transitions: ${graph.coverage.transitions}; observations: ${graph.coverage.observations}`,`Coverage depth: ${graph.coverage.maxDepth}; revisits: ${graph.coverage.revisitedStates}; self-loops: ${graph.coverage.selfLoops}`];
 for(const node of graph.nodes){const outgoing=graph.edges.filter(edge=>edge.fromNodeId===node.id);lines.push(`- ${node.id} visits=${node.visitCount} treeComplete=${node.treeComplete} screenshot=${node.screenshotAvailable}`);for(const edge of outgoing){const target=byId.get(edge.toNodeId);lines.push(`  - ${edge.stepId}: ${edge.rationale} -> ${edge.toNodeId}${target?` (visits=${target.visitCount})`:''} [${edge.durationMs}ms]`);}}
 if(graph.failures.length){lines.push('Failures:');for(const failure of graph.failures)lines.push(`- ${failure.kind}: ${failure.reason}${failure.observationId?` (observation ${failure.observationId})`:''}`);}
 return{summary:{id:trace.id,projectId:trace.projectId,appId:trace.project.appId,platform:trace.project.platform,status:trace.status,goal:trace.goal,uniqueStates:graph.coverage.uniqueStates,transitions:graph.coverage.transitions,observations:graph.coverage.observations,revisitedStates:graph.coverage.revisitedStates,selfLoops:graph.coverage.selfLoops,maxDepth:graph.coverage.maxDepth,blocked:graph.coverage.blocked,unknown:graph.coverage.unknown,stepCount:trace.steps.length,cleanup:trace.cleanup.status},graph,tree:lines.join('\n')+'\n',failureReview:graph.failures};
}
