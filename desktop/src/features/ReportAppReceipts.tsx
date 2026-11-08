import type { Report } from "../cache";
import { json } from "../components/ui";
import type { Receipt, ReportAppInstallSource, ReportAppReceipt, ReportNativeAppInstallSource } from "../generated/protocol";

function Fact({ label, value }: { label: string; value: string | number | boolean | undefined }) {
  return <><dt>{label}</dt><dd><code>{value === undefined || value === "" ? "未记录" : String(value)}</code></dd></>;
}
function SourceFacts({ source }: { source: ReportAppInstallSource | ReportNativeAppInstallSource }) {
  return <dl className="flow-facts">
    <Fact label="原安装源包 SHA-256" value={source.artifactHash} />
    <Fact label="原安装源包大小（bytes）" value={source.artifactSize} />
    {source.sourceId !== undefined && <Fact label="原来源 ID" value={source.sourceId} />}
    {"operationId" in source ? <Fact label="原来源关联 operation ID" value={source.operationId} />
      : <Fact label="原来源关联 input ID" value={source.inputId} />}
    <Fact label="原来源 App ID" value={source.appId} />
    <Fact label="原来源设备 ID" value={source.deviceId} />
    <Fact label="原来源平台" value={source.platform} />
    <Fact label="原来源平台身份引用" value={source.platformIdentityRef} />
    <Fact label="原来源请求 SHA-256" value={source.requestHash} />
    {"originKind" in source && <>
      <Fact label="原生来源类型" value={source.originKind} />
      {source.originKind === "frozen_definition" && <>
        <Fact label="原安装 run ID" value={source.runId} />
        <Fact label="原固定 definition SHA-256" value={source.definitionHash} />
        <Fact label="原冻结包平台" value={source.frozenArtifact?.platform} />
        <Fact label="原冻结包适用设备类型" value={source.frozenArtifact?.runtimeKinds.join(", ")} />
        <Fact label="原冻结包文件类型" value={source.frozenArtifact?.extension} />
      </>}
    </>}
  </dl>;
}
function NativeReceiptFacts({ receipt }: { receipt: Receipt }) {
  return <dl className="flow-facts">
    <Fact label="原回执 input ID" value={receipt.inputId} />
    <Fact label="原回执 payload SHA-256" value={receipt.payloadHash} />
    <Fact label="原回执 outcome" value={receipt.outcome} />
    <Fact label="原回执 source" value={receipt.source} />
    <Fact label="原回执终态依据" value={receipt.terminalBasis} />
    <Fact label="原回执时间" value={receipt.at} />
    <Fact label="原回执 session" value={receipt.sessionId} />
    <Fact label="原回执 epoch" value={receipt.epoch} />
    <Fact label="原回执 sequence" value={receipt.seq} />
    <Fact label="原回执 partial" value={receipt.partial} />
    <Fact label="原回执 activeContact" value={receipt.activeContact} />
  </dl>;
}
function ManagementHistory({ record }: { record: ReportAppReceipt }) {
  const { operation, receipt, source } = record;
  return <>
    <h5>已有管理安装历史（management）</h5>
    {source ? <SourceFacts source={source} /> : <p>原管理安装 source 未记录，源包身份未知。</p>}
    {operation ? <dl className="flow-facts">
      <Fact label="原 operation ID" value={operation.operationId} />
      <Fact label="原 operation action" value={operation.action} />
      <Fact label="原 operation state" value={operation.state} />
      <Fact label="原 operation resolution" value={operation.resolution} />
      <Fact label="原 operation App ID" value={operation.appId} />
      <Fact label="原 operation 包 SHA-256" value={operation.artifactHash} />
      <Fact label="原 operation source ID" value={operation.sourceId} />
      <Fact label="原 operation receipt ID" value={operation.receiptId} />
      <Fact label="原 operation 工作区" value={operation.workspaceId} />
      <Fact label="原 operation principal / hold" value={`${operation.principalId} / ${operation.holdId}`} />
      <Fact label="原 operation 创建 / 更新" value={`${operation.createdAt} / ${operation.updatedAt}`} />
      <Fact label="原 operation 错误" value={operation.errorCode} />
    </dl> : <p>原管理安装 operation 未记录，其原状态与终态未知。</p>}
    {receipt ? <dl className="flow-facts">
      <Fact label="原执行 receipt ID" value={receipt.receiptId} />
      <Fact label="原执行 receipt operation ID" value={receipt.operationId} />
      <Fact label="原执行 receipt source ID" value={receipt.sourceId} />
      <Fact label="原执行 receipt outcome" value={receipt.outcome} />
      <Fact label="原执行 receipt proof" value={receipt.proof} />
      <Fact label="原执行 receipt 时间" value={receipt.at} />
      <Fact label="原执行 receipt 工作区 / 设备" value={`${receipt.workspaceId} / ${receipt.deviceId}`} />
      <Fact label="原执行 receipt principal / hold" value={`${receipt.principalId} / ${receipt.holdId}`} />
      <Fact label="原执行 receipt 错误" value={receipt.errorCode} />
    </dl> : <p>原管理安装 execution receipt 未记录，其历史执行回执未知。</p>}
  </>;
}
function NativeHistory({ record }: { record: ReportAppReceipt }) {
  const { nativeInput, nativeSource } = record;
  return <>
    <h5>已有原生安装历史（native）</h5>
    {nativeSource ? <>
      <SourceFacts source={nativeSource} />
      {nativeSource.originKind === "lifecycle_source" ? <h5>原关闭检查（inspection）保留的回执</h5>
        : nativeSource.originKind === "frozen_definition" ? <>
          <h5>与原冻结 definition 关联的安装输入回执</h5>
          <p>包来源取自原安装 run 固定的 definition；该安装链没有 LifecycleSource inspection。原回执与冻结包身份的关联不代表已读回设备整包字节。</p>
        </> : <p>原生安装来源类型未记录，不能推定有关闭检查或冻结 definition 关联。</p>}
      <NativeReceiptFacts receipt={nativeSource.receipt} />
    </> : <p>原 native 来源与安装回执未记录，源包身份未知。</p>}
    {nativeInput ? <>
      <dl className="flow-facts">
        <Fact label="原安装 input ID" value={nativeInput.inputId} />
        <Fact label="原安装 input operation" value={nativeInput.operation} />
        <Fact label="原安装 input studioState" value={nativeInput.studioState} />
        <Fact label="原安装 input settlement" value={nativeInput.settlement} />
        <Fact label="原安装 input partial" value={nativeInput.partial} />
        <Fact label="原安装 input certaintyMode" value={nativeInput.certaintyMode} />
        <Fact label="原安装 input payload SHA-256" value={nativeInput.payloadHash} />
        <Fact label="原安装 input device ID" value={nativeInput.deviceId} />
        <Fact label="原安装 input owner" value={nativeInput.ownerId} />
        <Fact label="原安装 input hold" value={nativeInput.holdId} />
        <Fact label="原安装 input 的历史 attempt ID" value={nativeInput.attemptId} />
        <Fact label="原安装 input session / epoch" value={`${nativeInput.sessionId} / ${nativeInput.epoch}`} />
        <Fact label="原安装 input sequence" value={nativeInput.sequence} />
        <Fact label="原安装 input 创建时间" value={nativeInput.createdAt} />
        <Fact label="原安装 input 结束时间" value={nativeInput.finishedAt} />
        <Fact label="原安装 input 错误" value={nativeInput.errorCode} />
      </dl>
      <details><summary>原安装 input 自身保留的回执</summary>{nativeInput.receipt ? <NativeReceiptFacts receipt={nativeInput.receipt} /> : <p>原 input 未附带回执。</p>}</details>
    </> : <p>原安装 native input 未记录，原输入身份及结算未知。</p>}
  </>;
}

