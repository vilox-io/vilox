export interface NativePoint { x: number; y: number; }
export interface NativeWindowFilter { focused: boolean; bundleName?: string; }
export interface NativeWindowHandle {
  getBundleName(): Promise<string>;
  isFocused(): Promise<boolean>;
}
export interface NativeComponentHandle {
  getId(): Promise<number>;
  getKey(): Promise<string>;
  getType(): Promise<string>;
  getText(): Promise<string>;
  isEnabled(): Promise<boolean>;
  isClickable(): Promise<boolean>;
  isScrollable(): Promise<boolean>;
  isSelected(): Promise<boolean>;
  isFocused(): Promise<boolean>;
  click(): Promise<void>;
}
export interface NativePointers { inject(speed: number): Promise<boolean>; }

// A platform-version adapter inside the one executor lane. Implementations do
// not own admission, input replay, receipts or an independent test session.
export enum AccessibilityScope { AllWindows = 'all_windows', App = 'app' }
export interface UiTestBackend {
  accessibilityScope(): AccessibilityScope;
  forObservation(current: () => void): UiTestBackend;
  cleanup(drain?: boolean): Promise<void>;
  layout(): Promise<string>;
  screenshot(): Promise<ArrayBuffer>;
  findWindow(filter: NativeWindowFilter): Promise<NativeWindowHandle | null>;
  findComponents(accessibilityId: string, app: string, current: () => void): Promise<Array<NativeComponentHandle>>;
  getDisplaySize(): Promise<NativePoint>;
  getDisplayRotation(): Promise<number>;
  click(x: number, y: number): Promise<void>;
  inputText(point: NativePoint, text: string, mode: NativeInputMode): Promise<void>;
  pressBack(): Promise<void>;
  pressHome(): Promise<void>;
  triggerKey(code: number): Promise<void>;
  triggerCombineKeys(first: number, second: number): Promise<void>;
  swipe(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void>;
  drag(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void>;
  waitForIdle(idle: number, timeout: number): Promise<boolean>;
  createPointers(points: Array<Array<NativePoint>>): Promise<NativePointers>;
}
export interface NativeInputMode { addition: boolean; }
