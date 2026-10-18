import {useEffect, useRef, useState} from 'react';
import {call} from '../../api';
import {useWorkspace} from '../workspace';
import {useCapture} from '../use-capture';
import {useHistory} from '../history';
import {Panel, Empty, Details, HistoryBrowser, Status, DateTime} from '../ui';
import type {Scenario} from '../contracts';

function ScenarioEditor({capture}: {capture: Pick<ReturnType<typeof useCapture>, 'status' | 'readStatus'>}) {
  const {busy, run} = useWorkspace(),
    history = useHistory('scenarios');
  const [scene, setScene] = useState<Scenario>(),
    [selected, setSelected] = useState(''),
    [text, setText] = useState(''),
    [applied, setApplied] = useState(''),
    [readError, setReadError] = useState('');
  const epoch = useRef(0);
  useEffect(() => {
    const generation = ++epoch.current;
    if (!selected) {
      setScene(undefined);
      setText('');
      return;
    }
    setScene(undefined);
    setText('');
    setReadError('');
    void call<Scenario>('scenario.get', {id: selected})
      .then((value) => {
        if (generation === epoch.current) {
          setScene(value);
          setText(JSON.stringify(value, null, 2));
        }
      })
      .catch((cause) => {
        if (generation === epoch.current)
          setReadError(cause instanceof Error ? cause.message : String(cause));
      });
    return () => {
      epoch.current++;
    };
  }, [selected]);
  const dirty = Boolean(scene && text !== JSON.stringify(scene, null, 2));
  const save = (apply: boolean) =>
    run(apply ? '保存并应用场景' : '保存场景新版本', async () => {
      if (!scene) throw new Error('请选择场景');
      let saved = scene;
      if (dirty) {
        const edited: unknown = JSON.parse(text);
        saved = await call<Scenario>('scenario.revise', {
          id: scene.id,
          baseHash: scene.hash,
          scenario: edited
        });
        setScene(saved);
        setText(JSON.stringify(saved, null, 2));
        setSelected(saved.id);
        await history.refresh();
      }
      if (apply) {
        const result = await call('proxy.scene', {scenarioId: saved.id});
        setApplied(saved.id);
        try {
          await capture.readStatus();
        } catch (cause) {
          setReadError(
            '场景应用已确认，状态刷新失败：' + (cause instanceof Error ? cause.message : String(cause))
          );
        }
        return result;
      }
      return saved;
    });
  return (
    <Panel title="Rule Studio" description="编辑后保存为新版本，已有运行和原场景继续保留原内容。">
      <div className="capture-rule-layout">
        <HistoryBrowser
          history={history}
          selected={selected}
          onSelect={(row) => {
            if (!busy) {
              setSelected(row.id);
              setApplied('');
            }
          }}
          empty="还没有保存的场景"
        />
        <div className="scenario-editor">
          {readError && (
            <div className="error" role="alert">
              {readError}
            </div>
          )}
          {scene ? (
            <>
              <div className="editor-heading">
                <div>
                  <strong>{scene.name}</strong>
                  <code>{scene.id}</code>
                </div>
                {dirty && <span className="dirty-label">有未保存修改</span>}
              </div>
              <textarea
                className="code-editor"
                aria-label="场景 JSON"
                value={text}
                disabled={Boolean(busy)}
                onChange={(event) => {
                  setText(event.target.value);
                  setApplied('');
                }}
                spellCheck={false}
              />
              <div className="form-footer">
                <button
                  className="secondary"
                  disabled={Boolean(busy) || !dirty}
                  onClick={() => void save(false)}
                >
                  保存新版本
                </button>
                <button
                  className="primary"
                  disabled={Boolean(busy) || capture.status?.state !== 'ready'}
                  onClick={() => void save(true)}
                >
                  {dirty ? '保存并应用' : '应用此版本'}
                </button>
              </div>
              {applied && <p className="success">已应用版本：{applied}</p>}
              <small>
                项目、原始场景 ID 与基线身份保持固定；修改规则、名称或检查范围后会得到新的场景 ID。
              </small>
            </>
          ) : (
            <Empty title="选择一个场景" description="搜索场景名称或 ID，在右侧核对并编辑规则。" />
          )}
        </div>
      </div>
    </Panel>
  );
}

