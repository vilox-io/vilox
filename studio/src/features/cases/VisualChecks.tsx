import { useState } from "react";
import { ImagePlus, RefreshCw, Upload } from "lucide-react";
import type {
  CaseEntry,
  CaseVisualCheck,
  Workspace,
} from "../../generated/protocol";
import { Badge, Button, Dialog, Skeleton } from "../../ui";
import { useEngineFile } from "../RunTrace";
import { platformLabel } from "../../device-display";
import {
  sourceLabel,
  workspaceExtensionState,
  type WorkspaceCaseSelectionEntry,
} from "./market-data";

const ALL_PLATFORMS = ["android", "ios", "harmony"];

function declaredPlatforms(platforms?: string[]) {
  return [...new Set((platforms ?? []).map(item => item.trim()).filter(Boolean))];
}

function checkAppliesToPlatforms(check: CaseVisualCheck, declared?: string[]) {
  const owned = declaredPlatforms(declared);
  const platforms = owned.length ? owned : ALL_PLATFORMS;
  return platforms.filter(platform => !check.platform || platform === check.platform);
}

// Platforms that will run the check but have neither a platform image nor a
// shared image in the owning package. Dynamic or reference-free checks never
// count as missing.
export function missingCheckPlatforms(check: CaseVisualCheck, declared?: string[]) {
  if (!check.reference || check.dynamic) return [] as string[];
  const available = new Set([...Object.keys(check.images ?? {}), ...(check.invalidOn ?? [])]);
  return checkAppliesToPlatforms(check, declared).filter(platform => !available.has(platform));
}

export function caseMissingPlatforms(item: Pick<CaseEntry, "visualChecks" | "platforms">) {
  const missing = new Set<string>();
  for (const check of item.visualChecks ?? []) {
    for (const platform of missingCheckPlatforms(check, item.platforms)) {
      missing.add(platform);
    }
  }
  return [...missing];
}

// A catalog-installed package keeps its install receipt, which blocks local
// reference authoring regardless of the enabled flag.
export function installedCaseEntry(
  workspace: Workspace | undefined,
  packageId?: string,
): WorkspaceCaseSelectionEntry | undefined {
  if (!workspace || !packageId) return undefined;
  return workspaceExtensionState(workspace).cases.find(
    item => item.entry.entryId === packageId,
  );
}

function checkBadges(check: CaseVisualCheck, declared?: string[]) {
  const missing = missingCheckPlatforms(check, declared);
  return (
    <span className="case-visual-check-badges">
      {check.reference
        ? <Badge tone="muted" title={check.reference}>参考 {check.reference}</Badge>
        : <Badge tone="muted">{check.grounding ? "视觉定位" : "语义检查"}</Badge>}
      {check.dynamic && <Badge tone="warn">动态未知</Badge>}
      {check.platform && <Badge tone="info">仅{platformLabel(check.platform)}</Badge>}
      {check.platformOnly && <Badge tone="muted">平台专属图</Badge>}
      {check.requireExisting && <Badge tone="muted">仅比对</Badge>}
      {check.invalidOn?.length ? <Badge tone="err">图片无效 {check.invalidOn.map(platformLabel).join(" / ")}</Badge> : null}
      {missing.length > 0 && (
        <Badge tone="err">缺 {missing.map(platformLabel).join(" / ")}</Badge>
      )}
    </span>
  );
}

function ReferenceImages({ workspace, images }: { workspace: string; images: Record<string, string> }) {
  const [path, setPath] = useState("");
  const file = useEngineFile(workspace, path, "blob");
  const paths = [...new Set(Object.values(images))];
  return (
    <>
      {paths.map(name => (
        <button key={name} type="button" className="case-link case-reference-link"
          title={name} onClick={() => setPath(name)}>
          查看参考图 · {ALL_PLATFORMS.filter(platform => images[platform] === name).map(platformLabel).join(" / ")}
        </button>
      ))}
      {path && (
        <Dialog open title="用例参考图" onClose={() => setPath("")}>
          <figure className="case-reference-preview">
            {file.loading && <Skeleton lines={5} />}
            {file.error && <p role="alert" className="case-error-text">{file.error}</p>}
            {file.url && <img src={file.url} alt={path} />}
            <figcaption>{path}</figcaption>
          </figure>
        </Dialog>
      )}
    </>
  );
}

