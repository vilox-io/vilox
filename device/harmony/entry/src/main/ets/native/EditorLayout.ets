import systemDateTime from '@ohos.systemDateTime';
import http from '@ohos.net.http';
import { Bootstrap } from './Connection';
import { LayoutBasis, NativeLayoutRead } from './UiTestBackend';
import { nativeSDKCode } from './NativeReadError';
import { AbilityLaunch } from './AbilityLaunch';

interface EditorLayoutDiagnostic { stage: string; code?: number; exitCode?: number; bytes?: number; }
interface EditorLayoutReply {
  preparationId: string; deviceId: string; settled: boolean;
  editorLayout?: Array<Object>; abilityList?: string; editorFailure?: EditorLayoutDiagnostic;
}
interface EditorRequest {
  preparationId: string; deviceId: string; remainingMs: number; text?: string; launch?: AbilityLaunch;
}
export class EditorLayoutFailure extends Error {
  readonly stage: string;
  readonly code?: number;
  readonly exitCode?: number;
  readonly bytes?: number;
  constructor(stage: string, cause?: Object, exitCode?: number, bytes?: number) {
    super('editor layout read failed');
    this.stage = stage; this.code = cause === undefined ? undefined : nativeSDKCode(cause);
    this.exitCode = exitCode; this.bytes = bytes;
  }
}

// Both SDK backends share the preparation's HDC channel for editor and
// lifecycle operations. Unconfirmed writes prevent another dispatch.
export class EditorLayoutReader {
  private config: Bootstrap;
  private uncertain: boolean = false;
  constructor(config: Bootstrap) { this.config = config; }
  confirmSettled(): void {
    if (this.uncertain) { throw new Error('editor capture settlement unconfirmed'); }
  }
  async read(deadline: number | undefined, current?: () => void): Promise<NativeLayoutRead> {
    const result = await this.request('editor-layout', deadline, current);
    if (!Array.isArray(result.editorLayout)) { throw new EditorLayoutFailure('parse'); }
    const text = JSON.stringify({ children: result.editorLayout });
    if (text.length > 8 * 1024 * 1024) { throw new EditorLayoutFailure('parse'); }
    return { text: text, basis: LayoutBasis.WindowLocal };
  }
  async abilityList(deadline: number | undefined, current?: () => void): Promise<string> {
    const result = await this.request('ability-list', deadline, current);
    if (typeof result.abilityList !== 'string') { throw new EditorLayoutFailure('parse'); }
    return result.abilityList;
  }
  async launch(launch: AbilityLaunch, deadline: number, current: () => void): Promise<void> {
    await this.request('ability-start', deadline, current, undefined, launch);
  }
  async type(text: string, deadline: number | undefined): Promise<void> {
    await this.request('editor-text', deadline, undefined, text);
  }
  private async request(route: string, deadline: number | undefined, current?: () => void, text?: string,
    launch?: AbilityLaunch): Promise<EditorLayoutReply> {
    this.confirmSettled();
    if (deadline === undefined) { throw new Error('editor layout requires the owning operation deadline'); }
    if (current) { current(); }
    const remaining = Math.floor(deadline - systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false));
    if (remaining <= 0) { throw new Error('editor layout deadline elapsed'); }
    let stage = 'transport';
    const request = http.createHttp();
    try {
      const dispatched = text !== undefined || launch !== undefined;
      if (dispatched) { this.uncertain = true; }
      const body: EditorRequest = { preparationId: this.config.preparationId, deviceId: this.config.deviceId,
        remainingMs: remaining, text: text, launch: launch };
      const response = await request.request('http://127.0.0.1:' + String(this.config.editorPort) +
        '/' + this.config.preparationId + '/' + route, {
        method: http.RequestMethod.POST,
        header: { 'Content-Type': 'application/json' },
        extraData: JSON.stringify(body),
        expectDataType: http.HttpDataType.STRING, usingCache: false, usingProxy: false,
        connectTimeout: remaining, readTimeout: remaining, maxLimit: 9 * 1024 * 1024
      });
      if (response.responseCode !== 200 || typeof response.result !== 'string') { throw new Error('editor capture response unavailable'); }
      const result = JSON.parse(response.result) as EditorLayoutReply;
      if (result.preparationId !== this.config.preparationId || result.deviceId !== this.config.deviceId) {
        throw new EditorLayoutFailure('identity');
      }
      if (dispatched) { this.uncertain = !result.settled; }
      if (result.editorFailure !== undefined) {
        const failure = result.editorFailure;
        throw new EditorLayoutFailure(failure.stage, failure, failure.exitCode, failure.bytes);
      }
      if (!result.settled) { throw new Error('editor capture settlement unconfirmed'); }
      if (current) { current(); }
      stage = 'deadline';
      if (systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false) >= deadline) { throw new Error('editor layout deadline elapsed'); }
      return result;
    } catch (error) {
      if (error instanceof EditorLayoutFailure) { throw error; }
      throw new EditorLayoutFailure(stage, error as Object);
    } finally { request.destroy(); }
  }
}
