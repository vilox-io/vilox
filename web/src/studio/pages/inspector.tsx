import {useEffect, useRef, useState} from 'react';
import {call} from '../../api';
import {useInspection} from '../use-inspection';
import {useWorkspace} from '../workspace';
import {useHistory} from '../history';
import {Panel, Empty, DeviceSelect, HistoryBrowser} from '../ui';
import type {Recording, ScreenTextConfig, ScreenTextRead} from '../contracts';

function ScreenText({sessionId, allowed}: {sessionId: string; allowed: boolean}) {
  const {run, busy} = useWorkspace();
  const [config, setConfig] = useState<ScreenTextConfig>({
    provider: 'apple-vision',
    languages: ['zh-Hans', 'en-US'],
    recognitionLevel: 'accurate',
    revision: 3,
    languageCorrection: false,
    minimumTextHeight: 0
  });
  const [query, setQuery] = useState(''),
    [match, setMatch] = useState<'exact' | 'contains'>('exact'),
    [confidence, setConfidence] = useState(0.8),
    [timeout, setTimeoutMs] = useState(15000),
    [wait, setWait] = useState(false),
    [interval, setIntervalMs] = useState(200),
    [read, setRead] = useState<ScreenTextRead>();
  const epoch = useRef(0);
  useEffect(() => {
    epoch.current++;
    setRead(undefined);
    return () => {
      epoch.current++;
    };
  }, [sessionId, allowed, config, query, match, confidence, timeout, wait, interval]);
  const recognize = () =>
    run('读取屏幕文字', async () => {
      const generation = ++epoch.current;
      setRead(undefined);
      const queries = query
        .split('\n')
        .filter((text) => text.length > 0)
        .map((text) => ({text, match, minConfidence: confidence}));
      if (wait && !queries.length) throw new Error('请先填写要等待的文字');
      const value = await call<ScreenTextRead>('debug.screen-text', {
        sessionId,
        config,
        timeoutMs: timeout,
        ...(queries.length ? {queries, ...(wait ? {pollIntervalMs: interval} : {})} : {})
      });
      if (generation === epoch.current) setRead(value);
      return value;
    });
  return (
    <details className="technical-details screen-text-panel">
      <summary>屏幕文字（OCR）</summary>
      <div className="form">
        <div className="form-grid">
          <label>
            语言
            <select
              value={config.languages.join(',')}
              onChange={(event) => setConfig({...config, languages: event.target.value.split(',')})}
            >
              <option value="zh-Hans,en-US">简体中文与英文</option>
              <option value="zh-Hant,en-US">繁体中文与英文</option>
              <option value="en-US">英文</option>
            </select>
          </label>
          <label>
            识别模式
            <select
              value={config.recognitionLevel}
              onChange={(event) =>
                setConfig({...config, recognitionLevel: event.target.value as 'accurate' | 'fast'})
              }
            >
              <option value="accurate">准确</option>
              <option value="fast">快速</option>
            </select>
          </label>
          <label>
            最长时间（毫秒）
            <input
              type="number"
              min={100}
              max={60000}
              value={timeout}
              onChange={(event) => setTimeoutMs(Number(event.target.value))}
            />
          </label>
          <label>
            最低置信度
            <input
              type="number"
              min={0}
              max={1}
              step={0.05}
              value={confidence}
              onChange={(event) => setConfidence(Number(event.target.value))}
            />
          </label>
        </div>
        <label>
          文字条件（每行一条）
          <textarea rows={3} value={query} onChange={(event) => setQuery(event.target.value)} />
        </label>
        <label>
          匹配
          <select value={match} onChange={(event) => setMatch(event.target.value as 'exact' | 'contains')}>
            <option value="exact">文字完全相同</option>
            <option value="contains">包含文字</option>
          </select>
        </label>
        <label className="check">
          <input type="checkbox" checked={wait} onChange={(event) => setWait(event.target.checked)} />
          等待全部文字在同一帧出现
        </label>
        {wait && (
          <label>
            检查间隔（毫秒）
            <input
              type="number"
              min={100}
              max={10000}
              value={interval}
              onChange={(event) => setIntervalMs(Number(event.target.value))}
            />
          </label>
        )}
        <button className="secondary" disabled={Boolean(busy) || !allowed} onClick={() => void recognize()}>
          {wait ? '等待文字' : '读取当前文字'}
        </button>
        {read && allowed && (
          <>
            <p>
              {read.result.status} · {read.result.lines.length} 行 · 采集于{' '}
              {read.result.capture.captureEndedAt}
            </p>
            {read.conditions && (
              <p>
                {read.conditions.status === 'matched' ? '条件已匹配' : '尚未建立文字条件'} ·{' '}
                {read.conditions.attempts} 次读取
              </p>
            )}
            {read.result.issue && <div className="warning">{read.result.issue.nextAction}</div>}
            <div className="ocr-evidence">
              <img src={'data:image/png;base64,' + read.observation.screenshot} alt="本次 OCR 原始截图" />
              <svg
                viewBox={`0 0 ${read.result.pixelWidth} ${read.result.pixelHeight}`}
                preserveAspectRatio="none"
                aria-hidden="true"
              >
                {read.result.lines.map((line) => (
                  <rect
                    key={line.id}
                    x={line.bounds.x}
                    y={line.bounds.y}
                    width={line.bounds.width}
                    height={line.bounds.height}
                  />
                ))}
              </svg>
            </div>
            <div className="recognized-lines">
              {read.result.lines.map((line) => (
                <div key={line.id}>
                  <span>{line.text}</span>
                  <small>
                    {(line.confidence * 100).toFixed(1)}%{line.readonlyOnly ? ' · 边缘截断，只读' : ''}
                  </small>
                </div>
              ))}
            </div>
          </>
        )}
        <small>识别结果属于本次截图。未识别到文字不能证明页面为空。</small>
      </div>
    </details>
  );
}

