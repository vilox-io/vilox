import {useState} from 'react';
import {ProjectInputSchema} from '@vilox/wright/project';
import {call} from '../../api';
import {useWorkspace} from '../workspace';
import {useHistory} from '../history';
import {Panel, Empty, Details, DeviceSelect, Status, HistoryBrowser} from '../ui';
import type {ExplorationTrace, TestPlan} from '../contracts';
export function ExplorePage() {
  const {project, devices, deviceId, setDeviceId, run, busy, navigate} = useWorkspace();
  const history = useHistory('explorations', project.id || undefined);
  const [goal, setGoal] = useState(''),
    [restart, setRestart] = useState(false),
    [trace, setTrace] = useState<ExplorationTrace>(),
    [explorationId, setExplorationId] = useState(''),
    [title, setTitle] = useState('探索回归'),
    [checks, setChecks] = useState('[]');
  const selected = devices.find(
    (device) => device.id === deviceId && device.platform === project.platform && device.status === 'device'
  );
  const explore = () =>
    run('执行探索', async () => {
      await call('project.save', ProjectInputSchema.parse(project));
      const value = await call<ExplorationTrace>('exploration.execute', {
        projectId: project.id,
        deviceId: deviceId,
        goal,
        constraints: [],
        maxDecisions: 12,
        maxActions: 20,
        timeoutMs: 120000,
        restartApp: restart
      });
      setTrace(value);
      setExplorationId(value.id);
      await history.refresh();
      return value;
    });
  const freeze = () =>
    run('保存探索回归', async () => {
      const value = await call<TestPlan>('exploration.freeze', {
        explorationId,
        title,
        checks: JSON.parse(checks),
        sourceIds: []
      });
      navigate('run', value.id);
      return value;
    });
  return (
    <div className="workflow-page">
      <div className="two-col">
        <Panel title="探索目标" description="最多 12 次决策、20 次动作，探索预算 120 秒。">
          <div className="form">
            <DeviceSelect
              devices={devices}
              platform={project.platform}
              value={selected?.id ?? ''}
              onChange={setDeviceId}
            />
            <label>
              要发现的路径
              <textarea
                rows={8}
                value={goal}
                onChange={(event) => setGoal(event.target.value)}
                placeholder="例如：进入搜索页，输入关键词，找到结果列表。"
              />
            </label>
            <label className="check">
              <input
                type="checkbox"
                checked={restart}
                onChange={(event) => setRestart(event.target.checked)}
              />
              从冷启动开始
            </label>
            <footer className="form-footer">
              <small>
                {(project.modelRoles?.actor ?? project.model)
                  ? '使用项目的动作模型'
                  : '请先在项目设置中配置动作模型。'}
              </small>
              <button
                className="primary"
                disabled={
                  Boolean(busy) || !selected || !goal.trim() || !(project.modelRoles?.actor ?? project.model)
                }
                onClick={() => void explore()}
              >
                开始探索
              </button>
            </footer>
          </div>
        </Panel>
        <Panel title="探索结果">
          {trace ? (
            <>
              <div className="result-title">
                <code>{trace.id}</code>
                <Status value={trace.status} />
              </div>
              <p>探索记录已保存。复核轨迹并填写明确检查后，可以保存为回归方案。</p>
              <Details title="动作轨迹与证据" value={trace} />
            </>
          ) : (
            <Empty
              title="等待探索记录"
              description="探索完成后会保留路径和终止原因，测试结论由明确检查决定。"
            />
          )}
        </Panel>
      </div>
      <Panel title="已保存探索" description="读取历史轨迹后复核动作、终止原因与清理状态。">
        <HistoryBrowser
          history={history}
          selected={trace?.id}
          empty="还没有探索记录"
          onSelect={(row) =>
            void run('读取探索轨迹', async () => {
              const value = await call<ExplorationTrace>('exploration.get', {id: row.id});
              setTrace(value);
              setExplorationId(value.id);
              return value;
            })
          }
        />
      </Panel>
      <Panel title="保存为回归" description="选择一份干净的探索轨迹，并复核回归需要满足的检查。">
        <div className="form-grid">
          <label>
            探索 ID
            <input value={explorationId} onChange={(event) => setExplorationId(event.target.value)} />
          </label>
          <label>
            回归标题
            <input value={title} onChange={(event) => setTitle(event.target.value)} />
          </label>
        </div>
        <label>
          检查 JSON
          <textarea
            className="code-editor"
            rows={7}
            value={checks}
            onChange={(event) => setChecks(event.target.value)}
          />
        </label>
        <div className="form-footer">
          <button
            className="secondary"
            disabled={!project.appId}
            onClick={() =>
              setChecks(
                JSON.stringify(
                  [
                    {
                      id: 'foreground',
                      kind: 'foreground',
                      description: '目标 App 保持前台',
                      target: project.appId,
                      expected: project.appId
                    }
                  ],
                  null,
                  2
                )
              )
            }
          >
            添加 App 前台检查
          </button>
          <button
            className="primary"
            disabled={Boolean(busy) || !explorationId || !title.trim()}
            onClick={() => void freeze()}
          >
            冻结并前往运行
          </button>
        </div>
      </Panel>
    </div>
  );
}
