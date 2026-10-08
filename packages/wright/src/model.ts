import {z} from 'zod';
import type {ModelObservation} from './observation.js';
import type {ExplorationDecision, Project, SourceDocument, TestCase, TestRequest} from './contracts.js';
import type {ModelUsage,ContextLedgerEntry} from './model-context.js';
import type {AgentToolDescriptor} from './execution.js';

export interface PlanningModel {
  plan(project: Project, request: TestRequest, sources: SourceDocument[], signal?: AbortSignal): Promise<TestCase[]>;
}

export const GoalPlanSchema=z.object({subgoals:z.array(z.object({id:z.string().regex(/^[A-Za-z0-9_.-]+$/),goal:z.string().min(1).max(2000),successCriteria:z.string().min(1).max(2000)}).strict()).min(1).max(8),unresolved:z.array(z.string()).max(20)}).strict().superRefine((plan,ctx)=>{if(new Set(plan.subgoals.map(g=>g.id)).size!==plan.subgoals.length)ctx.addIssue({code:'custom',message:'Subgoal IDs must be unique'});});
export type GoalPlan=z.infer<typeof GoalPlanSchema>;
export interface ExplorationModel {
  planTask?(input:{project:Project;goal:string;constraints:readonly string[];previousPlan?:GoalPlan;completedSubgoals?:readonly string[];frozenSuccessCriteria?:readonly {id:string;successCriteria:string}[];revisionReason?:string;history?:readonly {action:unknown;outcome:'completed'|'rejected';error?:string}[];observation:ModelObservation;profileInstructions:readonly string[]},signal?:AbortSignal):Promise<GoalPlan>;
  readonly identity?: {provider:string;model:string;policyVersion:string};
  readonly identities?:Partial<Record<'planner'|'actor'|'reviewer'|'insight',{provider:string;model:string;policyVersion:string}>>;
  telemetry?(): ModelUsage|undefined;
  decide(input: {
    project: Project;
    goal: string;
    overallGoal?:string;
    completedSubgoals?:readonly string[];
    tools?:readonly AgentToolDescriptor[];
    context?:{ledger:ContextLedgerEntry[];historyCount:number;compacted:boolean;measurement:'character-bound-projection';characters:number};
    constraints: readonly string[];
    observation: ModelObservation;
    history: readonly {action: unknown; outcome: 'completed'|'rejected'; error?:string;result?:unknown}[];
    remainingDecisions: number;
    remainingActions: number;
    profileInstructions: readonly string[];
  }, signal?: AbortSignal): Promise<ExplorationDecision>;
}

export const ObservationReviewSchema=z.object({
  observationId:z.string().min(1),verdict:z.enum(['passed','failed','inconclusive']),
  reason:z.string().min(1),evidence:z.string().min(1),
}).strict();
export type ObservationReview=z.infer<typeof ObservationReviewSchema>;
export interface ObservationReviewer {
  review(input:{project:Pick<Project,'appId'|'platform'>;expectation:string;observation:ModelObservation},signal?:AbortSignal):Promise<ObservationReview>;
}
export interface ObservationQuerier {
  query(input:{project:Pick<Project,'appId'|'platform'>;instruction:string;schema:Record<string,unknown>;observation:ModelObservation},signal?:AbortSignal):Promise<unknown>;
}
export interface ModelTimelineFrame {sequence:number;receivedAt:string;mimeType:'image/jpeg'|'image/png';imageHash:string;screenshot:string}
export interface ModelTimeline {source:string;mode:'continuous'|'snapshot';startedAt:string;endedAt:string;startObservationId:string;endObservationId:string;frames:ModelTimelineFrame[]}
export interface TimelineQuerier {
  queryTimeline(input:{project:Pick<Project,'appId'|'platform'>;instruction:string;schema:Record<string,unknown>;observation:ModelObservation;timeline:ModelTimeline},signal?:AbortSignal):Promise<unknown>;
}
export interface GroundingModel {locate?(input:{project:Pick<Project,'appId'|'platform'>;instruction:string;stage:'search'|'precise';observation:ModelObservation},signal?:AbortSignal):Promise<unknown>}
export type WrightModel = PlanningModel & ExplorationModel & Partial<ObservationReviewer&ObservationQuerier&TimelineQuerier&GroundingModel>;