export function VisualChecksPanel({
  summary,
  online,
  workspace,
  hasLatestRun,
  onLocate,
  onAuthor,
  onPublish,
  onOpenLatestRun,
}: {
  summary: CaseEntry;
  online: boolean;
  workspace?: Workspace;
  hasLatestRun: boolean;
  onLocate: (line: number) => void;
  onAuthor: () => void;
  onPublish: () => void;
  onOpenLatestRun: () => void;
}) {
  const checks = summary.visualChecks;
  if (!checks) {
    return summary.testId ? null : <p className="case-muted-line">用例收集完成后显示视觉检查。</p>;
  }
  if (!checks.length) {
    return <p className="case-muted-line">此测试没有视觉检查。</p>;
  }
  const installed = installedCaseEntry(workspace, summary.packageId);
  const declared = summary.platforms;
  const missingChecks = checks.filter(item => missingCheckPlatforms(item, declared).length > 0);
  const authorableChecks = missingChecks.filter(item => item.authorable);
  const referenced = checks.some(item => item.reference);
  const platformCount = new Set(missingChecks.filter(item => item.platformOnly).flatMap(item => missingCheckPlatforms(item, declared))).size;

  const authorReason = !online
    ? "引擎未连接"
    : installed
      ? "目录安装的包不能在本地建图"
      : authorableChecks.length
        ? undefined
        : missingChecks.length
          ? "缺图的检查不可创作"
          : "没有缺图的检查";

  return (
    <div className="case-visual-inventory">
      <p className="case-visual-checks-summary">
        {checks.length} 个检查点
        {missingChecks.length > 0 && ` · ${missingChecks.length} 个缺图`}
      </p>
      <ul className="case-visual-check-list">
        {checks.map((check, index) => (
          <li key={check.obligationId + ":" + index} className="case-visual-check">
            <span className="case-visual-check-head">
              <code title={check.obligationId}>{check.obligationId || (check.grounding ? "ui.ground" : "agent.check")}</code>
              {check.line ? (
                <button
                  type="button"
                  className="case-link"
                  onClick={() => onLocate(check.line!)}
                >
                  第 {check.line} 行
                </button>
              ) : null}
            </span>
            {checkBadges(check, declared)}
            {check.images && summary.workspaceId && (
              <ReferenceImages workspace={summary.workspaceId} images={check.images} />
            )}
          </li>
        ))}
      </ul>

      {summary.packageId ? (
        <p className="case-muted-line">
          所属包 <code>cases/{summary.packageId}/</code>
          {installed
            ? ` · ${installed.entry.displayName ?? summary.packageId}，目录安装${installed.entry.sourceId
              ? `（${sourceLabel(installed.entry.sourceId, workspace?.workspaceId ?? "")}）`
              : ""}，首次建图由作者完成`
            : summary.publishable
              ? " · 本地包，可发布"
              : " · 本地包"}
        </p>
      ) : (
        <p className="case-muted-line">独立用例文件，不在用例包中，不能挂参考图。</p>
      )}

      {missingChecks.length > 0 && platformCount > 1 && (
        <p className="case-muted-line">{platformCount} 个平台缺少专属参考图，请分别建图。</p>
      )}
      {installed && missingChecks.length > 0 && (
        <p className="case-muted-line">
          联系用例作者补图并发布，在「发现」里检查更新。
        </p>
      )}
      {referenced && hasLatestRun && (
        <p className="case-muted-line">
          在
          <button type="button" className="case-link" onClick={onOpenLatestRun}>最近运行</button>
          中展开视觉检查步骤，选择「更新参考图」写入本地包。
        </p>
      )}

      <div className="case-property-actions">
        {summary.packageId && (
          <Button
            size="sm"
            variant="secondary"
            icon={<ImagePlus size={15} strokeWidth={1.75} />}
            disabled={Boolean(authorReason)}
            disabledReason={authorReason}
            onClick={onAuthor}
          >
            建参考图
          </Button>
        )}
        {summary.packageId && summary.publishable && !installed && (
          <Button
            size="sm"
            variant="ghost"
            icon={<Upload size={15} strokeWidth={1.75} />}
            disabled={!online}
            disabledReason={!online ? "引擎未连接" : undefined}
            onClick={onPublish}
          >
            发布用例包
          </Button>
        )}
        {installed && referenced && hasLatestRun && (
          <Button
            size="sm"
            variant="ghost"
            icon={<RefreshCw size={15} strokeWidth={1.75} />}
            onClick={onOpenLatestRun}
          >
            从最近运行更新
          </Button>
        )}
      </div>
    </div>
  );
}
