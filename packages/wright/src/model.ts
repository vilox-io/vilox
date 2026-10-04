import type {ExplorationDecision, Observation, Project, SourceDocument, TestCase, TestRequest} from './contracts.js';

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
    observation: Pick<Observation, 'id' | 'appId' | 'width' | 'height' | 'elements' | 'treeComplete' | 'treeError'>;
    history: readonly {action: unknown; outcome: 'completed'|'rejected'; error?:string}[];
    remainingDecisions: number;
    remainingActions: number;
    profileInstructions: readonly string[];
  }, signal?: AbortSignal): Promise<ExplorationDecision>;
}

export type WrightModel = PlanningModel & ExplorationModel;
