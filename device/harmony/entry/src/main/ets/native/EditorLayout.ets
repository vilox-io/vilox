import systemDateTime from '@ohos.systemDateTime';
import http from '@ohos.net.http';
import { Bootstrap } from './Connection';
import { LayoutBasis, NativeLayoutRead } from './UiTestBackend';
import { nativeSDKCode } from './NativeReadError';

interface EditorLayoutDiagnostic { stage: string; code?: number; exitCode?: number; bytes?: number; }
interface EditorLayoutReply {
  preparationId: string; deviceId: string; settled: boolean;
  editorLayout?: Array<Object>; editorFailure?: EditorLayoutDiagnostic;
}
interface EditorRequest {
  preparationId: string; deviceId: string; remainingMs: number; text?: string;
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

// Both SDK backends share this read-only channel. Engine owns the shell UID's
// CLI and file; its settled reply is the only inventory admitted into the App.
// An unknown remote exit fences cleanup and therefore the execution session.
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
  async type(text: string, deadline: number | undefined): Promise<void> {
    await this.request('editor-text', deadline, undefined, text);
  }
  private async request(route: string, deadline: number | undefined, current?: () => void, text?: string): Promise<EditorLayoutReply> {
    this.confirmSettled();
    if (deadline === undefined) { throw new Error('editor layout requires the owning operation deadline'); }
    if (current) { current(); }
    const remaining = Math.floor(deadline - systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false));
    if (remaining <= 0) { throw new Error('editor layout deadline elapsed'); }
    let stage = 'transport';
    const request = http.createHttp();
    try {
      this.uncertain = true;
      const body: EditorRequest = { preparationId: this.config.preparationId, deviceId: this.config.deviceId,
        remainingMs: remaining, text: text };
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
      this.uncertain = !result.settled;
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
