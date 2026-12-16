import { CircleX } from "lucide-react";
import { Button, Dialog } from "../../ui";
import type { MarketPackageView } from "./market";

export interface UninstallDialogState {
  pkg: MarketPackageView;
  busy: boolean;
  error: string;
}

export function PluginUninstallDialog({
  draft,
  onClose,
  onConfirm,
}: {
  draft: UninstallDialogState | null;
  onClose: () => void;
  onConfirm: () => void;
}) {
  if (!draft) return null;
  const plugin = draft.pkg.installedPlugin;
  if (!plugin) return null;
  const close = () => {
    if (!draft.busy) onClose();
  };

  return (
    <Dialog
      open
      onClose={close}
      title={`卸载本机插件 ${draft.pkg.name}`}
      footer={
        <>
          <Button variant="secondary" disabled={draft.busy} onClick={close}>
            取消
          </Button>
          <Button
            variant="danger"
            disabled={draft.busy}
            onClick={onConfirm}
          >
            {draft.busy
              ? "正在卸载…"
              : draft.error
                ? "重试本机卸载"
                : "确认本机卸载"}
          </Button>
        </>
      }
    >
      <div className="catalog-detail plugin-plan">
        <p className="catalog-detail-description">
          {draft.pkg.name}
          {plugin.id && plugin.id !== draft.pkg.name ? ` · ${plugin.id}` : ""}
        </p>
        <p className="catalog-muted">
          本机卸载会删除该插件在本机的全部已安装版本和包文件，并从本机插件列表移除。
          它与从工作区移除相互独立。
          若仍有工作区选择该插件，Engine 会阻断并显示占用原因。
        </p>
        {plugin.directory && (
          <p className="catalog-detail-path">
            <code>{plugin.directory}</code>
          </p>
        )}
        {draft.error && (
          <div className="catalog-problem" role="alert">
            <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
            <div className="plugin-problem-copy">
              <strong>无法卸载本机插件</strong>
              <span>{draft.error}</span>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  );
}
