import { abilityDelegatorRegistry, TestRunner } from '@kit.TestKit';
import { BusinessError } from '@kit.BasicServicesKit';
import application from '@ohos.app.ability.application';
import fs from '@ohos.file.fs';
import util from '@ohos.util';
import { NativeServer, Bootstrap } from '../../../main/ets/native/NativeServer';
import { Installation } from '../../../main/ets/native/Installation';
export default class ViloxTestRunner implements TestRunner {
  onPrepare(): void {}
  async onRun(): Promise<void> {
    const delegator = abilityDelegatorRegistry.getAbilityDelegator();
    let stage = 'arguments';
    try {
      const args = abilityDelegatorRegistry.getArguments();
      const action = args.parameters['vilox_action'];
      const preparation = args.parameters['vilox_preparation'];
      if (typeof preparation !== 'string' || !/^prepare_[a-zA-Z0-9]+$/.test(preparation)) { throw new Error('preparation identity required'); }
      if (args.parameters['-m'] !== 'entry_test' || (action !== 'keys' && action !== 'serve')) { throw new Error('explicit test module and action required'); }
      const report = async (value: string): Promise<void> => {
        stage = value;
        await delegator.print('VILOX_STAGE ' + preparation + ' ' + value);
      };
      await report('module_context');
      // The test module supplies resources. ApplicationContext storage is shared
      // with the local preparation UI; module-scoped filesDir is a different sandbox.
      const appContext = delegator.getAppContext().getApplicationContext();
      const testContext = await application.createModuleContext(appContext, 'entry_test');
      const context = appContext;
      if (!context.filesDir || !context.cacheDir) { throw new Error('entry module storage unavailable'); }
      await report('installation');
      const installation = await Installation.prepare(context.filesDir, report);
      if (action === 'keys') {
        // Only public SPKI leaves the trusted signed test/debug channel.
        await delegator.finishTest('VILOX_PUBLIC ' + preparation + ' ' + JSON.stringify(installation), 0);
        return;
      }
      await report('bootstrap');
      const value = args.parameters['vilox_public_bootstrap'];
      if (typeof value !== 'string' || value.length > 65536) { throw new Error('public bootstrap missing'); }
      const bytes = new util.Base64Helper().decodeSync(value);
      const config = JSON.parse(util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(bytes)) as Bootstrap;
      config.serverKeyPEM = Installation.privatePEM(context.filesDir);
      config.installationKey = installation.installationKey;
      const bootstrapPath = context.filesDir + '/vilox-bootstrap.json';
      const file = fs.openSync(bootstrapPath, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
      try { fs.writeSync(file.fd, JSON.stringify(config)); fs.fsyncSync(file.fd); } finally { fs.closeSync(file); }
      await report('schema');
      const schema = await testContext.resourceManager.getRawFileContent('schema.json');
      const server = new NativeServer(config, context.filesDir, context.cacheDir, util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(schema));
      await report('tls_listen');
      await server.start();
      await report('serving');
      await server.waitUntilClosed();
      await delegator.finishTest('VILOX_CLOSED ' + preparation, 0);
    } catch (error) {
      // An uncaught rejected Promise leaves aa test waiting without any result.
      // Stages and numeric SDK codes are safe; arbitrary messages can contain
      // bootstrap material and must never be printed.
      const code = (error as BusinessError).code;
      await delegator.finishTest('VILOX_FAILED stage=' + stage + ' code=' + (typeof code === 'number' ? String(code) : 'unknown'), 1);
    }
  }
}
