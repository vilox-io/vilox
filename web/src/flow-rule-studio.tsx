import {useEffect, useRef, useState} from 'react';
import type {NetworkFlow, Scenario} from '@vilox/wright';
import {call} from './api';
import {useWorkspace} from './studio/workspace';
import {Details, Empty} from './studio/ui';
import type {TrafficDraft} from './studio/contracts';
interface DraftCheck {
  status: string;
  losses: string[];
  draftId: string;
  ruleHash: string;
  validation: string;
  nativeSchemaVerified: boolean;
}
interface DraftActivation {
  scenario: Scenario;
  activation: {id: string; draftId: string; proxyApplied: boolean};
}
export function FlowRuleStudio({
  runId,
  projectId,
  flowIds
}: {
  runId: string;
  projectId: string;
  flowIds: string[];
}) {
  const {run, busy} = useWorkspace();
  const [selected, setSelected] = useState(flowIds[0] ?? ''),
    [flow, setFlow] = useState<NetworkFlow>(),
    [draft, setDraft] = useState<TrafficDraft>(),
    [text, setText] = useState(''),
    [check, setCheck] = useState<DraftCheck>(),
    [activation, setActivation] = useState<DraftActivation>(),
    [title, setTitle] = useState('从流量创建的场景'),
    [query, setQuery] = useState(''),
    [readError, setReadError] = useState('');
  const epoch = useRef(0);
  useEffect(() => {
    epoch.current++;
    setSelected(flowIds[0] ?? '');
    setFlow(undefined);
    setDraft(undefined);
    setText('');
    setCheck(undefined);
    setActivation(undefined);
  }, [runId, flowIds.join('|')]);
  useEffect(() => {
    const generation = ++epoch.current;
    setFlow(undefined);
    setDraft(undefined);
    setCheck(undefined);
    setActivation(undefined);
    if (selected) {
      setReadError('');
      void call<NetworkFlow>('traffic.flow', {runId, flowId: selected})
        .then((value) => {
          if (generation === epoch.current) setFlow(value);
        })
        .catch((cause) => {
          if (generation === epoch.current)
            setReadError(cause instanceof Error ? cause.message : String(cause));
        });
    }
    return () => {
      epoch.current++;
    };
  }, [runId, selected]);
  const dirty = Boolean(draft && text !== JSON.stringify(draft.rule, null, 2));
  const create = () =>
    run('生成 Draft', async () => {
      const value = await call<TrafficDraft>('traffic.draft', {runId, flowId: selected, projectId});
      setDraft(value);
      setText(JSON.stringify(value.rule, null, 2));
      setCheck(undefined);
      return value;
    });
  const save = async () => {
    if (!draft) throw new Error('请先生成 Draft');
    if (!dirty) return draft;
    const value = await call<TrafficDraft>('traffic.draft.update', {id: draft.id, rule: JSON.parse(text)});
    setDraft(value);
    setText(JSON.stringify(value.rule, null, 2));
    setCheck(undefined);
    setActivation(undefined);
    return value;
  };
  const validate = () =>
    run('保存并校验规则', async () => {
      const saved = await save();
      const value = await call<DraftCheck>('traffic.dry-run', {id: saved.id});
      setCheck(value);
      return value;
    });
  const publish = () =>
    run('保存为场景', async () => {
      if (!draft || dirty || check?.status !== 'passed' || check.draftId !== draft.id)
        throw new Error('请先校验当前 Draft 版本');
      const value = await call<DraftActivation>('traffic.activate', {id: draft.id, name: title});
      setActivation(value);
      return value;
    });
  if (!flowIds.length) return null;
  return (
    <section className="flow-rule-studio">
      <header className="panel-heading">
        <div>
          <h3>从 Flow 创建规则</h3>
          <p>保存 Draft、检查规则格式，再生成可选场景。</p>
        </div>
      </header>
      <div className="flow-rule-layout">
        <aside>
          <label>
            查找 Flow
            <input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Flow ID" />
          </label>
          <div className="record-list">
            {flowIds
              .filter((id) => !query || id.includes(query))
              .slice(0, 100)
              .map((id) => (
                <button
                  key={id}
                  disabled={Boolean(busy)}
                  className={id === selected ? 'selected' : ''}
                  onClick={() => setSelected(id)}
                >
                  <code>{id}</code>
                </button>
              ))}
          </div>
          <small>共 {flowIds.length} 个 Flow，每次最多显示 100 个。</small>
        </aside>
        <div className="flow-rule-editor">
          {readError && (
            <div className="error" role="alert">
              {readError}
            </div>
          )}
          {flow ? <Details title="原始 Flow" value={flow} /> : <Empty title="正在读取 Flow" />}
          {!draft ? (
            <button className="primary" disabled={Boolean(busy) || !flow} onClick={() => void create()}>
              生成 Draft Rule
            </button>
          ) : (
            <>
              <label>
                场景名称
                <input value={title} onChange={(event) => setTitle(event.target.value)} />
              </label>
              <textarea
                className="code-editor"
                aria-label="Draft Rule JSON"
                value={text}
                disabled={Boolean(busy)}
                onChange={(event) => {
                  setText(event.target.value);
                  setCheck(undefined);
                  setActivation(undefined);
                }}
                spellCheck={false}
              />
              <div className="inline-actions">
                <button
                  className="secondary"
                  disabled={Boolean(busy) || !dirty}
                  onClick={() => void run('保存 Draft 新版本', save)}
                >
                  保存新版本
                </button>
                <button className="secondary" disabled={Boolean(busy)} onClick={() => void validate()}>
                  保存并校验格式
                </button>
                <button
                  className="primary"
                  disabled={
                    Boolean(busy) ||
                    dirty ||
                    check?.status !== 'passed' ||
                    check.draftId !== draft.id ||
                    !title.trim()
                  }
                  onClick={() => void publish()}
                >
                  保存为场景
                </button>
              </div>
              {check && (
                <div className={check.status === 'passed' ? 'success' : 'warning'}>
                  规则格式：{check.status === 'passed' ? '通过' : '未通过'}
                  {check.losses.length ? ' · ' + check.losses.join('；') : ''}
                  <p>该检查不包含原生协议 Schema 准入，运行前仍会单独校验。</p>
                </div>
              )}
              {activation && (
                <p className="success">已保存场景 {activation.scenario.id}。尚未应用到常驻代理。</p>
              )}
            </>
          )}
        </div>
      </div>
    </section>
  );
}
