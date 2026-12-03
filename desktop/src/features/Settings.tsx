import { Cpu, Database, FolderKanban, RadioTower, Sparkles } from "lucide-react";
import { useStudio } from "../StudioContext";
import { SETTINGS_TABS, type SettingsTab } from "../navigation";
import { PageHeader } from "../ui";
import { EngineSettings } from "./EngineSettings";
import { ModelSettings } from "./ModelSettings";
import { WorkspaceManagement } from "./WorkspaceManagement";
import { CaptureHosts } from "./settings/CaptureHosts";
import { DataSources } from "./settings/DataSources";
import "../styles/settings.css";

const TABS = [
  { id: "workspace", icon: FolderKanban },
  { id: "engine", icon: Cpu },
  { id: "model", icon: Sparkles },
  { id: "sources", icon: Database },
  { id: "capture", icon: RadioTower },
] as const satisfies ReadonlyArray<{ id: SettingsTab; icon: typeof Cpu }>;

export function Settings({ tab }: { tab?: SettingsTab }) {
  const { workspace } = useStudio();
  const selected: SettingsTab = tab ?? (workspace ? "workspace" : "engine");

  return (
    <div className="settings-page">
      <PageHeader
        title="设置"
        description="工作区、引擎、模型、数据来源和抓包域名。"
      />
      <div className="settings-layout">
        <nav className="settings-nav" aria-label="设置分类">
          {TABS.map(({ id, icon: Icon }) => (
            <button
              key={id}
              type="button"
              className={"settings-nav-item" + (id === selected ? " is-selected" : "")}
              aria-current={id === selected ? "page" : undefined}
              onClick={() => {
                window.location.hash = "#/settings?tab=" + id;
              }}
            >
              <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
              <span>{SETTINGS_TABS[id]}</span>
            </button>
          ))}
        </nav>
        <div className="settings-pane">
          <header className="settings-pane-head">
            <h2>{SETTINGS_TABS[selected]}</h2>
          </header>
          {selected === "workspace" && <WorkspaceManagement />}
          {selected === "engine" && <EngineSettings />}
          {selected === "model" && <ModelSettings />}
          {selected === "sources" && <DataSources />}
          {selected === "capture" && <CaptureHosts />}
        </div>
      </div>
    </div>
  );
}
