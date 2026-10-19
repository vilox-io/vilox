export interface Draft {
  caseId: string;
  title: string;
  source: string;
  sourceKind: "flow" | "typescript";
  draft: boolean;
  inputs?: Record<string, string>;
}
export interface Session {
  sessionId: string;
  workspaceId: string;
  deviceId: string;
  generation: string;
  state: string;
  address: string;
  sourceAddress: string;
  rules: unknown[];
  bindingId?: string;
  borrowedBy?: string;
}
export type Perform = <T>(
  fn: () => Promise<T>,
  message?: string,
) => Promise<T | undefined>;
