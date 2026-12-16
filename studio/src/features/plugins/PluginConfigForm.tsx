import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../../bridge";
import type {
  PluginSetting,
  PluginSettingValue,
} from "../../generated/protocol";
import type { PluginView } from "../../studio-state";
import { Badge, Banner, Button, Field, Input, toast } from "../../ui";

type SettingStatus = Record<string, PluginSettingValue>;

interface ConfigState {
  status: SettingStatus;
  values: Record<string, string>;
  loading: boolean;
  saving: boolean;
  error: string;
}

const INITIAL_STATE: ConfigState = {
  status: {},
  values: {},
  loading: false,
  saving: false,
  error: "",
};

function errorMessage(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function statusFromSettings(
  fields: PluginSetting[],
  values: PluginSettingValue[],
): SettingStatus {
  const secretKeys = new Set(
    fields.filter((field) => field.secret).map((field) => field.key),
  );
  return Object.fromEntries(values.map((item) => [
    item.key,
    {
      key: item.key,
      set: item.set,
      value: item.set && !secretKeys.has(item.key) ? item.value : undefined,
    },
  ]));
}

function readbackMatches(
  fields: PluginSetting[],
  submitted: Record<string, string>,
  values: PluginSettingValue[],
) {
  const byKey = new Map(values.map((item) => [item.key, item]));
  return Object.entries(submitted).every(([key, expected]) => {
    const item = byKey.get(key);
    if (expected === "") return item?.set === false;
    if (!item?.set) return false;
    const field = fields.find((candidate) => candidate.key === key);
    return Boolean(field?.secret) || item.value === expected;
  });
}

export function PluginConfigForm({
  plugin,
  workspace,
  workspaceName,
  onSaved,
}: {
  plugin: PluginView;
  workspace: string;
  workspaceName?: string;
  onSaved?: () => void;
}) {
  const fields = plugin.settings ?? [];
  const [state, setState] = useState<ConfigState>(INITIAL_STATE);
  const requestRef = useRef({ active: true, sequence: 0 });

  useLayoutEffect(() => {
    const requests = requestRef.current;
    requests.active = true;
    return () => {
      requests.active = false;
      requests.sequence++;
    };
  }, []);

  function isCurrent(request: number) {
    return requestRef.current.active
      && requestRef.current.sequence === request;
  }

  async function readSettings() {
    if (!workspace || !fields.length) return;
    const request = ++requestRef.current.sequence;
    setState((previous) => ({
      ...previous,
      loading: true,
      error: "",
    }));
    try {
      const result = await call("plugin.settings.get", workspace, {
        pluginId: plugin.id,
      });
      if (!isCurrent(request)) return;
      setState((previous) => ({
        ...previous,
        status: statusFromSettings(fields, result.values),
        loading: false,
      }));
    } catch (reason) {
      if (!isCurrent(request)) return;
      setState((previous) => ({
        ...previous,
        loading: false,
        error: errorMessage(reason),
      }));
    }
  }

  useEffect(() => {
    if (workspace && fields.length) void readSettings();
  }, []);

  function save(event: FormEvent) {
    event.preventDefault();
    const submitted = Object.fromEntries(
      Object.entries(state.values).filter(([, value]) => value.length > 0),
    );
    if (Object.keys(submitted).length) void updateSettings(submitted);
  }

  async function updateSettings(submitted: Record<string, string>) {
    if (!workspace || state.saving || state.loading) return;
    const request = ++requestRef.current.sequence;
    setState((previous) => ({ ...previous, saving: true, error: "" }));
    let written = false;
    try {
      await call("plugin.settings.set", workspace, {
        pluginId: plugin.id,
        values: submitted,
      });
      if (!isCurrent(request)) return;
      written = true;
      const result = await call("plugin.settings.get", workspace, {
        pluginId: plugin.id,
      });
      if (!isCurrent(request)) return;
      const status = statusFromSettings(fields, result.values);
      const matches = readbackMatches(fields, submitted, result.values);
      setState((previous) => {
        const values = { ...previous.values };
        for (const key of Object.keys(submitted)) delete values[key];
        return {
          ...previous,
          status,
          values,
          saving: false,
          error: matches ? "" : "读取结果与提交的设置不一致，请刷新核对。",
        };
      });
      if (matches) toast("工作区插件设置已更新", "ok");
      onSaved?.();
    } catch (reason) {
      if (!isCurrent(request)) return;
      setState((previous) => ({
        ...previous,
        saving: false,
        error: (written ? "已提交，读取结果失败。" : "") + errorMessage(reason),
      }));
    }
  }

  if (!workspace || !fields.length) return null;
  const busy = state.saving || state.loading;

  return (
    <section aria-label="工作区插件设置" className="plugin-config">
      <div className="plugin-config-head">
        <p className="plugin-config-note">
          工作区「{workspaceName || workspace}」
        </p>
        <Button
          variant="ghost"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={busy}
          onClick={() => void readSettings()}
        >
          {state.loading ? "读取中…" : "刷新"}
        </Button>
      </div>
      <form
        className="settings-form plugin-config-form"
        onSubmit={(event) => void save(event)}
      >
        {fields.map((field) => (
          <div className="plugin-setting-row" key={field.key}>
            <Field
              label={
                <span>
                  {field.label}{" "}
                  <Badge tone={state.status[field.key]?.set ? "ok" : "muted"}>
                    {state.status[field.key]?.set ? "已设置" : "未设置"}
                  </Badge>
                </span>
              }
              hint={field.hint}
            >
              <Input
                type={field.secret ? "password" : "text"}
                autoComplete={field.secret ? "new-password" : "off"}
                disabled={busy}
                value={
                  state.values[field.key]
                  ?? (field.secret ? "" : state.status[field.key]?.value ?? "")
                }
                placeholder={
                  state.status[field.key]?.set
                    ? "已设置；输入新值可替换"
                    : "未设置"
                }
                onChange={(event) => {
                  const value = event.currentTarget.value;
                  setState((previous) => ({
                    ...previous,
                    values: {
                      ...previous.values,
                      [field.key]: value,
                    },
                  }));
                }}
              />
            </Field>
            {state.status[field.key]?.set && (
              <Button
                variant="ghost"
                size="sm"
                disabled={busy}
                aria-label={`清除 ${field.label}`}
                type="button"
                onClick={() => void updateSettings({ [field.key]: "" })}
              >
                清除
              </Button>
            )}
          </div>
        ))}
        {state.error && <Banner tone="err">{state.error}</Banner>}
        <div className="plugin-config-actions">
          <p className="plugin-config-note">
            留空保留原值。点击「清除」立即删除该项设置。
          </p>
          <Button
            variant="primary"
            type="submit"
            disabled={
              busy
              || !fields.some((field) => state.values[field.key]?.length)
            }
          >
            {state.saving ? "保存中…" : "保存到当前工作区"}
          </Button>
        </div>
      </form>
    </section>
  );
}
