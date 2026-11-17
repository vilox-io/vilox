import common from '@ohos.app.ability.common';
import { LocalRuntime } from '../native/LocalRuntime';
import { CapturePanel } from '../networkcapture/CapturePanel';
import { CertificatePanel } from '../certificate/CertificatePanel';

@Entry
@Component
struct Index {
  @State message: string = '在电脑准备测试';
  @State localDiagnostic: string = '';
  @State diagnostics: boolean = false;
  private files: string = '';
  aboutToAppear(): void {
    const context = getContext(this) as common.UIAbilityContext;
    this.files = context.getApplicationContext().filesDir;
    this.refreshDiagnostic();
  }
  onPageShow(): void { this.refreshDiagnostic(); }
  private refreshDiagnostic(): void {
    if (this.files) { this.localDiagnostic = LocalRuntime.describe(this.files); }
  }
  build() {
    Scroll() {
      Column({ space: 20 }) {
        Text('Vilox Agent').fontSize(30).fontWeight(FontWeight.Bold).width('100%');
        Text(this.message).fontSize(22).width('100%').accessibilityText(this.message);
        Text('连接 USB，或在电脑配置 Wi-Fi 调试后，通过 Vilox Studio、CLI 或 MCP 准备测试。保持手机解锁。')
          .fontSize(16).width('100%');
        Text('电脑端负责检查执行器，网络捕获需按系统提示授权。').fontSize(16).width('100%');
        Text('测试执行由电脑管理；网络捕获也可在本机停止。').fontSize(14).fontColor('#4F5662').width('100%');
        CapturePanel();
        CertificatePanel();
        Button('本机诊断').type(ButtonType.Normal).backgroundColor(Color.Transparent).fontColor('#176B83')
          .onClick(() => { this.diagnostics = !this.diagnostics; this.refreshDiagnostic(); });
        if (this.diagnostics) { Text(this.localDiagnostic).fontSize(14).width('100%'); }
      }.padding(24).width('100%');
    }.width('100%').height('100%').backgroundColor('#F6F7F9');
  }
}
