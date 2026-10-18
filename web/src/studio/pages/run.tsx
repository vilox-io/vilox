import {useEffect, useRef, useState} from 'react';
import {call} from '../../api';
import {useWorkspace} from '../workspace';
import {useHistory} from '../history';
import {Panel, Empty, Details, HistoryBrowser, DeviceSelect, Status} from '../ui';
import {Operations} from '../../operations';
import {SuiteResults} from '../../suite-results';
import {platformLabel} from '../../studio-model';
import type {TestPlan, TestReport, SuiteExecution} from '../contracts';
import type {MockAdmissionResult} from '@vilox/wright';

export function RunPage() {
  const {data, route, project, devices, deviceId, setDeviceId, run, busy, navigate, refresh} = useWorkspace();
  const plans = useHistory('plans', project.id || undefined);
  const [mode, setMode] = useState<'plan' | 'code'>('plan'),
    [plan, setPlan] = useState<TestPlan>(),
    [scenarioId, setScenarioId] = useState(''),
    [network, setNetwork] = useState(false),
    [video, setVideo] = useState(false),
    [restart, setRestart] = useState(false),
    [borrow, setBorrow] = useState(false),
    [clientIp, setClientIp] = useState(''),
    [cache, setCache] = useState(''),
    [config, setConfig] = useState(''),
    [result, setResult] = useState<TestReport>(),
    [suite, setSuite] = useState<SuiteExecution>(),
    [admission, setAdmission] = useState<MockAdmissionResult>();
  const scenarios = useHistory('scenarios', plan?.projectId);
  const [readError, setReadError] = useState('');
  const selectionEpoch = useRef(0);
  const loadPlan = async (id: string) => {
    const generation = ++selectionEpoch.current;
    setReadError('');
    const value = await call<TestPlan>('plan.get', {id});
    if (generation === selectionEpoch.current) {
      setPlan(value);
      setResult(undefined);
      setAdmission(undefined);
      setScenarioId('');
    }
    return value;
  };
  useEffect(() => {
    if (route.recordId)
      void loadPlan(route.recordId).catch((cause) =>
        setReadError(cause instanceof Error ? cause.message : String(cause))
      );
    return () => {
      selectionEpoch.current++;
    };
  }, [route.recordId]);
  const selectedDevice = devices.find(
    (device) =>
      device.id === deviceId && device.platform === plan?.project.platform && device.status === 'device'
  );
  const execute = () =>
    run('执行测试', async () => {
      if (!plan || !selectedDevice) throw new Error('请选择冻结方案和同平台在线设备');
      let runtimeBindingId: string | undefined;
      if (network && borrow) {
        const proxy = await call<{
          state: string;
          reachable?: boolean;
          workerId?: string;
          proxy?: string;
          root: string;
        }>('proxy.status');
        if (proxy.state !== 'ready' || !proxy.reachable || !proxy.workerId || !proxy.proxy)
          throw new Error('请先在抓包工作台检查独立代理');
        if (!clientIp.trim()) throw new Error('请填写设备此次使用的网络 IP');
        const port = Number(proxy.proxy.split(':').at(-1));
        if (!Number.isInteger(port)) throw new Error('代理没有返回可核验的端口');
        const binding = await call<{id: string}>('runtime.bind', {
          planId: plan.id,
          deviceId: selectedDevice.id,
          networkRoute: {
            mode: 'app-proxy',
            host: 'auto',
            port,
            clientIp: clientIp.trim(),
            service: {kind: 'existing', workerId: proxy.workerId, storePath: proxy.root + '/store'}
          }
        });
        runtimeBindingId = binding.id;
      }
      const value = await call<TestReport>('run.execute', {
        planId: plan.id,
        deviceId: selectedDevice.id,
        runtimeBindingId,
        scenarioId: scenarioId || undefined,
        captureNetwork: network,
        captureVideo: video,
        restartApp: restart,
        agentCache: cache || undefined
      });
      setResult(value);
      return value;
    });
  const checkMock = () =>
    run('离线校验 Mock', async () => {
      const value = await call<MockAdmissionResult>('scenario.admit', {planId: plan?.id, scenarioId});
      setAdmission(value);
      return value;
    });
  const executeCode = () =>
    run('执行代码测试', async () => {
      const value = await call<SuiteExecution>('suite.execute', {
        config,
        selection: {agentCache: cache || undefined}
      });
      setSuite(value);
      return value;
    });
  const attempt = result ? data?.attempts?.find((item) => item.id === result.attemptId) : undefined;
  return (
    <div className="workflow-page">
      {readError && (
        <div className="error" role="alert">
          {readError}
        </div>
      )}
      <div className="page-toolbar">
        <div className="segmented-control">
          <button className={mode === 'plan' ? 'active' : ''} onClick={() => setMode('plan')}>
            冻结方案
          </button>
          <button className={mode === 'code' ? 'active' : ''} onClick={() => setMode('code')}>
            代码测试
          </button>
        </div>
        <button className="text-button" onClick={() => navigate('plan')}>
          创建新方案 →
        </button>
      </div>
      {data && <Operations state={data} onChanged={() => refresh()} />}{' '}
      {mode === 'plan' ? (
        <div className="run-layout">
          <Panel title="选择方案">
            <HistoryBrowser
              history={plans}
              selected={plan?.id}
              onSelect={(row) => {
                void run('读取方案', () => loadPlan(row.id));
              }}
              empty="还没有冻结方案"
            />
          </Panel>
          <div className="stack">
            <Panel
              title="本次运行"
              description={
                plan
                  ? `${plan.title} · ${platformLabel[plan.project.platform]} · ${plan.project.appId}`
                  : '选择方案后绑定目标设备。'
              }
            >
              {plan ? (
                <div className="form">
                  <div className="identity-strip">
                    <span>{plan.cases.length} 个用例</span>
                    <code>{plan.id}</code>
                  </div>
                  <DeviceSelect
                    devices={devices}
                    platform={plan.project.platform}
                    value={selectedDevice?.id ?? ''}
                    onChange={setDeviceId}
                  />
                  <label>
                    Fixture 场景
                    <select
                      value={scenarioId}
                      onChange={(event) => {
                        setScenarioId(event.target.value);
                        setAdmission(undefined);
                        if (event.target.value) setNetwork(true);
                      }}
                    >
                      <option value="">不使用场景</option>
                      {scenarios.items
                        .filter((item) => item.projectId === plan.projectId)
                        .map((item) => (
                          <option key={item.id} value={item.id}>
                            {item.name ?? item.id}
                          </option>
                        ))}
                    </select>
                  </label>
                  {scenarios.hasMore && (
                    <button className="text-button" onClick={() => void scenarios.loadMore()}>
                      继续加载场景
                    </button>
                  )}
                  <details className="technical-details">
                    <summary>证据与运行选项</summary>
                    <div className="form">
                      <label>
                        智能回放策略
                        <select value={cache} onChange={(event) => setCache(event.target.value)}>
                          <option value="">按用例设置</option>
                          <option value="strict">严格复用</option>
                          <option value="fallback">变化时重新探索</option>
                          <option value="semantic">语义重新定位</option>
                          <option value="off">不使用缓存</option>
                        </select>
                      </label>
                      <label className="check">
                        <input
                          type="checkbox"
                          checked={network}
                          disabled={Boolean(scenarioId)}
                          onChange={(event) => setNetwork(event.target.checked)}
                        />
                        采集网络{scenarioId ? '（场景需要）' : ''}
                      </label>
                      {network && (
                        <>
                          <label className="check">
                            <input
                              type="checkbox"
                              checked={borrow}
                              onChange={(event) => setBorrow(event.target.checked)}
                            />
                            借用独立代理
                          </label>
                          {borrow && (
                            <label>
                              设备此次使用的网络 IP
                              <input
                                value={clientIp}
                                onChange={(event) => setClientIp(event.target.value)}
                                placeholder="192.168.1.20"
                              />
                            </label>
                          )}
                          <small>手机 App 的代理和 HTTPS 信任需已配置。运行会独立核验实际流量。</small>
                        </>
                      )}
                      <label className="check">
                        <input
                          type="checkbox"
                          checked={video}
                          onChange={(event) => setVideo(event.target.checked)}
                        />
                        保存运行录像
                      </label>
                      <label className="check">
                        <input
                          type="checkbox"
                          checked={restart}
                          onChange={(event) => setRestart(event.target.checked)}
                        />
                        冷启动 App
                      </label>
                    </div>
                  </details>
                  <div className="form-footer">
                    <button
                      className="secondary"
                      disabled={Boolean(busy) || !scenarioId}
                      onClick={() => void checkMock()}
                    >
                      离线校验 Mock
                    </button>
                    <button
                      className="primary"
                      disabled={Boolean(busy) || !selectedDevice}
                      onClick={() => void execute()}
                    >
                      开始运行
                    </button>
                  </div>
                  {admission && (
                    <>
                      <p>
                        Mock 校验：
                        <Status value={admission.status} />
                      </p>
                      <Details title="离线校验回执" value={admission} />
                    </>
                  )}
                </div>
              ) : (
                <Empty title="先选择冻结方案" description="运行采用方案创建时的 App、检查和项目配置。" />
              )}
            </Panel>
            <Panel title="运行结果">
              {result ? (
                <>
                  <div className="result-title">
                    <Status value={result.verdict} />
                    <code>{result.id}</code>
                  </div>
                  <div className="stat-strip compact">
                    <div>
                      <span>通过</span>
                      <strong>{result.summary.passed}</strong>
                    </div>
                    <div>
                      <span>失败</span>
                      <strong>{result.summary.failed}</strong>
                    </div>
                    <div>
                      <span>业务覆盖</span>
                      <strong>{result.acceptance?.status ?? '未声明'}</strong>
                    </div>
                    <div>
                      <span>清理</span>
                      <strong>{attempt?.cleanupStatus ?? '请查看报告'}</strong>
                    </div>
                  </div>
                  <button className="primary" onClick={() => navigate('reports', result.id)}>
                    查看完整证据
                  </button>
                  <Details title="本次 TestReport" value={result} />
                </>
              ) : (
                <Empty
                  title={busy === '执行测试' ? '已提交，等待执行与清理' : '等待本次结果'}
                  description={
                    busy === '执行测试'
                      ? '活动任务和取消状态显示在上方。'
                      : '完成后会显示最终结果及报告入口。'
                  }
                />
              )}
            </Panel>
          </div>
        </div>
      ) : (
        <>
          <Panel title="代码测试配置" description="使用同一引擎执行多目标、fixture、重试和聚合报告。">
            <div className="form-grid">
              <label>
                配置文件路径
                <input
                  value={config}
                  onChange={(event) => setConfig(event.target.value)}
                  placeholder="/path/to/vilox.config.ts"
                />
              </label>
              <label>
                智能回放策略
                <select value={cache} onChange={(event) => setCache(event.target.value)}>
                  <option value="">按配置</option>
                  <option value="strict">strict</option>
                  <option value="fallback">fallback</option>
                  <option value="semantic">semantic</option>
                  <option value="off">off</option>
                </select>
              </label>
            </div>
            <div className="form-footer">
              {window.viloxDesktop && (
                <button
                  className="secondary"
                  onClick={async () => {
                    const path = await window.viloxDesktop?.chooseFile('config');
                    if (path) setConfig(path);
                  }}
                >
                  选择配置
                </button>
              )}
              <button
                className="primary"
                disabled={Boolean(busy) || !config.trim()}
                onClick={() => void executeCode()}
              >
                执行代码测试
              </button>
            </div>
          </Panel>
          <Panel title="聚合结果">
            <SuiteResults
              suites={
                suite
                  ? [
                      {
                        id: suite.id,
                        startedAt: suite.report.startedAt,
                        status: suite.report.status,
                        report: suite.report
                      }
                    ]
                  : []
              }
              onReport={(id) => navigate('reports', id)}
            />
          </Panel>
        </>
      )}
    </div>
  );
}
