import { Fragment, useImperativeHandle, useLayoutEffect, useRef, useState, type Ref } from "react";
import {
  AlertTriangle,
  Braces,
  Check,
  FileWarning,
  Plus,
  Trash2,
  X,
} from "lucide-react";
import { StudioError } from "../../bridge";
import { Button, toast } from "../../ui";
import { CodeEditor } from "../../ui/CodeEditor";
import type { JSONPatchOperation, MockResponse, MockRule, MockSaveResult, ProtoPatch } from "../../generated/protocol";
import { activeScene, cloneRule, headerRows, newResponse, rowsToHeaders } from "./model";
import type { MockList } from "./rpc";

interface HeaderRow {
  name: string;
  value: string;
}

type PatchDraft<P> = P & { key: string; text?: string };

interface EditableResponse extends MockResponse {
  jsonPatches?: PatchDraft<JSONPatchOperation>[];
  patches?: PatchDraft<ProtoPatch>[];
}

interface ResponseDraft {
  response: EditableResponse;
  headers: HeaderRow[];
}

function ruleQueryRows(rule: MockRule): HeaderRow[] {
  return Object.entries(rule.match.queryContains ?? {}).map(([name, value]) => ({ name, value }));
}

function rowsToQuery(rows: HeaderRow[]): Record<string, string> {
  const result: Record<string, string> = {};
  for (const row of rows) {
    const name = row.name.trim();
    if (name) result[name] = row.value;
  }
  return result;
}

function draftPatch<P extends JSONPatchOperation | ProtoPatch>(patch: P): PatchDraft<P> {
  return { ...patch, key: crypto.randomUUID() };
}

function patchValue(patch: PatchDraft<JSONPatchOperation | ProtoPatch>) {
  return patch.text ?? (patch.value === undefined ? "" : JSON.stringify(patch.value, null, 2));
}

function savedPatch<P extends JSONPatchOperation | ProtoPatch>({ key, text, ...patch }: PatchDraft<P>) {
  if (text !== undefined && ["add", "replace", "test", "set", "switchOneof"].includes(patch.op)) {
    patch.value = JSON.parse(text);
  }
  return patch;
}

function responseDraft(response: MockResponse, previous?: EditableResponse): ResponseDraft {
  return {
    response: {
      ...response,
      jsonPatches: previous?.jsonPatches ?? response.jsonPatches?.map(draftPatch),
      patches: previous?.patches ?? response.patches?.map(draftPatch),
    },
    headers: headerRows(response.headers),
  };
}

function jsonBodyIsValid(response: MockResponse): string {
  if (response.kind !== "replace") return "";
  if (response.bodyKind !== "json" && !/json/i.test(Object.entries(response.headers ?? {}).map(([name, values]) => `${name}:${values.join(",")}`).join(""))) return "";
  if (!response.body?.trim()) return "";
  try {
    JSON.parse(response.body);
    return "";
  } catch (error) {
    return `响应“${response.name}”的 JSON 无效：${error instanceof Error ? error.message : "无法解析"}`;
  }
}

function responseError(response: EditableResponse): string {
  const { status, delayMs } = response;
  if (status !== undefined && (!Number.isInteger(status) || status < 200 || status > 599)) {
    return `响应“${response.name}”的状态码须为 200 到 599 的整数`;
  }
  if (delayMs !== undefined && (!Number.isInteger(delayMs) || delayMs < 0 || delayMs > 60000)) {
    return `响应“${response.name}”的延迟须为 0 到 60000 毫秒的整数`;
  }
  if (response.kind !== "patch") return jsonBodyIsValid(response);
  for (const [index, patch] of (response.jsonPatches ?? []).entries()) {
    if (!patch.path.startsWith("/")) return `第 ${index + 1} 个改字段路径必须是 JSON Pointer`;
    if (["add", "replace", "test"].includes(patch.op)) {
      const error = validateValue(patchValue(patch), `第 ${index + 1} 个改字段`);
      if (error) return error;
    }
  }
  for (const [index, patch] of (response.patches ?? []).entries()) {
    if (!patch.path.length) return `第 ${index + 1} 个 Protobuf 字段缺少路径`;
    if (patch.op === "set" || patch.op === "switchOneof") {
      const text = patchValue(patch);
      const error = validateValue(text, `第 ${index + 1} 个 Protobuf 字段`);
      if (error) return error;
      if (text.trim() === "null") return "清除 Protobuf 字段请使用 clear";
    }
  }
  return "";
}

