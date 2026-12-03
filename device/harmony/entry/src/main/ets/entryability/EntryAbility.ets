import UIAbility from '@ohos.app.ability.UIAbility';
import Want from '@ohos.app.ability.Want';
import window from '@ohos.window';

export default class EntryAbility extends UIAbility {
  onCreate(want: Want): void {}
  onWindowStageCreate(stage: window.WindowStage): void { stage.loadContent('pages/Index'); }
}
