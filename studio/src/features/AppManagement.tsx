import { useEffect, useRef, useState } from "react";
import { AppWindow, RefreshCw, Trash2 } from "lucide-react";
import type { DeviceView } from "../studio-state";
import { uploadEngineFile } from "../engine-upload";
import {
  installApp,
  launchApp,
  listApps,
  stopApp,
  uninstallApp,
  type InstalledApp,
} from "./device/contracts";
import { Badge, Banner, Button, Dialog, EmptyState, Field, toast } from "../ui";

function errorText(error: unknown) {
  return error instanceof Error ? error.message : "App 操作失败。";
}

export function AppManagement({
  workspace,
  device,
  online,
}: {
  workspace: string;
  device: DeviceView;
  online: boolean;
}) {
  const [apps, setApps] = useState<InstalledApp[]>();
  const [appId, setAppId] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [uninstall, setUninstall] = useState<InstalledApp>();
  const fileInput = useRef<HTMLInputElement>(null);
  const loadRequest = useRef(0);

  useEffect(() => {
    setApps(undefined);
    setAppId("");
    setFile(null);
    setError("");
    setUninstall(undefined);
    loadRequest.current++;
  }, [device.deviceId, workspace]);

  async function refresh() {
    if (!online || busy) return;
    const request = ++loadRequest.current;
    setBusy(true);
    setError("");
    try {
      const next = await listApps(workspace, device.deviceId);
      if (request === loadRequest.current) setApps(next);
    } catch (reason) {
      if (request === loadRequest.current) setError(errorText(reason));
    } finally {
      if (request === loadRequest.current) setBusy(false);
    }
  }

  useEffect(() => {
    if (online) void refresh();
  }, [online, device.deviceId, workspace]);

  async function run(action: () => Promise<unknown>, success: string, reload = false) {
    if (!online || busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
      if (reload) {
        const next = await listApps(workspace, device.deviceId);
        setApps(next);
      }
      toast(success, "ok");
    } catch (reason) {
      setError(errorText(reason));
    } finally {
      setBusy(false);
    }
  }

  async function installSelected() {
    if (!file || !online || busy) return;
    setBusy(true);
    setError("");
    try {
      const path = await uploadEngineFile(workspace, file);
      await installApp(workspace, device.deviceId, path);
      setApps(await listApps(workspace, device.deviceId));
      setFile(null);
      toast("App 已安装", "ok");
    } catch (reason) {
      setError(errorText(reason));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="device-app-panel" aria-label="App 管理">
      <div className="device-panel-head">
        <div>
          <h3>App</h3>
          <p>{apps ? `${apps.length} 个已安装 App` : "读取设备上的 App"}</p>
        </div>
        <Button
          size="sm"
          variant="ghost"
          icon={<RefreshCw size={15} strokeWidth={1.75} />}
          disabled={!online || busy}
          onClick={() => void refresh()}
        >
          刷新
        </Button>
      </div>

      {!apps ? (
        <EmptyState
          icon={<AppWindow size={32} strokeWidth={1.75} />}
          title={busy ? "正在读取 App" : "尚未读取 App"}
          description="刷新后显示当前设备上的已安装 App。"
        />
      ) : apps.length ? (
        <ul className="device-app-list">
          {apps.map(app => (
            <li key={app.appId}>
              <button
                type="button"
                className={app.appId === appId ? "is-selected" : ""}
                onClick={() => setAppId(app.appId)}
              >
                <span>{app.name || app.appId}</span>
                <small>{app.version ? `${app.appId} · ${app.version}` : app.appId}</small>
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <EmptyState
          icon={<AppWindow size={32} strokeWidth={1.75} />}
          title="没有可列出的 App"
          description="确认设备已连接并解锁。"
        />
      )}

      <div className="device-app-form">
        <Field label="App ID" hint="选择上方 App 或直接填写包名。">
          <input
            className="devices-control"
            value={appId}
            onChange={event => setAppId(event.target.value)}
            placeholder="dev.example.app"
            disabled={!online || busy}
          />
        </Field>
        <div className="device-app-actions">
          <Button
            size="sm"
            disabled={!online || busy || !appId}
            onClick={() => void run(() => launchApp(workspace, device.deviceId, appId), "已发送启动请求")}
          >
            启动
          </Button>
          <Button
            size="sm"
            disabled={!online || busy || !appId}
            onClick={() => void run(() => stopApp(workspace, device.deviceId, appId), "已发送停止请求")}
          >
            停止
          </Button>
          <Button
            size="sm"
            variant="danger"
            icon={<Trash2 size={15} strokeWidth={1.75} />}
            disabled={!online || busy || !appId}
            onClick={() => setUninstall({ appId, name: apps?.find(app => app.appId === appId)?.name })}
          >
            卸载
          </Button>
        </div>
      </div>

      <div className="device-app-form">
        <input
          ref={fileInput}
          type="file"
          accept=".apk,.hap,.ipa,.zip"
          hidden
          onChange={event => {
            setFile(event.target.files?.[0] ?? null);
            event.target.value = "";
          }}
        />
        <Field label="安装包" hint="选择 APK、IPA 或 HAP，文件会先上传到 Engine。">
          <p className="device-panel-note">
            {file ? `${file.name} · ${(file.size / 1024 / 1024).toFixed(1)} MB` : "尚未选择安装包"}
          </p>
        </Field>
        <div className="device-app-actions">
          <Button
            size="sm"
            disabled={!online || busy}
            onClick={() => fileInput.current?.click()}
          >
            选择安装包
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={!online || busy || !file}
            onClick={() => void installSelected()}
          >
            {busy ? "上传并安装中..." : "上传并安装"}
          </Button>
        </div>
      </div>

      {busy && <p className="device-panel-note">正在处理...</p>}
      {error && <Banner tone="err">{error}</Banner>}
      {apps && <p className="device-panel-note"><Badge tone="muted">{device.platform}</Badge> 清单来自当前设备。</p>}

      <Dialog
        open={!!uninstall}
        onClose={() => setUninstall(undefined)}
        title="卸载 App"
        footer={
          <>
            <Button size="sm" onClick={() => setUninstall(undefined)}>取消</Button>
            <Button
              size="sm"
              variant="danger"
              disabled={busy || !uninstall}
              onClick={() => {
                const target = uninstall;
                setUninstall(undefined);
                if (target) void run(
                  () => uninstallApp(workspace, device.deviceId, target.appId),
                  "App 已卸载",
                  true,
                );
              }}
            >
              卸载并删除数据
            </Button>
          </>
        }
      >
        <p>将从 {device.name || device.deviceId} 卸载 <strong>{uninstall?.name || uninstall?.appId}</strong>,并删除本地数据。</p>
      </Dialog>
    </section>
  );
}
