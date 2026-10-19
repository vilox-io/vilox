import { useEffect, useState } from "react";
import { call } from "../bridge";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
  date,
  json,
  names,
} from "../components/ui";
export function WorkspaceForm({
  submit,
}: {
  submit: (v: Record<string, unknown>) => Promise<void>;
}) {
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        const apps: Record<string, string> = {};
        for (const p of ["android", "ios", "harmony", "fake"]) {
          const v = String(f.get(p) ?? "");
          if (v) apps[p] = v;
        }
        void submit({
          name: f.get("name"),
          root: f.get("root"),
          apps,
          backendOrigins: [],
        });
      }}
    >
      <label>
        工作区名称
        <input name="name" required placeholder="例如：商城三端回归" />
      </label>
      <label>
        作者项目目录
        <input name="root" required placeholder="本机项目的绝对路径" />
      </label>
      <div className="form-grid">
        {["android", "ios", "harmony"].map((p) => (
          <label key={p}>
            {p === "android"
              ? "Android 包名"
              : p === "ios"
                ? "iOS Bundle ID"
                : "Harmony Bundle Name"}
            <input name={p} />
          </label>
        ))}
      </div>
      <details>
        <summary>模拟测试项目</summary>
        <label>
          模拟 App 身份
          <input name="fake" placeholder="dev.vilox.fixture" />
        </label>
      </details>
      <button className="primary">创建工作区</button>
    </form>
  );
}
export function RunForm({
  devices,
  versions,
  sessions,
  submit,
}: {
  devices: Device[];
  versions: CaseVersion[];
  sessions: Session[];
  submit: (v: Record<string, unknown>) => Promise<void>;
}) {
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        const borrowed = f.get("borrow") === "on";
        if (
          borrowed &&
          !window.confirm(
            "借用手工网络会话；结束后只在相关关键资源闭合时恢复最新规则。",
          )
        )
          return;
        void submit({
          definitionHash: f.get("definition"),
          deviceIds: f.getAll("devices"),
          kind: "regression",
          allowFlaky: f.get("flaky") === "on",
          borrowManualNetwork: borrowed,
        });
      }}
    >
      <label>
        已冻结版本
        <select name="definition" required>
          {versions.map((v) => (
            <option key={v.caseId + v.version} value={v.definitionHash}>
              {v.title} · v{v.version}
            </option>
          ))}
        </select>
      </label>
      {versions.length === 0 && (
        <p className="muted">先在用例页保存、校验并冻结一个版本。</p>
      )}
      <DeviceChoices devices={devices} />
      {sessions.some((s) => s.state === "active") && (
        <label className="check-label">
          <input name="borrow" type="checkbox" />
          明确借用占用中的手工网络会话
        </label>
      )}
      <label className="check-label">
        <input name="flaky" type="checkbox" />
        允许不稳定结果使用退出码 0（仍标为不稳定）
      </label>
      <button className="primary" disabled={!versions.length}>
        发起回归
      </button>
    </form>
  );
}
