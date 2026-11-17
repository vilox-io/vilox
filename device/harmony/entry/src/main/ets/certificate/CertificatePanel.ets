import fs, { WatchEvent } from '@ohos.file.fs';
import common from '@ohos.app.ability.common';
import { CertificateSetup, CertificateSetupError, CertificateSetupRecord, certificateActionPending, certificateInstallAwaitingTrust } from './CertificateSetup';

@Component
export struct CertificatePanel {
  @State record: CertificateSetupRecord | undefined = undefined;
  @State busy: boolean = false;
  @State localError: string = '';
  @StorageLink('viloxCertificateRevision') @Watch('recordChanged') revision: string = '';
  @StorageLink('viloxCertificateForeground') foreground: boolean = false;
  @StorageLink('viloxCertificateLocalError') lifecycleError: string = '';
  private files: string = '';
  private watcher?: fs.Watcher;
  private appeared: boolean = false;
  aboutToAppear(): void {
    this.appeared = true;
    this.files = (this.getUIContext().getHostContext() as common.UIAbilityContext).getApplicationContext().filesDir;
    // AppStorage is process-local. The ordinary Agent observes the shared
    // application directory, including atomic writes by the test process.
    try {
      this.watcher = fs.createWatcher(this.files, 0x80, (event: WatchEvent): void => {
        if (event.fileName.includes('vilox-certificate-') && event.fileName.endsWith('.json') && this.appeared) { this.load(); }
      });
      this.watcher.start();
    } catch (error) { this.localError = '证书记录观察未能建立，请返回前台或明确刷新核对。'; }
    this.load(false);
  }
  aboutToDisappear(): void { this.appeared = false; this.watcher?.stop(); this.watcher = undefined; }
  private recordChanged(): void { if (this.appeared) { this.load(); } }
  private load(clearError: boolean = true): void {
    try { this.record = new CertificateSetup(this.files).current(); if (clearError) { this.localError = ''; } }
    catch (error) { this.record = undefined; this.localError = '证书准备记录暂时无法读取，请在电脑核对原操作。'; }
  }
  private message(): string {
    if (this.lifecycleError) { return '这次系统证书查询未能确认或保存，旧观察不能代替当前状态。请刷新核对原操作。'; }
    if (!this.record) { return '电脑准备 HTTPS 检查时，会将本次公开证书送到这里。'; }
    const trust = this.record.trust;
    if (trust.state === 'enabled') { return '同一证书已在当前用户的系统证书库启用，无需重复导入。应用是否接受 HTTPS 由电脑继续检查。'; }
    if (trust.state === 'disabled') { return '同一证书已存在但未启用，请在系统证书管理中确认。'; }
    if (trust.state === 'absent') { return '当前用户证书库尚未找到这份证书。可安装当前证书并确认系统提示。'; }
    if (certificateInstallAwaitingTrust(this.record)) { return '系统安装流程已返回，但实际证书查询仍未确认。请刷新核对，不会重复发起安装。'; }
    if (trust.state === 'unsupported') { return '此系统暂不支持证书查询，尚未确认信任。可明确安装当前证书，由系统决定是否允许。'; }
    if (trust.state === 'permission_denied') { return '系统未允许证书查询，尚未确认信任。可明确安装当前证书，由系统决定是否允许。'; }
    if (trust.state === 'unknown') { return '实际证书查询尚未确认。可明确安装当前证书，或刷新核对；不会自动安装。'; }
    return '当前证书材料已核对。可明确安装，系统确认和应用 HTTPS 检查分别核对。';
  }
  private actionMessage(): string {
    if (!this.record || this.record.actions.length === 0) { return ''; }
    const action = this.record.actions[this.record.actions.length - 1];
    const name = action.kind === 'export' ? '保存证书' : '证书安装';
    if (action.state === 'dispatched') { return action.kind === 'export' ? '正在保存证书，请完成系统文件选择与保存。' : '正在打开系统证书页面，请完成系统提示。'; }
    if (action.state === 'saved') { return '公开证书文件已保存并核对，可继续安装当前证书。'; }
    if (action.state === 'opened') {
      return action.uri ? '系统安装流程已结束。证书是否启用以实际查询结果为准，应用 HTTPS 仍需检查。' :
        '已打开系统证书安装页，请选择保存的 Vilox Capture CA.crt。打开页面不代表安装或信任已确认。';
    }
    if (action.state === 'cancelled') { return name + '已取消，没有据此记录安装成功。'; }
    if (action.state === 'unsupported') { return name + '不受当前系统支持，尚未安装。'; }
    if (action.state === 'permission_denied') { return name + '权限不足，尚未确认安装。'; }
    if (action.state === 'blocked') { return '系统安全策略拒绝了操作，尚未确认安装。'; }
    if (action.kind === 'export') {
      const code = action.sdkCode === undefined ? '' : ' 系统错误码：' + action.sdkCode + '。';
      if (action.error === 'HARMONY_CERTIFICATE_EXPORT_FILE_DIALOG_UNCONFIRMED' || action.error === 'HARMONY_CERTIFICATE_EXPORT_URI_UNCONFIRMED') {
        return '证书文件选择结果未能确认，请核对原保存界面；不会自动重试。' + code;
      }
      if (action.error === 'HARMONY_CERTIFICATE_EXPORT_FILE_WRITE_UNCONFIRMED' || action.error === 'HARMONY_CERTIFICATE_EXPORT_SHORT_WRITE') {
        return '证书文件写入未能确认，请核对保存位置；不会自动重试。' + code;
      }
      if (action.error === 'HARMONY_CERTIFICATE_EXPORT_FILE_SYNC_UNCONFIRMED' || action.error === 'HARMONY_CERTIFICATE_EXPORT_FILE_CLOSE_UNCONFIRMED') {
        return '证书文件保存收尾未能确认，不会自动重试。' + code;
      }
      if (action.error === 'HARMONY_CERTIFICATE_EXPORT_READBACK_UNCONFIRMED') {
        return '证书文件已选择，但读回核对未能确认；不会打开安装页或自动重试。' + code;
      }
    }
    return '前次' + name + '的结果尚未确认，请核对原系统界面；不会自动重试。';
  }
  private canAct(kind: 'export' | 'manager'): boolean {
    return !this.busy && !this.lifecycleError && this.foreground && this.record !== undefined && !certificateActionPending(this.record) &&
      this.record.trust.state !== 'enabled' && (kind !== 'manager' || !certificateInstallAwaitingTrust(this.record));
  }
  private async refresh(): Promise<void> {
    const record = this.record;
    if (!record || this.busy) { return; }
    this.busy = true;
    try { await new CertificateSetup(this.files).query(record.request); AppStorage.setOrCreate('viloxCertificateLocalError', ''); }
    catch (error) { this.localError = '系统查询结果未能保存，请在电脑核对原操作。'; }
    finally { this.busy = false; if (this.appeared) { this.load(false); } }
  }
  private async operate(kind: 'export' | 'manager'): Promise<void> {
    const record = this.record;
    if (!record || !this.canAct(kind)) { return; }
    this.busy = true; this.localError = '';
    const context = this.getUIContext().getHostContext() as common.UIAbilityContext;
    const current = (): boolean => this.appeared && this.foreground && this.record?.request.operationId === record.request.operationId;
    try {
      const setup = new CertificateSetup(this.files);
      if (kind === 'export') { await setup.exportFile(context, record.request, current); }
      else { await setup.openManager(context, record.request, current); }
    } catch (error) {
      this.localError = error instanceof CertificateSetupError && (error as CertificateSetupError).reason === 'HARMONY_CERTIFICATE_ALREADY_ENABLED' ?
        '系统已查到同一证书启用，无需重复导入。' : '原操作的结果尚未确认，请在电脑核对；不会自动重试。';
    } finally { this.busy = false; if (this.appeared) { this.load(false); } }
  }
  build() {
    Column({ space: 10 }) {
      Text('HTTPS 证书准备').fontSize(22).width('100%');
      Text(this.message()).fontSize(16).width('100%');
      if (this.record) {
        Text('证书 SHA-256：' + this.record.request.caSha256).fontSize(12).width('100%');
        if (this.record.trust.observedAt) { Text('系统观察时间：' + this.record.trust.observedAt).fontSize(12).width('100%'); }
        Text('只使用当前公开证书，不包含私钥；系统确认和应用 HTTPS 检查分别记录。').fontSize(14).width('100%');
        Text(this.actionMessage()).fontSize(14).width('100%');
        Row({ space: 8 }) {
          Button('安装当前证书').enabled(this.canAct('manager')).onClick(() => { this.operate('manager'); });
          Button('保存证书文件').enabled(this.canAct('export')).onClick(() => { this.operate('export'); });
        }.width('100%');
        Button('刷新系统证书状态').enabled(!this.busy).onClick(() => { this.refresh(); });
      }
      if (this.localError) { Text(this.localError).fontColor('#A32121').fontSize(14).width('100%'); }
    }.alignItems(HorizontalAlign.Start).width('100%');
  }
}