export function ReportAppReceipts({ report, attemptId }: { report: Report; attemptId?: string }) {
  const attempts = report.attempts.filter(attempt => attempt.runId === report.run.runId && report.run.deviceIds.includes(attempt.deviceId) &&
    (!attemptId || attempt.attemptId === attemptId));
  const records = report.appReceipts ?? [];
  return <section aria-label={attemptId ? "此尝试开始时已有的 Engine 安装历史" : "报告各尝试开始时已有的 Engine 安装历史"}>
    <p className="muted">这些记录在尝试开始时冻结已有的 Engine 安装历史。冻结时间不是安装时间，也不代表重新读取了设备上的包；设备包字节与 App 版本仍未验证（devicePackageBytes: unverified）。缺项保持未记录，不使用当前设备或其他尝试补齐。</p>
    <p className="muted">安装回执或来源 SHA-256 不同不证明两个 App 功能不等价，也不说明运行差异的因果。</p>
    {!records.length && <p>原报告未记录开始阶段的 App 安装历史回执；设备包身份与版本未知。</p>}
    {!attempts.length && <p>{attemptId ? "原报告未提供可关联的本次尝试，不能展示其他尝试的安装历史作为替代。" : "原报告没有可关联到此运行与所选设备的尝试，开始阶段安装历史未知。"}</p>}
    {attempts.map(attempt => {
      const receipts = records.filter(record => record.attemptId === attempt.attemptId && record.deviceId === attempt.deviceId);
      return <section key={attempt.attemptId}>
        <h4>原尝试 <code>{attempt.attemptId}</code> · 原设备 <code>{attempt.deviceId}</code></h4>
        {!receipts.length && <p>该尝试开始时的已有安装历史未记录，包身份及来源未知。</p>}
        {receipts.map((record, index) => <article key={`${record.attemptId}:${index}`}>
          <p>{record.status === "recorded" ? "已记录 Engine 安装历史" : "未取得可用的 Engine 安装历史"} · 目标 App <code>{record.targetAppId || "未记录"}</code> · {record.platform}</p>
          <dl className="flow-facts">
            <Fact label="所属封存报告 run ID" value={report.run.runId} />
            <Fact label="原关联 attempt ID" value={record.attemptId} />
            <Fact label="原记录阶段" value={record.phase} />
            <Fact label="原事实冻结时间" value={record.capturedAt} />
            <Fact label="设备包字节核验" value={record.devicePackageBytes} />
          </dl>
          <p>原记录原因：{record.reason || "未记录"}</p>
          {record.status === "recorded" && (record.sourceKind === "management" ? <ManagementHistory record={record} />
            : record.sourceKind === "native" ? <NativeHistory record={record} /> : <p>原安装历史来源分支未记录，不能推断来源或当前包状态。</p>)}
          <details><summary>此尝试封存的原 App 安装历史 JSON</summary><pre>{json(record)}</pre></details>
        </article>)}
      </section>;
    })}
    {!attemptId && report.run.deviceIds.filter(deviceId => !attempts.some(attempt => attempt.deviceId === deviceId)).map(deviceId =>
      <p key={deviceId}>原设备 <code>{deviceId}</code> 没有可关联的尝试记录，开始阶段安装历史未记录。</p>)}
  </section>;
}
