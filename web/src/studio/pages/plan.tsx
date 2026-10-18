import {useState} from 'react';
import {ProjectInputSchema} from '@vilox/wright/project';
import {call} from '../../api';
import {useWorkspace} from '../workspace';
import {useHistory} from '../history';
import {Panel, Empty, Details, HistoryBrowser} from '../ui';
import {platformLabel} from '../../studio-model';
import type {TestPlan, SourceImport} from '../contracts';

function FrozenPlan({plan}: {plan: TestPlan}) {
  return (
    <div className="plan-review">
      <div className="identity-strip">
        <span>{platformLabel[plan.project.platform]}</span>
        <strong>{plan.project.appId}</strong>
        <code>{plan.id}</code>
      </div>
      <p className="inline-note">
        创建于 {new Date(plan.createdAt).toLocaleString()} · {plan.cases.length}{' '}
        个用例。项目后续修改应用于新方案。
      </p>
      {plan.cases.map((testCase) => (
        <details className="case-card" key={testCase.id}>
          <summary>
            <strong>{testCase.title}</strong>
            <span>
              {testCase.steps.length} 步 · {testCase.checks.length} 项检查
            </span>
          </summary>
          <p>{testCase.goal}</p>
          {testCase.preconditions.length > 0 && (
            <div className="warning">未满足的前置条件：{testCase.preconditions.join('；')}</div>
          )}
          <ol>
            {testCase.steps.map((step) => (
              <li key={step.id}>{step.title}</li>
            ))}
          </ol>
          <ul>
            {testCase.checks.map((check) => (
              <li key={check.id}>{check.description}</li>
            ))}
          </ul>
        </details>
      ))}
      <Details title="完整冻结方案" value={plan} />
    </div>
  );
}
export function PlanPage() {
  const {project, run, busy, navigate} = useWorkspace();
  const history = useHistory('plans', project.id || undefined);
  const [mode, setMode] = useState<'create' | 'saved'>('create'),
    [title, setTitle] = useState('新的测试方案'),
    [goal, setGoal] = useState(''),
    [cases, setCases] = useState(''),
    [sourcePaths, setSourcePaths] = useState<string[]>([]),
    [sourcePath, setSourcePath] = useState(''),
    [plan, setPlan] = useState<TestPlan>();
  const create = () =>
    run(
      '创建冻结方案',
      async () => {
        const sourceIds: string[] = [];
        for (const path of sourcePaths)
          sourceIds.push((await call<SourceImport>('source.import', {path})).sourceId);
        const explicit: unknown = cases.trim() ? JSON.parse(cases) : undefined;
        const value = await call<TestPlan>('plan.create', {
          project: ProjectInputSchema.parse(project),
          request: {
            projectId: project.id,
            title,
            goal,
            constraints: [],
            sourceIds,
            ...(explicit !== undefined ? {cases: explicit} : {})
          }
        });
        setPlan(value);
        await history.refresh();
        return value;
      },
      {refreshInventory: true}
    );
  const pickSource = async () => {
    const value = await window.viloxDesktop?.chooseFile('source');
    if (value) setSourcePaths((current) => [...new Set([...current, value])]);
  };
  const importPlan = async () => {
    const path = await window.viloxDesktop?.chooseFile('request');
    if (!path) return;
    await run('导入方案', async () => {
      const value = await call<TestPlan>('plan.file', {path});
      setPlan(value);
      await history.refresh();
      return value;
    });
  };
  return (
    <div className="workflow-page">
      <div className="page-toolbar">
        <div className="segmented-control">
          <button className={mode === 'create' ? 'active' : ''} onClick={() => setMode('create')}>
            创建方案
          </button>
          <button className={mode === 'saved' ? 'active' : ''} onClick={() => setMode('saved')}>
            已保存方案
          </button>
        </div>
        {window.viloxDesktop && (
          <button className="secondary" disabled={Boolean(busy)} onClick={() => void importPlan()}>
            导入方案 JSON
          </button>
        )}
      </div>
      {!project.id && (
        <div className="notice">
          先在项目与设置中配置 App。
          <button className="text-button" onClick={() => navigate('settings')}>
            前往设置 →
          </button>
        </div>
      )}
      <div className="authoring-layout">
        {mode === 'create' ? (
          <Panel title="测试需求" description={project.name ? `当前项目：${project.name}` : '新建需求'}>
            <div className="form">
              <label>
                方案标题
                <input value={title} onChange={(event) => setTitle(event.target.value)} />
              </label>
              <label>
                目标与预期
                <textarea
                  rows={7}
                  value={goal}
                  onChange={(event) => setGoal(event.target.value)}
                  placeholder="说明用户流程、触发条件，以及需要验证的界面或业务结果。"
                />
              </label>
              <details className="technical-details">
                <summary>直接填写明确用例（可选）</summary>
                <label>
                  用例 JSON 数组
                  <textarea
                    className="code-editor"
                    rows={8}
                    value={cases}
                    onChange={(event) => setCases(event.target.value)}
                    placeholder="[]"
                  />
                </label>
                <p>填写明确的步骤与检查时，不需要规划模型。</p>
              </details>
              <div className="field-heading">
                <strong>需求附件</strong>
                {window.viloxDesktop && (
                  <button className="text-button" onClick={() => void pickSource()}>
                    添加文件
                  </button>
                )}
              </div>
              {!window.viloxDesktop && (
                <div className="inline-actions">
                  <input
                    aria-label="需求文件路径"
                    value={sourcePath}
                    onChange={(event) => setSourcePath(event.target.value)}
                    placeholder="本机文件的绝对路径"
                  />
                  <button
                    className="secondary"
                    disabled={!sourcePath.trim()}
                    onClick={() => {
                      setSourcePaths((current) => [...new Set([...current, sourcePath.trim()])]);
                      setSourcePath('');
                    }}
                  >
                    添加
                  </button>
                </div>
              )}
              <div className="source-list">
                {sourcePaths.map((path) => (
                  <div key={path}>
                    <code>{path}</code>
                    <button
                      aria-label={'移除 ' + path}
                      onClick={() => setSourcePaths((current) => current.filter((item) => item !== path))}
                    >
                      ×
                    </button>
                  </div>
                ))}
              </div>
              <footer className="form-footer">
                <small>
                  {(project.modelRoles?.planner ?? project.model)
                    ? '使用当前项目的规划模型'
                    : '当前没有配置规划模型，请填写明确用例。'}
                </small>
                <button
                  className="primary"
                  disabled={
                    Boolean(busy) ||
                    !project.id ||
                    !title.trim() ||
                    !goal.trim() ||
                    (!cases.trim() && !(project.modelRoles?.planner ?? project.model))
                  }
                  onClick={() => void create()}
                >
                  生成并冻结方案
                </button>
              </footer>
            </div>
          </Panel>
        ) : (
          <Panel title="方案库">
            <HistoryBrowser
              history={history}
              selected={plan?.id}
              onSelect={(row) => {
                void run('读取方案', async () => {
                  const value = await call<TestPlan>('plan.get', {id: row.id});
                  setPlan(value);
                  return value;
                });
              }}
              empty="还没有保存的方案"
            />
          </Panel>
        )}
        <Panel
          title={plan?.title ?? '方案复核'}
          actions={
            plan && (
              <button className="primary" onClick={() => navigate('run', plan.id)}>
                运行此方案
              </button>
            )
          }
        >
          {plan ? (
            <FrozenPlan plan={plan} />
          ) : (
            <Empty title="等待冻结方案" description="创建或选择方案后，核对步骤、检查和未解决的前置条件。" />
          )}
        </Panel>
      </div>
    </div>
  );
}
