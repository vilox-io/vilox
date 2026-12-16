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
      title={`从当前工作区移除 ${draft.pkg.name}`}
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
              ? "正在移除…"
              : draft.error
                ? "重试移除"
                : "确认移除"}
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
          此操作仅从当前工作区解除插件选择，并移除该插件在本工作区的资源绑定，不影响其他工作区。
          磁盘上的插件制品会保留，Engine 不会删除共享包文件；制品仍可用时，已有运行可通过复现继续使用该插件。
          若当前工作区有已启用的用例依赖此插件，移除会被拒绝，需先更新该用例。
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
              <strong>无法从当前工作区移除插件</strong>
              <span>{draft.error}</span>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  );
}
