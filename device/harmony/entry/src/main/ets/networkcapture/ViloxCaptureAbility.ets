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
  private opening?: Promise<void>;
  private closing: boolean = false;
  private diagnosticOwner?: CaptureExtensionOwner;
  private diagnosticWant?: CaptureExtensionWant;
  private diagnostic(phase: string, error?: Object): void {
    const code = typeof error === 'object' && error !== null ? (error as BusinessError).code : undefined;
    console.info('VILOX_CAPTURE_EXTENSION ' + JSON.stringify({ phase: phase, want: this.diagnosticWant, source: this.diagnosticOwner,
      failure: error === undefined ? undefined : captureCode(error, 'HARMONY_CAPTURE_EXTENSION_OPEN_UNCONFIRMED'),
      sdkCode: typeof code === 'number' && Number.isSafeInteger(code) ? code : undefined }));
  }
  onCreate(want: Want): void {
    this.diagnostic('onCreate');
  }
  onRequest(want: Want, startId: number): void {
    this.diagnostic('onRequest');
    // Creation can precede the original start command. Only that command's
    // Want may claim its owner; repeated delivery must not open another actor.
    if (this.closing || this.opening !== undefined) { this.diagnostic('request_not_admitted'); return; }
    this.opening = this.open(want);
    this.opening.catch(async (error: Error) => {
      this.diagnostic('open_failed', error);
      console.error('VILOX_CAPTURE_EXTENSION_OPEN_FAILED');
      // A rejected/mismatched old Want owns no active generation. Never send
      // an ability-wide Stop that could retire a different current owner.
      if (this.actor && !this.closing) { await this.actor.openFailed(); }
    }).catch((error: Error) => { console.error('VILOX_CAPTURE_EXTENSION_RETIREMENT_UNCONFIRMED'); });
  }
  private async open(want: Want): Promise<void> {
    const journal = new CaptureJournal(this.context.getApplicationContext().filesDir);
    if (!want.parameters) { throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH'); }
    const captureId = want.parameters['captureId'];
    const generation = want.parameters['generation'];
    const planHash = want.parameters['planHash'];
    if (typeof captureId !== 'string' || typeof generation !== 'string' || typeof planHash !== 'string') { throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH'); }
    this.diagnosticWant = { captureId: captureId, generation: generation, planHash: planHash };
    this.diagnostic('want_owner_read');
    const bytes = await this.context.resourceManager.getRawFileContent('schema.json');
    if (this.closing) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
    const schema = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(bytes);
    const admitted = await journal.admitWant(captureId, generation, planHash, () => {
      if (this.closing) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
      this.actor = new CaptureActor(journal, this.context, schema);
      // This read is still under admitWant's owner/generation lock, after the
      // actor claimed that source. Never attribute an unadmitted Want to it.
      const record = journal.read();
      this.diagnosticOwner = { owner: record.request.owner, planHash: record.planHash,
        requestId: record.systemConsent?.requestId };
    });
    if (!admitted) { this.diagnostic('want_not_admitted'); console.info('VILOX_CAPTURE_GENERATION_FENCED'); return; }
    this.diagnostic('actor_admitted');
    await this.actor!.open();
    this.diagnostic('opened');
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
