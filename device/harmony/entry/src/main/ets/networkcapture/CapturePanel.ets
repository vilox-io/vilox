import common from '@ohos.app.ability.common';
import util from '@ohos.util';
import { CaptureClient } from './CaptureClient';
import { CaptureJournal, CaptureRecord } from './Journal';

@Component
export struct CapturePanel {
  @State state: string = '';
  @State apps: string = '';
  @State statistics: string = '';
  @State message: string = '请在 Studio 准备网络捕获';
  @State busy: boolean = false;
  @State consenting: boolean = false;
  @State permission: string = 'unknown';
  private files: string = '';
  aboutToAppear(): void {
    this.files = (getContext(this) as common.UIAbilityContext).getApplicationContext().filesDir;
    this.refresh();
  }
  private client(record: CaptureRecord): CaptureClient {
    return new CaptureClient({ deviceId: record.request.owner.deviceId, preparationId: record.request.owner.preparationId,
      allowedApps: record.request.appIds }, this.files);
  }
  private async refresh(): Promise<void> {
    const journal = new CaptureJournal(this.files);
    if (!journal.exists()) { return; }
    const record = journal.read();
    try {
      const snapshot = await this.client(record).localState(record.request.owner);
      const status = snapshot.status;
      this.state = status.state; this.permission = status.permission; this.apps = record.request.appIds.join('、');
      this.message = status.state === 'active' && status.appScopeApplied ? '正在捕获所选应用的网络' :
        status.state === 'consent_required' ? '等待系统 VPN 启动确认' : status.state === 'prepared' && status.permission === 'granted' ? '已获授权，可以开始捕获' : status.state === 'prepared' ? '请启动 VPN，系统会决定是否需要授权' :
        status.state === 'closed' ? '捕获已停止' : status.error ? '捕获状态未确认：' + status.error : '捕获状态：' + status.state;
      this.statistics = '已发送 ' + String(snapshot.packetsFromTun) + ' 个网络包，接收 ' + String(snapshot.packetsToTun) + ' 个网络包';
    } catch (error) { this.state = 'unresolved'; this.message = '捕获状态未确认，请在 Studio 检查'; }
  }
  private async perform(kind: string): Promise<void> {
    if (this.busy || kind === 'consent' && this.consenting) { return; }
    if (kind === 'consent') { this.consenting = true; } else { this.busy = true; }
    try {
      const record = new CaptureJournal(this.files).read();
      const client = this.client(record);
      const requestId = 'capture_ui_' + util.generateRandomUUID(true);
      if (kind === 'consent') {
        this.state = 'consent_required'; this.message = '等待系统 VPN 启动确认';
        await client.consent({ protocolVersion: '2.0.0', owner: record.request.owner, planHash: record.planHash, requestId: requestId });
      } else if (kind === 'start') {
        await client.mutation('start', { protocolVersion: '2.0.0', owner: record.request.owner, planHash: record.planHash, requestId: requestId });
      } else {
        await client.mutation('stop', { protocolVersion: '2.0.0', owner: record.request.owner, planHash: record.planHash,
          requestId: requestId, timeoutMs: 0 });
      }
      await this.refresh();
    } catch (error) { this.message = '操作尚未确认，请在 Studio 检查；不会自动重试'; }
    finally { if (kind === 'consent') { this.consenting = false; } else { this.busy = false; } }
  }
  build() {
    Column({ space: 10 }) {
      Text('应用网络捕获').fontSize(22).width('100%');
      Text(this.message).fontSize(16).width('100%');
      if (this.apps) { Text('所选应用：' + this.apps).fontSize(14).width('100%'); }
      if (this.statistics) { Text(this.statistics).fontSize(14).width('100%'); }
      Row({ space: 8 }) {
        Button('启动 VPN').enabled(!this.busy && !this.consenting && this.state === 'prepared' && this.permission === 'unknown').onClick(() => { this.perform('consent'); });
        Button('开始捕获').enabled(!this.busy && this.state === 'prepared' && this.permission === 'granted').onClick(() => { this.perform('start'); });
        Button('停止捕获').enabled(!this.busy && this.state !== '' && this.state !== 'closed').onClick(() => { this.perform('stop'); });
      }.width('100%');
      Button('刷新捕获状态').enabled(!this.busy).onClick(() => { this.refresh(); });
    }.alignItems(HorizontalAlign.Start).width('100%');
  }
}
