import type {z} from 'zod';
import type {RuntimeSnapshot,SemanticAction} from '@vela/device/protocol';
export type AgentDecision={status:'action'|'done'|'blocked'|'uncertain'|'needs_input'|'wait';action?:z.infer<typeof SemanticAction>;operation:string;latencyMs:number;reason?:string;requestedModel?:string;responseModel?:string};
export interface ExecutionStrategy{decide(goal:string,snapshot:RuntimeSnapshot,history:AgentDecision[],texts:string[],context?:{signal:AbortSignal;timeoutMs:number}):Promise<AgentDecision>}
