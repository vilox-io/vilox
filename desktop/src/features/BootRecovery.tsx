import type { Device } from "../generated/protocol";
import type { Perform } from "../types";
import { call } from "../bridge";

export function BootRecovery({device, workspace, online, perform}: {
  device: Device; workspace: string; online: boolean; perform: Perform;
}) {
  const verified = device.capabilities["boot.identity"]?.status === "available";
  return (
    <div className="recovery-option">
      <b>2　核验重启后的设备</b>
      <p>先在手机上完成重启并解锁，再核对新启动世代和旧执行源的关闭证明。原未决操作不会重放。</p>
      {!verified ? (
        <p className="muted">此设备的启动身份验证能力尚未通过，当前不能使用这条恢复路径。</p>
      ) : (
        <form onSubmit={(event) => {
          event.preventDefault();
          const form = new FormData(event.currentTarget);
          const artifact = String(form.get("artifact") ?? "").trim();
          const testArtifact = String(form.get("testArtifact") ?? "").trim();
          const teamId = String(form.get("teamId") ?? "").trim();
          void perform(() => call("input.recoverBoot", workspace, {
            deviceId: device.deviceId,
            ...(artifact ? {artifact} : {}),
            ...(testArtifact ? {testArtifact} : {}),
            ...(teamId ? {teamId} : {}),
          }), "恢复核验已登记，原未决结果保留。");
        }}>
          <label>
            {device.platform === "ios" ? "已签名的 Runner 测试记录路径（.xctestrun）" : device.platform === "harmony" ? "已签名的主程序 HAP 路径" : "设备程序 APK 路径"}
            <input name="artifact" required />
          </label>
          {device.platform === "harmony" && <label>已签名的测试 HAP 路径<input name="testArtifact" required /></label>}
          {device.platform === "ios" && <>
            <p className="muted">连接地址由系统开发工具核对此设备后取得。</p>
            <label>Apple Team ID<input name="teamId" /></label>
          </>}
          <label><input type="checkbox" required /> 已手动重启并解锁这台设备</label>
          <button disabled={!online || !device.fenced || !device.holdId}>核验并恢复此设备</button>
        </form>
      )}
    </div>
  );
}
