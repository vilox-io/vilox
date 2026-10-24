import { abilityDelegatorRegistry, TestRunner } from '@kit.TestKit';
import { BusinessError } from '@kit.BasicServicesKit';
import application from '@ohos.app.ability.application';
import util from '@ohos.util';
import deviceInfo from '@ohos.deviceInfo';
import { UiTestBackend } from '../../../main/ets/native/UiTestBackend';
import { NativeUiTest } from '../../../main/ets/native/NativeUiTest';
import { Bootstrap } from '../../../main/ets/native/Connection';
export default class ViloxTestRunner implements TestRunner {
  onPrepare(): void {}
  async onRun(): Promise<void> {
    const delegator = abilityDelegatorRegistry.getAbilityDelegator();
    let stage = 'arguments';
    try {
      const args = abilityDelegatorRegistry.getArguments();
      // aa test preserves the complete "-s <name>" key in the argument map.
      const preparation = args.parameters['-s vilox_preparation'];
      if (typeof preparation !== 'string' || !/^prepare_[a-f0-9]{32}$/.test(preparation)) { throw new Error('preparation identity required'); }
      if (args.parameters['-m'] !== 'entry_test' || args.parameters['-s vilox_action'] !== 'serve') { throw new Error('explicit test module and action required'); }
      const report = async (value: string): Promise<void> => {
        stage = value;
        console.info('VILOX_STAGE ' + preparation + ' ' + value);
        await delegator.print('VILOX_STAGE ' + preparation + ' ' + value);
      };
      await report('module_context');
      // The test module supplies resources. ApplicationContext storage is shared
      // with the local preparation UI; module-scoped filesDir is a different sandbox.
      const appContext = delegator.getAppContext().getApplicationContext();
      const testContext = await application.createModuleContext(appContext, 'entry_test');
      const context = appContext;
      if (!context.filesDir || !context.cacheDir) { throw new Error('entry module storage unavailable'); }
      await report('bootstrap');
      const value = args.parameters['-s vilox_connection'];
      if (typeof value !== 'string' || value.length > 65536) { throw new Error('public bootstrap missing'); }
      const bytes = new util.Base64Helper().decodeSync(value);
      const config = JSON.parse(util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(bytes)) as Bootstrap;
      if (config.preparationId !== preparation || config.listenHost !== '127.0.0.1' ||
          !config.deviceId || !Number.isInteger(config.port) || config.port < 1 || config.port > 65535 ||
          !Array.isArray(config.allowedApps) || config.allowedApps.length === 0 ||
          Object.keys(config).some((key: string) => !['deviceId','preparationId','listenHost','port','allowedApps'].includes(key))) {
        throw new Error('native bootstrap invalid');
      }
      await report('schema');
      const schema = await testContext.resourceManager.getRawFileContent('schema.json');
      // The chosen platform backend uses one official UiTest session.
      // This process owns admission, local stop and the current SDK task.
      const native = await import('../../../main/ets/native/NativeServer');
      let driver: UiTestBackend;
      if (deviceInfo.sdkApiVersion >= 26) {
        // Loading the UiTest exporter can start a native daemon. The extension
        // branch must never load this module and acquire a second controller.
        const direct = await import('../../../main/ets/native/DirectUiTest');
        driver = new direct.DirectUiTest(context.cacheDir, config.preparationId);
      } else {
        driver = new NativeUiTest(config.preparationId);
      }
      const server = new native.NativeServer(config, context.filesDir, util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(schema), driver);
      await report('listen');
      await server.start();
      await report('serving');
      await server.waitUntilClosed();
      await delegator.finishTest('VILOX_CLOSED ' + preparation, 0);
    } catch (error) {
      // An uncaught rejected Promise leaves aa test waiting without any result.
      // Stages and numeric SDK codes are safe; arbitrary messages can contain
      // bootstrap material and must never be printed.
      const code = (error as BusinessError).code;
      const failure = 'VILOX_FAILED stage=' + stage + ' code=' + (typeof code === 'number' ? String(code) : 'unknown');
      console.error(failure);
      await delegator.finishTest(failure, 1);
    }
  }
}