function validateValue(text: string, label: string) {
  if (!text.trim()) return label + "缺少值";
  try {
    JSON.parse(text);
    return "";
  } catch {
    return label + "的值不是合法 JSON";
  }
}

type SavedAction = (saved: MockRule) => void;
export type FinishRuleEdit = (action: SavedAction) => void;

export function MockRuleEditor({
  ref,
  rule,
  saveRule,
  online,
  refreshLibrary,
  onClose,
}: {
  ref: Ref<FinishRuleEdit>;
  rule: MockRule;
  saveRule: (rule: MockRule, expectedHash: string) => Promise<MockSaveResult>;
  online: boolean;
  refreshLibrary: () => Promise<MockList | null>;
  onClose: () => void;
}) {
  const [draft, setDraft] = useState<MockRule>(() => cloneRule(rule));
  const [responses, setResponses] = useState(() => rule.responses.map(item => responseDraft(item)));
  const [activeId, setActiveId] = useState(rule.responses[0]?.responseId);
  const [queryRows, setQueryRows] = useState<HeaderRow[]>(() => ruleQueryRows(rule));
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [validation, setValidation] = useState("");
  const [fileChanged, setFileChanged] = useState(false);
  const [loadedHash, setLoadedHash] = useState(rule.hash);
  const baseHash = useRef(rule.hash ?? "");
  const composition = useRef(false);
  const savingRef = useRef(false);
  const saveAfterCurrent = useRef(false);
  const afterSave = useRef<SavedAction | null>(null);
  const saveFailed = useRef(false);
  const dirtyRef = useRef(false);
  const draftRef = useRef(draft);
  const responsesRef = useRef(responses);
  const queryRowsRef = useRef(queryRows);
  dirtyRef.current = dirty;
  draftRef.current = draft;
  responsesRef.current = responses;
  queryRowsRef.current = queryRows;

  // Closing, switching rows and leaving the tab must await the same write.
  function finish(action: SavedAction, manual = false) {
    if (composition.current) return;
    if (!savingRef.current && !dirtyRef.current) {
      action(rule);
      return;
    }
    if (fileChanged || (saveFailed.current && !manual)) return;
    afterSave.current = action;
    void save(manual);
  }
  useImperativeHandle(ref, () => finish);
  useLayoutEffect(() => () => { afterSave.current = null; }, []);

  function replaceDraft(latest: MockRule) {
    setDraft(cloneRule(latest));
    setResponses(latest.responses.map(item => responseDraft(item)));
    setActiveId(id => latest.responses.some(item => item.responseId === id) ? id : latest.responses[0]?.responseId);
    setQueryRows(ruleQueryRows(latest));
    setDirty(false);
    setValidation("");
    setFileChanged(false);
    saveFailed.current = false;
    afterSave.current = null;
    setLoadedHash(latest.hash);
    baseHash.current = latest.hash ?? "";
    dirtyRef.current = false;
  }

  useLayoutEffect(() => {
    // A rename, star or duplicated response can update the same open rule.
    if (!dirtyRef.current && !savingRef.current && (rule.hash ?? "") !== baseHash.current) replaceDraft(rule);
  }, [rule]);

  async function reload() {
    const before = draftRef.current;
    const query = queryRowsRef.current;
    const library = await refreshLibrary();
    const latest = library?.rules.find(item => item.ruleId === rule.ruleId);
    if (latest && before === draftRef.current && query === queryRowsRef.current) replaceDraft(latest);
  }

  const active = responses.findIndex(item => item.response.responseId === activeId);
  const current = responses[active];

  function markDirty() {
    afterSave.current = null;
    saveFailed.current = false;
    dirtyRef.current = true;
    setDirty(true);
    setValidation("");
  }

  function change(mutator: (next: MockRule, nextResponses: ResponseDraft[]) => void) {
    const next = structuredClone(draftRef.current);
    const nextResponses = structuredClone(responsesRef.current);
    mutator(next, nextResponses);
    draftRef.current = next;
    responsesRef.current = nextResponses;
    setDraft(next);
    setResponses(nextResponses);
    markDirty();
  }

  function changeResponse(updater: (response: EditableResponse) => void) {
    change((_next, nextResponses) => {
      const item = nextResponses.find(item => item.response.responseId === activeId);
      if (item) updater(item.response);
    });
  }

  function buildRule(): MockRule {
    const next = structuredClone(draftRef.current);
    next.match.method = next.match.method.trim().toUpperCase();
    next.match.host = next.match.host.trim();
    next.match.path = next.match.path.trim();
    next.match.queryContains = rowsToQuery(queryRowsRef.current);
    next.responses = responsesRef.current.map(({ response, headers }) => ({
      ...response,
      headers: rowsToHeaders(headers),
      jsonPatches: response.jsonPatches?.map(savedPatch),
      patches: response.patches?.map(savedPatch),
    }));
    return next;
  }

  async function save(manual = false) {
    if (!online || fileChanged || composition.current) return;
    if (!manual && (!dirtyRef.current || saveFailed.current)) return;
    if (savingRef.current) {
      if (dirtyRef.current) saveAfterCurrent.current = true;
      return;
    }
    const { method, host, path } = draftRef.current.match;
    if (!method.trim() || !host.trim() || !path.trim()) {
      setValidation("方法、Host 和 Path 不能为空");
      return;
    }
    for (const { response } of responsesRef.current) {
      const invalid = responseError(response);
      if (invalid) {
        setValidation(invalid);
        return;
      }
    }
    setValidation("");
    let next: MockRule;
    try {
      next = buildRule();
    } catch (reason) {
      setValidation(reason instanceof Error ? reason.message : "规则内容无效");
      return;
    }
    const submittedChanges = dirtyRef.current;
    saveFailed.current = false;
    dirtyRef.current = false;
    setDirty(false);
    savingRef.current = true;
    setSaving(true);
    let written = false;
    try {
      const result = await saveRule(next, baseHash.current);
      written = true;
      baseHash.current = result.hash;
      if (!dirtyRef.current) {
        setDraft(cloneRule(result.rule));
        // Saving normalizes names and headers. Keep the submitted rows and their input focus.
        setResponses(result.rule.responses.map(response => {
          const previous = responsesRef.current.find(item => item.response.responseId === response.responseId);
          return responseDraft(response, previous?.response);
        }));
        setQueryRows(ruleQueryRows(result.rule));
      }
      const library = await refreshLibrary();
      if (library && activeScene(library)?.paused) toast("规则已保存，场景已暂停", "ok");
      if (!dirtyRef.current && !composition.current) {
        const action = afterSave.current;
        afterSave.current = null;
        if (library) action?.(result.rule);
      }
    } catch (reason) {
      afterSave.current = null;
      if (!written && submittedChanges) markDirty();
      saveFailed.current = true;
      if (reason instanceof StudioError && reason.code === "MOCK_FILE_CHANGED") {
        setFileChanged(true);
        toast(`规则“${rule.name || rule.match.path}”已在外部修改，请重新加载`, "err");
      } else {
        const message = reason instanceof Error ? reason.message : "Mock 规则保存失败";
        setValidation(message);
        toast(message, "err");
      }
    } finally {
      savingRef.current = false;
      setSaving(false);
      const pending = saveAfterCurrent.current;
      saveAfterCurrent.current = false;
      if (written && pending) void save();
    }
  }

  function scheduleSave() {
    if (composition.current) return;
    window.setTimeout(() => { void save(false); }, 0);
  }

  function addResponse() {
    const response = newResponse(`响应 ${responses.length + 1}`);
    change((_next, nextResponses) => {
      nextResponses.push(responseDraft(response));
    });
    setActiveId(response.responseId);
  }

  function removeResponse() {
    if (responses.length <= 1) return;
    change((_next, nextResponses) => {
      nextResponses.splice(active, 1);
    });
    setActiveId(responses[active > 0 ? active - 1 : 1].response.responseId);
  }

  function setResponsePatch(index: number, patch: PatchDraft<JSONPatchOperation>) {
    changeResponse((response) => {
      if (response.jsonPatches) response.jsonPatches[index] = patch;
    });
  }

  function updateQueryRows(next: HeaderRow[]) {
    queryRowsRef.current = next;
    setQueryRows(next);
    markDirty();
  }

  function setProtoPatch(index: number, patch: PatchDraft<ProtoPatch>) {
    changeResponse((response) => {
      if (response.patches) response.patches[index] = patch;
    });
  }

  const patchRows = current?.response.jsonPatches ?? [];
  const protoPatchRows = current?.response.patches ?? [];
  const protoMode = !!current && (current.response.bodyKind === "protobuf" || !!current.response.messageType ||
    (protoPatchRows.length > 0 && !patchRows.length));
  const status = validation || (current && responseError(current.response));

  return <div className="mock-rule-editor" onCompositionStart={() => { composition.current = true; }}
    onCompositionEnd={() => { composition.current = false; scheduleSave(); }}
    onKeyDown={(event) => {
      if (!event.defaultPrevented && (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
        event.preventDefault();
        void save(true);
      }
    }}
    onBlur={(event) => {
      if (event.currentTarget.contains(event.relatedTarget as Node | null)) return;
      scheduleSave();
    }}>
    <header className="mock-editor-head">
      <div className="mock-editor-title">
        <strong>{draft.name || draft.match.path || "Mock 规则"}</strong>
        <span>{saving ? "保存中…" : dirty ? "有修改" : "已保存"}</span>
      </div>
      <div className="mock-editor-actions">
        {dirty || saving ? <>
          <Button type="button" size="sm" variant="ghost" aria-label="关闭规则编辑并放弃修改"
            disabled={saving} onMouseDown={event => event.preventDefault()} onClick={() => {
              if (composition.current || savingRef.current) return;
              dirtyRef.current = false;
              onClose();
            }}>放弃修改</Button>
          <Button type="button" size="sm" variant="primary" disabled={fileChanged}
            onClick={() => finish(onClose, true)}>保存并关闭</Button>
        </> : (
          <button type="button" className="mock-icon-button" aria-label="关闭规则编辑" onClick={() => finish(onClose)}>
            <X size={15} strokeWidth={1.75} />
          </button>
        )}
      </div>
    </header>
    {fileChanged && <div className="mock-file-warning" role="alert">
      <FileWarning size={16} strokeWidth={1.75} />
      <span>文件已在外部修改。当前编辑不会覆盖磁盘内容。</span>
      <button type="button" onClick={() => void reload()}>重新加载</button>
    </div>}
    <div className="mock-editor-scroll">
      <section className="mock-editor-section">
        <div className="mock-section-title"><strong>匹配条件</strong><span>请求方法与地址</span></div>
        <div className="mock-match-grid">
          <label className="mock-field"><span>名称</span><input value={draft.name ?? ""} onChange={(event) => change((next) => { next.name = event.target.value; })} /></label>
          <label className="mock-field is-method"><span>Method</span><input value={draft.match.method} onChange={(event) => change((next) => { next.match.method = event.target.value; })} /></label>
          <label className="mock-field"><span>Host</span><input value={draft.match.host} onChange={(event) => change((next) => { next.match.host = event.target.value; })} /></label>
          <label className="mock-field"><span>Path</span><input value={draft.match.path} onChange={(event) => change((next) => { next.match.path = event.target.value; })} /></label>
        </div>
        <div className="mock-panel-head"><strong>Query 包含</strong>
          <button type="button" className="mock-text-button" onClick={() => updateQueryRows([...queryRowsRef.current, { name: "", value: "" }])}>
            <Plus size={13} strokeWidth={1.75} />添加
          </button>
        </div>
        <div className="mock-header-table">
          {queryRows.map((row, index) => <div className="mock-header-row" key={index}>
            <input aria-label="Query 参数名" placeholder="key" value={row.name} onChange={(event) => {
              const next = queryRows.map((item, itemIndex) => itemIndex === index ? { ...item, name: event.target.value } : item);
              updateQueryRows(next);
            }} />
            <input aria-label="Query 参数值" placeholder="value" value={row.value} onChange={(event) => {
              const next = queryRows.map((item, itemIndex) => itemIndex === index ? { ...item, value: event.target.value } : item);
              updateQueryRows(next);
            }} />
            <button type="button" className="mock-icon-button" aria-label="删除 Query 条件"
              onClick={() => updateQueryRows(queryRows.filter((_, itemIndex) => itemIndex !== index))}>
              <X size={13} strokeWidth={1.75} />
            </button>
          </div>)}
          {!queryRows.length && <p className="mock-empty-note">没有 Query 条件</p>}
        </div>
      </section>

      <section className="mock-editor-section">
        <div className="mock-section-title"><strong>响应</strong><span>{responses.length} 份</span></div>
        <div className="mock-response-tabs" role="tablist">
          {responses.map((item, index) => <button type="button" role="tab" key={item.response.responseId}
            aria-selected={active === index}
            className={"mock-response-tab" + (active === index ? " is-selected" : "")}
            onClick={() => setActiveId(item.response.responseId)}>
            {item.response.name || `响应 ${index + 1}`}
          </button>)}
          <button type="button" className="mock-response-add" aria-label="添加响应" onClick={addResponse}><Plus size={14} strokeWidth={1.75} /></button>
        </div>
        {current && <Fragment key={current.response.responseId}>
          <div className="mock-response-head">
            <label className="mock-field mock-response-name"><span>响应名</span>
              <input value={current.response.name} onChange={(event) => changeResponse((response) => { response.name = event.target.value; })} />
            </label>
            <div className="mock-response-controls">
              <label className="mock-field mock-response-kind-field"><span>类型</span>
                <select value={current.response.kind} onChange={(event) => changeResponse((response) => {
                  response.kind = event.target.value as MockResponse["kind"];
                  if (response.kind === "patch" && !response.jsonPatches?.length && !response.patches?.length) {
                    response.jsonPatches = [draftPatch({ op: "replace", path: "/value", value: null })];
                  }
                })}>
                  <option value="patch">改字段</option>
                  <option value="replace">整段替换</option>
                </select>
              </label>
              {responses.length > 1 && <button type="button" className="mock-icon-button mock-remove-response" title="删除这份响应" onClick={removeResponse}><Trash2 size={14} strokeWidth={1.75} /></button>}
            </div>
          </div>
          <div className="mock-number-grid">
            <label className="mock-field"><span>状态码</span>
              <input type="number" min={200} max={599} value={current.response.status ?? 200}
                onChange={(event) => changeResponse((response) => { response.status = Number(event.target.value); })} />
            </label>
            <label className="mock-field"><span>延迟</span>
              <div className="mock-number-unit">
                <input type="number" min={0} max={60000} value={current.response.delayMs ?? 0}
                  onChange={(event) => changeResponse((response) => { response.delayMs = Number(event.target.value); })} />
                <span>ms</span>
              </div>
            </label>
          </div>

          <div className="mock-panel-head"><strong>响应头</strong>
            <button type="button" className="mock-text-button" onClick={() => change((_next, nextResponses) => {
              nextResponses[active]?.headers.push({ name: "", value: "" });
            })}><Plus size={13} strokeWidth={1.75} />添加</button>
          </div>
          <div className="mock-header-table">
            {current.headers.map((row, index) => <div className="mock-header-row" key={index}>
              <input aria-label="响应头名称" placeholder="Header" value={row.name} onChange={(event) => change((_next, nextResponses) => {
                const item = nextResponses[active];
                if (item) item.headers[index] = { ...item.headers[index], name: event.target.value };
              })} />
              <input aria-label="响应头值" placeholder="Value" value={row.value} onChange={(event) => change((_next, nextResponses) => {
                const item = nextResponses[active];
                if (item) item.headers[index] = { ...item.headers[index], value: event.target.value };
              })} />
              <button type="button" className="mock-icon-button" aria-label="删除响应头" onClick={() => change((_next, nextResponses) => {
                nextResponses[active]?.headers.splice(index, 1);
              })}><X size={13} strokeWidth={1.75} /></button>
            </div>)}
            {!current.headers.length && <p className="mock-empty-note">没有响应头</p>}
          </div>

          <div className="mock-panel-head"><strong>快捷模板</strong></div>
          <div className="mock-template-row">
            <button type="button" onClick={() => changeResponse((response) => {
              response.kind = "replace"; response.status = 200; response.bodyKind = "json"; response.body = "[]";
            })}>返回空列表</button>
            <button type="button" onClick={() => changeResponse((response) => { response.status = 503; })}>改状态码</button>
            <button type="button" onClick={() => changeResponse((response) => { response.delayMs = 500; })}>延迟 500ms</button>
            <button type="button" onClick={() => changeResponse((response) => {
              response.kind = "replace"; response.status = 200; response.bodyKind = "json";
              response.body = "{\n  \"code\": -1,\n  \"message\": \"请求失败\"\n}";
            })}>业务错误码</button>
          </div>

          {current.response.kind === "patch" ? <>
            <div className="mock-panel-head"><strong>改字段</strong>
              <button type="button" className="mock-text-button" onClick={() => changeResponse((response) => {
                if (protoMode) {
                  response.patches = [...(response.patches ?? []), draftPatch({ op: "set", path: [], value: null })];
                } else {
                  response.jsonPatches = [...(response.jsonPatches ?? []), draftPatch({ op: "replace", path: "/", value: null })];
                }
                response.kind = "patch";
              })}><Plus size={13} strokeWidth={1.75} />添加字段</button>
            </div>
            {!!patchRows.length && <div className="mock-patch-table">
              {patchRows.map((patch, index) => <div className="mock-patch-row" key={patch.key}>
                <input className="mock-patch-path" aria-label="JSON Pointer" placeholder="/data/value" value={patch.path} onChange={(event) => {
                  setResponsePatch(index, { ...patch, path: event.target.value });
                }} />
                <select className="mock-patch-op" aria-label="操作" value={patch.op} onChange={(event) => {
                  setResponsePatch(index, { ...patch, op: event.target.value as JSONPatchOperation["op"] });
                }}>
                  <option value="replace">replace</option>
                  <option value="add">add</option>
                  <option value="remove">remove</option>
                  <option value="test">test</option>
                </select>
                <button type="button" className="mock-icon-button" aria-label="删除字段" onClick={() => changeResponse((response) => {
                  response.jsonPatches = (response.jsonPatches ?? []).filter((_, item) => item !== index);
                })}><Trash2 size={13} strokeWidth={1.75} /></button>
                <textarea className="mock-patch-value" aria-label="字段值" rows={2} value={patchValue(patch)}
                  onChange={(event) => setResponsePatch(index, { ...patch, text: event.target.value })} />
              </div>)}
            </div>}
            {!!protoPatchRows.length && <div className="mock-patch-table">
              {patchRows.length > 0 && <div className="mock-panel-subhead">Protobuf 字段</div>}
              {protoPatchRows.map((patch, index) => <div className="mock-patch-row" key={patch.key}>
                <input className="mock-patch-path" aria-label="Protobuf 字段路径" placeholder="data.value" value={patch.path.join(".")} onChange={(event) => {
                  setProtoPatch(index, { ...patch, path: event.target.value.split(".").map((item) => item.trim()).filter(Boolean) });
                }} />
                <select className="mock-patch-op" aria-label="Protobuf 操作" value={patch.op} onChange={(event) => {
                  setProtoPatch(index, { ...patch, op: event.target.value as ProtoPatch["op"] });
                }}>
                  <option value="set">set</option>
                  <option value="clear">clear</option>
                  <option value="switchOneof">switchOneof</option>
                </select>
                <button type="button" className="mock-icon-button" aria-label="删除 Protobuf 字段" onClick={() => changeResponse((response) => {
                  response.patches = (response.patches ?? []).filter((_, item) => item !== index);
                })}><Trash2 size={13} strokeWidth={1.75} /></button>
                <textarea className="mock-patch-value" aria-label="Protobuf 字段值" rows={2} value={patchValue(patch)}
                  onChange={(event) => setProtoPatch(index, { ...patch, text: event.target.value })} />
              </div>)}
            </div>}
            {!patchRows.length && !protoPatchRows.length && <p className="mock-empty-note">还没有改字段操作</p>}
          </> : <div className="mock-body-editor">
            <div className="mock-panel-head"><strong>正文</strong><span>{current.response.bodyKind ?? "json"}</span></div>
            <CodeEditor key={loadedHash} value={current.response.body ?? ""} jsonLanguage
              onChange={(value) => changeResponse((response) => { response.body = value; })}
              onSave={() => void save(true)}
              onComposition={(value) => { composition.current = value; }}
              ariaLabel="响应正文"
              minHeight={260} />
          </div>}
        </Fragment>}
      </section>
      {status && <p className="mock-inline-error mock-editor-error" role="alert"><AlertTriangle size={14} strokeWidth={1.75} />{status}</p>}
    </div>
    <footer className="mock-editor-foot">
      <span>{status || (dirty ? "有修改" : "已保存")}</span>
      <span>{status ? <AlertTriangle size={13} strokeWidth={1.75} /> : dirty ? <Braces size={13} strokeWidth={1.75} /> : <Check size={13} strokeWidth={1.75} />}</span>
    </footer>
  </div>;
}
