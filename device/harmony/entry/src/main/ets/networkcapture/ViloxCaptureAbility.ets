import VpnExtensionAbility from '@ohos.app.ability.VpnExtensionAbility';
import Want from '@ohos.app.ability.Want';
import util from '@ohos.util';
import { BusinessError } from '@ohos.base';
import { NativeNetworkCaptureOwner } from '../protocol/Generated';
import { CaptureJournal, captureCode } from './Journal';
import { CaptureActor } from './CaptureActor';

interface CaptureExtensionOwner { owner: NativeNetworkCaptureOwner; planHash: string; requestId?: string; }
interface CaptureExtensionWant { captureId: string; generation: string; planHash: string; }
export default class ViloxCaptureAbility extends VpnExtensionAbility {
  private actor?: CaptureActor;
  private closing: boolean = false;
  private diagnosticOwner?: CaptureExtensionOwner;
  private diagnosticWant?: CaptureExtensionWant;
  private diagnostic(phase: string, error?: Object, want?: CaptureExtensionWant): void {
    const code = typeof error === 'object' && error !== null ? (error as BusinessError).code : undefined;
    console.info('VILOX_CAPTURE_EXTENSION ' + JSON.stringify({ phase: phase, want: want ?? this.diagnosticWant, source: this.diagnosticOwner,
      failure: error === undefined ? undefined : captureCode(error, 'HARMONY_CAPTURE_EXTENSION_OPEN_UNCONFIRMED'),
      sdkCode: typeof code === 'number' && Number.isSafeInteger(code) ? code : undefined }));
  }
  onCreate(want: Want): void {
    this.diagnostic('onCreate');
    this.receiveStart(want);
  }
  onRequest(want: Want, startId: number): void {
    this.diagnostic('onRequest');
    this.receiveStart(want);
  }
  private receiveStart(want: Want): void {
    if (this.closing || this.actor || !want.parameters) { this.diagnostic('request_not_admitted'); return; }
    const captureId = want.parameters['captureId'];
    const generation = want.parameters['generation'];
    const planHash = want.parameters['planHash'];
    if (typeof captureId !== 'string' || !captureId || typeof generation !== 'string' || !generation ||
        typeof planHash !== 'string' || !planHash) { this.diagnostic('request_not_admitted'); return; }
    const owner: CaptureExtensionWant = { captureId: captureId, generation: generation, planHash: planHash };
    // The first start can arrive through onCreate alone. A separate command
    // may also deliver it; only the journal can claim a dispatched generation.
    this.open(owner).catch((error: Error) => this.diagnostic('start_unconfirmed', error, owner));
  }
  private async open(want: CaptureExtensionWant): Promise<void> {
    const journal = new CaptureJournal(this.context.getApplicationContext().filesDir);
    const bytes = await this.context.resourceManager.getRawFileContent('schema.json');
    if (this.closing) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
    const schema = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(bytes);
    const admitted = await journal.admitWant(want.captureId, want.generation, want.planHash, () => {
      if (this.closing) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
      this.actor = new CaptureActor(journal, this.context, schema);
      this.diagnosticWant = want;
      // This read is still under admitWant's owner/generation lock, after the
      // actor claimed that source. Never attribute an unadmitted Want to it.
      const record = journal.read();
      this.diagnosticOwner = { owner: record.request.owner, planHash: record.planHash,
        requestId: record.systemConsent?.requestId };
    });
    if (!admitted) { this.diagnostic('want_not_admitted', undefined, want); return; }
    this.diagnostic('actor_admitted');
    const actor = this.actor!;
    try {
      await actor.open();
      this.diagnostic('opened');
    } catch (error) {
      this.diagnostic('open_failed', error as Error);
      if (!this.closing) { await actor.openFailed(); }
    }
  }
  onDestroy(): void {
    this.diagnostic('onDestroy');
    this.closing = true;
    // The system may unload this runtime immediately after this void callback.
    // Never defer its final receipt behind opening, a file-lock Promise or SDK.
    if (this.actor) {
      this.actor.cancelOpening();
      try { this.actor.destroyed(); }
      catch (error) { this.diagnostic('destroy_journal_unconfirmed', error as Error); }
    }
  }
}