export function InspectorPage() {
  const inspection = useInspection(),
    {
      workspace,
      inspector,
      recording,
      setRecording,
      title,
      setTitle,
      elementId,
      setElementId,
      text,
      setText,
      live,
      setLive,
      frame,
      status,
      screenError,
      waiting,
      closeState,
      selected,
      blocked,
      code
    } = inspection;
  const history = useHistory('recordings');
  useEffect(() => {
    if (workspace.route.recordId) void inspection.resume(workspace.route.recordId);
  }, [workspace.route.recordId]);
  const ready = workspace.devices.some(
    (device) =>
      device.id === workspace.deviceId &&
      device.platform === workspace.project.platform &&
      device.status === 'device'
  );
  const saveCode = () => {
    const url = URL.createObjectURL(new Blob([code], {type: 'text/plain'}));
    const link = document.createElement('a');
    link.href = url;
    link.download = (inspection.codeId ?? 'recording') + '.vilox.ts';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  };
  return (
    <div className="workflow-page inspector-page">
      {!inspector ? (
        <div className="two-col">
          <Panel title="连接检查器" description="采用当前项目的 App，不重启已有进程。">
            <div className="form">
              <DeviceSelect
                devices={workspace.devices}
                platform={workspace.project.platform}
                value={ready ? workspace.deviceId : ''}
                onChange={workspace.setDeviceId}
              />
              <label>
                App ID
                <input
                  value={workspace.project.appId}
                  onChange={(event) =>
                    workspace.setProject({...workspace.project, appId: event.target.value})
                  }
                />
              </label>
              <label>
                录制标题
                <input value={title} onChange={(event) => setTitle(event.target.value)} />
              </label>
              <button
                className="primary"
                disabled={Boolean(workspace.busy) || !ready || !workspace.project.appId || !title.trim()}
                onClick={() => void inspection.start()}
              >
                连接并开始录制
              </button>
              {workspace.data?.debugSessions
                .filter((session) => session.mode === 'inspector')
                .map((session) => (
                  <button
                    className="secondary"
                    disabled={Boolean(workspace.busy)}
                    key={session.id}
                    onClick={() => void inspection.resume(session.id)}
                  >
                    继续 {session.appId} 的会话
                  </button>
                ))}
            </div>
          </Panel>
          <Panel title="已保存录制">
            <HistoryBrowser
              history={history}
              selected={recording?.id}
              onSelect={(row) => {
                void workspace.run('读取录制', async () => {
                  const value = await call<Recording>('recording.get', {id: row.id});
                  setRecording(value);
                  return value;
                });
              }}
              empty="还没有录制"
            />
          </Panel>
        </div>
      ) : (
        <>
          <div className="inspector-session-bar">
            <div>
              <strong>{inspector.device.name}</strong>
              <code>{inspector.appId}</code>
              <span>{inspector.recordedSteps} 个已确认步骤</span>
            </div>
            <div className="inline-actions">
              <button
                className="secondary"
                disabled={Boolean(workspace.busy) || closeState !== 'idle'}
                onClick={() => void inspection.observe()}
              >
                刷新语义观察
              </button>
              <button
                className="primary"
                disabled={Boolean(workspace.busy) || closeState === 'pending'}
                onClick={() => void inspection.close()}
              >
                {closeState === 'failed' ? '重试关闭' : '完成并关闭'}
              </button>
            </div>
          </div>
          {inspector.requiresObservation && (
            <div className="warning">当前观察不足以继续输入，请刷新观察。{inspector.observationError}</div>
          )}
          {inspection.owner?.outcomeUnknown && (
            <div className="error">上次输入结果未知，后续动作已阻止。请核对设备并关闭会话。</div>
          )}
          {inspection.owner?.pendingBatch && (
            <div className="notice">
              批次仍在结算：已派发 {inspection.owner.pendingBatch.dispatchedSteps} 步，已结束{' '}
              {inspection.owner.pendingBatch.settledSteps} 步。
            </div>
          )}
          {closeState === 'failed' && (
            <div className="warning">关闭尚未完成，预览保持暂停。请重试关闭以确认资源清理。</div>
          )}
          <div className="inspector-workspace">
            <Panel
              title="设备画面"
              className="inspector-screen-pane"
              actions={
                <button
                  className="secondary"
                  disabled={closeState !== 'idle'}
                  onClick={() => setLive((value) => !value)}
                >
                  {live ? '暂停' : '恢复'}
                </button>
              }
            >
              {screenError && <div className="warning">{screenError}</div>}
              {live && waiting && (
                <p className="inline-note">等待新帧{frame?.frame ? '，下方为最近一次接收的画面' : '…'}</p>
              )}
              {live && frame?.frame ? (
                <div className="live-screen">
                  <img
                    src={`data:${frame.frame.mimeType};base64,${frame.frame.screenshot}`}
                    alt="当前设备屏幕"
                  />
                  {frame.frame.viewport &&
                    Number.isFinite(frame.frame.viewport.width) &&
                    Number.isFinite(frame.frame.viewport.height) &&
                    frame.frame.viewport.width > 0 &&
                    frame.frame.viewport.height > 0 && (
                      <svg
                        className="screen-gestures"
                        viewBox={`0 0 ${frame.frame.viewport.width} ${frame.frame.viewport.height}`}
                        preserveAspectRatio="none"
                        aria-hidden="true"
                      >
                        {frame.events?.map((event) =>
                          event.kind === 'tap' &&
                          event.point &&
                          Number.isFinite(event.point.x) &&
                          Number.isFinite(event.point.y) ? (
                            <circle
                              key={event.id}
                              className="screen-tap"
                              cx={event.point.x}
                              cy={event.point.y}
                              r={
                                Math.min(frame.frame!.viewport!.width, frame.frame!.viewport!.height) * 0.025
                              }
                            />
                          ) : event.kind === 'drag' &&
                            event.from &&
                            event.to &&
                            [event.from.x, event.from.y, event.to.x, event.to.y].every(Number.isFinite) ? (
                            <line
                              key={event.id}
                              className="screen-drag"
                              x1={event.from.x}
                              y1={event.from.y}
                              x2={event.to.x}
                              y2={event.to.y}
                            />
                          ) : null
                        )}
                      </svg>
                    )}
                </div>
              ) : (
                <Empty title={live ? '等待设备画面' : '预览已暂停'} />
              )}
              <small>
                {status?.source ?? '尚未取得画面源'}
                {status?.quality?.skippedFrames ? ` · 跳过 ${status.quality.skippedFrames} 帧` : ''}
              </small>
              {status?.activity && (
                <p className="inline-note">
                  {status.activity.cleanupPending
                    ? '画面资源清理待确认'
                    : status.activity.outcomeUnknown
                      ? '操作结果未知'
                      : status.activity.pendingWork
                        ? '设备操作进行中'
                        : status.activity.requiresObservation
                          ? '需要新观察'
                          : '设备会话空闲'}
                </p>
              )}
            </Panel>
            <Panel title="语义元素" className="inspector-elements-pane">
              <div className="element-list">
                {inspector.candidates.map((candidate) => (
                  <button
                    key={candidate.elementId}
                    className={candidate.elementId === elementId ? 'selected' : ''}
                    onClick={() => setElementId(candidate.elementId)}
                  >
                    <span>{candidate.role ?? candidate.className}</span>
                    <strong>
                      {candidate.text || candidate.description || candidate.resourceId || candidate.elementId}
                    </strong>
                  </button>
                ))}
                {!inspector.candidates.length && (
                  <Empty title="当前没有可用语义元素" description="可以刷新观察，或读取当前屏幕文字。" />
                )}
              </div>
              {selected && (
                <div className="candidate-meta">
                  <code>{selected.locatorCode}</code>
                  <small>
                    {selected.elementId} · {selected.bounds.join(', ')}
                  </small>
                </div>
              )}
              <ScreenText
                sessionId={inspector.sessionId}
                allowed={live && closeState === 'idle' && !inspection.owner?.pendingBatch}
              />
            </Panel>
            <Panel title="动作与断言" className="inspector-action-pane">
              <label>
                输入或预期文字
                <input value={text} onChange={(event) => setText(event.target.value)} />
              </label>
              <div className="action-grid">
                <button
                  className="secondary"
                  disabled={blocked || !selected}
                  onClick={() => void inspection.act({type: 'tap', elementId})}
                >
                  点击
                </button>
                <button
                  className="secondary"
                  disabled={blocked || !selected}
                  onClick={() => void inspection.act({type: 'fill', elementId, text})}
                >
                  输入
                </button>
                <button
                  className="secondary"
                  disabled={blocked || !selected}
                  onClick={() => void inspection.act({type: 'expect_visible', elementId, visible: true})}
                >
                  断言可见
                </button>
                <button
                  className="secondary"
                  disabled={blocked || !selected || !text}
                  onClick={() => void inspection.act({type: 'expect_text', elementId, text, negated: false})}
                >
                  断言文本
                </button>
                <button
                  className="secondary"
                  disabled={blocked}
                  onClick={() => void inspection.act({type: 'back'})}
                >
                  返回
                </button>
                <button
                  className="secondary"
                  disabled={blocked}
                  onClick={() => void inspection.act({type: 'swipe', direction: 'up'})}
                >
                  上滑
                </button>
              </div>
              <pre className="json inspector-code-preview">{code}</pre>
            </Panel>
          </div>
        </>
      )}
      {code && (
        <Panel
          title={inspector ? '当前录制' : '录制成果'}
          description={inspector ? '已确认步骤会保存到工作区。' : recording?.title}
        >
          {!inspector && (
            <label className="check">
              <input
                type="checkbox"
                checked={inspection.restartRecording}
                disabled={Boolean(workspace.busy)}
                onChange={(event) => inspection.setRestartRecording(event.target.checked)}
              />
              回放前冷启动目标 App（会重置当前页面状态）
            </label>
          )}
          <div className="inline-actions">
            <button
              className="secondary"
              onClick={() => void workspace.run('复制代码', () => navigator.clipboard.writeText(code))}
            >
              复制代码
            </button>
            <button className="secondary" onClick={saveCode}>
              下载 .vilox.ts
            </button>
            <button
              className="primary"
              disabled={Boolean(inspector) || Boolean(workspace.busy) || !recording || !ready}
              onClick={() => void inspection.runRecording()}
            >
              运行已保存录制
            </button>
          </div>
          {!inspector && <pre className="json">{code}</pre>}
          <small>运行录制前需要明确断言，且目标 App 与平台须匹配当前项目。</small>
        </Panel>
      )}
    </div>
  );
}
