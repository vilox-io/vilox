import { nativeSDKCode, NativeAPIFailure } from './NativeReadError';

export enum TextInputStep {
  None = 'none', Focus = 'focus', SelectAll = 'select_all', Delete = 'delete',
  VerifyEmpty = 'verify_empty', Insert = 'insert', VerifyFinal = 'verify_final'
}
export enum TextInputCheck {
  CaptureTarget = 'capture_target', Session = 'session', Layout = 'layout', Identity = 'identity',
  AccessibilityUnique = 'accessibility_unique', ComponentLookup = 'component_lookup', ComponentUnique = 'component_unique',
  BindingLayout = 'binding_layout', BindingIdentity = 'binding_identity', BindingAccessibilityUnique = 'binding_accessibility_unique',
  BindingValue = 'binding_value', BindingFocus = 'binding_focus', BindingBounds = 'binding_bounds',
  TreeID = 'tree_id', TreeType = 'tree_type', Editable = 'editable', TreeEnabled = 'tree_enabled', Visible = 'visible',
  ComponentID = 'component_id', ComponentKey = 'component_key', ComponentType = 'component_type', ComponentEnabled = 'component_enabled',
  ValueType = 'value_type', TreeValue = 'tree_value', BoundsWidth = 'bounds_width', BoundsHeight = 'bounds_height',
  Window = 'window', DisplaySize = 'display_size', Rotation = 'rotation', Foreground = 'foreground',
  Width = 'width', Height = 'height', TreeFocus = 'tree_focus', ComponentFocus = 'component_focus',
  RequiredValue = 'required_value', ReadbackValue = 'readback_value', DispatchCurrent = 'dispatch_current'
}
export enum TextInputReadAPI {
  None = 'none', Session = 'execution_session', Layout = 'layout', ComponentID = 'component_get_accessibility_id',
  ComponentLookup = 'native_find_components',
  ComponentKey = 'component_get_id', ComponentType = 'component_get_type', ComponentEnabled = 'component_is_enabled',
  ComponentText = 'component_get_text', Window = 'driver_find_window', DisplaySize = 'driver_get_display_size',
  Rotation = 'driver_get_display_rotation', Foreground = 'window_get_bundle_name', ComponentFocus = 'component_is_focused',
  DispatchCurrent = 'session_dispatch'
}
export enum TextInputFailureBasis {
  Precondition = 'text_input_precondition_failed', Stopped = 'text_input_stopped_before_next_step',
  Readback = 'text_input_readback_failed', Mismatch = 'text_input_readback_mismatch'
}

// Only fixed tags, tri-state booleans and a checked SDK int32 enter the current SDK
// diagnostic. App values, identifiers and exception descriptions never enter here.
export class TextInputGuard {
  private step: TextInputStep;
  private lastCompletedStep: TextInputStep;
  private check: TextInputCheck = TextInputCheck.CaptureTarget;
  private api: TextInputReadAPI = TextInputReadAPI.None;
  private facts: Map<TextInputCheck, boolean> = new Map();
  constructor(step: TextInputStep, lastCompletedStep: TextInputStep) {
    this.step = step;
    this.lastCompletedStep = lastCompletedStep;
  }
  reading(check: TextInputCheck, api: TextInputReadAPI): void {
    this.check = check; this.api = api; this.facts.delete(check);
  }
  expect(value: boolean, check: TextInputCheck): void {
    this.check = check;
    this.facts.set(check, value);
    this.api = TextInputReadAPI.None;
    if (!value) { throw new Error('text input guard rejected'); }
  }
  terminalBasis(basis: TextInputFailureBasis, cause?: Object): string {
    let code: number | undefined;
    // Even an exceptional SDK code accessor must not turn a completed input's
    // pure-read failure into an unknown mutation.
    try { if (cause !== undefined && this.api !== TextInputReadAPI.None) { code = nativeSDKCode(cause); } }
    catch (error) { code = undefined; }
    let result = basis + ' step=' + this.step + ' lastCompletedStep=' + this.lastCompletedStep +
      ' failedCheck=' + this.check + ' readAPI=' + this.api +
      ' reason=' + (this.api === TextInputReadAPI.None ? 'check_failed' : 'read_failed');
    if (code !== undefined) { result += ' sdkCode=' + String(code); }
    if (cause instanceof NativeAPIFailure && cause.lookupAPI !== undefined) { result += ' lookupAPI=' + cause.lookupAPI; }
    const checks: Array<TextInputCheck> = [TextInputCheck.CaptureTarget, TextInputCheck.Session, TextInputCheck.Identity,
      TextInputCheck.AccessibilityUnique, TextInputCheck.ComponentUnique, TextInputCheck.BindingIdentity,
      TextInputCheck.BindingAccessibilityUnique, TextInputCheck.BindingValue, TextInputCheck.BindingFocus, TextInputCheck.BindingBounds,
      TextInputCheck.TreeID, TextInputCheck.TreeType, TextInputCheck.Editable, TextInputCheck.TreeEnabled, TextInputCheck.Visible,
      TextInputCheck.ComponentID, TextInputCheck.ComponentKey, TextInputCheck.ComponentType, TextInputCheck.ComponentEnabled,
      TextInputCheck.ValueType, TextInputCheck.TreeValue, TextInputCheck.BoundsWidth, TextInputCheck.BoundsHeight,
      TextInputCheck.Foreground, TextInputCheck.Width, TextInputCheck.Height, TextInputCheck.Rotation,
      TextInputCheck.TreeFocus, TextInputCheck.ComponentFocus, TextInputCheck.RequiredValue, TextInputCheck.ReadbackValue];
    for (const check of checks) {
      const value = this.facts.get(check);
      result += ' ' + check + '=' + (value === undefined ? 'unknown' : value ? 'true' : 'false');
    }
    return result;
  }
}
