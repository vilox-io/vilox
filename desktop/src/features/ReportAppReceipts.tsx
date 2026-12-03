import type { RunCommit, RunPlan } from "../run-submission";
import { platformLabel } from "../run-submission";
import { Badge } from "../ui";

function commitRows(run: RunPlan): RunCommit[] {
  if (Array.isArray(run.commits)) return run.commits;
  if (!run.commits) return [];
  return Object.entries(run.commits).map(([source, value]) => {
    if (typeof value === "string") return { source, sha: value };
    return { source: value.repo || source, sha: value.sha, fallback: value.fallback };
  });
}

function environmentLabel(environment: unknown) {
  if (environment === undefined || environment === null || environment === "") return "默认环境";
  if (typeof environment === "string") return environment;
  return JSON.stringify(environment);
}

function sceneLabel(value: unknown) {
  if (value === undefined || value === null || value === "") return "";
  if (typeof value === "string") return value;
  if (typeof value === "object") {
    const name = (value as { name?: unknown }).name;
    if (typeof name === "string" && name) return name;
    return "已选择";
  }
  return String(value);
}

export function ReportAppReceipts({ run }: { run: RunPlan }) {
  const app = run.app;
  const commits = commitRows(run);
  const scene = sceneLabel(run.mockScene ?? run.scene);
  if (!app && !commits.length && !run.environment) {
    return <p className="s4-muted">这次运行没有记录 App 或环境信息。</p>;
  }
  return (
    <div className="s4-facts">
      <dl>
        {app?.name && <div><dt>App</dt><dd>{app.name}</dd></div>}
        {app?.appId && <div><dt>App ID</dt><dd><code>{app.appId}</code></dd></div>}
        {app?.platform && <div><dt>平台</dt><dd>{platformLabel(app.platform)}</dd></div>}
        {(app?.version || app?.build) && (
          <div>
            <dt>版本</dt>
            <dd>{[app.version, app.build && `构建 ${app.build}`].filter(Boolean).join(" · ")}</dd>
          </div>
        )}
        {(app?.source || app?.path) && (
          <div><dt>安装来源</dt><dd>{app.source ?? app.path}</dd></div>
        )}
        {app?.commit && (
          <div><dt>App commit</dt><dd><code>{app.commit.slice(0, 12)}</code></dd></div>
        )}
        <div><dt>环境</dt><dd>{environmentLabel(run.environment)}</dd></div>
        {scene && <div><dt>Mock 场景</dt><dd>{scene}</dd></div>}
      </dl>
      {!!commits.length && (
        <div className="s4-commit-list">
          <span className="s4-facts-label">代码与协议</span>
          {commits.map(commit => (
            <div className="s4-commit-row" key={commit.source}>
              <span>{commit.source}</span>
              <code>{commit.sha.slice(0, 12)}</code>
              {commit.fallback && <Badge tone="warn">master</Badge>}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
