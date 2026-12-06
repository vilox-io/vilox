import { FolderKanban, Info, KeyRound } from "lucide-react";
import { useStudio } from "../StudioContext";
import { SETTINGS_TABS, type SettingsTab } from "../navigation";
import { PageHeader } from "../ui";
import { WorkspaceManagement } from "./WorkspaceManagement";
import { About } from "./settings/About";
import { EnvironmentVariables } from "./settings/EnvironmentVariables";
import "../styles/settings.css";

const TABS = [
  { id: "env", icon: KeyRound },
  { id: "workspace", icon: FolderKanban },
  { id: "about", icon: Info },
] as const satisfies ReadonlyArray<{ id: SettingsTab; icon: typeof Info }>;

export function Settings({ tab }: { tab?: SettingsTab }) {
  const { workspace, navigate } = useStudio();
  const selected: SettingsTab = tab ?? (workspace ? "env" : "about");

  return (
    <div className="settings-page">
      <PageHeader title="设置" />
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
          <header className="settings-pane-head">
            <h2>{SETTINGS_TABS[selected]}</h2>
          </header>
          {selected === "env" && <EnvironmentVariables />}
          {selected === "workspace" && <WorkspaceManagement />}
          {selected === "about" && <About />}
        </div>
      </div>
    </div>
  );
}
