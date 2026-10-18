type OperationHandler = (input: unknown) => Promise<unknown>;

/** Registration is atomic: a duplicate or malformed method cannot shadow another domain. */
export class OperationRegistry {
  private readonly handlers = new Map<string, {domain: string; handler: OperationHandler}>();

  register(
    domain: string,
    methods: readonly string[],
    dispatch: (method: string, input: unknown) => Promise<unknown>
  ) {
    const proposed = new Set<string>();
    for (const method of methods) {
      if (!/^[a-z][a-z0-9.-]*$/.test(method) || proposed.has(method) || this.handlers.has(method))
        throw new Error('Duplicate or invalid Service operation ' + method);
      proposed.add(method);
    }
    for (const method of methods)
      this.handlers.set(method, {domain, handler: (input) => dispatch(method, input)});
  }

  get(method: string): OperationHandler | undefined {
    return this.handlers.get(method)?.handler;
  }

  describe() {
    return [...this.handlers]
      .map(([method, {domain}]) => ({method, domain}))
      .sort((a, b) => a.method.localeCompare(b.method));
  }
}
