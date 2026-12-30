import { Badge, Button, Dialog } from "../../ui";
import "./example-report.css";

// Lab run 20261211-205754-079480, Android simulator, forms / echo (step 9).
export function ExampleReport({
  onClose,
  onOpenCase,
}: {
  onClose: () => void;
  onOpenCase?: () => void;
}) {
  return (
    <Dialog
      open
      title="示例报告 · 只读预览"
      onClose={onClose}
      footer={
        <div className="example-report-footer">
          {onOpenCase && (
            <Button variant="ghost" onClick={onOpenCase}>查看示例用例</Button>
          )}
          <Button onClick={onClose}>返回 Lab</Button>
        </div>
      }
    >
      <div className="example-report">
        <a href="/lab-nickname.jpg" target="_blank" rel="noreferrer" aria-label="查看断言原图">
          <img src="/lab-nickname.jpg" alt="Lab 表单的昵称栏与下方回显都显示 Vilox" />
        </a>
        <section>
          <Badge tone="ok">断言通过</Badge>
          <h3>输入昵称并验证回显</h3>
          <p>来自 Lab 在 Android 模拟器的一次真实运行，自己的运行也会保存同样的步骤、截图与断言结果。点击截图查看原图。</p>
          <dl>
            <dt>期望</dt>
            <dd><code>Nickname: Vilox</code></dd>
            <dt>实际</dt>
            <dd><code>Nickname: Vilox</code></dd>
            <dt>断言耗时</dt>
            <dd>11 毫秒</dd>
          </dl>
        </section>
      </div>
    </Dialog>
  );
}
