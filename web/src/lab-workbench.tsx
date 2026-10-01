import AppFilesPanel from './app-files-panel';
import AppLogsPanel from './app-logs-panel';
import React, { lazy, Suspense, useEffect, useRef, useState } from 'react';
import { api, upload } from './api';
import { Badge, Frame, Icon, WorkChecks, VersionResults } from './work-components';
import ClientSettings from './client-settings';
import ProxyRecovery from './proxy-recovery';
import CaptureRuleDialog from './capture-rule-dialog';
import NetworkInterceptionNotice from './network-interception-notice';
import WebViewPanel from './webview-panel';
import { preferredDeviceId } from '../../src/device-choice';
import { parseExactJSON, stringifyExactJSON } from '../../src/exact-json';
import type { Device, MockRule, Project } from '../../src/contracts';
import type { MockDocument, DocumentContent, DocumentSelection } from '../../src/mock-document-contract';
import { DocumentEditorModels, documentEditorModelKey } from './document-editor-models';

const JsonEditor = lazy(() => import('./json-editor'));
type RuleSummary = Omit<MockDocument, 'rules' | 'source' | 'hash'> & { ruleCount: number; endpoints: { host: string; path: string; protocol: string }[] };
interface SavedEditorValue { title: string; folder: string; starred: boolean; texts: string[]; }
interface EditorTab { document: MockDocument; texts: string[]; original: SavedEditorValue; ruleIndex: number; changed: boolean; editVersion: number; }
interface DraftClearIntent { baseRevision: number; inFlight?: Promise<boolean>; }
function hasUnsavedChanges(tab: EditorTab): boolean {
  return tab.document.title !== tab.original.title || tab.document.folder !== tab.original.folder || tab.document.starred !== tab.original.starred
    || tab.texts.length !== tab.original.texts.length || tab.texts.some((text, index) => text !== tab.original.texts[index]);
}
const contentOf = ({ id, projectId, revision, hash, updatedAt, ...content }: MockDocument): DocumentContent => content;
function download(name: string, data: unknown) {
  const url = URL.createObjectURL(new Blob([stringifyExactJSON(data, 2)], { type: 'application/json' }));
  const a = document.createElement('a'); a.href = url; a.download = name; a.click(); URL.revokeObjectURL(url);
}