export function CapturePage() {
  const {busy, navigate} = useWorkspace(),
    capture = useCapture();
  const [tab, setTab] = useState<'connection' | 'flows' | 'rules'>('connection');
  const {status, addresses} = capture,
    flows = capture.page?.evidence.flows ?? [],
    selected = flows.find((flow) => flow.id === capture.selectedFlow);
  const exportIndex = () => {
    if (!capture.page) return;
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(capture.page, null, 2)], {type: 'application/json'})
    );
    const link = document.createElement('a');
    link.href = url;
    link.download = 'vilox-flow-index-' + Date.now() + '.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  };
  return (
    <div className="workflow-page capture-page">
      <div className="capture-summary">
        <div>
          <span>代理</span>
          <Status value={status?.state} />
          <small>{status?.proxy ?? '监听尚未配置'}</small>
        </div>
        <div>
          <span>手机连接地址</span>
          <strong>{addresses?.selected?.host ?? '待选择'}</strong>
          <small>{addresses?.selected ? addresses.selected.address : '请选择手机可达的网卡'}</small>
        </div>
        <div>
          <span>CA 与控制端</span>
          <strong>{status?.reachable ? '控制端可达' : '待核验'}</strong>
          <small>
            {status?.caFingerprint256 ? status.caFingerprint256.slice(0, 23) + '…' : '尚未读回 CA 指纹'}
          </small>
        </div>
        <div>
          <span>当前场景</span>
          <strong>{status?.selection ? `${status.selection.rules} 条规则` : '未应用'}</strong>
          <small>{status?.selection?.id ?? '常驻场景独立于测试会话'}</small>
        </div>
      </div>
      <div className="page-toolbar">
        <div className="segmented-control" aria-label="抓包工作区导航">
          <button className={tab === 'connection' ? 'active' : ''} onClick={() => setTab('connection')}>
            连接与状态
          </button>
          <button className={tab === 'flows' ? 'active' : ''} onClick={() => setTab('flows')}>
            Traffic Inspector
          </button>
          <button className={tab === 'rules' ? 'active' : ''} onClick={() => setTab('rules')}>
            Rule Studio
          </button>
        </div>
        <button className="secondary" disabled={Boolean(busy)} onClick={() => void capture.refresh()}>
          刷新状态
        </button>
      </div>
      {capture.error && (
        <div className="error" role="alert">
          {capture.error}
        </div>
      )}
      {status?.error && <div className="error">{status.error}</div>}
      {status?.diagnostic && <div className="warning">{status.diagnostic.message}</div>}
      {tab === 'connection' && (
        <div className="two-col">
          <Panel title="代理连接">
            <div className="form">
              <label>
                电脑网卡
                <select
                  value={capture.networkInterface}
                  onChange={(event) => capture.setInterface(event.target.value)}
                >
                  <option value="">自动识别</option>
                  {[...new Set(addresses?.candidates.map((candidate) => candidate.interface) ?? [])].map(
                    (name) => (
                      <option key={name} value={name}>
                        {name}
                      </option>
                    )
                  )}
                </select>
              </label>
              {addresses?.selected ? (
                <div className="connection-result">
                  <span>手机代理设置</span>
                  <strong>{addresses.selected.host}</strong>
                  <code>{status?.proxy?.split(':').at(-1) ?? capture.port}</code>
                </div>
              ) : (
                <p className="inline-note">
                  {addresses?.status === 'ambiguous'
                    ? '存在多张网卡，请选择手机可以访问的一张。'
                    : '尚未取得可用的局域网地址。'}
                </p>
              )}
              {status?.state === 'not_configured' && (
                <div className="form-grid">
                  <label>
                    监听端口
                    <input
                      type="number"
                      min={1024}
                      max={65535}
                      value={capture.port}
                      onChange={(event) => capture.setPort(Number(event.target.value))}
                    />
                  </label>
                  <label>
                    访问范围
                    <select
                      value={capture.access}
                      onChange={(event) => capture.setAccess(event.target.value as 'loopback' | 'any-client')}
                    >
                      <option value="loopback">仅本机</option>
                      <option value="any-client">局域网设备</option>
                    </select>
                  </label>
                </div>
              )}
              {status?.legacy ? (
                <p className="warning">当前代理运行环境需要迁移，请先检查现有进程和配置。</p>
              ) : (
                <div className="inline-actions">
                  <button
                    className="primary"
                    disabled={
                      Boolean(busy) || !status || status.state === 'ready' || status.state === 'unreachable'
                    }
                    onClick={() => void capture.manage('start')}
                  >
                    启动代理
                  </button>
                  <button
                    className="secondary"
                    disabled={Boolean(busy) || status?.state !== 'ready'}
                    onClick={() => void capture.manage('stop')}
                  >
                    停止代理
                  </button>
                </div>
              )}
              <small>
                手机与电脑网络互通即可使用。目标 App 的代理路由、HTTPS 信任和实际 Mock 命中分别验证。
              </small>
            </div>
          </Panel>
          <Panel title="证书与范围">
            <dl className="facts">
              <dt>CA 指纹</dt>
              <dd>
                <code>{status?.caFingerprint256 ?? '尚未读取'}</code>
              </dd>
              <dt>控制端</dt>
              <dd>{status?.reachable ? '可达' : '未确认'}</dd>
              <dt>代理停止清理</dt>
              <dd>
                {status?.cleanupConfirmed === true
                  ? '已确认'
                  : status?.cleanupConfirmed === false
                    ? '待处理'
                    : '当前未取得停止回执'}
              </dd>
              <dt>历史流量</dt>
              <dd>{capture.page ? `当前已读取 ${flows.length} 条` : '尚未读取'}</dd>
            </dl>
            <p className="inline-note">
              控制端可达不能证明手机已经信任 HTTPS CA；运行报告分别记录流量与业务检查。
            </p>
            <div className="inline-actions">
              <button
                className="secondary"
                disabled={Boolean(busy) || status?.state !== 'ready'}
                onClick={() => {
                  setTab('flows');
                  void capture.loadFlows();
                }}
              >
                读取流量
              </button>
              <button className="text-button" onClick={() => navigate('reports')}>
                查看运行报告 →
              </button>
            </div>
          </Panel>
        </div>
      )}
      {tab === 'flows' && (
        <Panel
          title="Traffic Inspector"
          description="此页读取已提交的流量元数据，正文和运行归属在对应报告核对。"
          actions={
            <div className="inline-actions">
              <button
                className="secondary"
                disabled={Boolean(busy) || status?.state !== 'ready'}
                onClick={() => void capture.loadFlows()}
              >
                刷新第一页
              </button>
              <button className="secondary" disabled={!capture.page} onClick={exportIndex}>
                导出当前索引
              </button>
            </div>
          }
        >
          {flows.length ? (
            <div className="flow-inspector-layout">
              <div className="record-list">
                {flows.map((flow) => (
                  <button
                    key={flow.id}
                    className={flow.id === capture.selectedFlow ? 'selected' : ''}
                    onClick={() => capture.setSelectedFlow(flow.id)}
                  >
                    <div>
                      <strong>
                        {flow.method ?? '—'} {flow.url ?? flow.id}
                      </strong>
                      <span>{flow.status ?? '未取得响应'}</span>
                    </div>
                    <small>
                      {flow.complete === true
                        ? '响应已完成'
                        : flow.complete === false
                          ? '响应未完成'
                          : '终态未确认'}
                      {flow.ruleId ? ' · 命中 ' + flow.ruleId : ''}
                    </small>
                    <span className="record-date">
                      <DateTime value={flow.startedAt} />
                    </span>
                  </button>
                ))}
              </div>
              <div className="flow-detail">
                {selected && (
                  <>
                    <h3>{selected.method ?? '请求'}详情</h3>
                    {selected.error && <div className="error">{selected.error}</div>}
                    {selected.decodeError && <div className="warning">解码：{selected.decodeError}</div>}
                    {selected.truncated && <div className="warning">流量内容存在截断。</div>}
                    <Details title="流量元数据" value={selected} />
                  </>
                )}
              </div>
            </div>
          ) : (
            <Empty title="尚未读取流量" description="点击刷新读取索引，空列表不构成无流量证明。" />
          )}
          <footer className="list-footer">
            <span>
              当前页 {flows.length} 条
              {capture.page?.evidence.pendingWrites
                ? ` · ${capture.page.evidence.pendingWrites} 项待提交`
                : ''}
            </span>
            <button
              className="secondary"
              disabled={Boolean(busy) || !capture.page?.evidence.nextCursor}
              onClick={() => void capture.loadFlows(true)}
            >
              下一页
            </button>
          </footer>
        </Panel>
      )}
      {tab === 'rules' && <ScenarioEditor capture={capture} />}
    </div>
  );
}
