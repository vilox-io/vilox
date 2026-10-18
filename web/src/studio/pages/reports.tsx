import {useEffect, useState} from 'react';
import {call} from '../../api';
import {ReportTrace} from '../../report-trace';
import {SuiteResults, type SuiteResultView} from '../../suite-results';
import {useWorkspace} from '../workspace';
import {useHistory} from '../history';
import {Panel, Empty, HistoryBrowser} from '../ui';
export function ReportsPage() {
  const {route, run, busy} = useWorkspace();
  const history = useHistory('reports'),
    suiteHistory = useHistory('suites');
  const [selected, setSelected] = useState(route.recordId ?? ''),
    [directory, setDirectory] = useState(''),
    [suite, setSuite] = useState<SuiteResultView>(),
    [mode, setMode] = useState<'reports' | 'suites'>('reports');
  useEffect(() => {
    if (route.recordId) {
      setSelected(route.recordId);
      setMode('reports');
    }
  }, [route.recordId]);
  const exportReport = () => run('导出证据包', () => call('report.export', {id: selected, directory}));
  return (
    <div className="workflow-page reports-page">
      <div className="page-toolbar">
        <div className="segmented-control">
          <button className={mode === 'reports' ? 'active' : ''} onClick={() => setMode('reports')}>
            执行报告
          </button>
          <button className={mode === 'suites' ? 'active' : ''} onClick={() => setMode('suites')}>
            代码测试聚合
          </button>
        </div>
        <span className="muted">历史记录保留原始结果与用途。</span>
      </div>
      {mode === 'reports' ? (
        <div className="reports-layout">
          <Panel title="报告库">
            <HistoryBrowser
              history={history}
              selected={selected}
              onSelect={(row) => {
                setSelected(row.id);
                setDirectory('');
              }}
              empty="还没有执行报告"
            />
          </Panel>
          <Panel title="报告详情">
            {selected ? (
              <>
                <details className="technical-details export-details">
                  <summary>导出此报告</summary>
                  <div className="export-form">
                    <label>
                      新的目标目录
                      <input
                        value={directory}
                        onChange={(event) => setDirectory(event.target.value)}
                        placeholder="/path/to/new-evidence"
                      />
                    </label>
                    {window.viloxDesktop && (
                      <button
                        className="secondary"
                        onClick={async () => {
                          const path = await window.viloxDesktop?.chooseDirectory();
                          if (path) setDirectory(path + '/vilox-' + selected);
                        }}
                      >
                        选择父目录
                      </button>
                    )}
                    <button
                      className="primary"
                      disabled={Boolean(busy) || !directory.trim()}
                      onClick={() => void exportReport()}
                    >
                      导出证据包
                    </button>
                  </div>
                </details>
                <ReportTrace id={selected} />
              </>
            ) : (
              <Empty title="选择一份报告" description="查看检查点、截图、网络证据、执行身份和清理结果。" />
            )}
          </Panel>
        </div>
      ) : (
        <div className="reports-layout">
          <Panel title="聚合报告库">
            <HistoryBrowser
              history={suiteHistory}
              selected={suite?.id}
              onSelect={(row) => {
                void run('读取聚合结果', async () => {
                  const value = await call<SuiteResultView>('suite.get', {id: row.id});
                  setSuite(value);
                  return value;
                });
              }}
              empty="还没有代码测试聚合结果"
            />
          </Panel>
          <Panel title="聚合详情">
            <SuiteResults
              suites={suite ? [suite] : []}
              onReport={(id) => {
                setSelected(id);
                setMode('reports');
              }}
            />
          </Panel>
        </div>
      )}
    </div>
  );
}
