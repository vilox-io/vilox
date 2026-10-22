export type Draft = import("./generated/protocol").CaseDraft;
export type Session = import("./generated/protocol").NetworkSession;
export type Perform = <T>(
  fn: () => Promise<T>,
  message?: string,
) => Promise<T | undefined>;
