import {useWorkspace} from '../workspace';
import {platformLabel} from '../../studio-model';
import {Operations} from '../../operations';
import {Panel, Empty, Status, DateTime} from '../ui';

export function OverviewPage() {
  const {data, devices, project, navigate, setDeviceId, refresh} = useWorkspace();
  const counts = data?.history.counts;
  return (
    <div className="workflow-page overview-page">
      <div className="workspace-intro">
        <div>
          <h2>{project.name || '建立你的第一个项目'}</h2>
          <p>
            {project.appId
              ? `${project.appId} · ${platformLabel[project.platform]}`
              : '配置 App 和平台后，从方案、探索或检查器开始。'}
          </p>
        </div>
        <div className="inline-actions">
          <button className="secondary" onClick={() => navigate('settings')}>
            {project.id ? '项目设置' : '创建项目'}
          </button>
          <button className="primary" onClick={() => navigate('plan')}>
            新建方案
          </button>
        </div>
      </div>
      <div className="stat-strip">
        <div>
          <span>工作区方案</span>
          <strong>{counts?.plans ?? '—'}</strong>
        </div>
        <div>
          <span>历史运行</span>
          <strong>{counts?.attempts ?? '—'}</strong>
        </div>
        <div>
          <span>证据报告</span>
          <strong>{counts?.reports ?? '—'}</strong>
        </div>
        <div>
          <span>在线设备</span>
          <strong>{devices.filter((device) => device.status === 'device').length}</strong>
        </div>
      </div>
      {data && <Operations state={data} onChanged={() => refresh()} />}
      <div className="overview-grid">
        <Panel
          title="目标设备"
          actions={
            <button className="text-button" onClick={() => navigate('devices')}>
              管理设备 →
            </button>
          }
        >
          {devices.length ? (
            <div className="device-rows">
              {devices.map((device) => (
                <button
                  key={device.id}
                  className="device-row"
                  onClick={() => {
                    setDeviceId(device.id);
                    navigate('devices');
                  }}
                >
                  <span className={'platform-badge ' + device.platform}>
                    {platformLabel[device.platform]}
                  </span>
                  <div>
                    <strong>{device.name}</strong>
                    <small>
                      {device.kind === 'physical' ? '真机' : '模拟器'}
                      {device.osVersion ? ' · ' + device.osVersion : ''}
                    </small>
                  </div>
                  <Status value={device.status} />
                </button>
              ))}
            </div>
          ) : (
            <Empty
              title="尚未发现设备"
              description="在设备页查看接入方式，或刷新本机设备库存。"
              action={
                <button className="secondary" onClick={() => navigate('devices')}>
                  添加设备
                </button>
              }
            />
          )}
        </Panel>
        <Panel
          title="最近运行"
          actions={
            <button className="text-button" onClick={() => navigate('reports')}>
              全部报告 →
            </button>
          }
        >
          {data?.attempts?.length ? (
            <div className="activity-list">
              {data.attempts.slice(0, 8).map((attempt) => (
                <button
                  key={attempt.id}
                  className="activity-row"
                  onClick={() =>
                    navigate('reports', data.reports?.find((report) => report.attemptId === attempt.id)?.id)
                  }
                >
                  <div>
                    <strong>{attempt.id}</strong>
                    <small>
                      {platformLabel[attempt.platform ?? ''] ?? attempt.platform} ·{' '}
                      <DateTime value={attempt.startedAt} />
                    </small>
                  </div>
                  <Status value={attempt.verdict ?? attempt.status} />
                  <small className="cleanup-label">
                    {attempt.cleanupStatus === 'complete' ? '已清理' : '清理待核对'}
                  </small>
                </button>
              ))}
            </div>
          ) : (
            <Empty title="还没有运行记录" description="完成一次测试后，可以在这里回看报告和证据。" />
          )}
        </Panel>
      </div>
      <Panel title="本地设备矩阵" description="不同设备并行执行，各自保留结果与清理状态。">
        {data?.batches?.length ? (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>批次</th>
                  <th>开始时间</th>
                  <th>结果</th>
                  <th>清理</th>
                </tr>
              </thead>
              <tbody>
                {data.batches.slice(0, 5).map((batch) => (
                  <tr key={batch.id}>
                    <td>
                      <code>{batch.id}</code>
                    </td>
                    <td>
                      <DateTime value={batch.startedAt} />
                    </td>
                    <td>
                      <Status value={batch.verdict ?? batch.status} />
                    </td>
                    <td>
                      {batch.cleanupStatus === 'complete' ? '已完成' : (batch.cleanupStatus ?? '待核对')}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <Empty title="尚无批量运行" description="在运行中心选择代码测试配置，即可执行多目标测试。" />
        )}
      </Panel>
    </div>
  );
}
