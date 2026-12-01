import VpnExtensionAbility from '@ohos.app.ability.VpnExtensionAbility';
import Want from '@ohos.app.ability.Want';
import util from '@ohos.util';
import { CaptureActor } from './CaptureActor';
import { HarmonyCapturePrepareRequest, captureCode, capturePlanHash } from './CaptureClient';

interface CaptureExtensionStart {
  plan: HarmonyCapturePrepareRequest;
  planHash: string;
  controlToken: string;
  callbackAddress: string;
  callbackPort: number;
  callbackToken: string;
}

export default class ViloxCaptureAbility extends VpnExtensionAbility {
  private actor?: CaptureActor;
  private closing: boolean = false;
  private opening: boolean = false;
  private started: boolean = false;

  onCreate(want: Want): void {
    this.receiveStart(want);
  }

  onRequest(want: Want, startId: number): void {
    this.receiveStart(want);
  }

  private receiveStart(want: Want): void {
    if (this.closing || this.opening || this.started || !want.parameters) { return; }
    let start: CaptureExtensionStart | undefined;
    try { start = this.parse(want); }
    catch (error) {
      console.error('VILOX_CAPTURE_EXTENSION_START_INVALID ' + captureCode(error, 'HARMONY_CAPTURE_EXTENSION_START_INVALID'));
      return;
    }
    this.opening = true;
    this.open(start).catch((error: Error): void => {
      const reason = captureCode(error, 'HARMONY_CAPTURE_EXTENSION_OPEN_FAILED');
      console.error('VILOX_CAPTURE_EXTENSION_OPEN_FAILED ' + reason);
      if (this.actor) { this.actor.reportOpenFailure(reason).catch((): void => {}); }
    }).finally((): void => { this.opening = false; });
  }

  private parse(want: Want): CaptureExtensionStart {
    const planJson = want.parameters!['viloxCapturePlan'];
    const planHash = want.parameters!['viloxCapturePlanHash'];
    const controlToken = want.parameters!['viloxCaptureControlToken'];
    const callbackAddress = want.parameters!['viloxCaptureCallbackAddress'];
    const callbackPort = want.parameters!['viloxCaptureCallbackPort'];
    const callbackToken = want.parameters!['viloxCaptureCallbackToken'];
    if (typeof planJson !== 'string' || planJson.length === 0 || planJson.length > 131072 ||
        typeof planHash !== 'string' || !/^[0-9a-f]{64}$/.test(planHash) ||
        typeof controlToken !== 'string' || controlToken.length === 0 ||
        callbackAddress !== '127.0.0.1' || typeof callbackPort !== 'number' ||
        !Number.isInteger(callbackPort) || callbackPort <= 0 || callbackPort > 65535 ||
        typeof callbackToken !== 'string' || callbackToken.length === 0) {
      throw new Error('HARMONY_CAPTURE_EXTENSION_START_INVALID');
    }
    const plan = JSON.parse(planJson) as HarmonyCapturePrepareRequest;
    const owner = plan.owner;
    if (plan.platform !== 'harmony' || plan.protocolVersion !== '2.0.0' ||
        typeof plan.carrierToken !== 'string' || plan.carrierToken.length === 0 ||
        [owner.deviceId, owner.preparationId, owner.networkSessionId, owner.routeId, owner.captureId, owner.generation]
          .some((field: string): boolean => typeof field !== 'string' || field.length === 0) ||
        capturePlanHash(plan) !== planHash) {
      throw new Error('HARMONY_CAPTURE_EXTENSION_START_INVALID');
    }
    return { plan: plan, planHash: planHash, controlToken: controlToken, callbackAddress: '127.0.0.1',
      callbackPort: callbackPort, callbackToken: callbackToken };
  }

  private async open(start: CaptureExtensionStart): Promise<void> {
    const bytes = await this.context.resourceManager.getRawFileContent('schema.json');
    if (this.closing) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED'); }
    const schema = util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(bytes);
    const actor = new CaptureActor(this.context, schema, { plan: start.plan, planHash: start.planHash,
      controlToken: start.controlToken, callbackAddress: start.callbackAddress,
      callbackPort: start.callbackPort, callbackToken: start.callbackToken });
    this.actor = actor;
    await actor.open();
    if (this.closing) {
      actor.destroyed();
      throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED');
    }
    this.started = true;
  }

  onDestroy(): void {
    this.closing = true;
    if (this.actor) { this.actor.destroyed(); }
  }
}
