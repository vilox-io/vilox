import type { Report } from "../cache";
import { json } from "../components/ui";
import type { Receipt, ReportAppInstallSource, ReportAppReceipt, ReportNativeAppInstallSource } from "../generated/protocol";

function Fact({ label, value }: { label: string; value: string | number | boolean | undefined }) {
  return <><dt>{label}</dt><dd><code>{value === undefined || value === "" ? "未记录" : String(value)}</code></dd></>;
}
function SourceFacts({ source }: { source: ReportAppInstallSource | ReportNativeAppInstallSource }) {
  return <dl className="run-facts-list">
    <Fact label="源包 SHA-256" value={source.artifactHash} />
    <Fact label="源包大小" value={source.artifactSize} />
    {source.sourceId !== undefined && <Fact label="来源" value={source.sourceId} />}
    {"operationId" in source ? <Fact label="操作" value={source.operationId} />
      : <Fact label="输入" value={source.inputId} />}
    <Fact label="App" value={source.appId} />
    <Fact label="设备" value={source.deviceId} />
    <Fact label="平台" value={source.platform} />
    <Fact label="平台身份" value={source.platformIdentityRef} />
    <Fact label="请求 SHA-256" value={source.requestHash} />
    {"originKind" in source && <>
      <Fact label="来源类型" value={source.originKind} />
      {source.originKind === "frozen_definition" && <>
        <Fact label="安装运行" value={source.runId} />
        <Fact label="版本" value={source.definitionHash} />
        <Fact label="包平台" value={source.frozenArtifact?.platform} />
        <Fact label="包设备类型" value={source.frozenArtifact?.runtimeKinds.join(", ")} />
        <Fact label="包文件类型" value={source.frozenArtifact?.extension} />
      </>}
    </>}
  </dl>;
}
function NativeRecordFacts({ receipt }: { receipt: Receipt }) {
  return <dl className="run-facts-list">
    <Fact label="输入" value={receipt.inputId} />
    <Fact label="payload SHA-256" value={receipt.payloadHash} />
    <Fact label="结果" value={receipt.outcome} />
    <Fact label="来源" value={receipt.source} />
    <Fact label="终态依据" value={receipt.terminalBasis} />
    <Fact label="时间" value={receipt.at} />
    <Fact label="会话" value={receipt.sessionId} />
    <Fact label="epoch" value={receipt.epoch} />
    <Fact label="序号" value={receipt.seq} />
    <Fact label="部分完成" value={receipt.partial} />
    <Fact label="activeContact" value={receipt.activeContact} />
  </dl>;
}
function ManagementHistory({ record }: { record: ReportAppReceipt }) {
  const { operation, receipt, source } = record;
  return <>
    <h5>管理安装</h5>
    {source ? <SourceFacts source={source} /> : <p className="run-muted">没有管理安装来源。</p>}
    {operation ? <dl className="run-facts-list">
      <Fact label="操作" value={operation.operationId} />
      <Fact label="动作" value={operation.action} />
      <Fact label="状态" value={operation.state} />
      <Fact label="结果" value={operation.resolution} />
      <Fact label="App" value={operation.appId} />
      <Fact label="包 SHA-256" value={operation.artifactHash} />
      <Fact label="来源" value={operation.sourceId} />
      <Fact label="记录" value={operation.receiptId} />
      <Fact label="工作区" value={operation.workspaceId} />
      <Fact label="principal / hold" value={`${operation.principalId} / ${operation.holdId}`} />
      <Fact label="创建 / 更新" value={`${operation.createdAt} / ${operation.updatedAt}`} />
      <Fact label="错误" value={operation.errorCode} />
    </dl> : <p className="run-muted">没有管理安装操作。</p>}
    {receipt ? <dl className="run-facts-list">
      <Fact label="执行记录" value={receipt.receiptId} />
      <Fact label="操作" value={receipt.operationId} />
      <Fact label="来源" value={receipt.sourceId} />
      <Fact label="结果" value={receipt.outcome} />
      <Fact label="依据" value={receipt.proof} />
      <Fact label="时间" value={receipt.at} />
      <Fact label="工作区 / 设备" value={`${receipt.workspaceId} / ${receipt.deviceId}`} />
      <Fact label="principal / hold" value={`${receipt.principalId} / ${receipt.holdId}`} />
      <Fact label="错误" value={receipt.errorCode} />
    </dl> : <p className="run-muted">没有管理安装执行记录。</p>}
  </>;
}
function NativeHistory({ record }: { record: ReportAppReceipt }) {
  const { nativeInput, nativeSource } = record;
  return <>
    <h5>原生安装</h5>
    {nativeSource ? <>
      <SourceFacts source={nativeSource} />
      <NativeRecordFacts receipt={nativeSource.receipt} />
    </> : <p className="run-muted">没有原生安装来源。</p>}
    {nativeInput ? <>
      <dl className="run-facts-list">
        <Fact label="输入" value={nativeInput.inputId} />
        <Fact label="操作" value={nativeInput.operation} />
        <Fact label="状态" value={nativeInput.studioState} />
        <Fact label="结算" value={nativeInput.settlement} />
        <Fact label="部分完成" value={nativeInput.partial} />
        <Fact label="确定方式" value={nativeInput.certaintyMode} />
        <Fact label="payload SHA-256" value={nativeInput.payloadHash} />
        <Fact label="设备" value={nativeInput.deviceId} />
        <Fact label="owner" value={nativeInput.ownerId} />
        <Fact label="hold" value={nativeInput.holdId} />
        <Fact label="尝试" value={nativeInput.attemptId} />
        <Fact label="会话 / epoch" value={`${nativeInput.sessionId} / ${nativeInput.epoch}`} />
        <Fact label="序号" value={nativeInput.sequence} />
        <Fact label="创建" value={nativeInput.createdAt} />
        <Fact label="结束" value={nativeInput.finishedAt} />
        <Fact label="错误" value={nativeInput.errorCode} />
      </dl>
      {nativeInput.receipt && <details><summary>输入记录</summary><NativeRecordFacts receipt={nativeInput.receipt} /></details>}
    </> : <p className="run-muted">没有原生安装输入。</p>}
  </>;
}

