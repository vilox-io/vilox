import {withAbort} from '../execution.js';

/** Explicit dependencies avoid parsing callback source or guessing fixture order. */
export interface FixtureDefinition<Value, Fixtures> {
  scope?:'test'|'worker'|'suite';
  auto?:boolean;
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

/** A settled teardown failure permits remaining cleanup; live teardown fences its dependencies. */
export class FixtureCleanupError extends Error {
  constructor(readonly fixture:string,message:string,readonly cleanup:'failed'|'unknown',readonly fenced:readonly string[]=[]){
    super(`Fixture ${fixture} did not finish cleanly: ${message}`);this.name='FixtureCleanupError';
  }
}

/** One pool per attempt. Fixtures are test-scoped; auto:false requires an explicit test selection. */
export class FixturePool {
  private readonly values: Record<string, unknown>;
  private readonly started: {name: string; release: () => void; task: Promise<void>; settled:boolean}[] = [];
  private closing = false;
  private fenced:FixtureCleanupError|undefined;

  constructor(private readonly registry: FixtureRegistry, builtins: object) {
    this.values = Object.assign(Object.create(null), builtins);
  }

  /** A longer-lived scope supplies its current resolved dependencies on each admission. */
  supply(dependencies:Record<string,unknown>){
    if(this.closing)throw new Error('Fixture pool is closing');
    for(const [name,value] of Object.entries(dependencies)){
      if(this.registry.has(name))throw new Error(`Cannot supply owned fixture ${name}`);
      if(Object.hasOwn(this.values,name)&&this.values[name]!==value)throw new Error(`Fixture dependency ${name} changed within its scope`);
      this.values[name]=value;
    }
  }

  private order(requested:readonly string[]): string[] {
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
    for (const [name,definition] of this.registry)if(definition.auto!==false)visit(name);
    for(const name of requested)visit(name);
    return ordered;
  }

  async setup(requested:readonly string[]=[]): Promise<Record<string, unknown>> {
    // Validate the entire graph before acquiring any user resource.
    for (const name of this.order(requested)) {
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
      const fixture={name,release:()=>released.resolve(),task,settled:false};
      void task.then(()=>{fixture.settled=true;},()=>{fixture.settled=true;});
      this.started.push(fixture);
      this.values[name] = await ready.promise;
    }
    return new Proxy(Object.freeze({...this.values}),{get:(target,key)=>{if(typeof key==='string'&&this.registry.has(key)&&!Object.hasOwn(target,key))throw new Error(`Fixture ${key} is lazy; declare it in this test's fixtures option`);return Reflect.get(target,key);}});
  }

  async close(signal: AbortSignal): Promise<unknown[]> {
    this.closing = true;
    if(this.fenced)return[this.fenced];
    const errors: unknown[] = [];
    for (const fixture of [...this.started].reverse()) {
      if(signal.aborted){this.fenced=new FixtureCleanupError(fixture.name,'Cleanup budget ended before teardown admission','unknown',this.started.filter(item=>!item.settled).map(item=>item.name));errors.push(this.fenced);break;}
      fixture.release();
      try { await withAbort(fixture.task, signal); }
      catch (error) {
        const message=error instanceof Error?error.message:String(error);
        if(fixture.settled){errors.push(new FixtureCleanupError(fixture.name,message,'failed'));continue;}
        // A timer is not settlement. No prerequisite (including fixtures supplied
        // by a broader scope) may release while this teardown can still use it.
        const dependencies=new Set<string>(),visit=(name:string)=>{for(const dependency of this.registry.get(name)?.deps??[])if(!dependencies.has(dependency)){dependencies.add(dependency);visit(dependency);}};visit(fixture.name);
        this.fenced=new FixtureCleanupError(fixture.name,message,'unknown',[...dependencies]);errors.push(this.fenced);break;
      }
    }
    return errors;
  }
}


export interface WorkerInfo {workerId:string;target:string}
/** Worker fixtures may depend only on worker fixtures and immutable worker data. */
export class WorkerFixtures {
 private readonly pools=new Map<FixtureRegistry,FixturePool>();
 private fenced:unknown[]|undefined;
 constructor(readonly info:WorkerInfo={workerId:'inline',target:'inline'}){}
 async setup(registry:FixtureRegistry,requested:readonly string[],variables:Readonly<Record<string,string>>){
  const workerRegistry=new Map([...registry].filter(([,definition])=>definition.scope==='worker'));
  if(!workerRegistry.size)return{};
  for(const [name,definition] of workerRegistry)for(const dep of definition.deps)if(!workerRegistry.has(dep)&&!['vars','workerInfo'].includes(dep))throw new Error(`Worker fixture ${name} cannot depend on test-scoped ${dep}`);
  const required=new Set<string>(),visited=new Set<string>();
  const visit=(name:string)=>{if(visited.has(name))return;visited.add(name);const definition=registry.get(name);if(!definition)return;if(definition.scope==='worker')required.add(name);for(const dep of definition.deps)visit(dep);};
  for(const [name,definition] of registry)if(definition.auto!==false)visit(name);for(const name of requested)visit(name);
  let pool=[...this.pools].find(([existing])=>existing.size===workerRegistry.size&&[...existing].every(([name,definition])=>workerRegistry.get(name)===definition))?.[1];if(!pool){pool=new FixturePool(workerRegistry,{vars:Object.freeze({...variables}),workerInfo:Object.freeze({...this.info})});this.pools.set(workerRegistry,pool);}
  const values=await pool.setup([...required]);return Object.fromEntries(Object.entries(values).filter(([name])=>workerRegistry.has(name)));
 }
 async close(signal:AbortSignal){
  if(this.fenced)return this.fenced;
  const errors:unknown[]=[];
  for(const [registry,pool] of [...this.pools].reverse()){
   const closed=await pool.close(signal);errors.push(...closed);
   if(closed.some(error=>error instanceof FixtureCleanupError&&error.cleanup==='unknown')){this.fenced=errors;break;}
   this.pools.delete(registry);
  }
  return errors;
 }
}
