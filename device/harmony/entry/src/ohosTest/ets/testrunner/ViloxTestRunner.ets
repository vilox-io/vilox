/// <reference path="../../../main/ets/native/UiTestApi26.d.ts" />
import { CaptureConsentUIHandoff } from '../../../main/ets/networkcapture/CaptureClient';
import { abilityDelegatorRegistry, TestRunner } from '@kit.TestKit';
import { BusinessError } from '@kit.BasicServicesKit';
import application from '@ohos.app.ability.application';
import util from '@ohos.util';
import deviceInfo from '@ohos.deviceInfo';
import { UiTestBackend } from '../../../main/ets/native/UiTestBackend';
import { EditorLayoutReader } from '../../../main/ets/native/EditorLayout';
import { NativeIdentity } from '../../../main/ets/native/NativeIdentity';
import { NativeUiTest } from '../../../main/ets/native/NativeUiTest';
import { Bootstrap } from '../../../main/ets/native/Connection';
import { runtimeBootIdentity } from '../../../main/ets/native/RuntimeBoot';

function sdkCode(error: Error): string {
  const code = (error as BusinessError).code;
  return typeof code === 'number' ? String(code) : 'unknown';
}

// The Runner owns the one aa-test output stream. Producers enqueue without
// awaiting I/O on the input lane; only Runner retirement waits for the writes.
class RunnerOutput {
  private print: (message: string) => Promise<void>;
  private pending: Promise<void> = Promise.resolve();
  private queued: number = 0;
  private printed: number = 0;
  private failed: number = 0;
  private firstFailure?: Error;
  private firstFailedSource: string = '';
  constructor(print: (message: string) => Promise<void>) { this.print = print; }
  write(message: string): void {
    console.info(message);
    this.queued++;
    this.pending = this.pending.then(async (): Promise<void> => {
      await this.print(message);
      this.printed++;
    }).catch((error: Error): void => {
      this.failed++;
      if (this.firstFailure === undefined) {
        this.firstFailure = error;
        this.firstFailedSource = message.split(' ', 1)[0];
      }
    });
  }
  async drain(): Promise<void> {
    let pending: Promise<void>;
    do { pending = this.pending; await pending; } while (pending !== this.pending);
  }
  hasFailure(): boolean { return this.firstFailure !== undefined; }
  summary(): string {
    let value = 'outputDrained=true outputQueued=' + String(this.queued) +
      ' outputPrinted=' + String(this.printed) + ' outputFailed=' + String(this.failed);
    if (this.firstFailure !== undefined) {
      value += ' outputSource=' + this.firstFailedSource + ' outputCode=' + sdkCode(this.firstFailure);
    }
    return value;
  }
}

