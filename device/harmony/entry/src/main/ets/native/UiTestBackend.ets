import { UiTestLease } from './UiTestLane';

export interface NativePoint { x: number; y: number; }
export interface NativeWindowFilter { focused: boolean; bundleName?: string; }
export interface NativeWindowHandle {
  getBundleName(): Promise<string>;
}
export enum ComponentSelectorKind { AccessibilityId = 'accessibility_id', ResourceId = 'resource_id', Type = 'type' }
export interface NativeComponentSelector { kind: ComponentSelectorKind; value: string; text?: string; }
export interface NativeComponentRect { left: number; top: number; right: number; bottom: number; }
export interface NativeResourceComponentFacts { id: string; type: string; text: string; bounds: NativeComponentRect; }
// The value belongs to the selected SDK attribute. ID/type lookups also prove
// the returned handle's public ID/type/text/bounds; those properties never
// replace the captured full window/hash/accessibility identity.
export interface NativeComponentBindingFacts { value: string; resource?: NativeResourceComponentFacts; }
export interface NativeComponentHandle {
  getBindingFacts(): Promise<NativeComponentBindingFacts>;
  click(): Promise<void>;
}
export interface NativePointers { inject(speed: number): Promise<boolean>; }

// A platform-version adapter inside the one executor lane. Implementations do
// not own admission, input replay, receipts or an independent test session.
export enum AccessibilityScope { AllWindows = 'all_windows', App = 'app' }
export enum LayoutReadPurpose { Screen = 'screen', Editor = 'editor' }
export enum LayoutBasis { Merged = 'merged', WindowLocal = 'window_local' }
export interface NativeLayoutRead { text: string; basis: LayoutBasis; }
export enum ComponentLookupStage {
  Identity = 'identity', InitialCurrent = 'initial_current', SelectorCreate = 'selector_create',
  SelectorHandle = 'selector_handle', SelectorCurrent = 'selector_current', WindowScope = 'window_scope',
  WindowScopeHandle = 'window_scope_handle', WindowScopeCurrent = 'window_scope_current',
  Driver = 'driver', DriverCurrent = 'driver_current', Lookup = 'lookup', FinalCurrent = 'final_current',
  Response = 'response', Materialize = 'materialize'
}
export interface UiTestBackend {
  accessibilityScope(): AccessibilityScope;
  forObservation(current: () => void): UiTestBackend;
  acquireOperation(deadline?: number): Promise<UiTestLease>;
  cleanup(drain?: boolean): Promise<void>;
  cleanupOwned(drain?: boolean): Promise<void>;
  previewScreenshot(): Promise<ArrayBuffer | undefined>;
  // Opaque wake markers. Their value only proves that a later sample is fresh;
  // it is not an external version or proof field.
  changeToken(): Promise<string | undefined>;
  waitForChange(token: string, maximumMs: number): Promise<void>;
  layout(purpose: LayoutReadPurpose, deadline?: number): Promise<NativeLayoutRead>;
  screenshot(): Promise<ArrayBuffer>;
  findWindow(filter: NativeWindowFilter): Promise<NativeWindowHandle | null>;
  findComponents(selector: NativeComponentSelector, app: string, current: () => void,
    stage?: (value: ComponentLookupStage) => void): Promise<Array<NativeComponentHandle>>;
  getDisplaySize(): Promise<NativePoint>;
  getDisplayRotation(): Promise<number>;
  click(x: number, y: number): Promise<void>;
  longClick(x: number, y: number, durationMs: number): Promise<void>;
  doubleClick(x: number, y: number): Promise<void>;
  inputFocusedText(text: string, deadline: number | undefined): Promise<void>;
  pasteFocusedText(text: string, point: NativePoint): Promise<void>;
  pressBack(): Promise<void>;
  pressHome(): Promise<void>;
  triggerKey(code: number): Promise<void>;
  triggerCombineKeys(first: number, second: number): Promise<void>;
  swipe(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void>;
  drag(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void>;
  createPointers(points: Array<Array<NativePoint>>): Promise<NativePointers>;
}
