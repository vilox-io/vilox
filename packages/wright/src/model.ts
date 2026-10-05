import {z} from 'zod';
import type {ModelObservation} from './observation.js';
import type {ExplorationDecision, Project, SourceDocument, TestCase, TestRequest} from './contracts.js';

export interface PlanningModel {
  plan(project: Project, request: TestRequest, sources: SourceDocument[], signal?: AbortSignal): Promise<TestCase[]>;
}

export interface ExplorationModel {
  readonly identity?: {provider:string;model:string;policyVersion:string};
  telemetry?(): {inputTokens?:number;outputTokens?:number;cacheReadTokens?:number;cacheWriteTokens?:number}|undefined;
  decide(input: {
    project: Project;
    goal: string;
    constraints: readonly string[];
    observation: ModelObservation;
    history: readonly {action: unknown; outcome: 'completed'|'rejected'; error?:string}[];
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
export type WrightModel = PlanningModel & ExplorationModel & Partial<ObservationReviewer>;
