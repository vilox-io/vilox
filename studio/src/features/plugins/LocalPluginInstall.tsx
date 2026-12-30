import { useEffect, useState } from "react";
import { callWithCursor } from "../../bridge";
import { Button, Dialog, Field, Input, toast } from "../../ui";
import { messageOf } from "./pluginView";

export function LocalPluginInstall({ workspace, onRefresh }: {
  workspace: string;
  onRefresh: () => void;
}) {
  const [source, setSource] = useState<string>();
  const [request, setRequest] = useState<AbortController>();
  const [error, setError] = useState("");
  useEffect(() => () => request?.abort(), [request]);

  async function install() {
    const path = source?.trim();
    if (!path || request) return;
    const controller = new AbortController();
    setRequest(controller);
    setError("");
    try {
      const { result } = await callWithCursor<"plugin.install">(
        ["plugin.install", workspace, { source: path }], controller.signal,
      );
      setSource(undefined);
      toast(`${result.name} ${result.version} 已安装到当前工作区`, "ok");
      onRefresh();
    } catch (cause) {
      if (controller.signal.aborted) {
        setSource(undefined);
        onRefresh();
      } else {
        setError(messageOf(cause));
      }
    } finally {
      setRequest(undefined);
    }
  }

  return <>
    <Button size="sm" variant="secondary" onClick={() => { setError(""); setSource(""); }}>
      本地安装
    </Button>
    <Dialog open={source !== undefined} title="安装本地插件"
      onClose={() => setSource(undefined)}
      closeDisabledReason={request ? "安装中，可点击取消安装" : undefined}
      footer={<>
        <Button variant="secondary" onClick={() => request ? request.abort() : setSource(undefined)}>
          {request ? "取消安装" : "取消"}
        </Button>
        <Button disabled={!!request || !source?.trim()} onClick={() => void install()}>
          {request ? "安装中…" : "安装"}
        </Button>
      </>}>
      <Field label="插件路径" hint="填写本机插件 ZIP 或已构建插件目录的绝对路径。">
        <Input value={source ?? ""} disabled={!!request} autoComplete="off"
          onChange={event => setSource(event.target.value)} />
      </Field>
      {error && <p role="alert">{error}</p>}
    </Dialog>
  </>;
}
