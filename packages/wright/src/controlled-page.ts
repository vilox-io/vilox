import type { z } from 'zod';
import { SelectorSchema, type Selector } from '@vela/device/selectors';
import { SnapshotOptions, WaitCondition, DeviceBatchStep, SemanticAction, deviceOperations, type OperationReceipt, type RuntimeSnapshot } from '@vela/device/protocol';
import { immutable } from './identity.js';
import { ExecutionFault } from './runtime-fault.js';
import { UIConditionProof, type UICondition } from './ui-evidence.js';

/** SDK-to-proof projection belongs to the controlled Device boundary, not the
 * pure contract graph. Preserve every predicate input without a second oracle. */
export function uiProofFromSnapshot(condition: UICondition, snapshot: RuntimeSnapshot): UIConditionProof {
  const keys = ['id', 'text', 'description', 'resourceId', 'className', 'clickable', 'bounds', 'parentId', 'role', 'enabled', 'visible', 'checked', 'scrollable', 'windowId', 'windowType', 'windowLayer', 'zIndex', 'drawingOrder'] as const;
  const elements = snapshot.elements.map(element => Object.fromEntries(keys.flatMap(key => element[key] === undefined ? [] : [[key, structuredClone(element[key])]])));
  return UIConditionProof.parse({
    condition, treeComplete: snapshot.treeComplete,
    observation: { elements, width: snapshot.width, height: snapshot.height, omittedElements: snapshot.omittedElements, filteredElements: snapshot.filteredElements,
      ...(snapshot.visibilityModel === undefined ? {} : { visibilityModel: snapshot.visibilityModel }), ...(snapshot.treeError === undefined ? {} : { treeError: snapshot.treeError }) },
    ...(snapshot.absenceProof === undefined ? {} : { absenceProof: snapshot.absenceProof }),
  });
}

/** Host admission reuses the same Device schemas without importing a dispatcher. */
export function normalizeControlledDeviceRequest(method: 'snapshot' | 'wait' | 'batch' | 'act', request: { sessionId: string; requestId: string; input: unknown }) {
  return deviceOperations[method].schema.parse(request);
}

export interface WorkOwner { scopeInstanceId?: string; groupInstanceId?: string; checkInstanceId?: string; fixtureId?: string }
export interface ObservationHandle { readonly operationId: string; readonly snapshot: Readonly<RuntimeSnapshot> }
export interface ControlledDeviceHost {
  remaining(maximum: number, minimum?: number): number;
  reject(error: ExecutionFault, owner: WorkOwner): never;
  deviceOperation<T>(method: 'snapshot' | 'wait' | 'batch' | 'act', input: unknown, owner: WorkOwner): Promise<{ receipt: OperationReceipt; value: T; operationId: string }>;
  ownObservation(operationId: string, snapshot: RuntimeSnapshot, owner: WorkOwner): ObservationHandle;
  validateObservation(handle: ObservationHandle, owner: WorkOwner): RuntimeSnapshot;
}
export interface ControlledLocator {
  readonly selector: Selector;
  click(options?: { timeoutMs?: number }): Promise<OperationReceipt>;
  fill(value: string, options?: { timeoutMs?: number }): Promise<OperationReceipt>;
  wait(options?: Omit<z.input<typeof WaitCondition>, 'selector'>): Promise<ObservationHandle>;
}
export interface ControlledPage {
  locator(selector: Selector): ControlledLocator;
  getByText(text: string, within?: Selector['within']): ControlledLocator;
  getById(resourceId: string, within?: Selector['within']): ControlledLocator;
  getByRole(role: NonNullable<Selector['role']>, within?: Selector['within']): ControlledLocator;
  snapshot(options?: z.input<typeof SnapshotOptions>): Promise<ObservationHandle>;
  wait(condition: z.input<typeof WaitCondition>): Promise<ObservationHandle>;
}
export interface ControlledActions {
  deterministic(step: z.input<typeof DeviceBatchStep>): Promise<OperationReceipt>;
  back(): Promise<OperationReceipt>;
  openUrl(url: string): Promise<OperationReceipt>;
  act(observation: ObservationHandle, action: z.input<typeof SemanticAction>): Promise<OperationReceipt>;
}
/** The author gets these closures, not a DeviceSessionClient, client.call, or history. */
export function controlledDevice(host: ControlledDeviceHost, owner: WorkOwner = {}): { page: ControlledPage; actions: ControlledActions } {
  const parse = <T>(schema: { parse(input: unknown): T }, input: unknown): T => {
    host.remaining(Infinity);
    try { return schema.parse(input); }
    catch (error) { return host.reject(new ExecutionFault('contract', `Invalid controlled Device input: ${String(error)}`), owner); }
  };
  const action = async (step: z.input<typeof DeviceBatchStep>) => {
    const parsed = parse(DeviceBatchStep, step);
    if ('timeoutMs' in parsed) parsed.timeoutMs = host.remaining(parsed.timeoutMs, 100);
    if (parsed.kind === 'wait') parsed.condition.timeoutMs = host.remaining(parsed.condition.timeoutMs, 100);
    const result = await host.deviceOperation('batch', { steps: [parsed], timeoutMs: host.remaining(120000, 100) }, owner);
    return immutable(result.receipt);
  };
  const wait = async (condition: z.input<typeof WaitCondition>) => {
    const parsed = parse(WaitCondition, condition); parsed.timeoutMs = host.remaining(parsed.timeoutMs, 100);
    const result = await host.deviceOperation<RuntimeSnapshot>('wait', parsed, owner);
    return host.ownObservation(result.operationId, result.value, owner);
  };
  const locator = (selector: Selector): ControlledLocator => {
    const parsed = immutable(parse(SelectorSchema, selector));
    return Object.freeze({ selector: parsed,
      click: (options: { timeoutMs?: number } = {}) => action({ kind: 'tap', selector: parsed, timeoutMs: options.timeoutMs }),
      fill: (text: string, options: { timeoutMs?: number } = {}) => action({ kind: 'fill', selector: parsed, text, timeoutMs: options.timeoutMs }),
      wait: (options: Omit<z.input<typeof WaitCondition>, 'selector'> = {}) => wait({ ...options, selector: parsed }),
    });
  };
  return {
    page: Object.freeze({ locator,
      getByText: (text: string, within?: Selector['within']) => locator({ text, ...(within ? { within } : {}) }),
      getById: (resourceId: string, within?: Selector['within']) => locator({ resourceId, ...(within ? { within } : {}) }),
      getByRole: (role: NonNullable<Selector['role']>, within?: Selector['within']) => locator({ role, ...(within ? { within } : {}) }),
      snapshot: async (options: z.input<typeof SnapshotOptions> = {}) => {
        const result = await host.deviceOperation<RuntimeSnapshot>('snapshot', parse(SnapshotOptions, options), owner);
        return host.ownObservation(result.operationId, result.value, owner);
      }, wait,
    }),
    actions: Object.freeze({ deterministic: action, back: () => action({ kind: 'back' }), openUrl: (url: string) => action({ kind: 'open_url', url }),
      act: async (observation: ObservationHandle, input: z.input<typeof SemanticAction>) => {
        const snapshot = host.validateObservation(observation, owner), semantic = parse(SemanticAction, input);
        return immutable((await host.deviceOperation('act', { snapshotId: snapshot.id, action: semantic, observeAfter: false }, owner)).receipt);
      },
    }),
  };
}
