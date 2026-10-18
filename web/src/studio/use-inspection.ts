import {useEffect, useRef, useState} from 'react';
import {ProjectInputSchema} from '@vilox/wright/project';
import {call} from '../api';
import {ScreenPreview, withoutInspectorPixels, type ScreenPreviewState} from '../screen-preview';
import {useWorkspace} from './workspace';
import type {InspectorState, InspectorClose, InspectorCommand, Recording, SuiteExecution} from './contracts';

export function useInspection() {
  const workspace = useWorkspace(),
    {data, project, deviceId, run, refresh, navigate} = workspace;
  const [inspector, setInspector] = useState<InspectorState>(),
    [recording, setRecording] = useState<Recording>();
  const [title, setTitle] = useState('录制的移动测试'),
    [restartRecording, setRestartRecording] = useState(false),
    [elementId, setElementId] = useState(''),
    [text, setText] = useState('');
  const [live, setLive] = useState(true),
    [frame, setFrame] = useState<ScreenPreviewState>(),
    [status, setStatus] = useState<ScreenPreviewState>(),
    [screenError, setScreenError] = useState(''),
    [waiting, setWaiting] = useState(false);
  const [closeState, setCloseState] = useState<'idle' | 'pending' | 'failed'>('idle');
  const preview = useRef<ScreenPreview>(undefined);
  preview.current ??= new ScreenPreview({
    request: (input) => call<ScreenPreviewState>('debug.screen', input),
    pixels: setFrame,
    status: setStatus,
    error: setScreenError,
    waiting: setWaiting,
    halted: () => {
      setLive(false);
      void refresh().catch(() => {});
    }
  });
  const accept = (value: InspectorState) => {
    setInspector(withoutInspectorPixels(value));
    setElementId((current) =>
      value.candidates.some((candidate) => candidate.elementId === current)
        ? current
        : (value.candidates[0]?.elementId ?? '')
    );
  };
  useEffect(() => {
    void preview.current!.configure(inspector?.sessionId, live);
  }, [inspector?.sessionId, live]);
  useEffect(
    () => () => {
      void preview.current!.configure(undefined, false);
    },
    []
  );
  useEffect(() => {
    if (!inspector || !data) return;
    const summary = data.recordings?.find((item) => item.id === inspector.sessionId && item.closed);
    if (summary && !data.debugSessions.some((session) => session.id === inspector.sessionId)) {
      const sessionId = inspector.sessionId;
      preview.current!.retireSession(sessionId);
      setInspector(undefined);
      setElementId('');
      void call<Recording>('recording.get', {id: sessionId})
        .then((value) => setRecording(value))
        .catch((cause) => setScreenError(cause instanceof Error ? cause.message : String(cause)));
    }
  }, [data, inspector?.sessionId]);
  const resume = (sessionId: string) =>
    run('恢复检查器', async () => {
      const value = await call<InspectorState>('inspector.observe', {sessionId});
      accept(value);
      setCloseState('idle');
      setLive(true);
      setRecording(undefined);
      return value;
    });
  const start = () =>
    run('启动检查器', async () => {
      const value = await call<InspectorState>('inspector.start', {
        deviceId,
        appId: project.appId,
        restartApp: false,
        title
      });
      accept(value);
      setCloseState('idle');
      setLive(true);
      setRecording(undefined);
      return value;
    });
  const observe = () =>
    run('刷新语义观察', async () => {
      if (!inspector) throw new Error('检查器尚未连接');
      const value = await call<InspectorState>('inspector.observe', {
        sessionId: inspector.sessionId,
        screenshot: false,
        tree: true
      });
      accept(value);
      return value;
    });
  const act = (command: InspectorCommand) =>
    run('执行并录制', async () => {
      if (!inspector) throw new Error('检查器尚未连接');
      const value = await call<InspectorState>('inspector.act', {sessionId: inspector.sessionId, command});
      accept(value);
      return value;
    });
  const close = () =>
    run('关闭检查器', async () => {
      if (!inspector) throw new Error('检查器尚未连接');
      const sessionId = inspector.sessionId;
      setCloseState('pending');
      setLive(false);
      try {
        const value = await preview.current!.closeSession(sessionId, () =>
          call<InspectorClose>('inspector.close', {sessionId})
        );
        setRecording(value.recording);
        setInspector(undefined);
        setFrame(undefined);
        setElementId('');
        setCloseState('idle');
        return value;
      } catch (cause) {
        setCloseState('failed');
        throw cause;
      }
    });
  const runRecording = () =>
    run('运行录制用例', async () => {
      if (!recording) throw new Error('请先选择录制');
      const result = await call<SuiteExecution>('recording.run', {
        id: recording.id,
        deviceId,
        restartApp: restartRecording,
        project: ProjectInputSchema.parse(project)
      });
      const reportId = result.report.tests
        .flatMap((test) => test.attempts)
        .find((attempt) => attempt.reportId)?.reportId;
      if (reportId) navigate('reports', reportId);
      return result;
    });
  const owner = data?.debugSessions.find((session) => session.id === inspector?.sessionId);
  const blocked = Boolean(
    workspace.busy ||
      closeState !== 'idle' ||
      inspector?.requiresObservation ||
      inspector?.outcomeUnknown ||
      owner?.outcomeUnknown ||
      owner?.pendingBatch
  );
  return {
    workspace,
    inspector,
    recording,
    setRecording,
    title,
    setTitle,
    restartRecording,
    setRestartRecording,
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
    start,
    resume,
    observe,
    act,
    close,
    runRecording,
    owner,
    blocked,
    selected: inspector?.candidates.find((candidate) => candidate.elementId === elementId),
    code: inspector?.generatedCode ?? recording?.generatedCode ?? '',
    codeId: inspector?.recordingId ?? recording?.id
  };
}
