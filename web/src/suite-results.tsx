import type {SuiteReport} from '@vilox/wright';
import {Details, Empty, Status, DateTime} from './studio/ui';
export interface SuiteResultView {
  id: string;
  startedAt: string;
  status: string;
  ownership?: string;
  error?: string;
  report?: SuiteReport;
  related?: {reports: {id: string; verdict: string}[]; pendingRecoveryIds: string[]};
}
export function SuiteResults({
  suites,
  onReport
}: {
  suites: SuiteResultView[];
  onReport: (id: string) => void;
}) {
  const download = (suite: SuiteResultView) => {
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(suite.report ?? suite, null, 2)], {type: 'application/json'})
    );
    const link = document.createElement('a');
    link.href = url;
    link.download = suite.id + '.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  };
  if (!suites.length)
    return <Empty title="暂无代码测试结果" description="运行后会保存每个目标、重试与聚合结果。" />;
  return (
    <div className="suite-results">
      {suites.map((suite) => (
        <section className="suite-result" key={suite.id}>
          <div className="result-title">
            <code>{suite.id}</code>
            <Status value={suite.status} />
            <span>
              <DateTime value={suite.startedAt} />
            </span>
          </div>
          {suite.status === 'running' && suite.ownership && suite.ownership !== 'active' && (
            <p className="warning">
              当前执行归属：
              {(
                {
                  unverified: '尚未核实',
                  other_host: '属于其他宿主',
                  live_or_unconfirmed: '原进程或执行状态待核实',
                  owner_exited: '原进程已退出'
                } as Record<string, string>
              )[suite.ownership] ?? suite.ownership}
            </p>
          )}
          {suite.status === 'interrupted' && (
            <p className="warning">运行所属进程已退出，已完成的结果仍保留。请检查资源恢复状态。</p>
          )}
          {suite.error && <p className="error">{suite.error}</p>}
          {!suite.report &&
            suite.related?.reports.map((report) => (
              <p key={report.id}>
                <Status value={report.verdict} />
                <button className="text-button" onClick={() => onReport(report.id)}>
                  查看 {report.id}
                </button>
              </p>
            ))}
          {suite.related?.pendingRecoveryIds.length ? (
            <p className="warning">仍需处理的资源：{suite.related.pendingRecoveryIds.join('、')}</p>
          ) : null}
          {suite.report && (
            <>
              <div className="stat-strip compact">
                <div>
                  <span>通过</span>
                  <strong>{suite.report.summary.passed}</strong>
                </div>
                <div>
                  <span>失败</span>
                  <strong>{suite.report.summary.failed}</strong>
                </div>
                <div>
                  <span>不确定</span>
                  <strong>{suite.report.summary.inconclusive}</strong>
                </div>
                <div>
                  <span>跳过</span>
                  <strong>{suite.report.summary.skipped}</strong>
                </div>
              </div>
              {suite.report.tests.map((result) => (
                <details className="case-card" key={result.id}>
                  <summary>{result.titlePath.join(' › ')}</summary>
                  {result.attempts.map((attempt, index) => (
                    <div className="suite-attempt" key={index}>
                      <div>
                        <strong>{attempt.target}</strong>
                        <span>
                          {attempt.platform} · {attempt.deviceId}
                        </span>
                      </div>
                      <Status value={attempt.verdict} />
                      <small>清理：{attempt.cleanup}</small>
                      <small>
                        {attempt.model.calls === 0
                          ? '未调用模型'
                          : `模型 ${attempt.model.calls ?? '未知'} 次 · ${({known: '完整计量', estimated: '估算', partial: '部分计量', unavailable: '用量未知'} as Record<string, string>)[attempt.model.usageStatus ?? 'unavailable']}`}
                      </small>
                      {attempt.reportId && (
                        <button className="secondary" onClick={() => onReport(attempt.reportId!)}>
                          查看证据
                        </button>
                      )}
                      {attempt.error && <p className="error">{attempt.error}</p>}
                    </div>
                  ))}
                </details>
              ))}
            </>
          )}
          <button className="secondary" onClick={() => download(suite)}>
            下载聚合结果
          </button>
          <Details title="完整聚合报告" value={suite.report ?? suite} />
        </section>
      ))}
    </div>
  );
}
