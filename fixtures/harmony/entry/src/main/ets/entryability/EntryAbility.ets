import UIAbility from '@ohos.app.ability.UIAbility';
import window from '@ohos.window';
import Want from '@ohos.app.ability.Want';
export default class EntryAbility extends UIAbility {
  private configure(want: Want, initial: boolean): void {
    const scenario = want.parameters?.['VILOX_DEMO_SCENARIO'];
    AppStorage.setOrCreate<string>('viloxDemoScenario', typeof scenario === 'string' ? scenario : '');
    const api = want.parameters?.['VILOX_DEMO_API_ORIGIN'];
    const proxy = want.parameters?.['VILOX_DEMO_PROXY_URL'];
    if (!initial && api === undefined && proxy === undefined) { return; }
    const value = JSON.stringify({ apiOrigin: typeof api === 'string' ? api : '', proxyURL: typeof proxy === 'string' ? proxy : '' });
    AppStorage.setOrCreate<string>('viloxDemoConnection', value);
  }
  onCreate(want: Want): void { this.configure(want, true); }
  onNewWant(want: Want): void { this.configure(want, false); }
  onWindowStageCreate(stage: window.WindowStage): void { stage.loadContent('pages/Index'); }
}
