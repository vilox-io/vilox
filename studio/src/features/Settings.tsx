import { Cpu, FolderKanban, HardDrive, Info, KeyRound, Library, Palette, SlidersHorizontal } from "lucide-react";
import { useStudio } from "../StudioContext";
import { SETTINGS_TABS, type SettingsTab } from "../navigation";
import { PageHeader } from "../ui";
import { WorkspaceManagement } from "./WorkspaceManagement";
import { About } from "./settings/About";
import { Appearance } from "./settings/Appearance";
import { CatalogSources } from "./settings/CatalogSources";
import { EnvironmentVariables } from "./settings/EnvironmentVariables";
import { General } from "./settings/General";
import { Storage } from "./settings/Storage";
import { ModelSettings } from "./ModelSettings";
import "../styles/settings.css";

const TABS = [
  { id: "general", icon: SlidersHorizontal },
  { id: "appearance", icon: Palette },
  { id: "model", icon: Cpu },
  { id: "env", icon: KeyRound },
  { id: "storage", icon: HardDrive },
  { id: "catalog", icon: Library },
  { id: "workspace", icon: FolderKanban },
  { id: "about", icon: Info },
] as const satisfies ReadonlyArray<{ id: SettingsTab; icon: typeof Info }>;

export function Settings({ tab }: { tab?: SettingsTab }) {
  const { workspace, navigate } = useStudio();
  const selected: SettingsTab = tab ?? (workspace ? "general" : "about");

  return (
    <div className="document-page settings-page">
      <PageHeader title="设置" />
      <div className="document-page-body">
        <div className="settings-layout">
          <nav className="settings-nav" aria-label="设置分类">
            {TABS.map(({ id, icon: Icon }) => (
              <button
                key={id}
                type="button"
                className={"settings-nav-item" + (id === selected ? " is-selected" : "")}
                aria-current={id === selected ? "page" : undefined}
                onClick={() => navigate("settings", { settingsTab: id })}
              >
                <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
                <span>{SETTINGS_TABS[id]}</span>
              </button>
            ))}
          </nav>
          <div className="settings-pane">
            {selected === "general" && <General />}
            {selected === "appearance" && <Appearance />}
            {selected === "model" && <ModelSettings />}
            {selected === "env" && <EnvironmentVariables />}
            {selected === "storage" && <Storage />}
            {selected === "catalog" && <CatalogSources />}
            {selected === "workspace" && <WorkspaceManagement />}
            {selected === "about" && <About />}
          </div>
        </div>
      </div>
    </div>
  );
}
