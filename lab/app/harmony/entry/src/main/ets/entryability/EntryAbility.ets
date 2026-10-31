import UIAbility from '@ohos.app.ability.UIAbility';
import window from '@ohos.window';
import Want from '@ohos.app.ability.Want';

// Launch arguments (spec.yaml app.launchArguments) arrive as want parameters.
// Deep links arrive as want.uri. Both are published through AppStorage.
export default class EntryAbility extends UIAbility {
  private configure(want: Want): void {
    const server = want.parameters?.['labServer'];
    const delay = want.parameters?.['labRenderDelay'];
    const run = want.parameters?.['labRun'];
    if (typeof server === 'string') { AppStorage.setOrCreate<string>('labServer', server.replace(/\/+$/, '')); }
    if (typeof delay === 'string') { AppStorage.setOrCreate<string>('labRenderDelay', delay); }
    if (typeof run === 'string') { AppStorage.setOrCreate<string>('labRun', run); }
    if (want.uri !== undefined && want.uri.length > 0) { AppStorage.setOrCreate<string>('labDeepLink', want.uri); }
  }

  onCreate(want: Want): void { this.configure(want); }

  onNewWant(want: Want): void { this.configure(want); }

  onWindowStageCreate(stage: window.WindowStage): void { stage.loadContent('pages/Index'); }
}
