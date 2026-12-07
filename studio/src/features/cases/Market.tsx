import { useEffect, useState } from "react";
import { Boxes, FileCode2, Layers3, RefreshCw, Store, Upload } from "lucide-react";
import { useStudio } from "../../StudioContext";
import { MARKET_TABS, type MarketTab } from "../../navigation";
import { Badge, Button, EmptyState, PageHeader, Skeleton, Tabs } from "../../ui";
import { MyPublishes } from "../publish/MyPublishes";
import { PublishWizard } from "../publish/PublishWizard";
import { UpdatesPanel } from "../publish/UpdatesPanel";
import { Resources } from "../resources/Resources";
import { CaseCenter } from "./CaseCenter";
import { entryDetail, listMarketEntries, MARKET_MODE, sourceLabel, type MarketEntryDetail } from "./market-data";
import "./market.css";

function MarketLibrary({
  kind,
  workspace,
  online,
  onOpenCases,
}: {
  kind: "plugin" | "resource";
  workspace: string;
  online: boolean;
  onOpenCases: () => void;
}) {
  const [entries, setEntries] = useState<MarketEntryDetail[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    setLoading(true);
    setError("");
    void listMarketEntries(kind)
      .then(setEntries)
      .catch(cause => setError(cause instanceof Error ? cause.message : "读取目录失败"))
      .finally(() => setLoading(false));
  }, [kind]);

  return (
    <section className="market-section">
      <PageHeader
        title={kind === "plugin" ? "插件市场" : "资源库"}
        description={kind === "plugin"
          ? "发现协议、构建定位和广告执行插件。安装与依赖详情由用例安装计划统一处理。"
          : "浏览可挂载的协议 schema、Mock 与运行资源，版本策略跟随发布源。"}
      />
      <div className="market-mode-note">
        <Badge tone={MARKET_MODE === "mock" ? "warn" : "ok"}>
          {MARKET_MODE === "mock" ? "本地样例数据" : "Engine 实时目录"}
        </Badge>
        <span>
          {MARKET_MODE === "mock"
            ? "当前使用 T01 样例，真实目录接线后由 catalog.* 提供。"
            : online ? "目录读取已切换到 Engine。" : "Engine 未连接，实时目录请求会直接报错。"}
        </span>
      </div>
      {loading && <Skeleton lines={7} />}
      {error && <p className="market-error-text" role="alert">{error}</p>}
      {!loading && !error && !entries.length && (
        <EmptyState
          icon={kind === "plugin" ? <Boxes size={32} strokeWidth={1.75} /> : <Layers3 size={32} strokeWidth={1.75} />}
          title={kind === "plugin" ? "还没有可用插件" : "还没有可用资源"}
          description="检查市场源配置，或从发布流程上传新内容。"
        />
      )}
      <div className="market-card-grid">
        {entries.map(detail => (
          <article className="market-entry-card" key={detail.entry.sourceId + detail.entry.entryId}>
            <div className="market-entry-static-head">
              <span className="market-entry-icon" aria-hidden="true">
                {kind === "plugin"
                  ? <Boxes size={18} strokeWidth={1.7} />
                  : <Layers3 size={18} strokeWidth={1.7} />}
              </span>
              <span className="market-entry-copy">
                <span className="market-entry-title">
                  <strong>{detail.entry.displayName ?? detail.entry.entryId}</strong>
                  <Badge tone="muted">{detail.entry.version ?? "未声明版本"}</Badge>
                </span>
                <span className="market-entry-description">{detail.description}</span>
              </span>
            </div>
            <div className="market-entry-meta">
              <span>{sourceLabel(detail.entry.sourceId)}</span>
              {detail.author && <span>{detail.author}</span>}
              <span>{detail.platforms.join(" · ") || "平台未声明"}</span>
            </div>
            <dl className="market-definition-list market-library-facts">
              <div><dt>修订</dt><dd><code>{detail.entry.revision.slice(0, 12)}</code></dd></div>
              <div><dt>文件</dt><dd>{detail.files.length || "未声明"}</dd></div>
              <div>
                <dt>依赖</dt>
                <dd>{detail.dependencies.map(item => item.displayName ?? item.entryId).join("、") ||
                  (detail.metadataAvailable ? "无" : "未声明")}</dd>
              </div>
            </dl>
            <footer className="market-entry-foot">
              <span>{detail.environments.join(" · ") || "适用环境未声明"}</span>
              <button type="button" className="market-text-action" onClick={onOpenCases}>
                在用例中安装
              </button>
            </footer>
          </article>
        ))}
      </div>
      {workspace && !online && (
        <p className="market-muted">工作区已选择，连接 Engine 后可生成安装与挂载计划。</p>
      )}
    </section>
  );
}

