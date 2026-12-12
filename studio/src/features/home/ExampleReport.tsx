import { Badge, Button, Dialog } from "../../ui";
import "./example-report.css";

// Lab run 20261211-205754-079480, Android simulator, forms / echo (step 9).
export function ExampleReport({ onClose }: { onClose: () => void }) {
  return (
    <Dialog
      open
      title="示例报告 · 只读预览"
      onClose={onClose}
      footer={<Button onClick={onClose}>返回 Lab</Button>}
    >
      <div className="example-report">
        <a href="/lab-nickname.jpg" target="_blank" rel="noreferrer" aria-label="查看断言原图">
          <img src="/lab-nickname.jpg" alt="Lab 表单的昵称栏与下方回显都显示 Vilox" />
        </a>
        <section>
          <Badge tone="ok">断言通过</Badge>
          <h3>输入昵称并验证回显</h3>
          <p>来自 Lab 在 Android 模拟器上的一次运行。点击截图可查看原图。</p>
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
