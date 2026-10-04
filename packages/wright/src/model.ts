import type {ExplorationDecision, Observation, Project, SourceDocument, TestCase, TestRequest} from './contracts.js';

export interface PlanningModel {
  plan(project: Project, request: TestRequest, sources: SourceDocument[], signal?: AbortSignal): Promise<TestCase[]>;
}

export interface ExplorationModel {
  decide(input: {
    project: Project;
    goal: string;
    constraints: readonly string[];
    observation: Pick<Observation, 'id' | 'appId' | 'width' | 'height' | 'elements' | 'treeComplete' | 'treeError'>;
    history: readonly {action: unknown; outcome: 'completed'}[];
    remainingDecisions: number;
    remainingActions: number;
    profileInstructions: readonly string[];
  }, signal?: AbortSignal): Promise<ExplorationDecision>;
}

export type WrightModel = PlanningModel & ExplorationModel;
