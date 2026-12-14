import type { ReactNode } from "react";
import { Cable, RefreshCw, RotateCcw, ShieldCheck, Wifi } from "lucide-react";
import { Button } from "../../ui";
import type { PrepareAction, PrepareDiagnostic } from "./prepare-diagnostic";
import "./prepare-failure.css";

export function PrepareFailure({
  diagnostic,
  message,
  preparing,
  online,
  onRetry,
  onRefresh,
  onWireless,
  onSigning,
}: {
  diagnostic: PrepareDiagnostic;
  message: string;
  preparing: boolean;
  online: boolean;
  onRetry: () => void;
  onRefresh: () => void;
  onWireless: () => void;
  onSigning?: () => void;
}) {
  const action = {
    retry: {
      label: "重试准备",
      icon: <RotateCcw size={14} strokeWidth={1.75} />,
      run: onRetry,
    },
    refresh: {
      label: "刷新设备",
      icon: <RefreshCw size={14} strokeWidth={1.75} />,
      run: onRefresh,
    },
    wireless: {
      label: "无线连接",
      icon: <Wifi size={14} strokeWidth={1.75} />,
      run: onWireless,
    },
    "harmony-signing": {
      label: "导入鸿蒙签名",
      icon: <ShieldCheck size={14} strokeWidth={1.75} />,
      run: onSigning,
    },
  } satisfies Record<
    PrepareAction,
    { label: string; icon: ReactNode; run?: () => void }
  >;

  return (
    <section className="device-prepare-failure" role="alert">
      <div className="device-prepare-failure-head">
        <span className="device-prepare-failure-icon" aria-hidden="true">
          <Cable size={16} strokeWidth={1.75} />
        </span>
        <div>
          <strong>{diagnostic.stage}失败</strong>
          {diagnostic.code && <code>{diagnostic.code}</code>}
        </div>
      </div>
      <p>{diagnostic.summary}</p>
      {message && message !== diagnostic.summary && (
        <p className="device-prepare-failure-detail">{message}</p>
      )}
      <p className="device-prepare-failure-next">
        <strong>处理方式</strong>
        {diagnostic.next}
      </p>
      <div className="device-prepare-failure-actions">
        {diagnostic.actions.map((id) => {
          const item = action[id];
          if (!item.run) return null;
          return (
            <Button
              key={id}
              size="sm"
              variant={id === "retry" ? "primary" : "secondary"}
              icon={item.icon}
              disabled={!online || preparing}
              disabledReason={
                !online ? "引擎未连接" : preparing ? "正在准备设备" : undefined
              }
              onClick={item.run}
            >
              {item.label}
            </Button>
          );
        })}
      </div>
    </section>
  );
}
