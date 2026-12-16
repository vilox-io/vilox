import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  CircleAlert,
  CircleCheck,
  FileText,
  GitCompare,
  LoaderCircle,
  Lock,
  Plus,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { call } from "../../bridge";
import type { MethodParams } from "../../generated/protocol";
import { Badge, Button, Drawer, Field, Input, Skeleton } from "../../ui";
import "./feedback-panel.css";

type FeedbackStatus = "draft" | "closed";
type SaveAction = "save" | "close" | "check";

interface FeedbackRecord {
  id: string;
  revision: number;
  title: string;
  scenario: string;
  expected: string;
  acceptance: string;
  sessionId: string;
  status: FeedbackStatus;
  updatedAt: string;
}

interface DraftForm {
  title: string;
  scenario: string;
  expected: string;
  acceptance: string;
}

interface EditingTarget {
  id: string;
  revision: number;
  status: FeedbackStatus;
  sessionId: string;
  updatedAt: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function textValue(value: unknown) {
  return typeof value === "string" ? value : "";
}

function compactText(value: unknown) {
  return textValue(value).trim();
}

function formFromRecord(record: FeedbackRecord): DraftForm {
  return {
    title: record.title,
    scenario: record.scenario,
    expected: record.expected,
    acceptance: record.acceptance,
  };
}

function emptyForm(title = ""): DraftForm {
  return { title, scenario: "", expected: "", acceptance: "" };
}

function parseFeedback(value: unknown): FeedbackRecord | undefined {
  if (!isRecord(value)) return undefined;
  const id = compactText(value.id);
  if (!id) return undefined;
  const revision =
    typeof value.revision === "number" && Number.isFinite(value.revision)
      ? value.revision
      : 0;
  return {
    id,
    revision,
    title: textValue(value.title),
    scenario: textValue(value.scenario),
    expected: textValue(value.expected),
    acceptance: textValue(value.acceptance),
    sessionId: compactText(value.sessionId),
    status: value.status === "closed" ? "closed" : "draft",
    updatedAt: textValue(value.updatedAt),
  };
}

function parseFeedbackList(value: unknown): FeedbackRecord[] {
  if (!Array.isArray(value)) throw new Error("需求列表格式无效");
  const seen = new Set<string>();
  const records: FeedbackRecord[] = [];
  for (const item of value) {
    const record = parseFeedback(item);
    if (!record || seen.has(record.id)) continue;
    seen.add(record.id);
    records.push(record);
  }
  return records;
}

async function readFeedback(workspace: string, id: string) {
  const record = parseFeedback(
    await call("agent.feedback.get", workspace, { id }),
  );
  if (!record || record.id !== id) throw new Error("引擎返回的需求记录无效");
  return record;
}

function dedupQueries(form: DraftForm) {
  const title = form.title.trim();
  const content =
    [form.scenario, form.expected, form.acceptance]
      .map((value) => value.trim())
      .filter(Boolean)
      .sort((left, right) => right.length - left.length)[0] ?? "";
  return [title, content].filter(
    (query, index, queries) => query && queries.indexOf(query) === index,
  );
}

async function findDuplicates(
  workspace: string,
  queries: string[],
  excludeId?: string,
) {
  const responses = await Promise.all(
    queries.map((query) => call("agent.feedback.list", workspace, { query })),
  );
  const merged = new Map<string, FeedbackRecord>();
  for (const response of responses) {
    for (const record of parseFeedbackList(response)) {
      if (record.id === excludeId || merged.has(record.id)) continue;
      merged.set(record.id, record);
    }
  }
  return [...merged.values()];
}

function statusLabel(status: FeedbackStatus) {
  return status === "closed" ? "已关闭" : "草稿";
}

function summaryText(record: FeedbackRecord) {
  return (
    record.scenario.trim() ||
    record.expected.trim() ||
    record.acceptance.trim() ||
    "未填写场景、期望或验收条件。"
  );
}

function recordMatchesQuery(record: FeedbackRecord, query: string) {
  const needle = query.trim().toLocaleLowerCase();
  if (!needle) return true;
  return [
    record.id,
    record.title,
    record.scenario,
    record.expected,
    record.acceptance,
  ].some((value) => value.toLocaleLowerCase().includes(needle));
}

function shortRef(value: string) {
  return value.length <= 18 ? value : `${value.slice(0, 8)}…${value.slice(-6)}`;
}

function formatTimestamp(value: string) {
  if (!value) return "";
  const millis = Date.parse(value);
  if (Number.isNaN(millis)) return value;
  return new Date(millis).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function errorText(reason: unknown, fallback: string) {
  if (reason instanceof Error && reason.message.trim())
    return reason.message.trim();
  if (typeof reason === "string" && reason.trim()) return reason.trim();
  return fallback;
}

export function FeedbackPanel({
  workspace,
  sessionId,
  initialText,
  onClose,
}: {
  workspace: string;
  sessionId?: string;
  initialText?: string;
  onClose: () => void;
}) {
  const initialForm = emptyForm(initialText?.trim() ?? "");
  const [search, setSearch] = useState("");
  const [listReload, setListReload] = useState(0);
  const [items, setItems] = useState<FeedbackRecord[]>([]);
  const [listLoading, setListLoading] = useState(true);
  const [listLoaded, setListLoaded] = useState(false);
  const [listError, setListError] = useState("");
  const [selectedId, setSelectedId] = useState("");
  const [detailLoadingId, setDetailLoadingId] = useState("");
  const [editing, setEditing] = useState<EditingTarget>();
  const [form, setForm] = useState<DraftForm>(initialForm);
  const [baseline, setBaseline] = useState<DraftForm>(initialForm);
  const [action, setAction] = useState<SaveAction | null>(null);
  const [pendingReadbackId, setPendingReadbackId] = useState("");
  const [duplicateItems, setDuplicateItems] = useState<FeedbackRecord[]>([]);
  const [duplicatePending, setDuplicatePending] = useState(false);
  const [dedupLoading, setDedupLoading] = useState(false);
  const [dedupKey, setDedupKey] = useState("");
  const [dedupError, setDedupError] = useState("");
  const [dedupRound, setDedupRound] = useState(0);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const workspaceRef = useRef(workspace);
  const mountedRef = useRef(true);
  const busyRef = useRef(false);
  const listSeqRef = useRef(0);
  const detailSeqRef = useRef(0);
  const dedupSeqRef = useRef(0);

  const dirty =
    form.title !== baseline.title ||
    form.scenario !== baseline.scenario ||
    form.expected !== baseline.expected ||
    form.acceptance !== baseline.acceptance;
  const propSession = sessionId?.trim() ?? "";
  const sourceSession = editing
    ? editing.sessionId || propSession
    : propSession;
  const formLocked =
    action !== null || Boolean(detailLoadingId) || Boolean(pendingReadbackId);
  const listActionsLocked =
    action !== null || Boolean(detailLoadingId) || Boolean(pendingReadbackId);
  const visibleDuplicates = duplicateItems.slice(0, 4);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useLayoutEffect(() => {
    workspaceRef.current = workspace;
    listSeqRef.current += 1;
    detailSeqRef.current += 1;
    dedupSeqRef.current += 1;
    busyRef.current = false;
    const fresh = emptyForm(initialText?.trim() ?? "");
    setSearch("");
    setItems([]);
    setListLoading(true);
    setListLoaded(false);
    setListError("");
    setSelectedId("");
    setDetailLoadingId("");
    setEditing(undefined);
    setForm(fresh);
    setBaseline(fresh);
    setAction(null);
    setPendingReadbackId("");
    setDuplicateItems([]);
    setDuplicatePending(false);
    setDedupLoading(false);
    setDedupKey("");
    setDedupError("");
    setDedupRound(0);
    setNotice("");
    setError("");
  }, [workspace]);

  useEffect(() => {
    const targetWorkspace = workspace;
    const query = search.trim();
    const seq = ++listSeqRef.current;
    setListLoading(true);
    setListError("");
    const timer = window.setTimeout(
      () => {
        void call(
          "agent.feedback.list",
          targetWorkspace,
          query ? { query } : {},
        )
          .then((response) => {
            if (
              !mountedRef.current ||
              workspaceRef.current !== targetWorkspace ||
              listSeqRef.current !== seq
            )
              return;
            setItems(parseFeedbackList(response));
            setListLoaded(true);
          })
          .catch((reason) => {
            if (
              !mountedRef.current ||
              workspaceRef.current !== targetWorkspace ||
              listSeqRef.current !== seq
            )
              return;
            setItems([]);
            setListLoaded(true);
            setListError(errorText(reason, "读取本机需求失败"));
          })
          .finally(() => {
            if (
              !mountedRef.current ||
              workspaceRef.current !== targetWorkspace ||
              listSeqRef.current !== seq
            )
              return;
            setListLoading(false);
          });
      },
      query ? 220 : 0,
    );
    return () => window.clearTimeout(timer);
  }, [workspace, search, listReload]);

  useEffect(() => {
    const targetWorkspace = workspace;
    const queries = dedupQueries(form);
    const excludeId = editing?.id;
    const seq = ++dedupSeqRef.current;
    setDuplicatePending(false);
    setDedupError("");
    if (!queries.length) {
      setDuplicateItems([]);
      setDedupLoading(false);
      setDedupKey("");
      return;
    }
    const key = queries.join("\n");
    setDedupKey(key);
    setDedupLoading(true);
    const timer = window.setTimeout(() => {
      void findDuplicates(targetWorkspace, queries, excludeId)
        .then((records) => {
          if (
            !mountedRef.current ||
            workspaceRef.current !== targetWorkspace ||
            dedupSeqRef.current !== seq
          )
            return;
          setDuplicateItems(records);
        })
        .catch((reason) => {
          if (
            !mountedRef.current ||
            workspaceRef.current !== targetWorkspace ||
            dedupSeqRef.current !== seq
          )
            return;
          setDuplicateItems([]);
          setDedupError(errorText(reason, "查找相近需求失败"));
        })
        .finally(() => {
          if (
            !mountedRef.current ||
            workspaceRef.current !== targetWorkspace ||
            dedupSeqRef.current !== seq
          )
            return;
          setDedupLoading(false);
        });
    }, 320);
    return () => window.clearTimeout(timer);
  }, [
    workspace,
    form.title,
    form.scenario,
    form.expected,
    form.acceptance,
    editing?.id,
    dedupRound,
  ]);

  function updateForm(field: keyof DraftForm, value: string) {
    setForm((current) => ({ ...current, [field]: value }));
    setNotice("");
    setError("");
    setDuplicatePending(false);
  }

  function showLoadedRecord(record: FeedbackRecord, message: string) {
    const next = formFromRecord(record);
    dedupSeqRef.current += 1;
    setEditing({
      id: record.id,
      revision: record.revision,
      status: record.status,
      sessionId: record.sessionId,
      updatedAt: record.updatedAt,
    });
    setForm(next);
    setBaseline(next);
    setSelectedId(record.id);
    setPendingReadbackId("");
    setDuplicatePending(false);
    setDuplicateItems([]);
    setDedupKey("");
    setDedupLoading(false);
    setDedupError("");
    setDedupRound((value) => value + 1);
    setError("");
    setNotice(message);
  }

  function showSavedRecord(record: FeedbackRecord, message: string) {
    showLoadedRecord(record, message);
    const query = search.trim();
    setItems((current) => {
      const remaining = current.filter((item) => item.id !== record.id);
      if (!query || recordMatchesQuery(record, query))
        return [record, ...remaining];
      return remaining;
    });
    setListReload((value) => value + 1);
  }

  function startNewDraft() {
    if (busyRef.current || listActionsLocked) return;
    detailSeqRef.current += 1;
    dedupSeqRef.current += 1;
    const fresh = emptyForm();
    setDetailLoadingId("");
    setEditing(undefined);
    setSelectedId("");
    setForm(fresh);
    setBaseline(fresh);
    setPendingReadbackId("");
    setDuplicatePending(false);
    setDuplicateItems([]);
    setDedupKey("");
    setDedupLoading(false);
    setDedupError("");
    setDedupRound((value) => value + 1);
    setNotice("");
    setError("");
  }

  async function openFeedback(id: string, force = false) {
    if (!id || busyRef.current || pendingReadbackId) return;
    if (!force && id === editing?.id && id === selectedId) return;
    const targetWorkspace = workspace;
    const seq = ++detailSeqRef.current;
    setDetailLoadingId(id);
    setError("");
    setNotice("");
    setDuplicatePending(false);
    try {
      const record = await readFeedback(targetWorkspace, id);
      if (
        !mountedRef.current ||
        workspaceRef.current !== targetWorkspace ||
        detailSeqRef.current !== seq
      )
        return;
      showLoadedRecord(record, "已从本机读回需求。");
    } catch (reason) {
      if (
        !mountedRef.current ||
        workspaceRef.current !== targetWorkspace ||
        detailSeqRef.current !== seq
      )
        return;
      setError(errorText(reason, "读取本机需求失败"));
    } finally {
      if (
        mountedRef.current &&
        workspaceRef.current === targetWorkspace &&
        detailSeqRef.current === seq
      ) {
        setDetailLoadingId("");
      }
    }
  }

  async function submitNew(kind: "save" | "close") {
    if (busyRef.current || detailLoadingId || pendingReadbackId) return;
    const title = form.title.trim();
    if (!title) {
      setError("请先填写标题或原话。");
      return;
    }
    const targetWorkspace = workspace;
    const snapshot = form;
    const currentEditing = editing;
    const alive = () =>
      mountedRef.current && workspaceRef.current === targetWorkspace;
    busyRef.current = true;
    setAction(kind === "close" ? "close" : "save");
    setError("");
    setNotice("");
    try {
      if (!currentEditing && kind === "save" && !duplicatePending) {
        setAction("check");
        const queries = dedupQueries(snapshot);
        const seq = ++dedupSeqRef.current;
        setDedupKey(queries.join("\n"));
        setDedupLoading(true);
        setDedupError("");
        let candidates: FeedbackRecord[] = [];
        try {
          candidates = queries.length
            ? await findDuplicates(targetWorkspace, queries)
            : [];
        } catch (reason) {
          if (!alive()) return;
          setDedupLoading(false);
          setDuplicateItems([]);
          setDuplicatePending(true);
          setError(
            `查重失败，尚未保存：${errorText(reason, "无法查找已有需求")}。修改内容后会重新查重，或明确选择“仍然新建并保存”。`,
          );
          return;
        }
        if (!alive()) return;
        if (dedupSeqRef.current !== seq) {
          setDedupLoading(false);
          return;
        }
        setDedupLoading(false);
        setDedupKey(queries.join("\n"));
        setDuplicateItems(candidates);
        if (candidates.length) {
          setDuplicatePending(true);
          setError("");
          return;
        }
      }

      const targetStatus: FeedbackStatus =
        kind === "close" ? "closed" : (currentEditing?.status ?? "draft");
      const payload: MethodParams<"agent.feedback.save"> = {
        title,
        scenario: snapshot.scenario,
        expected: snapshot.expected,
        acceptance: snapshot.acceptance,
        status: targetStatus,
      };
      if (currentEditing) {
        payload.id = currentEditing.id;
        payload.revision = currentEditing.revision;
      }
      const sourceSessionId = currentEditing
        ? currentEditing.sessionId || propSession
        : propSession;
      if (sourceSessionId) payload.sessionId = sourceSessionId;
      setAction(kind === "close" ? "close" : "save");

      let saved: Record<string, unknown>;
      try {
        saved = await call("agent.feedback.save", targetWorkspace, payload);
      } catch (reason) {
        if (!alive()) return;
        setError(
          `${kind === "close" ? "关闭" : "保存"}失败，尚未读回：${errorText(reason, "请稍后重试")}`,
        );
        return;
      }
      if (!alive()) return;
      const savedId =
        compactText(isRecord(saved) ? saved.id : undefined) ||
        currentEditing?.id ||
        "";
      if (!savedId) {
        setError(
          "保存请求已返回，但引擎未给出需求编号，无法独立读回。请刷新列表确认。",
        );
        setListReload((value) => value + 1);
        return;
      }
      try {
        const record = await readFeedback(targetWorkspace, savedId);
        if (!alive()) return;
        const message =
          kind === "close"
            ? "需求已关闭，已从本机读回。"
            : record.status === "closed"
              ? "已关闭的需求已保存，已从本机读回。"
              : "草稿已保存，已从本机读回。";
        showSavedRecord(record, message);
      } catch (reason) {
        if (!alive()) return;
        setPendingReadbackId(savedId);
        setError(
          `${kind === "close" ? "关闭" : "保存"}请求已返回，但独立读回失败：${errorText(reason, "请重试读取")}。请先重新读取确认，避免重复保存。`,
        );
        setListReload((value) => value + 1);
      }
    } finally {
      if (workspaceRef.current === targetWorkspace) {
        busyRef.current = false;
        setAction(null);
      }
    }
  }

  async function retryReadback() {
    if (!pendingReadbackId || busyRef.current) return;
    const targetWorkspace = workspace;
    const id = pendingReadbackId;
    busyRef.current = true;
    setAction("save");
    setError("");
    setNotice("");
    try {
      const record = await readFeedback(targetWorkspace, id);
      if (!mountedRef.current || workspaceRef.current !== targetWorkspace)
        return;
      const message =
        record.status === "closed"
          ? "需求已保存，当前状态为已关闭，已从本机读回。"
          : "草稿已保存，已从本机读回。";
      showSavedRecord(record, message);
    } catch (reason) {
      if (!mountedRef.current || workspaceRef.current !== targetWorkspace)
        return;
      setError(
        `独立读回仍失败：${errorText(reason, "请稍后重试")}。请勿重复保存，可继续重新读取。`,
      );
    } finally {
      if (workspaceRef.current === targetWorkspace) {
        busyRef.current = false;
        setAction(null);
      }
    }
  }

  function handleClose() {
    if (busyRef.current) return;
    onClose();
  }

  const titleMissing = !form.title.trim();
  const primaryDisabled =
    action !== null ||
    Boolean(detailLoadingId) ||
    (!pendingReadbackId && titleMissing);
  const primaryDisabledReason = pendingReadbackId
    ? action !== null
      ? "正在处理当前操作"
      : undefined
    : titleMissing
      ? "先填写标题或原话"
      : action !== null || detailLoadingId
        ? "正在处理当前操作"
        : undefined;
  const closeDisabled =
    action !== null ||
    Boolean(detailLoadingId) ||
    Boolean(pendingReadbackId) ||
    titleMissing;
  const primaryBusy = action === "save" || action === "check";
  const primaryLabel = pendingReadbackId
    ? action === "save"
      ? "重新读取中…"
      : "重新读取并确认"
    : action === "check"
      ? "正在查重…"
      : action === "save"
        ? "处理中…"
        : editing
          ? "保存修改"
          : duplicatePending
            ? "仍然新建并保存"
            : "保存草稿";
  const closeLabel =
    action === "close" ? "关闭中…" : dirty ? "保存并关闭" : "关闭需求";
  const duplicateStatus = dedupLoading
    ? "正在查找相近需求…"
    : dedupError
      ? "查重暂不可用"
      : duplicateItems.length
        ? `${duplicateItems.length} 条相近`
        : dedupKey
          ? "未发现相近需求"
          : "输入标题或内容后查找";

  return (
    <Drawer
      open
      onClose={handleClose}
      title="产品需求草稿"
      width={940}
      className="feedback-drawer"
      footer={
        <>
          <span className="feedback-footer-note">
            <Lock size={13} strokeWidth={1.75} aria-hidden="true" />
            仅保存在本机，尚未提交
          </span>
          {editing?.status === "draft" && (
            <Button
              variant="secondary"
              disabled={closeDisabled}
              disabledReason={titleMissing ? "先填写标题或原话" : undefined}
              onClick={() => void submitNew("close")}
            >
              {closeLabel}
            </Button>
          )}
          <Button
            variant="primary"
            icon={
              primaryBusy ? (
                <LoaderCircle size={15} className="feedback-spin" />
              ) : undefined
            }
            disabled={primaryDisabled}
            disabledReason={primaryDisabledReason}
            onClick={() => {
              if (pendingReadbackId) void retryReadback();
              else void submitNew("save");
            }}
          >
            {primaryLabel}
          </Button>
        </>
      }
    >
      <div className="feedback-panel">
        <aside className="feedback-library" aria-label="本机需求列表">
          <div className="feedback-library-head">
            <div className="feedback-library-heading">
              <h3>本机需求</h3>
              <p>包含草稿与已关闭记录，仅保存在当前工作区本机。</p>
            </div>
            <Button
              size="sm"
              variant="secondary"
              icon={<Plus size={14} strokeWidth={1.75} />}
              disabled={listActionsLocked}
              onClick={startNewDraft}
            >
              新建草稿
            </Button>
          </div>

          <form
            className="feedback-search-row"
            role="search"
            onSubmit={(event) => {
              event.preventDefault();
              setListReload((value) => value + 1);
            }}
          >
            <div className="feedback-search-field">
              <Input
                size="sm"
                icon={<Search size={14} strokeWidth={1.75} />}
                value={search}
                onChange={(event) => setSearch(event.target.value)}
                placeholder="搜索标题或内容"
                aria-label="搜索本机产品需求"
              />
              {search && (
                <button
                  type="button"
                  className="feedback-search-clear"
                  aria-label="清除搜索"
                  onClick={() => setSearch("")}
                >
                  <X size={13} strokeWidth={1.75} />
                </button>
              )}
            </div>
            <Button
              type="submit"
              size="sm"
              variant="ghost"
              aria-label="刷新需求列表"
              title="刷新需求列表"
              icon={
                <RefreshCw
                  size={14}
                  strokeWidth={1.75}
                  className={listLoading ? "feedback-spin" : undefined}
                />
              }
            />
          </form>

          {listError && !items.length ? (
            <div className="feedback-list-error" role="alert">
              <p>{listError}</p>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => setListReload((value) => value + 1)}
              >
                重试
              </Button>
            </div>
          ) : listLoading && !items.length ? (
            <Skeleton lines={4} />
          ) : listLoaded && !items.length ? (
            <div className="feedback-list-empty">
              <FileText size={20} strokeWidth={1.6} aria-hidden="true" />
              <span>
                {search.trim() ? "没有匹配的本机需求" : "还没有本机需求草稿"}
              </span>
              <small>
                {search.trim()
                  ? "换一个标题或内容关键词。"
                  : "可以在右侧整理第一条产品需求。"}
              </small>
            </div>
          ) : (
            <div className="feedback-list" aria-busy={listLoading}>
              {items.map((item) => (
                <button
                  type="button"
                  className={
                    "feedback-list-item" +
                    (selectedId === item.id ? " is-selected" : "")
                  }
                  key={item.id}
                  disabled={listActionsLocked || listLoading}
                  aria-current={selectedId === item.id ? "true" : undefined}
                  onClick={() => void openFeedback(item.id)}
                >
                  <span className="feedback-list-item-head">
                    <span
                      className="feedback-list-item-title"
                      title={item.title || "未命名需求"}
                    >
                      {item.title.trim() || "未命名需求"}
                    </span>
                    <Badge tone={item.status === "closed" ? "muted" : "info"}>
                      {statusLabel(item.status)}
                    </Badge>
                  </span>
                  <span className="feedback-list-item-excerpt">
                    {summaryText(item)}
                  </span>
                  {item.updatedAt && (
                    <span className="feedback-list-item-meta">
                      更新于 {formatTimestamp(item.updatedAt)}
                    </span>
                  )}
                </button>
              ))}
            </div>
          )}
        </aside>

        <section className="feedback-editor" aria-label="需求草稿编辑区">
          <div className="feedback-editor-head">
            <div className="feedback-editor-heading">
              <div className="feedback-editor-title">
                <h3>
                  {editing
                    ? editing.status === "closed"
                      ? "已关闭的需求"
                      : "编辑需求草稿"
                    : "新需求草稿"}
                </h3>
                <Badge tone={editing?.status === "closed" ? "muted" : "info"}>
                  {statusLabel(editing?.status ?? "draft")}
                </Badge>
              </div>
              <p className="feedback-editor-meta">
                {editing ? (
                  <>
                    <span>
                      编号{" "}
                      <code title={editing.id}>{shortRef(editing.id)}</code>
                    </span>
                    <span>修订 {editing.revision}</span>
                    {editing.updatedAt && (
                      <span>更新于 {formatTimestamp(editing.updatedAt)}</span>
                    )}
                    {sourceSession && (
                      <span title={sourceSession}>
                        来源会话 <code>{shortRef(sourceSession)}</code>
                      </span>
                    )}
                    {dirty && (
                      <span className="feedback-dirty">有未保存修改</span>
                    )}
                  </>
                ) : (
                  <>
                    <span>新草稿，尚未保存</span>
                    {sourceSession && (
                      <span title={sourceSession}>
                        来源会话 <code>{shortRef(sourceSession)}</code>
                      </span>
                    )}
                  </>
                )}
              </p>
            </div>
            {editing && (
              <Button
                size="sm"
                variant="ghost"
                icon={
                  <RefreshCw
                    size={14}
                    strokeWidth={1.75}
                    className={
                      detailLoadingId === editing.id
                        ? "feedback-spin"
                        : undefined
                    }
                  />
                }
                disabled={
                  action !== null ||
                  Boolean(detailLoadingId) ||
                  Boolean(pendingReadbackId)
                }
                onClick={() => void openFeedback(editing.id, true)}
              >
                {detailLoadingId === editing.id
                  ? "读取中…"
                  : dirty
                    ? "放弃修改并重读"
                    : "重新读取"}
              </Button>
            )}
          </div>

          {notice && (
            <div className="feedback-notice" role="status">
              <CircleCheck size={15} strokeWidth={1.75} aria-hidden="true" />
              <span>{notice}</span>
            </div>
          )}
          {error && (
            <div className="feedback-alert" role="alert">
              <CircleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
              <span>{error}</span>
            </div>
          )}

          <div className="feedback-form">
            <Field label="标题 / 原话">
              <Input
                value={form.title}
                onChange={(event) => updateForm("title", event.target.value)}
                placeholder="写下想记录的产品需求或用户原话"
                disabled={formLocked}
              />
            </Field>
            <Field
              label="使用场景与目标"
              hint="在什么情况下遇到，现有做法为什么不够。"
            >
              <textarea
                className="feedback-textarea"
                rows={3}
                value={form.scenario}
                onChange={(event) => updateForm("scenario", event.target.value)}
                placeholder="描述使用场景与希望解决的问题"
                disabled={formLocked}
              />
            </Field>
            <Field label="期望结果" hint="希望 Vilox 如何处理。">
              <textarea
                className="feedback-textarea"
                rows={3}
                value={form.expected}
                onChange={(event) => updateForm("expected", event.target.value)}
                placeholder="写下期望看到的行为"
                disabled={formLocked}
              />
            </Field>
            <Field
              label="验收条件"
              hint="写出可以逐条核对、判断是否完成的条件。"
            >
              <textarea
                className="feedback-textarea"
                rows={3}
                value={form.acceptance}
                onChange={(event) =>
                  updateForm("acceptance", event.target.value)
                }
                placeholder="例如：保存后从本机读回，且保留原话与来源会话"
                disabled={formLocked}
              />
            </Field>
          </div>

          <section
            className={
              "feedback-duplicates" + (duplicatePending ? " is-pending" : "")
            }
            aria-label="相近需求查重"
            aria-busy={dedupLoading}
          >
            <div className="feedback-duplicates-head">
              <span className="feedback-duplicates-title">
                <GitCompare size={14} strokeWidth={1.75} aria-hidden="true" />
                查重
              </span>
              <span className="feedback-duplicates-status" aria-live="polite">
                {duplicateStatus}
              </span>
            </div>
            {dedupError && (
              <p className="feedback-duplicates-error">
                暂时无法查找相近需求：{dedupError}
                。修改内容后会重新查重，新建保存前也会再次检查。
              </p>
            )}
            {!editing && duplicateItems.length > 0 && (
              <p className="feedback-duplicates-lead">
                已有相近需求。可以直接编辑已有条目，或核对后明确选择新建，不会自动覆盖。
              </p>
            )}
            {visibleDuplicates.length > 0 && (
              <ul className="feedback-duplicate-list">
                {visibleDuplicates.map((item) => (
                  <li className="feedback-duplicate-item" key={item.id}>
                    <div className="feedback-duplicate-copy">
                      <div className="feedback-duplicate-head">
                        <strong title={item.title || "未命名需求"}>
                          {item.title.trim() || "未命名需求"}
                        </strong>
                        <Badge
                          tone={item.status === "closed" ? "muted" : "info"}
                        >
                          {statusLabel(item.status)}
                        </Badge>
                      </div>
                      <p className="feedback-duplicate-excerpt">
                        {summaryText(item)}
                      </p>
                      <span className="feedback-duplicate-meta">
                        {[
                          item.updatedAt
                            ? `更新于 ${formatTimestamp(item.updatedAt)}`
                            : "",
                          shortRef(item.id),
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    </div>
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={
                        listActionsLocked || detailLoadingId === item.id
                      }
                      onClick={() => void openFeedback(item.id)}
                    >
                      {detailLoadingId === item.id ? "读取中…" : "编辑已有"}
                    </Button>
                  </li>
                ))}
              </ul>
            )}
            {duplicateItems.length > visibleDuplicates.length && (
              <p className="feedback-duplicates-more">
                另有 {duplicateItems.length - visibleDuplicates.length}{" "}
                条相近需求，可缩小标题或内容后再查。
              </p>
            )}
            {duplicatePending && !editing && duplicateItems.length > 0 && (
              <p className="feedback-duplicates-confirm">
                尚未保存。请先核对相近条目，需要另建时点击底部“仍然新建并保存”。
              </p>
            )}
          </section>
        </section>
      </div>
    </Drawer>
  );
}
