import util from '@ohos.util';
import { NativeNetworkCaptureResult, NativeNetworkCaptureStatusRequest } from '../protocol/Generated';
import { CaptureConsentLaunchRequest, CaptureConsentUIHandoff, CaptureUIStopRequest, LocalCaptureState,
  captureCallback } from './CaptureClient';

@Component
export struct CapturePanel {
  @State state: string = '';
  @State apps: string = '';
  @State statistics: string = '';
  @State message: string = '请在 Studio 准备网络捕获';
  @State busy: boolean = false;
  @StorageLink('viloxCaptureConsentRequest') @Watch('handoffChanged') handoffJSON: string = '';
  @StorageLink('viloxCaptureConsentForeground') @Watch('handoffChanged') foreground: boolean = false;
  private appeared: boolean = false;
  private automaticBinding: string = '';
  private refreshTimer: number = -1;

  aboutToAppear(): void {
    this.appeared = true;
    this.observeHandoff();
  }

  aboutToDisappear(): void {
    this.appeared = false;
    if (this.refreshTimer >= 0) { clearTimeout(this.refreshTimer); this.refreshTimer = -1; }
  }

  private handoffChanged(): void {
    if (this.appeared) { this.observeHandoff(); }
  }

  private handoff(): CaptureConsentUIHandoff | undefined {
    if (!this.handoffJSON) { return undefined; }
    try {
      const value = JSON.parse(this.handoffJSON) as CaptureConsentUIHandoff;
      const request = value.request;
      const owner = request.owner;
      if (request.protocolVersion !== '2.0.0' || typeof request.requestId !== 'string' || !request.requestId ||
          typeof request.planHash !== 'string' || !request.planHash || typeof value.uiToken !== 'string' || !value.uiToken ||
          value.callbackAddress !== '127.0.0.1' || !Number.isInteger(value.callbackPort) ||
          value.callbackPort <= 0 || value.callbackPort > 65535 ||
          typeof value.callbackToken !== 'string' || !value.callbackToken ||
          [owner.deviceId, owner.preparationId, owner.networkSessionId, owner.routeId, owner.captureId, owner.generation]
            .some((field: string): boolean => typeof field !== 'string' || field.length === 0)) {
        return undefined;
      }
      return value;
    } catch (error) { return undefined; }
  }

  private async observeHandoff(): Promise<void> {
    const binding = this.handoffJSON;
    const handoff = this.handoff();
    if (this.appeared && this.foreground && binding && handoff && this.automaticBinding !== binding) {
      this.automaticBinding = binding;
      try {
        const request: CaptureConsentLaunchRequest = { request: handoff.request, uiToken: handoff.uiToken };
        const value = await captureCallback(handoff, 'consent-launch', request) as NativeNetworkCaptureResult;
        if (this.appeared && this.handoffJSON === binding) { this.applyStatus(value); }
      } catch (error) {
        if (this.appeared && this.handoffJSON === binding) { this.message = '系统 VPN 启动失败，请在电脑核对原操作。'; }
      }
      if (this.appeared && this.handoffJSON === binding) { this.scheduleRefresh(); }
    }
    await this.refresh();
  }

  private scheduleRefresh(): void {
    if (this.refreshTimer >= 0) { clearTimeout(this.refreshTimer); }
    this.refreshTimer = setTimeout((): void => {
      this.refreshTimer = -1;
      if (this.appeared) { this.refresh(); }
    }, 800);
  }

  private applyStatus(status: NativeNetworkCaptureResult): void {
    this.state = status.state;
    this.apps = status.actualApps.map((app): string => app.appId).join('、');
    if (status.state === 'active' && status.appScopeApplied) {
      this.message = '正在捕获所选应用的网络';
    } else if (status.state === 'consent_required') {
      this.message = status.systemConsent?.state === 'failed' ? '系统 VPN 授权失败，请在电脑核对原操作。' :
        '等待系统 VPN 确认；请按系统提示操作';
    } else if (status.state === 'prepared' && status.permission === 'granted') {
      this.message = '已获授权，捕获由电脑端管理';
    } else if (status.state === 'prepared') {
      this.message = '请在电脑端申请系统 VPN 确认';
    } else if (status.state === 'starting') {
      this.message = '正在启动网络捕获';
    } else if (status.state === 'stopping') {
      this.message = '正在停止捕获';
    } else if (status.state === 'closed') {
      this.message = '捕获已停止';
    } else if (status.state === 'failed') {
      this.message = status.error ? '捕获失败：' + status.error : '捕获失败';
    } else {
      this.message = '捕获状态：' + status.state;
    }
  }

  private apply(snapshot: LocalCaptureState): void {
    this.applyStatus(snapshot.status);
    this.statistics = '已发送 ' + String(snapshot.packetsFromTun) + ' 个网络包，接收 ' + String(snapshot.packetsToTun) + ' 个网络包';
  }

  private async refresh(): Promise<void> {
    const handoff = this.handoff();
    if (!handoff) { return; }
    try {
      const request: NativeNetworkCaptureStatusRequest = { protocolVersion: '2.0.0', owner: handoff.request.owner };
      const snapshot = await captureCallback(handoff, 'ui-state', request) as LocalCaptureState;
      if (this.appeared && this.handoffJSON === JSON.stringify(handoff)) { this.apply(snapshot); }
    } catch (error) {
      if (this.appeared) { this.message = '捕获状态读取失败，请在电脑核对原操作。'; }
    }
  }

  private async stop(): Promise<void> {
    if (this.busy) { return; }
    const handoff = this.handoff();
    if (!handoff) { return; }
    this.busy = true;
    try {
      const request: CaptureUIStopRequest = { owner: handoff.request.owner, planHash: handoff.request.planHash,
        requestId: 'capture_ui_' + util.generateRandomUUID(true), timeoutMs: 0 };
      await captureCallback(handoff, 'ui-stop', request);
      await this.refresh();
    } catch (error) {
      if (this.appeared) { this.message = '停止捕获失败，请在电脑核对原操作。'; }
    } finally { this.busy = false; }
  }

  build() {
    Column({ space: 10 }) {
      Text('应用网络捕获').fontSize(22).width('100%');
      Text(this.message).fontSize(16).width('100%');
      if (this.apps) { Text('所选应用：' + this.apps).fontSize(14).width('100%'); }
      if (this.statistics) { Text(this.statistics).fontSize(14).width('100%'); }
      Row({ space: 8 }) {
        Button('停止捕获').enabled(!this.busy && this.state !== '' && this.state !== 'closed')
          .onClick(() => { this.stop(); });
      }.width('100%');
      Button('刷新捕获状态').enabled(!this.busy).onClick(() => { this.refresh(); });
    }.alignItems(HorizontalAlign.Start).width('100%');
  }
}