export function ReportAppReceipts({ report, attemptId }: { report: Report; attemptId?: string }) {
  const attempts = report.attempts.filter(attempt => attempt.runId === report.run.runId && report.run.deviceIds.includes(attempt.deviceId) &&
    (!attemptId || attempt.attemptId === attemptId));
  const records = report.appReceipts ?? [];
  return <section className="run-app-records" aria-label={attemptId ? "本次尝试的 App 安装记录" : "报告 App 安装记录"}>
    <p className="run-muted">这些是尝试开始前保存的安装记录，不代表重新读取了设备上的包。</p>
    {!records.length && <p className="run-empty-line">没有 App 安装记录。</p>}
    {!attempts.length && <p className="run-muted">{attemptId ? "没有可关联的尝试。" : "没有可关联的尝试。"}</p>}
    {attempts.map(attempt => {
      const receipts = records.filter(record => record.attemptId === attempt.attemptId && record.deviceId === attempt.deviceId);
      return <section key={attempt.attemptId}>
        <div className="run-record-head">
          <strong>第 {attempt.index + 1} 次尝试</strong>
          <small>{attempt.deviceId}</small>
        </div>
        {!receipts.length && <p className="run-muted">开始时没有安装记录。</p>}
        {receipts.map((record, index) => <details className="run-record" key={`${record.attemptId}:${index}`}>
          <summary>
            <span>{record.status === "recorded" ? `已记录${record.platform ? " · " + record.platform : ""}` : "未取得安装记录"}</span>
            <small>{record.capturedAt}</small>
          </summary>
          <dl className="run-facts-list">
            <Fact label="App" value={record.targetAppId || undefined} />
            <Fact label="阶段" value={record.phase} />
            <Fact label="设备包" value={record.devicePackageBytes} />
            <Fact label="原因" value={record.reason || undefined} />
          </dl>
          {record.status === "recorded" && (record.sourceKind === "management" ? <ManagementHistory record={record} />
            : record.sourceKind === "native" ? <NativeHistory record={record} /> : <p className="run-muted">来源类型未记录。</p>)}
          <details><summary>原始记录</summary><pre>{json(record)}</pre></details>
        </details>)}
      </section>;
    })}
    {!attemptId && report.run.deviceIds.filter(deviceId => !attempts.some(attempt => attempt.deviceId === deviceId)).map(deviceId =>
      <p className="run-muted" key={deviceId}>设备 <code>{deviceId}</code> 没有尝试记录。</p>)}
  </section>;
}
