import { useEffect, useState } from "react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { WorkspaceView } from "../studio-state";
import { Button, Field, Input, toast } from "../ui";
import { CaptureHosts } from "./settings/CaptureHosts";

const PLATFORMS = [
  { id: "android", label: "Android 包名" },
  { id: "ios", label: "iOS Bundle ID" },
  { id: "harmony", label: "HarmonyOS 包名" },
] as const;

export function WorkspaceManagement() {
  const { online, workspace, workspaceInfo, busy, refreshWorkspaces, setError } = useStudio();
  const [name, setName] = useState("");
  const [apps, setApps] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setName(workspaceInfo?.name ?? "");
    setApps(workspaceInfo?.apps ?? {});
  }, [workspaceInfo]);

  async function save() {
    if (!workspace) return;
    setSaving(true);
    setError("");
    try {
      const nextApps = { ...(workspaceInfo?.apps ?? {}) };
      for (const platform of PLATFORMS) {
        const value = (apps[platform.id] ?? "").trim();
        if (value) nextApps[platform.id] = value;
        else delete nextApps[platform.id];
      }
      await call("workspace.update", "", {
        workspaceId: workspace,
        name: name.trim(),
        apps: nextApps,
      }) as WorkspaceView;
      await refreshWorkspaces();
      toast("工作区已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

  if (!workspace) {
    return (
      <section className="settings-section">
        <p className="settings-note">还没有工作区。从侧栏的工作区菜单新建一个。</p>
      </section>
    );
  }

  return (
    <>
    <section className="settings-section" aria-label="工作区">
      <div className="settings-section-head">
        <div>
          <h3>工作区</h3>
          <p className="settings-note">用例、Mock 和运行记录保存在工作区目录。</p>
        </div>
      </div>
      <div className="settings-form">
        <Field label="名称">
          <Input value={name} onChange={event => setName(event.target.value)} disabled={!online || saving} />
        </Field>
        <Field label="目录" hint="目录创建后不在这里移动。">
          <Input value={workspaceInfo?.root ?? ""} readOnly />
        </Field>
        {PLATFORMS.map(platform => (
          <Field label={platform.label} key={platform.id}>
            <Input
              value={apps[platform.id] ?? ""}
              placeholder={platform.id === "ios" ? "com.example.app" : "com.example.app"}
              disabled={!online || saving}
              onChange={event => setApps(current => ({ ...current, [platform.id]: event.target.value }))}
            />
          </Field>
        ))}
        <div className="settings-actions">
          <Button
            variant="primary"
            disabled={!online || saving || busy || !name.trim()}
            onClick={() => void save()}
          >
            {saving ? "..." : "保存"}
          </Button>
        </div>
      </div>
    </section>
    <CaptureHosts />
    </>
  );
}
