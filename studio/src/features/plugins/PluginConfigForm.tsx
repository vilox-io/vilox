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
  PluginAccount,
  PluginSetting,
  PluginSettingValue,
} from "../../generated/protocol";
import type { PluginView } from "../../studio-state";
import { Badge, Banner, Button, Field, Input, Select, toast } from "../../ui";
import {
  PluginAccounts,
  accountScopeLabel,
  settingHint,
  settingStatus,
  type PluginSettingStatus,
} from "./PluginAccounts";

interface ConfigState {
  scope: string;
  status: PluginSettingStatus;
  values: Record<string, string>;
  accountId: string;
  loaded: boolean;
  loading: boolean;
  saving: boolean;
  binding: boolean;
  error: string;
}

interface AccountsState {
  scope: string;
  items: PluginAccount[];
  loading: boolean;
  error: string;
}

const INITIAL_CONFIG: ConfigState = {
  scope: "",
  status: {},
  values: {},
  accountId: "",
  loaded: false,
  loading: false,
  saving: false,
  binding: false,
  error: "",
};

const INITIAL_ACCOUNTS: AccountsState = {
  scope: "",
  items: [],
  loading: false,
  error: "",
};

function errorMessage(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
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
  onSaved,
}: {
  plugin: PluginView;
  workspace: string;
  workspaceName?: string;
  onSaved?: () => void;
}) {
  const fields = plugin.settings ?? [];
  const scope = JSON.stringify([
    workspace,
    plugin.id,
    plugin.version,
    fields.length,
  ]);
  const [configState, setConfigState] = useState<ConfigState>(() => ({
    ...INITIAL_CONFIG,
    scope,
  }));
  const [accountsStateValue, setAccountsState] = useState<AccountsState>(() => ({
    ...INITIAL_ACCOUNTS,
    scope,
  }));
  const config = configState.scope === scope ? configState : INITIAL_CONFIG;
  const accountsState = accountsStateValue.scope === scope
    ? accountsStateValue
    : INITIAL_ACCOUNTS;
  const settingsRef = useRef(0);
  const accountsRef = useRef(0);
  const scopeRef = useRef(scope);
  scopeRef.current = scope;

  useLayoutEffect(() => {
    return () => {
      settingsRef.current++;
      accountsRef.current++;
    };
  }, [scope]);

  async function readSettings() {
    if (!workspace || !fields.length) return;
    const targetWorkspace = workspace;
    const targetScope = scope;
    const request = ++settingsRef.current;
    setConfigState((previous) => ({
      ...previous,
      scope: targetScope,
      loading: true,
      error: "",
    }));
    try {
      const result = await call("plugin.settings.get", targetWorkspace, {
        pluginId: plugin.id,
      });
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setConfigState((previous) => ({
        ...previous,
        scope: targetScope,
        status: settingStatus(fields, result.values),
        accountId: result.accountId ?? "",
        values: {},
        loaded: true,
        loading: false,
      }));
    } catch (reason) {
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setConfigState((previous) => ({
        ...previous,
        scope: targetScope,
        loading: false,
        error: errorMessage(reason),
      }));
    }
  }

  async function loadAccounts() {
    if (!workspace) return;
    const targetWorkspace = workspace;
    const targetScope = scope;
    const request = ++accountsRef.current;
    setAccountsState((previous) => ({
      ...previous,
      scope: targetScope,
      loading: true,
      error: "",
    }));
    try {
      const result = await call("plugin.account.list", targetWorkspace, {
        pluginId: plugin.id,
      });
      if (
        request !== accountsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setAccountsState({
        scope: targetScope,
        items: result,
        loading: false,
        error: "",
      });
    } catch (reason) {
      if (
        request !== accountsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setAccountsState((previous) => ({
        ...previous,
        scope: targetScope,
        loading: false,
        error: errorMessage(reason),
      }));
    }
  }

  useEffect(() => {
    setConfigState({ ...INITIAL_CONFIG, scope });
    setAccountsState({ ...INITIAL_ACCOUNTS, scope });
    if (!workspace || !fields.length) return;
    void readSettings();
    void loadAccounts();
  }, [scope]);

  async function bindAccount(nextAccountId: string) {
    if (
      !workspace
      || config.binding
      || !config.loaded
      || nextAccountId === config.accountId
    ) return;
    const targetWorkspace = workspace;
    const targetScope = scope;
    const request = ++settingsRef.current;
    setConfigState((previous) => ({
      ...previous,
      scope: targetScope,
      binding: true,
      error: "",
    }));
    try {
      const result = await call("plugin.account.bind", targetWorkspace, {
        pluginId: plugin.id,
        accountId: nextAccountId,
      });
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setConfigState((previous) => ({
        ...previous,
        scope: targetScope,
        status: settingStatus(fields, result.values),
        accountId: result.accountId ?? "",
        values: {},
        loaded: true,
        binding: false,
      }));
      const selected = accountsState.items.find(
        (account) => account.accountId === result.accountId,
      );
      toast(
        result.accountId
          ? `当前工作区已改用共享账号「${selected?.name ?? "共享账号"}」`
          : "已恢复当前工作区专用配置",
        "ok",
      );
      onSaved?.();
      void loadAccounts();
    } catch (reason) {
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setConfigState((previous) => ({
        ...previous,
        scope: targetScope,
        binding: false,
        error: errorMessage(reason),
      }));
    }
  }

  function save(event: FormEvent) {
    event.preventDefault();
    if (config.accountId) return;
    const submitted = Object.fromEntries(
      Object.entries(config.values).filter(([, value]) => value.length > 0),
    );
    if (Object.keys(submitted).length) void updateSettings(submitted);
  }

  async function updateSettings(submitted: Record<string, string>) {
    if (
      !workspace
      || config.accountId
      || config.saving
      || config.loading
      || config.binding
    ) return;
    const targetWorkspace = workspace;
    const targetScope = scope;
    const request = ++settingsRef.current;
    setConfigState((previous) => ({
      ...previous,
      scope: targetScope,
      saving: true,
      error: "",
    }));
    let written = false;
    try {
      await call("plugin.settings.set", targetWorkspace, {
        pluginId: plugin.id,
        values: submitted,
      });
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      written = true;
      const result = await call("plugin.settings.get", targetWorkspace, {
        pluginId: plugin.id,
      });
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      const status = settingStatus(fields, result.values);
      const matches = readbackMatches(fields, submitted, result.values);
      setConfigState((previous) => {
        const values = { ...previous.values };
        for (const key of Object.keys(values)) {
          if (values[key] === "" || Object.hasOwn(submitted, key)) delete values[key];
        }
        return {
          ...previous,
          scope: targetScope,
          status,
          values,
          accountId: result.accountId ?? "",
          loaded: true,
          saving: false,
          error: matches ? "" : "读取结果与提交的设置不一致，请刷新核对。",
        };
      });
      if (matches) toast("当前工作区专用设置已更新", "ok");
      onSaved?.();
    } catch (reason) {
      if (
        request !== settingsRef.current
        || scopeRef.current !== targetScope
      ) return;
      setConfigState((previous) => ({
        ...previous,
        scope: targetScope,
        saving: false,
        error: (written ? "已提交，读取结果失败。" : "") + errorMessage(reason),
      }));
    }
  }

  function handleAccountSaved(saved: PluginAccount) {
    if (scopeRef.current !== scope) return;
    accountsRef.current++;
    setAccountsState((previous) => {
      const current = previous.scope === scope ? previous : INITIAL_ACCOUNTS;
      const exists = current.items.some(
        (account) => account.accountId === saved.accountId,
      );
      return {
        ...current,
        scope,
        items: exists
          ? current.items.map((account) =>
              account.accountId === saved.accountId ? saved : account
            )
          : [...current.items, saved],
        loading: false,
        error: "",
      };
    });
    if (saved.accountId === config.accountId) {
      void readSettings();
      onSaved?.();
    }
  }

  function handleAccountRemoved(accountId: string) {
    if (scopeRef.current !== scope) return;
    accountsRef.current++;
    setAccountsState((previous) => {
      const current = previous.scope === scope ? previous : INITIAL_ACCOUNTS;
      return {
        ...current,
        scope,
        items: current.items.filter(
          (account) => account.accountId !== accountId,
        ),
        loading: false,
        error: "",
      };
    });
    if (accountId === config.accountId) {
      void readSettings();
      onSaved?.();
    }
  }

  if (!workspace || !fields.length) return null;

  const busy = config.loading || config.saving || config.binding;
  const boundAccount = config.accountId
    ? accountsState.items.find(
        (account) => account.accountId === config.accountId,
      )
    : undefined;
  const boundStatus = boundAccount
    ? settingStatus(fields, boundAccount.values)
    : undefined;

  return (
    <section aria-label="当前工作区插件配置" className="plugin-config">
      <div className="plugin-config-head">
        <p className="plugin-config-note">以下配置仅作用于当前工作区。</p>
        <Button
          variant="ghost"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={busy || accountsState.loading}
          onClick={() => {
            void readSettings();
            void loadAccounts();
          }}
        >
          {config.loading || accountsState.loading ? "读取中…" : "刷新"}
        </Button>
      </div>

      <Field
        label="当前工作区配置来源"
        hint="选择共享账号后，当前工作区内所有应用都将使用它。切回「当前工作区专用」可恢复原配置。"
      >
        <Select
          value={config.accountId}
          disabled={busy || !config.loaded}
          aria-busy={config.binding}
          onChange={(event) => void bindAccount(event.currentTarget.value)}
        >
          <option value="">当前工作区专用</option>
          {accountsState.items.map((account) => (
            <option key={account.accountId} value={account.accountId}>
              {account.name}
            </option>
          ))}
          {config.accountId && !boundAccount && (
            <option value={config.accountId}>
              {accountsState.loading
                ? "正在读取共享账号…"
                : "当前绑定的共享账号"}
            </option>
          )}
        </Select>
      </Field>

      {config.binding && (
        <p className="plugin-config-note">正在切换当前工作区的配置来源…</p>
      )}
      {config.error && <Banner tone="err">{config.error}</Banner>}

      {!config.loaded ? (
        <p className="plugin-config-note">
          {config.loading ? "正在读取当前工作区配置…" : "刷新后查看当前工作区配置。"}
        </p>
      ) : boundAccount && boundStatus ? (
        <div className="plugin-account-bound" aria-label="当前使用的共享账号">
          <div className="plugin-account-bound-head">
            <div className="plugin-account-title">
              <Badge tone="ok">共享账号</Badge>
              <strong>{boundAccount.name}</strong>
            </div>
          </div>
          <p className="plugin-config-note">
            当前工作区正在使用该共享账号，原专用配置已保留。修改账号内容会同步影响其绑定的所有工作区。
          </p>
          <p className="plugin-account-scope">
            影响范围：
            {accountsState.loading
              ? "正在更新绑定范围…"
              : accountScopeLabel(boundAccount)}
          </p>
          <dl className="plugin-account-values">
            {fields.map((field) => {
              const item = boundStatus[field.key];
              return (
                <div className="plugin-account-value-row" key={field.key}>
                  <dt>{field.label}</dt>
                  <dd>
                    {item?.set ? (
                      item.value === undefined ? (
                        <Badge tone="ok">已设置</Badge>
                      ) : (
                        <code>{item.value}</code>
                      )
                    ) : (
                      <Badge tone="muted">未设置</Badge>
                    )}
                  </dd>
                </div>
              );
            })}
          </dl>
        </div>
      ) : config.accountId ? (
        <div className="plugin-account-bound" aria-label="当前绑定的共享账号">
          <div className="plugin-account-title">
            <Badge tone="warn">共享账号</Badge>
            <strong>账号暂不可用</strong>
          </div>
          <p className="plugin-config-note">
            当前工作区已绑定共享账号，但账号内容尚未读取。请刷新，或在上方切回「当前工作区专用」。
          </p>
        </div>
      ) : (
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
                    <Badge
                      tone={config.status[field.key]?.set ? "ok" : "muted"}
                    >
                      {config.status[field.key]?.set ? "已设置" : "未设置"}
                    </Badge>
                  </span>
                }
                hint={settingHint(field, config.status[field.key])}
              >
                <Input
                  type={field.secret ? "password" : "text"}
                  autoComplete={field.secret ? "new-password" : "off"}
                  disabled={busy}
                  value={
                    config.values[field.key]
                    ?? config.status[field.key]?.value
                    ?? ""
                  }
                  placeholder={
                    config.status[field.key]?.set
                      ? "已设置；输入新值可替换"
                      : "未设置"
                  }
                  onChange={(event) => {
                    const value = event.currentTarget.value;
                    setConfigState((previous) => ({
                      ...previous,
                      values: {
                        ...previous.values,
                        [field.key]: value,
                      },
                    }));
                  }}
                />
              </Field>
              {config.status[field.key]?.set && (
                <Button
                  variant="ghost"
                  size="sm"
                  type="button"
                  disabled={busy}
                  aria-label={`清除 ${field.label}`}
                  onClick={() => void updateSettings({ [field.key]: "" })}
                >
                  清除
                </Button>
              )}
            </div>
          ))}
          <div className="plugin-config-actions">
            <p className="plugin-config-note">
              仅当前工作区使用。留空保留原值；点击「清除」立即删除该项。
            </p>
            <Button
              variant="primary"
              type="submit"
              disabled={
                busy
                || !fields.some(
                  (field) => config.values[field.key]?.length,
                )
              }
            >
              {config.saving ? "保存中…" : "保存专用设置"}
            </Button>
          </div>
        </form>
      )}

      <PluginAccounts
        workspace={workspace}
        plugin={plugin}
        accounts={accountsState.items}
        boundAccountId={config.accountId}
        loading={accountsState.loading}
        error={accountsState.error}
        busy={config.binding}
        onRetry={() => void loadAccounts()}
        onSaved={handleAccountSaved}
        onRemoved={handleAccountRemoved}
      />
    </section>
  );
}