export default class ViloxTestRunner implements TestRunner {
  onPrepare(): void {}
  async onRun(): Promise<void> {
    const delegator = abilityDelegatorRegistry.getAbilityDelegator();
    const output = new RunnerOutput((message: string): Promise<void> => delegator.print(message));
    let stage = 'arguments';
    let preparation = '';
    let failure: Error | undefined;
    try {
      const args = abilityDelegatorRegistry.getArguments();
      // aa test preserves the complete "-s <name>" key in the argument map.
      preparation = args.parameters['-s vilox_preparation'];
      if (typeof preparation !== 'string' || !/^prepare_[a-f0-9]{32}$/.test(preparation)) { throw new Error('preparation identity required'); }
      if (args.parameters['-m'] !== 'entry_test') { throw new Error('explicit test module required'); }
      const action = args.parameters['-s vilox_action'];
      if (action === 'probe_boot') {
        // One-shot kernel boot observation. The public deviceInfo.bootCount is
        // maintained by system startup and readable by any application. This
        // process never starts UiTest, never executes an input and never opens
        // a control connection; it reports the fact and exits immediately.
        const identity = runtimeBootIdentity();
        if (identity === undefined) { throw new Error('boot count unavailable'); }
        output.write('VILOX_BOOT_PROBE ' + preparation + ' ' + identity);
        await output.drain();
        await delegator.finishTest('VILOX_PROBE_DONE ' + preparation + ' ' + output.summary(), 0);
        return;
      }
      if (action !== 'serve') { throw new Error('explicit test action required'); }
      const report = (value: string): void => {
        stage = value;
        output.write('VILOX_STAGE ' + preparation + ' ' + value);
      };
      report('module_context');
      // The test module supplies resources. ApplicationContext storage is shared
      // with the local preparation UI; module-scoped filesDir is a different sandbox.
      const appContext = delegator.getAppContext().getApplicationContext();
      if (appContext.applicationInfo.name !== 'dev.vilox.mobile') { throw new Error('native application storage owner changed'); }
      const testContext = await application.createModuleContext(appContext, 'entry_test');
      const context = appContext;
      if (!context.filesDir || !context.cacheDir) { throw new Error('entry module storage unavailable'); }
      report('bootstrap');
      const value = args.parameters['-s vilox_connection'];
      if (typeof value !== 'string' || value.length > 65536) { throw new Error('public bootstrap missing'); }
      const bytes = new util.Base64Helper().decodeSync(value);
      const config = JSON.parse(util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(bytes)) as Bootstrap;
      if (config.preparationId !== preparation || config.listenHost !== '127.0.0.1' ||
          !/^[0-9a-f]{64}$/.test(config.harmonyCaSha256) || !config.deviceId || !Number.isInteger(config.port) || config.port < 1 || config.port > 65535 ||
          !Number.isInteger(config.editorPort) || config.editorPort < 1024 || config.editorPort > 65535 ||
          config.editorSourceHash !== NativeIdentity.sourceHash || !Array.isArray(config.allowedApps) || config.allowedApps.length === 0 ||
          Object.keys(config).some((key: string) => !['deviceId','preparationId','listenHost','port','allowedApps','editorPort','editorSourceHash','harmonyCaSha256'].includes(key))) {
        throw new Error('native bootstrap invalid');
      }
      report('schema');
      const schema = await testContext.resourceManager.getRawFileContent('schema.json');
      // The chosen platform backend uses one official UiTest session.
      // This process owns admission, local stop and the current SDK task.
      const native = await import('../../../main/ets/native/NativeServer');
      const editor = new EditorLayoutReader(config);
      let driver: UiTestBackend;
      if (deviceInfo.sdkApiVersion >= 26) {
        const direct = await import('../../../main/ets/native/DirectUiTest');
        driver = new direct.DirectUiTest(context.cacheDir, config.preparationId, editor);
      } else {
        // Loading the public exporter here would acquire a second controller.
        driver = new NativeUiTest(config.preparationId, editor);
      }
      const server = new native.NativeServer(config, context.filesDir,
        util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(schema), driver,
        (message: string): void => { output.write(message); },
        async (handoff: CaptureConsentUIHandoff): Promise<void> => {
          if (handoff.request.owner.deviceId !== config.deviceId || handoff.request.owner.preparationId !== config.preparationId) {
            throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
          }
          await delegator.startAbility({ bundleName: 'dev.vilox.mobile', moduleName: 'entry', abilityName: 'EntryAbility',
            parameters: { viloxCaptureConsent: JSON.stringify(handoff) } });
        });
      report('listen');
      await server.start();
      report('serving');
      await server.waitUntilClosed();
    } catch (error) {
      // An uncaught rejected Promise leaves aa test waiting without any result.
      // Stages and numeric SDK codes are safe; arbitrary messages can contain
      // bootstrap material and must never be printed.
      failure = error as Error;
    }
    await output.drain();
    const failed = failure !== undefined || output.hasFailure();
    const terminal = failure !== undefined ? 'VILOX_FAILED stage=' + stage + ' code=' + sdkCode(failure) :
      output.hasFailure() ? 'VILOX_FAILED stage=diagnostic_output' : 'VILOX_CLOSED ' + preparation;
    try {
      await delegator.finishTest(terminal + ' ' + output.summary(), failed ? 1 : 0);
    } catch (error) {
      console.error('VILOX_FAILED stage=finish_test code=' + sdkCode(error as Error));
      throw error as Error;
    }
  }
}
