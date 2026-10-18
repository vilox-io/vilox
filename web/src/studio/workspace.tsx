import {createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode} from 'react';
import {ProjectInputSchema, toProjectInput} from '@vilox/wright/project';
import {call} from '../api';
import {initialProject, isStudioTab, type StudioTab} from '../studio-model';
import {usePreferences} from './preferences';
import {createStudioRefresh} from '../../../src/studio-refresh';
import {studioProjects, type StudioProjectIssue} from '../../../src/studio-projects';
import type {Device, ProjectInput, Workspace} from './contracts';

export interface TaskFeedback {
  message: string;
  actions: string[];
}
function feedback(error: unknown): TaskFeedback {
  const object = error && typeof error === 'object' ? error : undefined;
  const actions =
    object && 'nextActions' in object && Array.isArray(object.nextActions) ? object.nextActions : [];
  return {
    message: error instanceof Error ? error.message : String(error),
    actions: actions.flatMap((action: unknown) =>
      action &&
      typeof action === 'object' &&
      'description' in action &&
      typeof action.description === 'string'
        ? [action.description]
        : []
    )
  };
}
function useWorkspaceState() {
  const {preferences, setPreferences, storageError, loaded: preferencesLoaded} = usePreferences();
  const [data, setData] = useState<Workspace>();
  const [devices, setDevices] = useState<Device[]>([]);
  const [projects, setProjects] = useState<ProjectInput[]>([]);
  const [invalidProjects, setInvalidProjects] = useState<StudioProjectIssue[]>([]);
  const [projectsLoaded, setProjectsLoaded] = useState(false);
  const [project, setProject] = useState<ProjectInput>(initialProject);
  const [projectSelection, setProjectSelection] = useState(0);
  const [deviceId, setDeviceId] = useState('');
  const [route, setRoute] = useState<{tab: StudioTab; recordId?: string}>(() => ({
    tab: preferences.rememberPage && isStudioTab(preferences.lastPage) ? preferences.lastPage : 'overview'
  }));
  const [busy, setBusy] = useState(''),
    [error, setError] = useState<TaskFeedback>(),
    [notice, setNotice] = useState('');
  const [connection, setConnection] = useState<'loading' | 'ready' | 'error'>('loading');
  const taskPending = useRef(false),
    loadedProject = useRef(false),
    mounted = useRef(true);
  const refreshOwner = useRef<ReturnType<typeof createStudioRefresh>>(undefined);
  refreshOwner.current ??= createStudioRefresh({
    mounted: () => mounted.current,
    readOverview: () => call<Workspace>('workspace.overview', {limit: 20}),
    readInventory: async () => {
      const [inventoryDevices, inventoryProjects] = await Promise.all([
        call<Device[]>('devices'),
        call<unknown>('project.list')
      ]);
      return {devices: inventoryDevices, ...studioProjects(inventoryProjects)};
    },
    overview: (overview) => {
      setData(overview);
      setConnection('ready');
    },
    inventory: (inventory) => {
      setDevices(inventory.devices);
      setProjects(inventory.projects);
      setInvalidProjects(inventory.invalidProjects);
      setProjectsLoaded(true);
    },
    failed: () => setConnection('error')
  });
  const refresh = useCallback((inventory = false) => refreshOwner.current!.refresh(inventory), []);
  useEffect(() => {
    if (!preferencesLoaded || !projectsLoaded || loadedProject.current) return;
    loadedProject.current = true;
    const selected = projects.find((item) => item.id === preferences.projectId) ?? projects[0];
    if (selected) setProject(selected);
    setRoute({tab: preferences.rememberPage ? preferences.lastPage : 'overview'});
  }, [preferencesLoaded, projectsLoaded, projects, preferences]);
  useEffect(() => {
    let disposed = false;
    mounted.current = true;
    void refresh(true).catch((cause) => {
      if (!disposed && mounted.current) setError(feedback(cause));
    });
    return () => {
      disposed = true;
      mounted.current = false;
      refreshOwner.current!.invalidate();
    };
  }, []);
  const active = Boolean(
    busy ||
      data?.activeOperations.length ||
      data?.pendingCleanup.some((item) => !item.canRetry) ||
      data?.debugSessions.some((session) => session.pendingBatch)
  );
  useEffect(() => {
    if (!active) return;
    let disposed = false,
      timer: ReturnType<typeof setTimeout>;
    const update = async () => {
      try {
        await refresh();
      } catch (cause) {
        if (!disposed) setError(feedback(cause));
      }
      if (!disposed) timer = setTimeout(update, 1000);
    };
    timer = setTimeout(update, 250);
    return () => {
      disposed = true;
      clearTimeout(timer);
    };
  }, [active, refresh]);
  const run = useCallback(
    async <T,>(
      label: string,
      task: () => Promise<T>,
      options: {refreshInventory?: boolean} = {}
    ): Promise<T | undefined> => {
      if (taskPending.current) return;
      taskPending.current = true;
      setBusy(label);
      setError(undefined);
      setNotice('');
      try {
        const value = await task();
        if (mounted.current) setNotice(label + '完成');
        try {
          await refresh(options.refreshInventory);
        } catch (cause) {
          if (mounted.current)
            setError({
              message: '操作已完成，工作区状态刷新失败：' + feedback(cause).message,
              actions: ['使用刷新读取结果后再决定下一步。']
            });
        }
        return value;
      } catch (cause) {
        if (mounted.current) setError(feedback(cause));
        return undefined;
      } finally {
        taskPending.current = false;
        if (mounted.current) setBusy('');
      }
    },
    [refresh]
  );
  const navigate = useCallback(
    (tab: StudioTab, recordId?: string) => {
      setRoute({tab, recordId});
      setPreferences((value) => ({...value, lastPage: tab}));
    },
    [setPreferences]
  );
  const chooseProject = useCallback(
    (selected: ProjectInput) => {
      setProject(selected);
      loadedProject.current = true;
      setDeviceId('');
      setProjectSelection((value) => value + 1);
      setRoute((value) => ({tab: value.tab}));
      setNotice('');
      setError(undefined);
      setPreferences((value) => ({...value, projectId: selected.id}));
    },
    [setPreferences]
  );
  const saveProject = useCallback(async () => {
    const saved = await run('保存项目', () =>
      call<import('@vilox/wright/project').Project>('project.save', ProjectInputSchema.parse(project))
    );
    if (saved) {
      const value = toProjectInput(saved);
      setProject(value);
      setProjects((current) => [value, ...current.filter((item) => item.id !== value.id)]);
      setPreferences((current) => ({...current, projectId: value.id}));
    }
    return saved;
  }, [project, run, setPreferences]);
  const selectedDevice = devices.find((device) => device.id === deviceId);
  return {
    data,
    devices,
    projects,
    invalidProjects,
    project,
    projectSelection,
    setProject,
    chooseProject,
    saveProject,
    deviceId,
    setDeviceId,
    selectedDevice,
    route,
    navigate,
    busy,
    run,
    error,
    notice,
    connection,
    refresh,
    preferences,
    setPreferences,
    storageError,
    dismiss: () => {
      setError(undefined);
      setNotice('');
    }
  };
}
export type StudioWorkspace = ReturnType<typeof useWorkspaceState>;
const WorkspaceContext = createContext<StudioWorkspace | undefined>(undefined);
export function WorkspaceProvider({children}: {children: ReactNode}) {
  const value = useWorkspaceState();
  return <WorkspaceContext.Provider value={value}>{children}</WorkspaceContext.Provider>;
}
export function useWorkspace() {
  const value = useContext(WorkspaceContext);
  if (!value) throw new Error('Studio workspace is not mounted');
  return value;
}
