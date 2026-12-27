import type { Ref } from "react";
import { ShieldCheck } from "lucide-react";
import type { RunPreflight } from "../generated/protocol";
import { caseFileName, deviceName, formatSize } from "../run-submission";
import { StatusDot } from "../ui";

export function PreflightReport({ preflight, deviceList, resultPanel }: {
  preflight: RunPreflight;
  deviceList: Parameters<typeof deviceName>[1];
  resultPanel?: Ref<HTMLDivElement>;
}) {
  return (
    <div ref={resultPanel} className="s4-preflight" role="region" aria-label="运行前检查结果" aria-live="polite">
      <div className="s4-preflight-head">
        <ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />
        <strong>运行前检查</strong>
        <span className="s4-preflight-cells">{preflight.cells} 个可执行格</span>
      </div>
      {preflight.checks.length === 0 ? (
        <p className="s4-preflight-ok">没有需要报告的问题。</p>
      ) : (
        <div className="s4-preflight-list">
          {preflight.checks.map((checkItem, index) => {
            const tone = ({ ok: "ok", warning: "warn", blocked: "err", unknown: "muted" } as const)[checkItem.level] ?? "muted";
            const context = [
              checkItem.deviceId ? deviceName(checkItem.deviceId, deviceList) : "",
              checkItem.caseId ? caseFileName(checkItem.caseId.split("#", 1)[0]) : "",
              checkItem.availableBytes !== undefined ? `可用 ${formatSize(checkItem.availableBytes)}` : "",
              checkItem.referenceBytes !== undefined ? `参考 ${formatSize(checkItem.referenceBytes)}` : "",
              checkItem.referenceRunId ? `参考 ${checkItem.referenceRunId}` : "",
            ].filter(Boolean).join(" · ");
            return (
              <div className="s4-preflight-row" key={index}>
                <StatusDot
                  tone={tone}
                  label={{ ok: "通过", warning: "注意", blocked: "阻塞", unknown: "未知" }[checkItem.level]}
                  title={checkItem.code}
                />
                <span className="s4-preflight-copy">
                  <span className="s4-preflight-message">{checkItem.message}</span>
                  {context && <small className="s4-preflight-context">{context}</small>}
                </span>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
