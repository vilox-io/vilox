import TestRunner from '@ohos.application.testRunner';
import { abilityDelegatorRegistry } from '@kit.TestKit';

export default class OpenHarmonyTestRunner implements TestRunner {
  onPrepare(): void {}
  onRun(): void {
    const delegator = abilityDelegatorRegistry.getAbilityDelegator();
    const args = abilityDelegatorRegistry.getArguments();
    void delegator.startAbility({ bundleName: args.bundleName, abilityName: 'TestAbility' });
  }
}
