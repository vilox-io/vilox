import {withAbort} from '../execution.js';

/** Explicit dependencies avoid parsing callback source or guessing fixture order. */
export interface FixtureDefinition<Value, Fixtures> {
  deps: readonly (keyof Fixtures & string)[];
  setup(fixtures: Readonly<Fixtures>, use: (value: Value) => Promise<void>): Promise<void>;
}
export type FixtureDefinitions<Added, All> = {[K in keyof Added]: FixtureDefinition<Added[K], All>};
export type FixtureRegistry = ReadonlyMap<string, FixtureDefinition<unknown, any>>;

function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (error: unknown) => void;
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no; });
  return {promise, resolve, reject};
}

/** One pool per attempt. Every registered fixture is test-scoped and automatic. */
export class FixturePool {
  private readonly values: Record<string, unknown>;
  private readonly started: {name: string; release: () => void; task: Promise<void>}[] = [];
  private closing = false;

  constructor(private readonly registry: FixtureRegistry, builtins: object) {
    this.values = Object.assign(Object.create(null), builtins);
  }

  private order(): string[] {
    const ordered: string[] = [], visiting = new Set<string>(), visited = new Set<string>();
    const visit = (name: string) => {
      if (Object.hasOwn(this.values, name) || visited.has(name)) return;
      if (visiting.has(name)) throw new Error(`Cyclic fixture dependency: ${[...visiting, name].join(' -> ')}`);
      const definition = this.registry.get(name);
      if (!definition) throw new Error(`Unknown fixture dependency: ${name}`);
      visiting.add(name);
      for (const dependency of definition.deps) visit(dependency);
      visiting.delete(name); visited.add(name); ordered.push(name);
    };
    for (const name of this.registry.keys()) visit(name);
    return ordered;
  }

  async setup(): Promise<Record<string, unknown>> {
    // Validate the entire graph before acquiring any user resource.
    for (const name of this.order()) {
      if (this.closing) throw new Error('Fixture setup interrupted');
      const definition = this.registry.get(name)!, ready = deferred<unknown>(), released = deferred<void>();
      const dependencies = Object.create(null);
      for (const dependency of definition.deps) dependencies[dependency] = this.values[dependency];
      const input = new Proxy(Object.freeze(dependencies), {get: (target, key) => {
        if (typeof key === 'string' && !Object.hasOwn(target, key)) throw new Error(`Fixture ${name} accessed undeclared dependency ${key}`);
        return Reflect.get(target, key);
      }});
      let used = false, violation: Error | undefined;
      const task = Promise.resolve().then(() => definition.setup(input, async value => {
        if (used || this.closing) {
          violation = new Error(used ? `Fixture ${name} called use more than once` : `Fixture ${name} setup was interrupted`);
          throw violation;
        }
        used = true; ready.resolve(value);
        await released.promise;
      })).then(() => {
        if (violation) throw violation;
        if (!used) throw new Error(`Fixture ${name} completed without calling use`);
        if (!this.closing) throw new Error(`Fixture ${name} must await use until teardown`);
      });
      // Observe setup failures immediately without creating unhandled rejections.
      void task.catch(ready.reject);
      this.started.push({name, release: () => released.resolve(), task});
      this.values[name] = await ready.promise;
    }
    return Object.freeze({...this.values});
  }

  async close(signal: AbortSignal): Promise<unknown[]> {
    this.closing = true;
    const errors: unknown[] = [];
    for (const fixture of [...this.started].reverse()) {
      fixture.release();
      try { await withAbort(fixture.task, signal); }
      catch (error) { errors.push(new Error(`Fixture ${fixture.name} did not finish cleanly: ${error instanceof Error ? error.message : String(error)}`)); }
    }
    return errors;
  }
}