export default function LabWorkbench() {
  const [workspace, setWorkspace] = useState<any>({ projects: [], works: [], scenarios: [] });
  const [projectId, setProjectId] = useState(''), [devices, setDevices] = useState<Device[]>([]), [deviceId, setDeviceId] = useState('');
  const [view, setView] = useState<'lab' | 'verify' | 'results'>('lab');
  const [documents, setDocuments] = useState<RuleSummary[]>([]), [tabs, setTabs] = useState<EditorTab[]>([]), [selected, setSelected] = useState('');
  const [search, setSearch] = useState(''), [busy, setBusy] = useState(''), [error, setError] = useState(''), [notice, setNotice] = useState('');
  const [work, setWork] = useState<any>(), [traffic, setTraffic] = useState<any>(), [flow, setFlow] = useState<any>(), [flowQuery, setFlowQuery] = useState('');
  const [activation, setActivation] = useState<any>(), [enabled, setEnabled] = useState<DocumentSelection[]>([]), [preview, setPreview] = useState<any>();
  const [goal, setGoal] = useState(''), [sources, setSources] = useState<any[]>([]), [samples, setSamples] = useState<any[]>([]), [account, setAccount] = useState(false);
  const [regressionSetup, setRegressionSetup] = useState(false), [pool, setPool] = useState<string[]>([]);
  const [settings, setSettings] = useState(false), [newRule, setNewRule] = useState(false), [fieldPanel, setFieldPanel] = useState(false);
  const [captureSource,setCaptureSource]=useState<{flow:any;runId:string;projectId:string}>();
  useEffect(()=>setCaptureSource(undefined),[projectId]);
  const [flowPart, setFlowPart] = useState('responseJson'), [history, setHistory] = useState<{ documentId: string; revision: number; data: any }>();
  const files = useRef<HTMLInputElement>(null), ticket = useRef(0), workRequest = useRef(0), workSelection = useRef<string | undefined>(undefined);
  const trafficRequest=useRef(0),flowQueryRef=useRef(flowQuery);flowQueryRef.current=flowQuery;
  const [runState, setRunState] = useState<any>();
  const actionSequence = useRef(0), activeActions = useRef(new Map<number, string>()), documentOpenSequence = useRef(0), historyRequest = useRef(0);
  const draftRevisions = useRef(new Map<string, number>()), draftQueues = useRef(new Map<string, Promise<unknown>>()), draftBlocked = useRef(new Set<string>());
  const dirtyDrafts = useRef(new Map<string, number>());
  const pendingDraftClears = useRef(new Map<string, DraftClearIntent>()), draftAcknowledgements = useRef(new Map<string, string>());
  const projectIdRef = useRef(projectId);
  const editorModels = useRef<DocumentEditorModels | null>(null);
  if (!editorModels.current) editorModels.current = new DocumentEditorModels();
  projectIdRef.current = projectId;
  const project: Project | undefined = workspace.projects.find((p: Project) => p.id === projectId);
  const networkReady = project?.platform === 'android';
  const device = devices.find(d => d.id === deviceId && d.platform === project?.platform && d.status === 'device');
  const tab = tabs.find(t => t.document.id === selected);
  const currentDocument = tab ? { id: tab.document.id, revision: tab.document.revision } : undefined;
  const editorModelKey = tab ? documentEditorModelKey(tab.document.id, tab.document.rules[tab.ruleIndex]!.id) : undefined;
  const currentDocumentRef = useRef<{ id: string; revision: number } | undefined>(currentDocument);
  currentDocumentRef.current = currentDocument;
  const entry = work?.entries?.at(-1), runId = entry?.kind === 'debug' ? entry.id : undefined;
  const capturing = !!runId && work?.current?.status === 'running';
  const sceneRunId = runId ?? work?.current?.liveRunIds?.at(-1) ?? work?.current?.runIds?.at(-1);
  const visibleRun = runState?.workId === work?.id && runState?.run?.id === sceneRunId ? runState : undefined;
  const sceneRunning = visibleRun?.run.status === 'running';
  const frame = preview?.runId === sceneRunId ? preview : undefined;
  const lastImage = visibleRun?.events.filter((e: any) => e.type === 'observation' && e.data?.screenshot).at(-1)?.data.screenshot;
  const active = capturing || work?.status === 'running';
  const works = workspace.works.filter((w: any) => w.projectId === projectId);

  async function action(label: string, fn: () => Promise<void>) {
    const request = ++actionSequence.current;
    activeActions.current.set(request, label);
    setBusy(label); setError(''); setNotice('');
    try { await fn(); } catch (e: any) { setError(e.message); } finally {
      activeActions.current.delete(request);
      setBusy([...activeActions.current.values()].at(-1) ?? '');
    }
  }
  async function refresh() {
    await api('bilibili.workspace');
    const data = await api('workspace.state'); setWorkspace(data);
    setProjectId(old => old || data.projects.find((p: Project) => p.platform === 'android')?.id || data.projects[0]?.id || '');
    return data;
  }
  async function refreshDocumentLibrary(forProjectId: string) {
    const current = await api('lab.documents', { projectId: forProjectId });
    if (projectIdRef.current === forProjectId) setDocuments(current);
  }
  async function loadDocuments() { if (projectId) await refreshDocumentLibrary(projectId); }
  function selectWork(value: any) { workSelection.current = value?.id; workRequest.current++; setWork(value); }
  async function loadWork(id: string, refreshOnly = false) {
    if (refreshOnly && workSelection.current !== id) return;
    if (!refreshOnly) workSelection.current = id;
    const request = ++workRequest.current, project = projectIdRef.current;
    const current = () => request === workRequest.current && project === projectIdRef.current && workSelection.current === id;
    const value = await api('work.get', { id });
    if (!current()) return value;
    setWork(value);
    const last = value.entries.at(-1);
    const sceneId = last?.kind === 'debug' ? last.id : value.current?.liveRunIds?.at(-1) ?? value.current?.runIds?.at(-1);
    const trafficTicket=++trafficRequest.current,trafficQuery=flowQueryRef.current;
    const [run, t, a] = await Promise.all([
      sceneId ? api('run.get', { runId: sceneId }) : undefined,
      last?.kind === 'debug' ? api('debug.traffic', { runId: last.id, query: trafficQuery }) : undefined,
      last?.kind === 'debug' ? api('lab.activation', { runId: last.id }) : undefined,
    ]);
    if (!current()) return value;
    setRunState(run ? {...run, workId:id} : undefined);
    if(trafficTicket===trafficRequest.current&&trafficQuery===flowQueryRef.current)setTraffic(t); setActivation(a);
    setEnabled(a?.status === 'active' || a?.status === 'unknown' ? a.selections : []);
    if (run?.run.status === 'running') {
      const result = await api('run.preview', { runId: sceneId }).catch((e: Error) => ({available:false, reason:e.message}));
      if (current()) setPreview({...result, runId:sceneId});
    } else setPreview(undefined);
    return value;
  }
  useEffect(() => { void action('连接工作台', async () => { await refresh(); setDevices(await api('devices')); }); }, []);
  useEffect(() => () => { editorModels.current?.disposeAll(); }, []);
  useEffect(() => {
    setDeviceId(old => work?.current?.status === 'running' && work.device?.platform === project?.platform && work.device?.id
      ? work.device.id : project ? preferredDeviceId(devices, project.platform, old, project.deviceId ?? '') : '');
  }, [devices, projectId, work?.current?.status, work?.device?.id]);
  useEffect(() => { void loadDocuments().catch(e => setError(e.message)); }, [projectId]);
  useEffect(()=>{
    const request=++trafficRequest.current;
    if(!runId)return;
    const selectedWork=workSelection.current,selectedProject=projectIdRef.current;
    let disposed=false;
    const timer=setTimeout(()=>{
      void api('debug.traffic',{runId,query:flowQuery}).then(value=>{
        if(!disposed&&request===trafficRequest.current&&selectedWork===workSelection.current&&selectedProject===projectIdRef.current)setTraffic(value);
      },(e:Error)=>{if(!disposed&&request===trafficRequest.current&&selectedWork===workSelection.current&&selectedProject===projectIdRef.current)setError(e.message);});
    },200);
    return()=>{disposed=true;clearTimeout(timer);};
  },[runId,flowQuery,projectId]);
  useEffect(() => {
    if (!active || !work?.id) return;
    let disposed = false, timer: ReturnType<typeof setTimeout>;
    const tick = async () => {
      try { await loadWork(work.id, true); if (workSelection.current === work.id) await refresh(); }
      catch (e: any) { if (!disposed) setError(e.message); }
      finally { if (!disposed) timer = setTimeout(tick, 2000); }
    };
    timer = setTimeout(tick, 1000);
    return () => { disposed = true; clearTimeout(timer); };
  }, [work?.id, active, flowQuery]);
  useEffect(() => { workRequest.current++; setRunState(undefined); setPreview(undefined); setTraffic(undefined); setActivation(undefined); }, [projectId]);

  async function openDocument(id: string) {
    const request = ++documentOpenSequence.current;
    if (!tabs.some(t => t.document.id === id)) {
      const clearIntent = pendingDraftClears.current.get(id);
      if (clearIntent && !await flushDraftClear(id, clearIntent)) {
        if (request === documentOpenSequence.current) throw Error('未能确认旧草稿已清除，请重试打开文档');
        return;
      }
      let d: MockDocument, draft: any;
      try { [d, draft] = await Promise.all([api('lab.document', { id }), api('lab.draft', { id })]); }
      catch (e) { if (request !== documentOpenSequence.current) return; throw e; }
      if (request !== documentOpenSequence.current) return;
      draftRevisions.current.set(id, draft.revision);
      const savedTexts = d.rules.map(r => stringifyExactJSON(r.body, 2));
      const restored = draft.baseRevision === d.revision && Array.isArray(draft.payload?.texts) && draft.payload.texts.length === d.rules.length && draft.payload.texts.every((t: unknown) => typeof t === 'string') ? draft.payload : undefined;
      if (draft.payload && !restored) setNotice('旧草稿对应历史版本，未覆盖当前文档；可从历史版本核对。');
      if (restored) setNotice('已恢复未保存的编辑草稿');
      const edited = restored ? { ...d, title: typeof restored.title === 'string' ? restored.title : d.title, folder: typeof restored.folder === 'string' ? restored.folder : d.folder, starred: restored.starred === true } : d;
      const original = { title: d.title, folder: d.folder, starred: d.starred, texts: savedTexts };
      const next: EditorTab = { document: edited, texts: restored?.texts ?? savedTexts, original, ruleIndex: 0, changed: false, editVersion: 0 };
      next.changed = hasUnsavedChanges(next);
      setTabs(old => old.some(t => t.document.id === id) ? old : [...old, next]);
    }
    if (request !== documentOpenSequence.current) return;
    setSelected(id); setFlow(undefined); historyRequest.current++; setHistory(undefined); setView('lab');
  }
  function selectTab(id: string) {
    documentOpenSequence.current++; historyRequest.current++;
    setSelected(id); setFlow(undefined); setHistory(undefined);
  }
  function changeTab(change: (t: EditorTab) => EditorTab) {
    setTabs(all => all.map(t => {
      if (t.document.id !== selected) return t;
      const updated = change(t), next = { ...updated, changed: false, editVersion: t.editVersion + 1 };
      next.changed = hasUnsavedChanges(next);
      return next;
    }));
  }
  function persistDraft(id: string, baseRevision: number, payload: unknown): Promise<boolean> {
    if (draftBlocked.current.has(id)) return Promise.resolve(false);
    const fingerprint = JSON.stringify([baseRevision, payload]);
    const operation = (draftQueues.current.get(id) ?? Promise.resolve()).catch(() => {}).then(async () => {
      if (draftBlocked.current.has(id)) return false;
      if (draftAcknowledgements.current.get(id) === fingerprint) return true;
      try {
        const result = await api('lab.draft.save', { id, baseRevision, revision: draftRevisions.current.get(id) ?? 0, payload });
        draftRevisions.current.set(id, result.revision);
        draftAcknowledgements.current.set(id, fingerprint);
        return true;
      } catch (e: any) { draftBlocked.current.add(id); setError(e.message); return false; }
    });
    draftQueues.current.set(id, operation); return operation;
  }
  function flushDraftClear(id: string, intent: DraftClearIntent): Promise<boolean> {
    if (pendingDraftClears.current.get(id) !== intent) return Promise.resolve(false);
    if (intent.inFlight) return intent.inFlight;
    const operation = (async () => {
      await (draftQueues.current.get(id) ?? Promise.resolve());
      if (pendingDraftClears.current.get(id) !== intent) return false;
      if (draftAcknowledgements.current.get(id) === JSON.stringify([intent.baseRevision, null])) {
        pendingDraftClears.current.delete(id);
        return true;
      }
      const acknowledged = await persistDraft(id, intent.baseRevision, null);
      if (acknowledged && pendingDraftClears.current.get(id) === intent) pendingDraftClears.current.delete(id);
      return acknowledged;
    })().finally(() => { if (intent.inFlight === operation) intent.inFlight = undefined; });
    intent.inFlight = operation;
    return operation;
  }
  useEffect(() => {
    const previousDrafts = dirtyDrafts.current;
    const currentDrafts = new Map<string, number>();
    const writes: { id: string; revision: number; payload: unknown }[] = [];
    for (const t of tabs.filter(t => t.changed)) {
      const payload = { texts: t.texts, title: t.document.title, folder: t.document.folder, starred: t.document.starred };
      const fingerprint = JSON.stringify([t.document.revision, payload]);
      currentDrafts.set(t.document.id, t.document.revision);
      pendingDraftClears.current.delete(t.document.id);
      if (draftAcknowledgements.current.get(t.document.id) !== fingerprint) {
        writes.push({ id: t.document.id, revision: t.document.revision, payload });
      }
    }
    for (const [id, previousRevision] of previousDrafts) {
      if (currentDrafts.has(id)) continue;
      const baseRevision = tabs.find(t => t.document.id === id)?.document.revision ?? previousRevision;
      const pending = pendingDraftClears.current.get(id);
      if (!pending || pending.baseRevision !== baseRevision) pendingDraftClears.current.set(id, { baseRevision });
    }
    dirtyDrafts.current = currentDrafts;
    const clears = [...pendingDraftClears.current];
    if (!clears.length && !writes.length) return;
    const timer = setTimeout(() => {
      for (const [id, intent] of clears) void flushDraftClear(id, intent);
      for (const write of writes) void persistDraft(write.id, write.revision, write.payload);
    }, 700);
    return () => clearTimeout(timer);
  }, [tabs]);
  async function saveTab(apply = false) {
    if (!tab) return;
    const content = contentOf(tab.document);
    content.rules = content.rules.map((r, i) => ({ ...r, body: parseExactJSON(tab.texts[i]!, false) }));
    await (draftQueues.current.get(tab.document.id) ?? Promise.resolve());
    const saved: MockDocument = await api('lab.save', { id: tab.document.id, revision: tab.document.revision, content });
    setTabs(all => all.map(t => {
      if (t.document.id !== saved.id) return t;
      const current = t.editVersion === tab.editVersion ? { ...t, document: saved } : { ...t, document: { ...saved, title: t.document.title, folder: t.document.folder, starred: t.document.starred } };
      const next = { ...current, original: { title: saved.title, folder: saved.folder, starred: saved.starred, texts: tab.texts }, changed: false };
      next.changed = hasUnsavedChanges(next);
      return next;
    }));
    await persistDraft(saved.id, saved.revision, null);
    await loadDocuments(); setNotice(`已保存 v${saved.revision}，历史版本保持不变`);
    if (apply) {
      if (!capturing) throw Error('数据已保存。请先开始现场，再激活到设备。');
      await applySelections([...enabled.filter(s => s.documentId !== saved.id), { documentId: saved.id, revision: saved.revision }]);
    }
  }
  useEffect(() => {
    const key = (e: KeyboardEvent) => { if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's' && tab) { e.preventDefault(); if (!busy) void action('保存数据', () => saveTab(false)); } };
    window.addEventListener('keydown', key); return () => window.removeEventListener('keydown', key);
  }, [tabs, selected, busy, capturing, enabled]);

  async function applySelections(selections: DocumentSelection[]) {
    if (!runId || !capturing) throw Error('请先开始现场');
    if (activation?.status === 'unknown' && selections.length) throw Error('请先核对当前生效数据；状态不明时仍可停用全部 Mock');
    const current = await api('lab.activate', { runId, selections });
    setActivation(current); setEnabled(current.status === 'active' ? current.selections : []); await loadWork(work.id);
  }
  async function startCapture() {
    if (!networkReady) throw Error('当前仅 Android 支持实时抓包与 Mock 现场；该平台可执行界面验证');
    if (!device) throw Error('请连接并选择 Android 设备；数据仍可离线编辑');
    const w = await api('work.create', { projectId, kind: 'mock', goal: '日常调试现场', device, authorizeTaskTools: true });
    selectWork(w); setEnabled([]); setFlow(undefined); await loadWork(w.id); await refresh();
  }
  async function selectFlow(row: any) {
    const current = ++ticket.current;
    const value = await api('run.flow', { runId, flowId: row.id });
    if (ticket.current === current) { documentOpenSequence.current++; historyRequest.current++; setFlow(value); setSelected(''); setHistory(undefined); setFlowPart('responseJson'); }
  }
  async function attach(input: FileList | null) {
    for (const file of Array.from(input ?? [])) {
      if (file.name.endsWith('.json')) {
        const text = await file.text(), data = parseExactJSON(text, false);
        if (data?.format === 'mtest-documents-v1') { await api('lab.import', { projectId, bundle: data }); await loadDocuments(); setNotice('规则包已导入，尚未激活'); }
        else { const sample = await api('sample.import', { projectId, name: file.name, text }); setSamples(all => [...all, sample]); setView('verify'); }
      } else { const source = await upload(file); setSources(all => [...all, source]); setView('verify'); }
    }
  }
  async function verify() {
    if (!networkReady && samples.length) throw Error('该平台尚未接通 Mock；请移除 JSON 测试数据后运行界面验证');
    const selections = networkReady ? enabled.length ? enabled : tab ? [{ documentId: tab.document.id, revision: tab.document.revision }] : [] : [];
    if (tab?.changed && selections.some(s => s.documentId === tab.document.id)) throw Error('当前规则还有未保存修改，请先保存再验证');
    const scenario = selections.length ? await api('lab.materialize', { projectId, selections }) : undefined;
    const input = { goal, seedScenarioIds: scenario ? [scenario.id] : [] };
    const w = capturing && !sources.length && !samples.length ? await api('work.verify', { id: work.id, ...input })
      : await api('work.create', { projectId, kind: 'verify', ...input, device, sourceIds: sources.map(s => s.sourceId), sampleIds: samples.map(s => s.id), captureNetwork: networkReady, allowAccountActions: account, authorizeTaskTools: true });
    selectWork(w); setView('results'); await refresh();
  }
  async function runWork(command: string) { await api(`work.${command}`, { id: work.id, device }); await loadWork(work.id); await refresh(); }
  function switchProject(id: string, platform?: Project['platform']) {
    if (tabs.some(t => t.changed)) throw Error('请先保存当前规则修改，再切换客户端环境');
    documentOpenSequence.current++; historyRequest.current++; editorModels.current?.disposeAll();
    setProjectId(id); setDeviceId(''); selectWork(undefined); setTabs([]); setSelected(''); setHistory(undefined);
    setSources([]); setSamples([]); setEnabled([]); setFlow(undefined); setView(platform === 'android' ? 'lab' : 'verify');
  }
  const folders = [...new Set(documents.filter(d => !search || [d.title, d.folder, ...d.tags, ...d.endpoints.map(e => e.path)].join(' ').toLowerCase().includes(search.toLowerCase())).map(d => d.folder))];

  return <div className="lab-shell">
    <nav className="lab-rail" aria-label="工作台导航"><div className="lab-logo">V</div>{([['lab', 'network', '调试现场'], ['verify', 'spark', '自动验证'], ['results', 'history', '运行结果']] as const).map(([id, icon, title]) => <button key={id} className={view === id ? 'selected' : ''} onClick={() => setView(id)} title={title}><Icon name={icon}/><span>{title}</span></button>)}<button className="lab-settings" onClick={() => setSettings(true)} title="工作空间设置"><Icon name="settings"/><span>设置</span></button></nav>
    <header className="lab-top"><strong>Vela <small>哔哩哔哩广告验证</small></strong><select aria-label="工作环境" value={projectId} onChange={e => { const next=workspace.projects.find((p: Project)=>p.id===e.target.value);if(next)try{switchProject(next.id,next.platform)}catch(error:any){setError(error.message)} }} disabled={active || tabs.some(t => t.changed)}>{workspace.projects.map((p: Project) => <option key={p.id} value={p.id}>{p.name}</option>)}</select><select aria-label="测试设备" value={deviceId} disabled={active} onChange={e => setDeviceId(e.target.value)}><option value="">离线准备 · 未选择设备</option>{devices.filter(d => d.platform === project?.platform).map(d => <option key={d.id} value={d.id}>{d.name} · {d.status === 'device' ? '已连接' : d.status}</option>)}</select><button className="icon-button" title="刷新设备和工作空间" onClick={() => void action('刷新', async () => { setDevices(await api('devices')); await refresh(); await loadDocuments(); })}><Icon name="refresh"/></button><span className="lab-top-spacer"/><span className="lab-connection">本地工作空间</span>{networkReady ? capturing ? <button onClick={() => void action('结束现场', () => runWork('finish'))} disabled={!!busy}><Icon name="pause"/>结束抓包</button> : <button className="primary" onClick={() => void action('连接现场', startCapture)} disabled={!!busy || !device || active}><Icon name="play"/>开始现场</button> : <span className="lab-connection">仅界面验证 · 暂无抓包与 Mock</span>}</header>
    {(error || notice || busy) && <div className={'lab-banner ' + (error ? 'error' : '')} role={error ? 'alert' : 'status'}><span>{error || busy || notice}</span>{error && <button onClick={() => setError('')} aria-label="关闭提示"><Icon name="close" size={14}/></button>}</div>}
    <aside className="lab-browser"><div className="lab-section-title"><span>数据工作区</span><button className="icon-button" title="新建响应规则" onClick={() => setNewRule(true)}><Icon name="plus" size={16}/></button></div><input aria-label="搜索规则" placeholder="搜索场景、接口、规则…" value={search} onChange={e => setSearch(e.target.value)}/><div className="lab-rule-tree">{folders.map(folder => <details key={folder} open><summary><Icon name="folder" size={15}/>{folder || '未分组'}<small>{documents.filter(d => d.folder === folder).length}</small></summary>{documents.filter(d => d.folder === folder && (!search || [d.title, ...d.tags, ...d.endpoints.map(e => e.path), folder].join(' ').toLowerCase().includes(search.toLowerCase()))).map(d => <button key={d.id} className={'lab-rule ' + (selected === d.id ? 'selected' : '')} onClick={() => void action('读取数据', () => openDocument(d.id))}><span className={'rule-status ' + (enabled.some(s => s.documentId === d.id) && capturing ? 'active' : '')}/><div><strong>{d.starred ? '★ ' : ''}{d.title}</strong><small>{d.endpoints[0]?.path}</small></div><em>v{d.revision}</em></button>)}</details>)}{!documents.length && <div className="lab-empty-small">从真实请求保存规则，或新建、导入已有数据。编辑无需连接设备。</div>}</div><button className="lab-import" onClick={() => files.current?.click()}><Icon name="file" size={15}/>导入数据或测试材料</button><div className="lab-section-title"><span>最近工作</span></div><div className="lab-recent">{works.slice(0, 12).map((w: any) => <button key={w.id} onClick={() => void action('读取工作', async () => { await loadWork(w.id); setView(w.kind === 'mock' ? 'lab' : 'results'); })}><span>{w.title}</span><Badge value={w.status}/></button>)}</div></aside>
    <main className="lab-main">
      {view === 'lab' && <><div className="lab-tabs"><button className={!selected ? 'selected' : ''} onClick={() => selectTab('')}>实时流量 <small>{traffic?.total ?? 0}</small></button>{tabs.map(t => <button key={t.document.id} className={selected === t.document.id ? 'selected' : ''} onClick={() => selectTab(t.document.id)}>{t.changed ? '● ' : ''}{t.document.title}<span onClick={e => { e.stopPropagation(); if (t.changed) { setError('请先保存修改再关闭文档'); return; } editorModels.current?.disposeDocument(t.document.id); setTabs(all => all.filter(v => v.document.id !== t.document.id)); if (selected === t.document.id) { documentOpenSequence.current++; historyRequest.current++; setSelected(''); setHistory(undefined); } }} role="button" aria-label={'关闭 ' + t.document.title}>×</span></button>)}</div>
        {tab ? <><div className="lab-document-toolbar"><input aria-label="规则名称" value={tab.document.title} onChange={e => changeTab(t => ({ ...t, changed: true, document: { ...t.document, title: e.target.value } }))}/><input className="lab-folder" aria-label="业务分组" value={tab.document.folder} onChange={e => changeTab(t => ({ ...t, changed: true, document: { ...t.document, folder: e.target.value } }))}/><button title="星标" onClick={() => changeTab(t => ({ ...t, changed: true, document: { ...t.document, starred: !t.document.starred } }))}>{tab.document.starred ? '★' : '☆'}</button><span className="lab-top-spacer"/><button disabled={!!busy} onClick={() => void action('保存版本', () => saveTab())}>保存 ⌘S</button><button className="primary" disabled={!!busy || !capturing || activation?.status === 'unknown'} onClick={() => void action('保存并激活', () => saveTab(true))}>保存并激活</button></div><div className="lab-document-meta"><select aria-label="当前规则接口" value={tab.ruleIndex} onChange={e => changeTab(t => ({ ...t, ruleIndex: +e.target.value }))}>{tab.document.rules.map((r, i) => <option key={r.id} value={i}>{r.method} {r.host}{r.path}</option>)}</select><span>{tab.document.rules[tab.ruleIndex]?.protocol.toUpperCase()} · {(['pb_patch', 'json_patch'].includes(tab.document.rules[tab.ruleIndex]!.mode ?? '') ? '字段补丁' : tab.document.rules[tab.ruleIndex]!.mode === 'overlay' ? '字段覆盖' : '整包替换')} · v{tab.document.revision}</span><button className="text-button" onClick={() => setFieldPanel(v => !v)}>字段与变体</button><button className="text-button" onClick={() => void action('读取版本', async () => {
          const origin = { documentId: tab.document.id, revision: tab.document.revision }, request = ++historyRequest.current;
          setHistory(undefined);
          try {
            const data = await api('lab.history', { id: origin.documentId });
            const current = currentDocumentRef.current;
            if (request === historyRequest.current && current?.id === origin.documentId && current.revision === origin.revision) setHistory({ ...origin, data });
          } catch (e) {
            const current = currentDocumentRef.current;
            if (request === historyRequest.current && current?.id === origin.documentId && current.revision === origin.revision) throw e;
          }
        })}>历史</button><button className="text-button" onClick={() => void action('导出', async () => download(tab.document.title + '.json', await api('lab.export', { selections: [{ documentId: selected, revision: tab.document.revision }] })))}>导出</button></div><div className="lab-editor"><Suspense fallback={<p>加载编辑器…</p>}><JsonEditor key={editorModelKey} label="响应 JSON" editorModels={editorModels.current!} documentId={tab.document.id} ruleId={tab.document.rules[tab.ruleIndex]!.id} value={tab.texts[tab.ruleIndex]!} onChange={text => changeTab(t => ({ ...t, texts: t.texts.map((old, i) => i === t.ruleIndex ? text : old) }))}/></Suspense></div>{fieldPanel && <VariantPanel key={`${tab.document.id}:${tab.document.revision}:${tab.document.rules[tab.ruleIndex]?.id}:${tab.changed ? 'draft' : 'saved'}`} document={tab.document} ruleIndex={tab.ruleIndex} dirty={tab.changed} onLibraryMutation={refreshDocumentLibrary} action={action}/>} {history?.documentId === tab.document.id && history.revision === tab.document.revision && <div className="lab-history"><strong>版本历史 · 旧运行不随编辑改变</strong>{history.data.versions.map((v: any) => <button key={v.revision} onClick={() => void action('读取历史版本', async () => { const d = await api('lab.document', { id: tab.document.id, revision: v.revision }); download(tab.document.title + '-v' + v.revision + '.json', d); })}>v{v.revision} · {new Date(v.createdAt).toLocaleString()}</button>)}{history.data.conflicts.map((c: any) => <button key={c.id} onClick={() => download('未保存冲突-' + c.id + '.json', c.content)}>取回冲突草稿</button>)}<button onClick={() => { historyRequest.current++; setHistory(undefined); }}>关闭</button></div>}</> : <div className="lab-traffic"><NetworkInterceptionNotice failures={traffic?.interceptionFailures??[]}/><div className="lab-traffic-toolbar"><input placeholder="搜索域名、接口、方法" aria-label="搜索流量" value={flowQuery} onChange={e => setFlowQuery(e.target.value)}/><button disabled={!runId} onClick={() => void action('刷新流量', async () => { await loadWork(work.id); })}>刷新</button><span>{traffic?.matched ?? 0} 条</span></div><div className="lab-traffic-body"><div className="lab-flows">{traffic?.requests?.map((f: any) => <button key={f.id} className={flow?.id === f.id ? 'selected' : ''} onClick={() => void action('读取请求', () => selectFlow(f))}><div><span className="method">{f.protocol === 'websocket' ? 'WS' : f.method}</span><span>{f.status || '…'} {f.ruleId ? '· Mock' : ''}</span></div><strong>{new URL(f.url).pathname}</strong><small>{new URL(f.url).hostname}</small></button>)}{!traffic?.requests?.length && <div className="lab-empty"><Icon name="network" size={32}/><h2>{capturing ? '等待手机产生请求' : '你的调试现场'}</h2><p>{capturing ? '在手机打开目标页面，相关请求会出现在这里。' : networkReady ? '连接设备后开始抓包。你也可以直接打开左侧规则，或离线准备测试数据。' : '该平台尚未接通抓包。可离线编辑规则，或切换到自动验证执行界面用例。'}</p></div>}</div><div className="lab-flow-detail">{flow ? <><div className="lab-flow-head"><strong>{flow.method} {new URL(flow.url).pathname}</strong><button disabled={!!busy} onClick={() => void action('保存请求为规则', async () => { if (flow.grpcStatus !== undefined || flow.contentType?.includes('application/grpc')) { setCaptureSource({flow,runId,projectId}); return; } const d = await api('lab.from_flow', { runId, flowId: flow.id }); await loadDocuments(); await openDocument(d.id); })}>保存为规则</button></div><div className="lab-subtabs">{[['responseJson', '响应'], ['requestJson', '请求'], ['headers', 'Headers'], ['details', '详情'], ...(flow.protocol === 'websocket' ? [['stream', '长连接帧']] : [])].map(([id, title]) => <button key={id} className={flowPart === id ? 'selected' : ''} onClick={() => setFlowPart(id!)}>{title}</button>)}</div><Suspense fallback={<p>加载响应…</p>}><JsonEditor readOnly value={stringifyExactJSON(flowPart === 'stream' ? { state:flow.streamState, droppedFrames:flow.droppedFrames??0, truncated:flow.truncated, note:'按方向记录的 WebSocket 帧；压缩帧和分片保留原始载荷，不冒充完整业务消息。',frames:flow.webSocketFrames??[] } : flowPart === 'headers' ? { request: flow.requestHeaders, response: flow.responseHeaders } : flowPart === 'details' ? { url: flow.url, status: flow.status, grpcStatus: flow.grpcStatus, complete: flow.complete, error: flow.error, decodeError: flow.decodeError, ruleId: flow.ruleId, scenarioId: flow.scenarioId } : flow[flowPart] ?? { information: '该消息尚未解码为 JSON，请查看完整性和协议状态' }, 2)}/></Suspense></> : <div className="lab-empty"><h3>选择请求查看数据</h3><p>请求与响应分别保留，Mock 命中不会被当作业务检查通过。</p></div>}</div></div></div>}</>}
      {view === 'verify' && <div className="lab-composer"><span className="eyebrow">自动准备 · 操作 · 检查 · 复现</span><h1>告诉 Vela 要验证什么</h1><p>{networkReady ? '直接验证当前安装的哔哩哔哩。已有数据可复用，缺少的条件由系统准备。' : '当前平台只执行界面验证。需要抓包、Mock 或网络证据的要求会保留为未完成条件。'}</p><textarea aria-label="验证目标" placeholder="例如：检查评论蓝链下载页，覆盖横图、竖图和缺省布局，并核对点击和曝光。" value={goal} onChange={e => setGoal(e.target.value)}/><div className="lab-materials">{sources.map(s => <span key={s.sourceId}>{s.name}</span>)}{samples.map(s => <span key={s.id}>{s.name}</span>)}{networkReady ? <>{enabled.length > 0 && <span>复用 {enabled.length} 份已激活数据</span>}{!enabled.length && tab && <span>使用 {tab.document.title} · v{tab.document.revision}</span>}</> : <span>仅界面验证 · 不注入 Mock</span>}</div><div className="lab-composer-actions"><button onClick={() => files.current?.click()}>添加 XMind / 表格 / 文档 / JSON</button><label><input type="checkbox" checked={account} onChange={e => setAccount(e.target.checked)}/>允许在所选测试设备改变预约、点赞等测试账号状态</label><button className="primary" disabled={!!busy || !goal.trim() || !projectId} onClick={() => void action('开始自动验证', verify)}><Icon name="play"/>开始验证</button></div>{!device && <p className="muted">当前无设备：先准备要求与数据，连接后继续执行。</p>}</div>}
      {view === 'results' && <div className="lab-results">{work ? <><div className="lab-result-heading"><div><small>验证工作</small><h1>{work.title}</h1><Badge value={work.presentation?.state ?? work.status}/></div><div>{work.status === 'running' ? <button onClick={() => void action('暂停', () => runWork('pause'))}>暂停</button> : work.presentation?.action && <button disabled={!!busy || !device} className="primary" onClick={() => void action(work.presentation.actionLabel, () => runWork(work.presentation.action))}>{work.presentation.actionLabel}</button>}{entry?.kind === 'mission' && work.current?.executionPackageId && <button disabled={active || !!busy} onClick={() => {setPool(deviceId ? [deviceId] : []); setRegressionSetup(true);}}>多设备回归</button>}{networkReady && <button disabled={!!busy || !device} onClick={() => void action('接管现场', async () => { await runWork('takeover'); setView('lab'); })}>手动接管</button>}</div></div><div className="lab-state-panel"><strong>{work.presentation?.title}</strong><p>{work.presentation?.message}</p>{work.current?.activity && <small>{work.current.activity.label}</small>}{work.current?.summary && work.current.summary !== work.presentation?.message && <details><summary>技术详情</summary><pre>{work.current.summary}</pre></details>}</div>{entry?.kind === 'regression' ? <VersionResults record={work.current}/> : work.review?.items?.length > 0 ? <WorkChecks work={work} onRun={(ids, missionId) => void action('原条件复测', async () => { await api('work.rerun', { id: work.id, caseIds: ids, missionId }); await loadWork(work.id); await refresh(); })}/> : <div className="lab-empty-small">尚未产生可验收的检查结果。准备、执行和通过会分别记录。</div>}</> : <div className="lab-empty"><h2>运行和问题保存在这里</h2><p>选择左侧最近工作，或开始一次自动验证。</p><button onClick={() => setView('verify')}>描述验证目标</button></div>}</div>}
      <footer className="lab-command"><Icon name="spark" size={18}/><input aria-label="现场验证要求" placeholder="让 Vela 检查当前数据或页面…" value={goal} onChange={e => setGoal(e.target.value)} onKeyDown={e => { if (e.key === 'Enter' && goal.trim() && !busy) void action('开始验证', verify); }}/><button disabled={!!busy || !goal.trim() || !projectId} onClick={() => void action('开始验证', verify)}>交给 Vela</button></footer>
    </main>
    <aside className="lab-device">{networkReady && device && <ProxyRecovery key={device.id} device={device} active={!!active}/>}<div className="lab-section-title"><span>设备现场</span><small>{sceneRunning ? frame?.mode === 'on-demand' ? '按需预览' : '执行现场' : lastImage ? '最近执行证据' : active ? '准备设备现场' : '未采集'}</small></div><div className="lab-phone">{frame?.available && sceneRunning ? <img alt="当前测试设备预览" src={`data:${frame.mime};base64,${frame.image}`}/> : !sceneRunning && lastImage ? <Frame path={lastImage} label="最近执行证据"/> : <div><Icon name="phone" size={40}/><strong>{visibleRun?.run.device?.name ?? work?.device?.name ?? device?.name ?? '未选择设备'}</strong><p>{sceneRunning ? frame?.reason ? '预览不可用：' + frame.reason : '正在读取执行现场…' : active ? '正在准备本次任务，设备开始执行后显示画面。' : networkReady ? '开始现场后显示手机画面。离线仍可编辑、准备数据。' : '界面验证开始后显示观察画面。抓包与 Mock 目前仅支持 Android。'}</p></div>}</div><div className="lab-input-state"><strong>输入状态</strong><p>{activation?.display ?? (capturing ? '仅抓包 · 原始响应' : work?.control === 'automatic' ? work.captureNetwork ? '数据由本次执行任务管理' : '本次仅验证界面 · 未开启抓包' : '未激活到设备')}</p>{['failed', 'interrupted', 'applying'].includes(activation?.lastAttempt?.status) && <small role="status">最近切换{activation.lastAttempt.status === 'failed' ? '失败' : '尚未确认'}{activation.lastAttempt.error ? '：' + activation.lastAttempt.error : ''}；当前生效数据以上方核对结果为准。</small>}{activation?.selections?.map((s: DocumentSelection) => <small key={s.documentId}>{documents.find(d => d.id === s.documentId)?.title ?? s.documentId} · v{s.revision}</small>)}{capturing && (enabled.length > 0 || activation?.status === 'unknown') && <button onClick={() => void action('停用 Mock', () => applySelections([]))}>停用全部 Mock</button>}</div><WebViewPanel key={sceneRunId??'none'} runId={sceneRunId} platform={project?.platform} manual={capturing&&sceneRunning&&work?.control==='manual'} disabled={!!busy} events={visibleRun?.events??[]}/><AppLogsPanel key={'logs-'+(sceneRunId??'none')} runId={sceneRunId} manual={capturing&&sceneRunning&&work?.control==='manual'} disabled={!!busy}/><AppFilesPanel key={'files-'+(sceneRunId??'none')} runId={sceneRunId} platform={project?.platform} kind={work?.device?.kind} manual={capturing&&sceneRunning&&work?.control==='manual'} disabled={!!busy}/><div className="lab-section-title">本次时间线</div><div className="lab-timeline">{(visibleRun?.events ?? []).slice(-12).reverse().map((e: any) => <div key={e.id}><time>{new Date(e.at).toLocaleTimeString()}</time><span>{({ scenario_activated: '数据已切换', app_identity: '已核对测试包', host_session_started: '现场已建立', debug_capture_started: '已开始抓包', debug_apply_requested: '正在切换 Mock', debug_scenario_applied: 'Mock 已切换', debug_scenario_readback: '已核对代理生效数据', proxy_attached: '代理已连接', observation: '已观察页面', action: '已执行操作', check: '已完成检查', run_finished: '现场已结束', proxy_restored: '代理已恢复' } as Record<string, string>)[e.type] ?? e.type}</span></div>)}</div></aside>
    <input ref={files} type="file" multiple hidden accept=".json,.xmind,.docx,.xlsx,.csv,.md,.txt" onChange={e => { const input = e.target.files; void action('导入材料', () => attach(input)); e.target.value = ''; }}/>
    {captureSource && <CaptureRuleDialog key={captureSource.runId+':'+captureSource.flow.id} flow={captureSource.flow} onClose={()=>setCaptureSource(undefined)} onSave={async input=>{const source=captureSource;const d=await api('lab.from_flow',{runId:source.runId,flowId:source.flow.id,...input});if(projectIdRef.current!==source.projectId)return;setCaptureSource(undefined);await loadDocuments();await openDocument(d.id);}}/>}
    {settings && <ClientSettings project={project} projects={workspace.projects} onClose={() => setSettings(false)} onSaved={async id => { const data=await refresh();if(id!==projectId){if(tabs.some(t=>t.changed)){setNotice('新环境已保存；请先保存当前规则再切换');return;}const next=data.projects.find((p: Project)=>p.id===id);if(next)switchProject(id,next.platform);} }}/>}
    {regressionSetup && <div className="lab-modal-backdrop"><section className="lab-modal" role="dialog" aria-label="多设备回归"><h2>按已有检查回归</h2><p>直接运行设备当前版本。独立用例会分配到多台设备，有共享状态的用例保持顺序；无需提供新旧包。</p>{devices.filter(d=>d.platform===project?.platform&&d.status==='device').map(d=><label key={d.id}><span><input type="checkbox" checked={pool.includes(d.id)} onChange={e=>setPool(old=>e.target.checked?[...old,d.id]:old.filter(id=>id!==d.id))}/> {d.name} · {d.id}</span></label>)}<footer><button onClick={()=>setRegressionSetup(false)}>取消</button><button className="primary" disabled={!pool.length||!!busy} onClick={()=>void action('准备多设备回归',async()=>{const w=await api('work.regress',{referenceMissionId:work.current.id,devices:devices.filter(d=>pool.includes(d.id)&&d.platform===project?.platform&&d.status==='device'),allowAccountActions:false,authorizeTaskTools:true});selectWork(w);setRegressionSetup(false);await refresh();})}>开始回归 · {pool.length} 台</button></footer></section></div>}
    {newRule && <NewRule projectId={projectId} close={() => setNewRule(false)} created={async id => { await loadDocuments(); await openDocument(id); setNewRule(false); }} action={action}/>}
  </div>;
}

