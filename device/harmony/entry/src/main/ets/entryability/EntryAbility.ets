import UIAbility from '@ohos.app.ability.UIAbility';
import Want from '@ohos.app.ability.Want';
import window from '@ohos.window';
import { CaptureConsentUIHandoff } from '../networkcapture/CaptureClient';
import { refreshCurrentCertificateSetup } from '../certificate/CertificateSetup';

export default class EntryAbility extends UIAbility {
  private acceptHandoff(want: Want): void {
    let binding: string = '';
    const value = want.parameters?.['viloxCaptureConsent'];
    if (typeof value === 'string') {
      try {
        const handoff = JSON.parse(value) as CaptureConsentUIHandoff;
        const request = handoff.request;
        const owner = request.owner;
        if (request.protocolVersion === '2.0.0' && typeof request.requestId === 'string' && request.requestId.length > 0 &&
            typeof request.planHash === 'string' && request.planHash.length > 0 &&
            typeof handoff.uiToken === 'string' && handoff.uiToken.length > 0 &&
            handoff.callbackAddress === '127.0.0.1' && Number.isInteger(handoff.callbackPort) &&
            handoff.callbackPort > 0 && handoff.callbackPort <= 65535 &&
            typeof handoff.callbackToken === 'string' && handoff.callbackToken.length > 0 &&
            [owner.deviceId, owner.preparationId, owner.networkSessionId, owner.routeId, owner.captureId, owner.generation]
              .every((field: string): boolean => typeof field === 'string' && field.length > 0)) {
          binding = JSON.stringify(handoff);
        }
      } catch (error) { console.error('VILOX_CAPTURE_CONSENT_UI_WANT_INVALID'); }
    }
    // The panel calls the runner's process-local callback. The want contains
    // only the public owner, UI token and callback credentials.
    AppStorage.setOrCreate('viloxCaptureConsentRequest', binding);
  }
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
    AppStorage.setOrCreate('viloxCaptureConsentForeground', false);
    this.acceptHandoff(want);
  }
  onNewWant(want: Want): void { this.acceptHandoff(want); this.refreshCertificateSetup(); }
  onForeground(): void {
    AppStorage.setOrCreate('viloxCaptureConsentForeground', true);
    AppStorage.setOrCreate('viloxCertificateForeground', true);
    this.refreshCertificateSetup();
  }
  onBackground(): void {
    AppStorage.setOrCreate('viloxCaptureConsentForeground', false);
    AppStorage.setOrCreate('viloxCertificateForeground', false);
  }
  onDestroy(): void {
    AppStorage.setOrCreate('viloxCertificateForeground', false);
    AppStorage.setOrCreate('viloxCaptureConsentForeground', false);
    AppStorage.setOrCreate('viloxCaptureConsentRequest', '');
  }
  onWindowStageCreate(stage: window.WindowStage): void { stage.loadContent('pages/Index'); }
  onWindowStageDestroy(): void {
    AppStorage.setOrCreate('viloxCaptureConsentForeground', false);
    AppStorage.setOrCreate('viloxCertificateForeground', false);
  }
}