export function Market({ tab }: { tab: MarketTab }) {
  const studio = useStudio();
  const [publishOpen, setPublishOpen] = useState(false);
  const [publishVersion, setPublishVersion] = useState(0);
  const [checkVersion, setCheckVersion] = useState(0);
  const [notice, setNotice] = useState("");

  function navigateTab(next: MarketTab) {
    studio.navigate("market", { marketTab: next });
  }

  const tabs = [
    { id: "plugins", label: MARKET_TABS.plugins },
    { id: "resources", label: MARKET_TABS.resources },
    { id: "cases", label: MARKET_TABS.cases },
    { id: "publishes", label: MARKET_TABS.publishes },
    { id: "updates", label: MARKET_TABS.updates },
  ];

  return (
    <div className="market-page">
      <header className="market-page-head">
        <div>
          <span className="market-page-kicker"><Store size={14} strokeWidth={1.75} />市场</span>
          <h1>把可复用的测试能力带进工作区</h1>
          <p>插件、协议资源与团队用例共用一个目录，安装计划明确显示依赖和版本冲突。</p>
        </div>
        <Button
          variant="primary"
          icon={<Upload size={15} strokeWidth={1.75} />}
          onClick={() => setPublishOpen(true)}
        >
          发布
        </Button>
      </header>
      <div className="market-page-tabs">
        <Tabs items={tabs} value={tab} onChange={value => navigateTab(value as MarketTab)} />
        <button
          type="button"
          className="market-tab-refresh"
          aria-label="刷新市场"
          title="刷新市场"
          onClick={() => {
            setPublishVersion(value => value + 1);
            setCheckVersion(value => value + 1);
          }}
        >
          <RefreshCw size={15} strokeWidth={1.75} />
        </button>
      </div>
      {notice && (
        <div className="market-success-note" role="status">
          <FileCode2 size={15} strokeWidth={1.75} />
          <span>{notice}</span>
        </div>
      )}
      {tab === "plugins" && (
        <MarketLibrary kind="plugin" workspace={studio.workspace} online={studio.online} onOpenCases={() => navigateTab("cases")} />
      )}
      {tab === "resources" && (
        <Resources />
      )}
      {tab === "cases" && (
        <CaseCenter
          workspace={studio.workspace}
          online={studio.online}
          onInstalled={() => {
            setNotice("用例与依赖已安装，已切换到“我的用例”。");
            studio.navigate("cases");
          }}
        />
      )}
      {tab === "publishes" && (
        <div key={publishVersion}>
          <MyPublishes onPublish={() => setPublishOpen(true)} />
        </div>
      )}
      {tab === "updates" && (
        <div key={checkVersion}>
          <UpdatesPanel workspace={studio.workspace} />
        </div>
      )}
      <PublishWizard
        open={publishOpen}
        workspace={studio.workspace}
        online={studio.online}
        onClose={() => setPublishOpen(false)}
        onPublished={() => {
          setPublishOpen(false);
          setPublishVersion(value => value + 1);
          navigateTab("publishes");
        }}
      />
    </div>
  );
}