function NewRule({ projectId, close, created, action }: { projectId: string; close: () => void; created: (id: string) => Promise<void>; action: (label: string, fn: () => Promise<void>) => Promise<void> }) {
  const [title, setTitle] = useState(''), [host, setHost] = useState('app.bilibili.com'), [path, setPath] = useState('/'), [method, setMethod] = useState('GET');
  return <div className="lab-modal-backdrop"><section className="lab-modal" role="dialog" aria-label="新建响应规则"><h2>新建响应规则</h2><p>也可以直接从抓包保存完整响应，自动带入接口信息。</p><label>规则名称<input value={title} onChange={e => setTitle(e.target.value)}/></label><label>域名<input value={host} onChange={e => setHost(e.target.value)}/></label><label>路径<input value={path} onChange={e => setPath(e.target.value)}/></label><label>方法<select value={method} onChange={e => setMethod(e.target.value)}>{['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map(m => <option key={m}>{m}</option>)}</select></label><footer><button onClick={close}>取消</button><button className="primary" disabled={!title.trim() || !host.trim() || !path.startsWith('/')} onClick={() => void action('新建规则', async () => { const d = await api('lab.create', { projectId, content: { title, rules: [{ id: 'response', host, path, method, protocol: 'json', mode: 'replace', body: {} }] } }); await created(d.id); })}>创建并编辑</button></footer></section></div>;
}

function VariantPanel({ document, ruleIndex, dirty, onLibraryMutation, action }: { document: MockDocument; ruleIndex: number; dirty: boolean; onLibraryMutation: (projectId: string) => Promise<void>; action: (label: string, fn: () => Promise<void>) => Promise<void> }) {
  const [query, setQuery] = useState(''), [fields, setFields] = useState<any[]>([]), [selected, setSelected] = useState<any>(), [values, setValues] = useState('0\n1'), [basis, setBasis] = useState(''), [omit, setOmit] = useState(true), [result, setResult] = useState<any>();
  const queryRef = useRef(query), fieldRequest = useRef(0), variantRequest = useRef(0);

  useEffect(() => () => { fieldRequest.current++; variantRequest.current++; }, []);

  async function search() {
    const request = ++fieldRequest.current, requestedQuery = query;
    try {
      const response = await api('lab.fields', { id: document.id, revision: document.revision, ruleIndex, query: requestedQuery });
      if (request === fieldRequest.current && queryRef.current === requestedQuery) setFields(response.fields);
    } catch (error) {
      if (request === fieldRequest.current && queryRef.current === requestedQuery) throw error;
    }
  }

  async function generate(save: boolean) {
    const request = ++variantRequest.current, field = selected;
    const choices = values.split('\n').filter(s => s.trim()).map(s => ({ label: s.trim(), value: parseExactJSON(s, false) }));
    const design = { axes: [{ address: field.address, basis, choices: [...choices, ...(omit ? [{ label: '字段缺省', remove: true }] : [])] }] };
    let response: any;
    try {
      response = await api('lab.variants', { id: document.id, revision: document.revision, ruleIndex, design, save });
    } catch (error) {
      if (request === variantRequest.current) throw error;
      return;
    }
    // A successful save mutates the project library even if this panel was switched away.
    if (save) await onLibraryMutation(document.projectId);
    if (request !== variantRequest.current) return;
    setResult(response);
  }

  return <section className="lab-variants"><div className="lab-section-title">字段与独立变体 <small>支持嵌套 JSON 字符串</small></div><div className="lab-variant-search"><input aria-label="查找变体字段" placeholder="例如 detail_img_layout" value={query} onChange={e => { const value = e.target.value; queryRef.current = value; fieldRequest.current++; variantRequest.current++; setQuery(value); setFields([]); setSelected(undefined); setResult(undefined); }}/><button disabled={dirty} onClick={() => void action('检索字段', search)}>查找字段</button></div>{dirty && <p>先保存修改，再针对固定版本生成变体。</p>}<div className="lab-field-results">{fields.slice(0, 15).map(f => <button key={f.label} className={selected?.label === f.label ? 'selected' : ''} onClick={() => { fieldRequest.current++; variantRequest.current++; setSelected(f); setBasis(''); setResult(undefined); }}><code>{f.label}</code><small>{f.kind} · {stringifyExactJSON(f.value)?.slice(0, 80)}</small></button>)}</div>{selected && <div className="lab-variant-form"><label>候选值，每行一个 JSON 值<textarea aria-label="变体候选值" value={values} onChange={e => { variantRequest.current++; setValues(e.target.value); setResult(undefined); }}/></label><label>字段含义依据<input aria-label="字段依据" value={basis} onChange={e => { variantRequest.current++; setBasis(e.target.value); setResult(undefined); }} placeholder="需求、Case 或已确认字段合同"/></label><label><input type="checkbox" checked={omit} onChange={e => { variantRequest.current++; setOmit(e.target.checked); setResult(undefined); }}/>增加字段缺省情况</label><div><button disabled={!basis.trim() || dirty} onClick={() => void action('预览变体', () => generate(false))}>预览</button><button disabled={!basis.trim() || dirty} onClick={() => void action('保存独立变体', () => generate(true))}>保存独立变体</button></div></div>}{result && <p>已生成 {result.variants.length} 个数据候选，排除 {result.excluded.length} 个。{result.documents ? '已保存到左侧工作区。' : '仅预览，未保存。'}尚未进行手机业务验证。</p>}</section>;
}
