import common from '@ohos.app.ability.common';
import { FenceFile } from '../native/FenceFile';
import { LocalRuntime } from '../native/LocalRuntime';

@Entry
@Component
struct Index {
  @State message: string = '在电脑准备测试';
  @State localDiagnostic: string = '';
  @State diagnostics: boolean = false;
  @State stopping: boolean = false;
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
  private async stop(): Promise<void> {
    this.stopping = true;
    try {
      await new FenceFile(this.files).localStop();
      this.message = '本机围栏已登记，后续输入已拦截；正在执行的操作仍需在电脑核对结果';
    } catch (error) { this.message = '本机围栏未确认，请在电脑停止并核对执行结果'; }
    finally { this.stopping = false; this.refreshDiagnostic(); }
  }
  build() {
    Scroll() {
      Column({ space: 20 }) {
        Text('Vilox Mobile').fontSize(30).fontWeight(FontWeight.Bold).width('100%');
        Text(this.message).fontSize(22).width('100%').accessibilityText(this.message);
        Text('连接 USB，或在电脑配置 Wi-Fi 调试后，在 Vilox Studio 中选择本机并准备测试。保持手机解锁。')
          .fontSize(16).width('100%');
        Text('设备权限和测试程序由 Studio 检查；此页面无需单独连接或授权。').fontSize(16).width('100%');
        Button(this.stopping ? '正在登记停止' : '停止本机运行').height(48).width('100%')
          .enabled(!this.stopping && this.files.length > 0).backgroundColor('#C42B2B')
          .onClick(() => { this.stop(); });
        Text('本机停止只写入持久化围栏，不会强行终止测试程序或把尚未确认的操作记为已完成。')
          .fontSize(12).fontColor('#4F5662').width('100%');
        Button('本机诊断').type(ButtonType.Normal).backgroundColor(Color.Transparent).fontColor('#176B83')
          .onClick(() => { this.diagnostics = !this.diagnostics; this.refreshDiagnostic(); });
        if (this.diagnostics) { Text(this.localDiagnostic).fontSize(14).width('100%'); }
      }.padding(24).width('100%');
    }.width('100%').height('100%').backgroundColor('#F6F7F9');
  }
}
