import { useEffect, useState } from "react";
import { call } from "../bridge";
import type { Attempt, Device, Run, Verdict, GoalView } from "../generated/protocol";
import type { Perform } from "../types";
import { Badge, names } from "../components/ui";
import { RunTrace } from "./RunTrace";
import { GoalTrace } from "./GoalTrace";
import { deviceLabel } from "../device-state";

interface Details {
  run: Run;
  attempts: Attempt[];
  goals: GoalView[];
  matrix: Array<{
    testId: string;
    title: string;
    deviceId: string;
    status?: string;
    applicable?: boolean;
    verdict?: Verdict;
  }>;
}

export function LiveRun({
  run,
  activityRevision,
  devices,
  workspace,
  online,
  perform,
  openReport,
}: {
  run: Run;
  activityRevision?: string;
  devices: Device[];
  workspace: string;
  online: boolean;
  perform: Perform;
  openReport: (id: string) => void;
}) {
  const [details, setDetails] = useState<Details | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!online) {
      setDetails(null);
      return;
    }
    let active = true;
    void call("run.details", workspace, { runId: run.runId })
      .then((value) => {
        if (active) {
          setDetails(value);
          setError("");
        }
      })
      .catch((error: unknown) => {
        if (active)
          setError(error instanceof Error ? error.message : "执行详情不可用");
      });
    return () => {
      active = false;
    };
  }, [run, activityRevision, workspace, online]);
  const current = details?.run ?? run;
  return (
    <section className="panel run-live">
      <div className="panel-heading">
        <h2>当前运行 · {current.runId.slice(-12)}</h2>
        <Badge state={current.verdict?.headline ?? current.lifecycle} />
      </div>
      {error && <p role="alert">{error}</p>}
      {!online && <p>执行引擎离线，执行详情不可用。仅已封存报告可离线读取。</p>}
      {online && (
        <>
          <div className="actions">
            {current.deviceIds.map((id) => (
              <div key={id}>
                <span>
                  {deviceLabel(devices.find((device) => device.deviceId === id), id)}
                </span>{" "}
                <button
                  className="danger"
                  disabled={
                    !!current.sealedAt ||
                    current.cancelRequested ||
                    current.cancelledDeviceIds?.includes(id)
                  }
                  onClick={() =>
                    void perform(
                      () =>
                        call("run.cancelDevice", workspace, {
                          runId: current.runId,
                          deviceId: id,
                        }),
                      "本机停止请求已登记；其他设备继续运行。",
                    )
                  }
                >
                  停止此设备
                </button>
              </div>
            ))}
            <button
              className="danger"
              disabled={!!current.sealedAt || current.cancelRequested}
              onClick={() =>
                void perform(
                  () => call("run.cancel", workspace, { runId: current.runId }),
                  "全部设备停止请求已登记；原生结算须分别核对。",
                )
              }
            >
              ■ 停止运行 ⌘.
            </button>
            <button
              disabled={!current.sealedAt}
              onClick={() => openReport(current.runId)}
            >
              打开已封存报告
            </button>
          </div>
          <RunTrace key={workspace+":"+current.runId} workspace={workspace} runId={current.runId} online={online} />
          {details?.goals && <GoalTrace goals={details.goals} devices={devices} />}
          {details && (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>用例 / 设备</th>
                    {current.deviceIds.map((id) => (
                      <th key={id} title={id}>
                        {deviceLabel(devices.find((device) => device.deviceId === id), id)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {Array.from(
                    new Set(details.matrix.map((row) => row.testId)),
                  ).map((testId) => (
                    <tr key={testId}>
                      <td>
                        {
                          details.matrix.find((row) => row.testId === testId)
                            ?.title
                        }
                      </td>
                      {current.deviceIds.map((deviceId) => {
                        const attempts = details.attempts
                          .filter(
                            (attempt) =>
                              attempt.testId === testId &&
                              attempt.deviceId === deviceId,
                          )
                          .sort((a, b) => a.index - b.index);
                        const attempt = attempts.at(-1);
                        const result = details.matrix.find(
                          (row) =>
                            row.testId === testId && row.deviceId === deviceId,
                        );
                        return (
                          <td key={deviceId}>
                            {result?.status === "skip" || result?.applicable === false ? <span title="不计入这台设备的必测项"><Badge state="skip">平台不适用</Badge></span> : <Badge
                              state={
                                attempt && !attempt.sealedAt
                                  ? attempt.lifecycle
                                  : (result?.verdict?.headline ?? "not_run")
                              }
                            />}
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {details?.attempts
            .filter((attempt) => !attempt.sealedAt)
            .map((attempt) => (
              <div className="check-card" key={attempt.attemptId}>
                <strong>
                  {deviceLabel(devices.find((device) => device.deviceId === attempt.deviceId), attempt.deviceId)}{" "}
                  · 第 {attempt.index + 1} 次尝试
                </strong>
                <span>
                  生命周期：{names[attempt.lifecycle] ?? attempt.lifecycle}
                </span>
                <span>
                  检查{" "}
                  {
                    attempt.checks.filter((check) => check.status === "pass")
                      .length
                  }
                  /{attempt.checks.length}
                </span>
                <span>
                  未确认输入{" "}
                  {
                    attempt.inputs.filter((input) =>
                      input.settlement === "interrupted" || input.settlement === "running",
                    ).length
                  }
                </span>
                <span>
                  待结算资源{" "}
                  {
                    attempt.cleanup.filter(
                      (resource) => resource.status !== "closed",
                    ).length
                  }
                </span>
                <small>
                  执行中的结果尚未封存；停止请求的完成情况以各设备的执行和资源收尾结果为准。
                </small>
              </div>
            ))}
        </>
      )}
    </section>
  );
}
