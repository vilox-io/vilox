import { useEffect, useMemo, useRef, useState } from "react";
import {
  FileText,
  Play,
  Search,
  Smartphone,
  type LucideIcon,
} from "lucide-react";
import { deviceLabel } from "../device-state";
import type { CaseDraft, CaseVersion, Run } from "../generated/protocol";
import { MAIN_PAGES, type Page } from "../navigation";
import { useStudio } from "../StudioContext";
import { Dialog, Kbd } from "../ui";
import "../styles/quick-jump.css";

type JumpGroup = "页面" | "在线设备" | "用例" | "最近运行";

interface JumpItem {
  id: string;
  group: JumpGroup;
  label: string;
  detail: string;
  icon: LucideIcon;
  keywords: string;
  select: () => void;
}

const GROUP_ORDER: JumpGroup[] = ["页面", "在线设备", "用例", "最近运行"];

function runKindLabel(run: Run) {
  if (run.kind === "exploration") return "探索";
  if (run.kind === "draft") return "草稿试验";
  if (run.kind === "qualification") return "复跑验证";
  return "版本回归";
}

function runTitle(run: Run, versions: CaseVersion[]) {
  return versions.find(version => version.definitionHash === run.definitionHash)?.title ?? runKindLabel(run);
}

function runTime(value: string) {
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "时间未知";
  return parsed.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function caseDrafts(drafts: CaseDraft[]) {
  const latest = new Map<string, CaseDraft>();
  for (const draft of drafts) {
    const previous = latest.get(draft.caseId);
    if (!previous || draft.revision > previous.revision) latest.set(draft.caseId, draft);
  }
  return latest;
}

function caseVersions(versions: CaseVersion[]) {
  const latest = new Map<string, CaseVersion>();
  for (const version of versions) {
    if (version.draft) continue;
    const previous = latest.get(version.caseId);
    if (!previous || version.version > previous.version) latest.set(version.caseId, version);
  }
  return latest;
}

export function QuickJump({ onClose }: { onClose: () => void }) {
  const {
    workspace,
    drafts,
    versions,
    devices,
    runs,
    online,
    setPage,
    setReport,
    setSelectedDeviceId,
    setSelectedRun,
    openDraft,
    openReport,
  } = useStudio();
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const items = useMemo(() => {
    const result: JumpItem[] = MAIN_PAGES.map(page => ({
      id: "page:" + page.id,
      group: "页面",
      label: page.label,
      detail: "",
      icon: page.icon,
      keywords: page.label + " " + page.id,
      select: () => {
        setPage(page.id as Page);
        if (page.id !== "runs") setReport(null);
      },
    }));

    for (const device of devices.filter(item => item.presence?.status !== "absent")) {
      const name = deviceLabel(device);
      result.push({
        id: "device:" + device.deviceId,
        group: "在线设备",
        label: name,
        detail: [device.platform, device.kind === "simulator" ? "模拟器" : "真机", device.osVersion]
          .filter(Boolean)
          .join(" · "),
        icon: Smartphone,
        keywords: [name, device.platform, device.kind, device.alias, device.model, device.osVersion, device.deviceId]
          .filter(Boolean)
          .join(" "),
        select: () => {
          setSelectedDeviceId(device.deviceId);
          setPage("inspect");
        },
      });
    }

    const draftsByCase = caseDrafts(drafts);
    const versionsByCase = caseVersions(versions);
    const caseIds = [...new Set([...draftsByCase.keys(), ...versionsByCase.keys()])];
    for (const caseId of caseIds) {
      const draft = draftsByCase.get(caseId);
      const version = versionsByCase.get(caseId);
      const title = draft?.title || version?.title || caseId;
      result.push({
        id: "case:" + caseId,
        group: "用例",
        label: title,
        detail: draft ? `草稿 r${draft.revision}` : version ? `冻结 v${version.version}` : caseId,
        icon: FileText,
        keywords: [title, caseId, draft?.title, version?.title].filter(Boolean).join(" "),
        select: () => {
          if (draft && online) openDraft(workspace, { caseId: draft.caseId, revision: draft.revision });
          else setPage("cases");
        },
      });
    }

    const recentRuns = runs
      .filter(run => run.workspaceId === workspace)
      .slice()
      .sort((left, right) => Date.parse(right.createdAt) - Date.parse(left.createdAt))
      .slice(0, 8);
    for (const run of recentRuns) {
      const title = runTitle(run, versions);
      result.push({
        id: "run:" + run.runId,
        group: "最近运行",
        label: title,
        detail: `${runKindLabel(run)} · ${runTime(run.createdAt)} · ${run.runId.slice(-8)}`,
        icon: Play,
        keywords: [title, run.runId, run.kind, run.lifecycle, run.verdict?.headline].filter(Boolean).join(" "),
        select: () => {
          setSelectedRun(run);
          setReport(null);
          setPage("runs");
          if (run.sealedAt) void openReport(run.runId);
        },
      });
    }

    return result;
  }, [
    devices,
    drafts,
    online,
    openDraft,
    openReport,
    runs,
    setPage,
    setReport,
    setSelectedDeviceId,
    setSelectedRun,
    versions,
    workspace,
  ]);

  const groups = useMemo(() => {
    const term = query.trim().toLocaleLowerCase();
    const visible = term
      ? items.filter(item => item.keywords.toLocaleLowerCase().includes(term))
      : items;
    return GROUP_ORDER
      .map(group => ({ group, items: visible.filter(item => item.group === group) }))
      .filter(group => group.items.length);
  }, [items, query]);
  const results = groups.flatMap(group => group.items);
  const active = results[activeIndex];

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  useEffect(() => {
    if (activeIndex < results.length) return;
    setActiveIndex(Math.max(0, results.length - 1));
  }, [activeIndex, results.length]);

  useEffect(() => {
    itemRefs.current[activeIndex]?.scrollIntoView({ block: "nearest" });
  }, [activeIndex]);

  function select(item: JumpItem | undefined) {
    if (!item) return;
    onClose();
    item.select();
  }

  return <Dialog
    open
    title="快速跳转"
    onClose={onClose}
    footer={<>
      <span className="jump-hint"><Kbd>↑</Kbd><Kbd>↓</Kbd>选择</span>
      <span className="jump-hint"><Kbd>↵</Kbd>跳转</span>
      <span className="jump-hint"><Kbd>Esc</Kbd>关闭</span>
    </>}
  >
    <div className="jump-dialog">
      <label className="jump-search">
        <Search size={17} strokeWidth={1.75} aria-hidden="true" />
        <input
          autoFocus
          value={query}
          placeholder="搜索页面、设备、用例或运行"
          aria-label="搜索页面、设备、用例或运行"
          onChange={event => setQuery(event.target.value)}
          onKeyDown={event => {
            if (event.key === "ArrowDown") {
              event.preventDefault();
              setActiveIndex(current => results.length ? (current + 1) % results.length : 0);
            } else if (event.key === "ArrowUp") {
              event.preventDefault();
              setActiveIndex(current => results.length ? (current - 1 + results.length) % results.length : 0);
            } else if (event.key === "Enter") {
              event.preventDefault();
              select(active);
            }
          }}
        />
      </label>
      {results.length ? (
        <div className="jump-results" role="listbox" aria-label="快速跳转结果">
          {groups.map(group => (
            <section
              className={"jump-group" + (group.group === "页面" ? " is-pages" : "")}
              key={group.group}
              aria-label={group.group}
            >
              <h3>{group.group}</h3>
              {group.items.map(item => {
                const index = results.indexOf(item);
                const Icon = item.icon;
                return <button
                  key={item.id}
                  ref={node => { itemRefs.current[index] = node; }}
                  type="button"
                  role="option"
                  aria-selected={index === activeIndex}
                  data-active={index === activeIndex || undefined}
                  className={"jump-item" + (index === activeIndex ? " is-active" : "")}
                  onMouseMove={() => setActiveIndex(index)}
                  onClick={() => select(item)}
                >
                  <span className="jump-item-icon"><Icon size={16} strokeWidth={1.75} /></span>
                  <span className="jump-item-copy">
                    <strong>{item.label}</strong>
                    <span>{item.detail}</span>
                  </span>
                </button>;
              })}
            </section>
          ))}
        </div>
      ) : (
        <p className="jump-empty">没有匹配的页面、设备、用例或运行。</p>
      )}
    </div>
  </Dialog>;
}
