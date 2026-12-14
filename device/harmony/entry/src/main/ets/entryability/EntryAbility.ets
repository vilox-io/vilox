import UIAbility from '@ohos.app.ability.UIAbility';
import Want from '@ohos.app.ability.Want';
import window from '@ohos.window';

export default class EntryAbility extends UIAbility {
  onCreate(want: Want): void {}
  onWindowStageCreate(stage: window.WindowStage): void {
    const mainWindow = stage.getMainWindowSync();
    mainWindow.setWindowLayoutFullScreen(true);
    mainWindow.setWindowSystemBarProperties({
      statusBarColor: '#00000000', statusBarContentColor: '#1C3452',
      navigationBarColor: '#00000000', navigationBarContentColor: '#1C3452'
    });
    stage.loadContent('pages/Index');
  }
}
