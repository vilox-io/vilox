import { Image as ImageIcon, RefreshCw } from "lucide-react";
import { Badge, Button, Field, Skeleton } from "../../ui";
import { useEngineFile } from "../RunTrace";
import type { BaselineCandidate } from "./api";
import { baselineCandidateId, baselineDiffText, baselinePublishTargetError, baselineSourcePreviewPath, baselineStatusView } from "./baseline-review";
import type { BaselineReview } from "./useBaselineReview";

function BaselinePreview({ workspace, path, caption }: { workspace: string; path: string; caption: string }) {
  const file = useEngineFile(workspace, path, "blob");
  if (!path) return <p className="case-muted-line">当前步骤没有可预览的运行截图。</p>;
  if (file.loading) return <Skeleton lines={4} />;
  if (file.error) return <p className="case-error-text" role="alert">{file.error}</p>;
  if (!file.url) return <Skeleton lines={4} />;
  return (
    <figure className="baseline-shot">
      <img src={file.url} alt={caption} />
      <figcaption className="case-muted-line">{caption}</figcaption>
    </figure>
  );
}

function CandidateThumb({ workspace, candidate }: { workspace: string; candidate: BaselineCandidate }) {
  const file = useEngineFile(workspace, baselineSourcePreviewPath(candidate), "blob");
  return (
    <span className="baseline-thumb" aria-hidden="true">
      {file.url ? <img src={file.url} alt="" /> : <ImageIcon size={16} strokeWidth={1.75} />}
    </span>
  );
}

