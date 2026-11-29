import { nativeSDKCode, NativeAPIFailure } from './NativeReadError';

export enum TextInputStep {
  None = 'none', Focus = 'focus', SelectAll = 'select_all', Delete = 'delete',
  MoveToEnd = 'move_to_end', Clipboard = 'clipboard', Insert = 'insert',
  TrimLeadingSeparator = 'trim_leading_separator', VerifyFinal = 'verify_final'
}
export enum TextInputCheck {
  CaptureTarget = 'capture_target', Session = 'session', Layout = 'layout', Identity = 'identity',
  TargetFacts = 'target_facts', NativeBinding = 'native_binding',
  TreeID = 'tree_id', TreeType = 'tree_type', Editable = 'editable', TreeEnabled = 'tree_enabled', Visible = 'visible',
  ValueType = 'value_type', BoundsWidth = 'bounds_width', BoundsHeight = 'bounds_height',
  Window = 'window', DisplaySize = 'display_size', Rotation = 'rotation', Foreground = 'foreground',
  Width = 'width', Height = 'height', TreeFocus = 'tree_focus',
  RequiredValue = 'required_value', ReadbackValue = 'readback_value', DispatchCurrent = 'dispatch_current'
}
export enum TextInputReadAPI {
  None = 'none', Session = 'execution_session', Layout = 'layout', NativeBinding = 'captured_native_binding',
  Window = 'driver_find_window', DisplaySize = 'driver_get_display_size', Rotation = 'driver_get_display_rotation',
  DispatchCurrent = 'session_dispatch'
}
export enum TextInputFailureBasis {
  Precondition = 'text_input_precondition_failed', Stopped = 'text_input_stopped_before_next_step',
  Dispatch = 'text_input_dispatch_completion_unconfirmed',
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
  failed(check: TextInputCheck): void {
    this.check = check; this.api = TextInputReadAPI.None;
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
      TextInputCheck.NativeBinding,
      TextInputCheck.TreeID, TextInputCheck.TreeType, TextInputCheck.Editable, TextInputCheck.TreeEnabled, TextInputCheck.Visible,
      TextInputCheck.ValueType, TextInputCheck.BoundsWidth, TextInputCheck.BoundsHeight,
      TextInputCheck.Foreground, TextInputCheck.Width, TextInputCheck.Height, TextInputCheck.Rotation,
      TextInputCheck.TreeFocus, TextInputCheck.RequiredValue, TextInputCheck.ReadbackValue];
    for (const check of checks) {
      const value = this.facts.get(check);
      result += ' ' + check + '=' + (value === undefined ? 'unknown' : value ? 'true' : 'false');
    }
    return result;
  }
}
