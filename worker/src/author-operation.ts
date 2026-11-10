/** Lifecycle registration supplied by the one author execution owner. */
export type AuthorOperationRunner = <T>(action: () => Promise<T>) => Promise<T>;
export interface AuthorOperationLifecycle {
  readonly run: AuthorOperationRunner;
  readonly signal: AbortSignal;
  readonly deadline: number;
}
