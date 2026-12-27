import { useStudio } from "../StudioContext";
import { EXTENSION_TABS, type ExtensionTab } from "../navigation";
import { Tabs } from "../ui";
import { PluginPage } from "./plugins/PluginActions";
import { PluginCenter } from "./Plugins";
import { CaseCenter } from "./cases/CaseCenter";
import { Resources } from "./resources/Resources";
import { CatalogSources } from "./settings/CatalogSources";

const tabs = Object.entries(EXTENSION_TABS).map(([id, label]) => ({ id, label }));

export function Extensions() {
  const { route, navigate, workspace, online } = useStudio();
  if (route.pluginPage) return <PluginPage id={route.pluginPage} />;
  const tab = route.extensionTab ?? "plugins";
  const open = (extensionTab: ExtensionTab) => navigate("extensions", { extensionTab });

  return (
    <div className="document-page extension-center">
      <header className="extension-header">
        <h1>扩展</h1>
        <Tabs items={tabs} value={tab} onChange={id => open(id as ExtensionTab)} />
      </header>
      {tab === "plugins" && <PluginCenter key={workspace} />}
      {tab === "resources" && <Resources key={workspace} />}
      {tab === "cases" && (
        <div className="document-page-body">
          <CaseCenter
            key={workspace}
            workspace={workspace}
            online={online}
            onConfigure={() => open("sources")}
            onChanged={(action, casePackage) => {
              if (action === "install") navigate("cases", { casesTab: "mine", casePackage });
            }}
          />
        </div>
      )}
      {tab === "sources" && (
        <div className="document-page-body">
          <div className="settings-pane"><CatalogSources key={workspace} /></div>
        </div>
      )}
    </div>
  );
}
