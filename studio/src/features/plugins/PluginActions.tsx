import {
  createContext,
  lazy,
  Suspense,
  useContext,
  useEffect,
  useState,
  type ReactNode,
} from "react";
import { ArrowLeft, Pin, PinOff, Puzzle } from "lucide-react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type {
  InstalledPlugin,
  PluginAction,
  PluginActionUI,
} from "../../generated/protocol";
import { Button, EmptyState, Menu, Skeleton } from "../../ui";
import pkg from "../../../package.json";
const PluginActionForm = lazy(() => import("./PluginActionForm")
  .then(module => ({ default: module.PluginActionForm })));

type Placement = PluginActionUI["placements"][number];
type Entry = { id: string; plugin: InstalledPlugin; action: PluginAction };
type Inventory = {
  workspace: string;
  plugins: InstalledPlugin[];
  entries: Entry[];
  refresh: () => Promise<void>;
  error?: string;
};
const Registry = createContext<Inventory | undefined>(undefined);
const Pins = createContext<{ ids: string[]; toggle: (id: string) => void }>({
  ids: [],
  toggle() {},
});

export function usePluginInventory() {
  return useContext(Registry);
}

export function usePinnedPluginPages() {
  const inventory = useContext(Registry);
  const { ids } = useContext(Pins);
  const pages = inventory?.entries.filter(
    (entry) => entry.action.ui?.placements.includes("page"),
  ) ?? [];
  return ids.flatMap((id) => {
    const entry = pages.find((item) => item.id === id);
    return entry ? [{ id, label: labelFor(entry, pages) }] : [];
  });
}

function readPins(key: string): string[] {
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(key) ?? "[]");
    return Array.isArray(stored)
      ? stored.filter((id) => typeof id === "string")
      : [];
  } catch {
    return [];
  }
}

export function PluginUIProvider({ children }: { children: ReactNode }) {
  const { workspace, online, page, agentDisabled, subscribeEngineEvents } = useStudio();
  const pinKey = "vilox:plugin-pages:" + workspace;
  const [pinned, setPinned] = useState(() => ({
    key: pinKey,
    ids: readPins(pinKey),
  }));
  const ids = pinned.key === pinKey ? pinned.ids : readPins(pinKey);
  function toggle(id: string) {
    const next = ids.includes(id)
      ? ids.filter((item) => item !== id)
      : [...ids, id];
    localStorage.setItem(pinKey, JSON.stringify(next));
    setPinned({ key: pinKey, ids: next });
  }
  const needsInventory = ids.length > 0 || page === "extensions" || page === "settings" ||
    page === "network" || page === "runs" || (page === "overview" && !agentDisabled);
  const [inventory, setInventory] = useState<Inventory>();
  useEffect(() => {
    setInventory(undefined);
    if (!workspace || !online || !needsInventory) return;
    let generation = 0;
    async function refresh() {
      const request = ++generation;
      try {
        const plugins = await call("plugin.list", workspace, {});
        if (request !== generation) return;
        const entries = plugins
          .filter((plugin) => plugin.enabled && !plugin.problem)
          .flatMap((plugin) =>
            (plugin.actions ?? [])
              .filter((action) => action.ui)
              .map((action) => ({
                id: plugin.id + "/" + action.id,
                plugin,
                action,
              }))
          );
        setInventory({ workspace, plugins, entries, refresh });
      } catch (reason) {
        if (request === generation) {
          setInventory({
            workspace,
            plugins: [],
            entries: [],
            refresh,
            error: reason instanceof Error ? reason.message : String(reason),
          });
        }
      }
    }
    const unsubscribe = subscribeEngineEvents((event) => {
      if (event.kind !== "engine.events.gap" && event.kind !== "plugin.inventory.changed") return;
      if (!event.workspaceId || event.workspaceId === workspace) void refresh();
    });
    void refresh();
    return () => {
      generation++;
      unsubscribe();
    };
  }, [workspace, online, needsInventory, subscribeEngineEvents]);
  const current =
    online && inventory?.workspace === workspace ? inventory : undefined;
  return (
    <Registry.Provider value={current}>
      <Pins.Provider value={{ ids, toggle }}>{children}</Pins.Provider>
    </Registry.Provider>
  );
}

