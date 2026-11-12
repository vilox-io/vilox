import common from '@ohos.app.ability.common';
import util from '@ohos.util';
import { CaptureClient, CaptureConsentUIHandoff } from './CaptureClient';
import { CaptureJournal, CaptureRecord, sameOwner } from './Journal';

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
  private files: string = '';
  private automaticBinding: string = '';
  aboutToAppear(): void {
    this.appeared = true;
    this.files = (getContext(this) as common.UIAbilityContext).getApplicationContext().filesDir;
    this.observeHandoff();
  }
  aboutToDisappear(): void { this.appeared = false; }
  private handoffChanged(): void { if (this.appeared && this.files) { this.observeHandoff(); } }
  private async observeHandoff(): Promise<void> {
    const binding = this.handoffJSON;
    if (this.appeared && this.foreground && binding && this.automaticBinding !== binding) {
      try {
        const journal = new CaptureJournal(this.files);
        if (journal.exists()) {
          const record = journal.read();
          const handoff = this.bound(record);
          const client = this.client(record);
          if (handoff && client.consentUIReady(record, handoff)) {
            // Lifecycle admission replaces the extra Agent confirmation click.
            // The journal still owns the single durable claim; this local
            // marker prevents concurrent lifecycle notifications or retries.
            this.automaticBinding = binding;
            await client.consentFromUI(handoff, (): boolean => this.appeared && this.foreground && this.handoffJSON === binding);
          }
        }
      } catch (error) {
        if (this.appeared && this.handoffJSON === binding) {
          this.message = '系统 VPN 启动尚未确认，请在电脑端检查；不会自动重试';
        }
        console.error('VILOX_CAPTURE_CONSENT_UI_HANDOFF_UNCONFIRMED');
        return;
      }
    }
    await this.refresh();
  }
  private bound(record: CaptureRecord): CaptureConsentUIHandoff | undefined {
    if (!this.handoffJSON) { return undefined; }
    const handoff = JSON.parse(this.handoffJSON) as CaptureConsentUIHandoff;
    if (!sameOwner(record.request.owner, handoff.request.owner) || record.planHash !== handoff.request.planHash) {
      throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
    }
    return handoff;
  }
  private client(record: CaptureRecord): CaptureClient {
    return new CaptureClient({ deviceId: record.request.owner.deviceId, preparationId: record.request.owner.preparationId,
      allowedApps: record.request.appIds }, this.files);
  }
  private async refresh(): Promise<void> {
    const journal = new CaptureJournal(this.files);
    if (!journal.exists()) { return; }
    try {
      const record = journal.read();
      this.bound(record);
      const binding = this.handoffJSON;
      const snapshot = await this.client(record).localState(record.request.owner);
      if (!this.appeared || this.handoffJSON !== binding) { return; }
      const status = snapshot.status;
      this.state = status.state; this.apps = record.request.appIds.join('、');
      this.message = status.state === 'active' && status.appScopeApplied ? '正在捕获所选应用的网络' :
        status.state === 'consent_required' ? '等待系统 VPN 确认；请按系统提示操作' : status.state === 'prepared' && status.permission === 'granted' ? '已获授权，捕获由电脑端管理' : status.state === 'prepared' ? '请在电脑端申请系统 VPN 确认' :
        status.state === 'closed' ? '捕获已停止' : status.error ? '捕获状态未确认：' + status.error : '捕获状态：' + status.state;
      this.statistics = '已发送 ' + String(snapshot.packetsFromTun) + ' 个网络包，接收 ' + String(snapshot.packetsToTun) + ' 个网络包';
    } catch (error) { this.state = 'unresolved'; this.message = '捕获状态未确认，请在 Studio 检查'; }
  }
  private async stop(): Promise<void> {
    if (this.busy) { return; }
    this.busy = true;
    try {
      const record = new CaptureJournal(this.files).read();
      const client = this.client(record);
      this.bound(record);
      await client.mutation('stop', { protocolVersion: '2.0.0', owner: record.request.owner, planHash: record.planHash,
        requestId: 'capture_ui_' + util.generateRandomUUID(true), timeoutMs: 0 });
      await this.refresh();
    } catch (error) { this.message = '操作尚未确认，请在电脑端检查；不会自动重试'; }
    finally { this.busy = false; }
  }
  build() {
    Column({ space: 10 }) {
      Text('应用网络捕获').fontSize(22).width('100%');
      Text(this.message).fontSize(16).width('100%');
      if (this.apps) { Text('所选应用：' + this.apps).fontSize(14).width('100%'); }
      if (this.statistics) { Text(this.statistics).fontSize(14).width('100%'); }
      Row({ space: 8 }) {
        Button('停止捕获').enabled(!this.busy && this.state !== '' && this.state !== 'closed').onClick(() => { this.stop(); });
      }.width('100%');
      Button('刷新捕获状态').enabled(!this.busy).onClick(() => { this.refresh(); });
    }.alignItems(HorizontalAlign.Start).width('100%');
  }
}
