import UIAbility from '@ohos.app.ability.UIAbility';
import Want from '@ohos.app.ability.Want';
import window from '@ohos.window';
import { refreshCurrentCertificateSetup } from '../certificate/CertificateSetup';

export default class EntryAbility extends UIAbility {
  private refreshCertificateSetup(): void {
    refreshCurrentCertificateSetup(this.context.getApplicationContext().filesDir).then(() => {
      AppStorage.setOrCreate('viloxCertificateLocalError', '');
    }).catch(() => {
      AppStorage.setOrCreate('viloxCertificateLocalError', 'HARMONY_CERTIFICATE_LOCAL_QUERY_FAILED');
      console.error('HARMONY_CERTIFICATE_LOCAL_QUERY_FAILED');
      AppStorage.setOrCreate('viloxCertificateRevision', String(Date.now()));
    });
  }
  onCreate(want: Want): void {
    AppStorage.setOrCreate('viloxCertificateForeground', false);
    AppStorage.setOrCreate('viloxCertificateRevision', '');
    AppStorage.setOrCreate('viloxCertificateLocalError', '');
  }
  onNewWant(want: Want): void { this.refreshCertificateSetup(); }
  onForeground(): void {
    AppStorage.setOrCreate('viloxCertificateForeground', true);
    this.refreshCertificateSetup();
  }
  onBackground(): void {
    AppStorage.setOrCreate('viloxCertificateForeground', false);
  }
  onDestroy(): void {
    AppStorage.setOrCreate('viloxCertificateForeground', false);
  }
  onWindowStageCreate(stage: window.WindowStage): void { stage.loadContent('pages/Index'); }
  onWindowStageDestroy(): void {
    AppStorage.setOrCreate('viloxCertificateForeground', false);
  }
}