export function BaselineReviewBody({ review }: { review: BaselineReview }) {
  const selected = review.selected;
  const selectedStatus = baselineStatusView(selected?.status);
  const targetError = selected ? baselinePublishTargetError(review.publishTarget, selected.baselineRef) : "";
  const captureDisabled = !review.online || !review.runId || !review.cellId || Boolean(review.busy);
  const captureReason = !review.online
    ? "引擎未连接"
    : !review.runId
      ? "这个用例还没有运行记录"
      : !review.cellId
        ? "这次运行没有可截图的结果"
        : undefined;
  return (
    <div className="baseline-review">
      <div className="baseline-summary">
        <p className="case-muted-line">用例 <code>{review.path}</code></p>
        <p className="case-muted-line">运行 {review.runId || "无"} · 步骤 {review.step || "—"} · 设备 {review.deviceText}</p>
        <p className="case-muted-line">{review.selected ? `候选档位 ${review.profileText}` : review.profileText}</p>
        <p className="case-muted-line">候选截图仅保存到暂存区，审核发布后才会参与回归比对。</p>
      </div>
      <BaselinePreview workspace={review.workspace} path={review.previewPath} caption={review.previewCaption} />
      {review.cropNote && <p className="case-muted-line">组件候选发布的是裁切区域，这里预览运行步骤的完整截图。</p>}
      {review.error && <p className="case-error-text" role="alert">{review.error}</p>}

      <section className="baseline-section">
        <h3>采集候选</h3>
        {review.loading && <Skeleton lines={3} />}
        {!review.runId && <p className="case-muted-line">这个用例还没有运行记录，只能审核已有候选。</p>}
        {review.runId && !review.loading && (
          <>
            <Field label="结果格">
              <select value={review.cellId} onChange={event => review.chooseCell(event.target.value)}>
                {review.cells.length
                  ? review.cells.map(cell => <option key={cell.id} value={cell.id}>{cell.label}</option>)
                  : <option value="">这次运行没有结果格</option>}
              </select>
            </Field>
            <Field label="步骤" hint="失败步骤或任意已截图的步骤序号">
              <input type="number" min={1} value={review.step} onChange={event => review.setStep(event.target.value)} />
            </Field>
            <Field label="基线标识" hint="留空由引擎按步骤生成。components/ 开头是组件基线，否则作为基线标识。">
              <input value={review.baselineKey} onChange={event => review.setBaselineKey(event.target.value)} placeholder="可留空" />
            </Field>
            <div className="baseline-selector">
              <Field label="组件 selector">
                <select value={review.selectorKind} onChange={event => review.setSelectorKind(event.target.value)}>
                  <option value="">不指定</option>
                  <option value="id">id</option>
                  <option value="text">text</option>
                  <option value="role">role</option>
                </select>
              </Field>
              <Field label="值">
                <input
                  value={review.selectorValue}
                  disabled={!review.selectorKind}
                  onChange={event => review.setSelectorValue(event.target.value)}
                />
              </Field>
            </div>
            <div className="baseline-actions">
              <Button
                variant="secondary"
                icon={<ImageIcon size={16} strokeWidth={1.75} />}
                disabled={captureDisabled}
                disabledReason={captureReason}
                onClick={review.capture}
              >{review.busy === "capture" ? "采集中…" : "采集候选截图"}</Button>
            </div>
          </>
        )}
      </section>

      <section className="baseline-section">
        <div className="baseline-section-head">
          <h3>候选</h3>
          <Button size="sm" variant="ghost" icon={<RefreshCw size={15} strokeWidth={1.75} />} disabled={!review.online || Boolean(review.busy)} onClick={review.refresh}>刷新</Button>
        </div>
        {review.listing && <Skeleton lines={3} />}
        {!review.listing && review.candidates.length === 0 && <p className="case-muted-line">还没有候选。</p>}
        <div className="baseline-list" role="listbox" aria-label="基线候选">
          {review.candidates.map(candidate => {
            const id = baselineCandidateId(candidate);
            const status = baselineStatusView(candidate.status);
            const selectedRow = id !== "" && id === baselineCandidateId(selected);
            return (
              <button
                key={id || `${candidate.baselineRef ?? "candidate"}-${candidate.source?.step ?? 0}-${candidate.profileKey ?? ""}`}
                type="button"
                role="option"
                aria-selected={selectedRow}
                className={"ui-list-row baseline-candidate" + (selectedRow ? " is-selected" : "")}
                onClick={() => review.selectCandidate(id)}
              >
                <CandidateThumb workspace={review.workspace} candidate={candidate} />
                <span className="baseline-meta">
                  <span className="baseline-meta-title">
                    <Badge tone={status.tone}>{status.label}</Badge>
                    <code>{candidate.profileKey || "无档位"}</code>
                  </span>
                  <span>步骤 {candidate.source?.step ?? "—"} · {candidate.source?.deviceId || "未知设备"}</span>
                  <span>{baselineDiffText(candidate.diff)}</span>
                  <code>{candidate.baselineRef || candidate.baselineDir || "默认位置"}</code>
                </span>
              </button>
            );
          })}
        </div>
      </section>

      {selected && (
        <section className="baseline-section">
          <h3>发布</h3>
          <p className="case-muted-line">发布写入正式基线，候选记录会保留。</p>
          <Field label="目标基线位置" hint={selected.baselineRef ? `留空使用 ${selected.baselineRef}` : "留空使用候选默认位置"} error={targetError || undefined}>
            <input
              value={review.publishTarget}
              placeholder={selected.baselineRef || ""}
              onChange={event => review.setPublishTarget(event.target.value)}
            />
          </Field>
          <label className="baseline-check">
            <input type="checkbox" checked={review.replace} onChange={event => review.setReplace(event.target.checked)} />
            <span>允许替换同档已有基线</span>
          </label>
          <Field label="拒绝理由">
            <input value={review.reason} onChange={event => review.setReason(event.target.value)} />
          </Field>
          <div className="baseline-actions">
            <Button
              variant="primary"
              disabled={!review.online || Boolean(review.busy) || selected.status === "rejected" || Boolean(targetError)}
              disabledReason={!review.online ? "引擎未连接" : selected.status === "rejected" ? "已拒绝的候选不能发布" : undefined}
              onClick={review.approve}
            >{review.busy === "approve" ? "发布中…" : "审核并发布基线"}</Button>
            <Button
              variant="secondary"
              disabled={!review.online || Boolean(review.busy)}
              disabledReason={!review.online ? "引擎未连接" : undefined}
              onClick={review.reject}
            >{review.busy === "reject" ? "拒绝中…" : "拒绝"}</Button>
          </div>
          {selected.status && <p className="case-muted-line">当前状态：{selectedStatus.label}</p>}
        </section>
      )}
    </div>
  );
}