function labelFor(entry: Entry, entries: Entry[]) {
  return entries.some(
    (other) => other.id !== entry.id
      && other.action.name === entry.action.name,
  )
    ? entry.plugin.name + " · " + entry.action.name
    : entry.action.name;
}

export function PluginActions({
  placement,
  context,
  pluginId,
}: {
  pluginId?: string;
  placement: Placement;
  context?: Record<string, string | number | undefined>;
}) {
  const { workspace, workspaceInfo, navigate } = useStudio();
  const inventory = useContext(Registry);
  const entries = inventory?.entries.filter(
    (entry) =>
      (!pluginId || entry.plugin.id === pluginId)
      && entry.action.ui?.placements.includes(placement),
  ) ?? [];
  const [opened, setOpened] = useState<{
    entry: Entry;
    workspace: string;
    data: Record<string, string | number | undefined>;
  }>();
  useEffect(() => {
    setOpened((current) =>
      current
      && current.workspace === workspace
      && inventory?.entries.some((entry) => entry.id === current.entry.id && entry.plugin.version === current.entry.plugin.version)
        ? current
        : undefined
    );
  }, [workspace, inventory]);
  if (!entries.length) return null;
  function choose(entry: Entry) {
    if (placement === "page") {
      navigate("extensions", {
        extensionTab: "plugins",
        pluginPage: entry.id,
      });
      return;
    }
    setOpened({
      entry,
      workspace,
      data: { version: pkg.version, ...context },
    });
  }
  const active =
    opened && opened.workspace === workspace && entries.some((entry) => entry.id === opened.entry.id && entry.plugin.version === opened.entry.plugin.version)
      ? opened
      : undefined;
  return (
    <>
      {entries.length === 1 ? (
        <Button
          size="sm"
          variant="secondary"
          icon={<Puzzle size={14} />}
          onClick={() => choose(entries[0])}
        >
          {entries[0].action.name}
        </Button>
      ) : (
        <Menu
          ariaLabel="插件操作"
          trigger={<><Puzzle size={14} />插件操作</>}
          items={entries.map((entry) => ({
            label: labelFor(entry, entries),
            onSelect: () => choose(entry),
          }))}
        />
      )}
      {active && (
        <Suspense fallback={<Skeleton lines={3} />}>
          <PluginActionForm
            workspace={workspace}
            workspaceName={workspaceInfo?.name || "当前工作区"}
            plugin={active.entry.plugin}
            action={active.entry.action}
            context={active.data}
            onClose={() => setOpened(undefined)}
          />
        </Suspense>
      )}
    </>
  );
}

export function PluginPage({ id }: { id: string }) {
  const { workspace, workspaceInfo, navigate, online } = useStudio();
  const inventory = useContext(Registry);
  const entry = inventory?.entries.find(
    (item) =>
      item.id === id
      && item.action.ui?.placements.includes("page")
      && item.plugin.enabled
      && !item.plugin.problem,
  );
  const { ids, toggle } = useContext(Pins);
  const pinned = ids.includes(id);
  const close = () => navigate("extensions", { extensionTab: "plugins" });
  return (
    <div className="document-page">
      <header className="extension-header">
        <Button
          size="sm"
          variant="ghost"
          icon={<ArrowLeft size={14} />}
          onClick={close}
        >
          插件
        </Button>
        {entry && (
          <>
            <h1>{entry.action.name}</h1>
            <Button
              variant="ghost"
              size="sm"
              icon={pinned ? <PinOff size={14} /> : <Pin size={14} />}
              onClick={() => toggle(id)}
            >
              {pinned ? "取消固定" : "固定到侧栏"}
            </Button>
          </>
        )}
      </header>
      <div className="document-page-body">
        {entry ? (
          <Suspense fallback={<Skeleton lines={4} />}>
            <PluginActionForm
              key={entry.id + entry.plugin.version + workspace}
              embedded
              workspace={workspace}
              workspaceName={workspaceInfo?.name || "当前工作区"}
              plugin={entry.plugin}
              action={entry.action}
              context={{ version: pkg.version }}
              onClose={close}
            />
          </Suspense>
        ) : online && workspace && !inventory ? (
          <Skeleton lines={4} />
        ) : (
          <EmptyState
            title="插件页面不可用"
            description={
              inventory?.error
              ?? "请检查当前工作区的插件安装和启用状态。"
            }
          />
        )}
      </div>
    </div>
  );
}
