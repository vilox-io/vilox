import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { call } from "../../bridge";
import type {
  PluginAccount,
  PluginSetting,
  PluginSettingValue,
} from "../../generated/protocol";
import type { PluginView } from "../../studio-state";
import { Badge, Banner, Button, Dialog, Field, Input, toast } from "../../ui";
import "./PluginAccounts.css";

export type PluginSettingStatus = Record<string, PluginSettingValue>;

export interface PluginAccountsProps {
  workspace: string;
  plugin: PluginView;
  accounts: PluginAccount[];
  boundAccountId: string;
  loading: boolean;
  error: string;
  busy: boolean;
  onRetry: () => void;
  onSaved: (account: PluginAccount) => void;
  onRemoved: (accountId: string) => void;
}

export function settingStatus(
  fields: PluginSetting[],
  values: PluginSettingValue[],
): PluginSettingStatus {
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

export function accountScopeLabel(account: PluginAccount) {
  return account.workspaceNames.length
    ? account.workspaceNames.join("、")
    : "尚未绑定工作区";
}

function errorMessage(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

export function settingHint(
  field: PluginSetting,
  status: PluginSettingValue | undefined,
  editingAccount = false,
) {
  if (field.secret && editingAccount) {
    return [field.hint, "密钥不会回显；留空保留原值。"].filter(Boolean).join(" ");
  }
  if (!field.secret && status?.set && status.value === undefined) {
    return [field.hint, "原值已隐藏，留空保留。替换后，新值将按普通字段显示。"]
      .filter(Boolean)
      .join(" ");
  }
  return field.hint;
}

function AccountEditorDialog({
  workspace,
  plugin,
  account,
  onClose,
  onSaved,
}: {
  workspace: string;
  plugin: PluginView;
  account?: PluginAccount;
  onClose: () => void;
  onSaved: (account: PluginAccount) => void;
}) {
  const fields = plugin.settings ?? [];
  const initialStatus = settingStatus(fields, account?.values ?? []);
  const formId = useId();
  const [name, setName] = useState(account?.name ?? "");
  const [draftValues, setDraftValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(fields.map((field) => [
      field.key,
      initialStatus[field.key]?.value ?? "",
    ]))
  );
  const [cleared, setCleared] = useState<Record<string, boolean>>({});
  const [nameError, setNameError] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const scope = JSON.stringify([workspace, plugin.id, plugin.version]);
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  const requestRef = useRef(0);

  useLayoutEffect(() => () => {
    requestRef.current++;
  }, [scope, account?.accountId]);

  const scopeNote = account
    ? account.workspaceNames.length
      ? `影响范围：${accountScopeLabel(account)}。保存后，这些工作区会立即使用新内容。`
      : "尚未绑定工作区。保存后不会自动绑定当前工作区。"
    : "新账号单独保存，绑定到工作区后生效。";

  async function save() {
    if (!workspace || saving) return;
    const trimmedName = name.trim();
    if (!trimmedName) {
      setNameError("请输入账号名。");
      return;
    }
    const payload: Record<string, string> = {};
    for (const field of fields) {
      const key = field.key;
      const draft = draftValues[key] ?? "";
      if (cleared[key] === true) {
        payload[key] = "";
      } else if (draft !== "" && draft !== initialStatus[key]?.value) {
        payload[key] = draft;
      }
    }
    const targetWorkspace = workspace;
    const targetScope = scope;
    const request = ++requestRef.current;
    setSaving(true);
    setError("");
    try {
      const saved = await call("plugin.account.save", targetWorkspace, {
        pluginId: plugin.id,
        ...(account ? { accountId: account.accountId } : {}),
        name: trimmedName,
        values: payload,
      });
      if (
        request !== requestRef.current
        || scopeRef.current !== targetScope
      ) return;
      toast(account ? "共享账号已更新" : "共享账号已创建", "ok");
      onSaved(saved);
    } catch (reason) {
      if (
        request !== requestRef.current
        || scopeRef.current !== targetScope
      ) return;
      setError(errorMessage(reason));
      setSaving(false);
    }
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    void save();
  }

  return (
    <Dialog
      open
      onClose={() => {
        if (!saving) onClose();
      }}
      title={account ? "编辑共享账号" : "新建共享账号"}
      footer={
        <>
          <Button size="sm" type="button" disabled={saving} onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            variant="primary"
            type="submit"
            form={formId}
            disabled={saving}
          >
            {saving ? "保存中…" : "保存"}
          </Button>
        </>
      }
    >
      <form id={formId} className="plugin-account-form" onSubmit={submit}>
        <p className="plugin-account-dialog-scope">{scopeNote}</p>
        <Field
          label="账号名"
          hint="用于在配置来源中区分不同账号。"
          error={nameError}
        >
          <Input
            value={name}
            disabled={saving}
            autoFocus
            placeholder="例如：测试账号"
            onChange={(event) => {
              setName(event.currentTarget.value);
              if (nameError) setNameError("");
            }}
          />
        </Field>
        <div className="plugin-account-fields">
          {fields.map((field) => {
            const isSet = initialStatus[field.key]?.set === true;
            const isCleared = cleared[field.key] === true;
            return (
              <div className="plugin-setting-row" key={field.key}>
                <Field
                  label={
                    <span className="plugin-account-field-label">
                      {field.label}
                      <Badge
                        tone={isCleared ? "warn" : isSet ? "ok" : "muted"}
                      >
                        {isCleared
                          ? "待清除"
                          : isSet
                            ? "已设置"
                            : "未设置"}
                      </Badge>
                    </span>
                  }
                  hint={settingHint(field, initialStatus[field.key], Boolean(account))}
                >
                  <Input
                    type={field.secret ? "password" : "text"}
                    autoComplete={field.secret ? "new-password" : "off"}
                    disabled={saving}
                    value={draftValues[field.key] ?? ""}
                    placeholder={
                      isCleared
                        ? "保存后清除"
                        : isSet
                          ? field.secret
                            ? "已设置；留空保留，输入新值可替换"
                            : "已设置"
                          : field.secret
                            ? "未设置"
                            : "输入值"
                    }
                    onChange={(event) => {
                      const value = event.currentTarget.value;
                      setDraftValues((previous) => ({
                        ...previous,
                        [field.key]: value,
                      }));
                      if (isCleared) {
                        setCleared((previous) => ({
                          ...previous,
                          [field.key]: false,
                        }));
                      }
                    }}
                  />
                </Field>
                {isSet && (
                  <Button
                    variant="ghost"
                    size="sm"
                    type="button"
                    disabled={saving}
                    aria-label={
                      isCleared
                        ? `撤销清除 ${field.label}`
                        : `清除 ${field.label}`
                    }
                    onClick={() => {
                      if (isCleared) {
                        setCleared((previous) => ({
                          ...previous,
                          [field.key]: false,
                        }));
                        setDraftValues((previous) => ({
                          ...previous,
                          [field.key]: initialStatus[field.key]?.value ?? "",
                        }));
                        return;
                      }
                      setCleared((previous) => ({
                        ...previous,
                        [field.key]: true,
                      }));
                      setDraftValues((previous) => ({
                        ...previous,
                        [field.key]: "",
                      }));
                    }}
                  >
                    {isCleared ? "撤销" : "清除"}
                  </Button>
                )}
              </div>
            );
          })}
        </div>
        {error && <Banner tone="err">{error}</Banner>}
      </form>
    </Dialog>
  );
}

function DeleteAccountDialog({
  workspace,
  account,
  boundAccountId,
  onClose,
  onRemoved,
}: {
  workspace: string;
  account: PluginAccount;
  boundAccountId: string;
  onClose: () => void;
  onRemoved: (accountId: string) => void;
}) {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const inUse = account.accountId === boundAccountId
    || account.workspaceNames.length > 0;
  const scope = JSON.stringify([
    workspace,
    account.pluginId,
    account.accountId,
  ]);
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  const requestRef = useRef(0);

  useLayoutEffect(() => () => {
    requestRef.current++;
  }, [scope]);

  async function remove() {
    if (!workspace || saving || inUse) return;
    const targetWorkspace = workspace;
    const targetScope = scope;
    const request = ++requestRef.current;
    setSaving(true);
    setError("");
    try {
      const result = await call("plugin.account.remove", targetWorkspace, {
        pluginId: account.pluginId,
        accountId: account.accountId,
      });
      if (
        request !== requestRef.current
        || scopeRef.current !== targetScope
      ) return;
      if (!result.removed) {
        toast("账号不存在或已被删除", "info");
        onRemoved(account.accountId);
        return;
      }
      toast("共享账号已删除", "ok");
      onRemoved(account.accountId);
    } catch (reason) {
      if (
        request !== requestRef.current
        || scopeRef.current !== targetScope
      ) return;
      setError(errorMessage(reason));
      setSaving(false);
    }
  }

  return (
    <Dialog
      open
      onClose={() => {
        if (!saving) onClose();
      }}
      title="删除共享账号"
      footer={
        <>
          <Button size="sm" type="button" disabled={saving} onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            variant="danger"
            disabled={saving || inUse}
            disabledReason={
              inUse ? "账号正在被工作区使用，解除绑定后才能删除。" : undefined
            }
            onClick={() => void remove()}
          >
            {saving ? "删除中…" : "删除"}
          </Button>
        </>
      }
    >
      <div className="plugin-account-dialog-copy">
        <p>
          删除共享账号「{account.name}」？各工作区的专用配置不会被改动。
        </p>
        {inUse && (
          <Banner tone="warn">
            该账号正在被工作区使用。请先让相关工作区改用其他配置，再删除账号。
          </Banner>
        )}
        {error && <Banner tone="err">{error}</Banner>}
      </div>
    </Dialog>
  );
}

export function PluginAccounts({
  workspace,
  plugin,
  accounts,
  boundAccountId,
  loading,
  error,
  busy,
  onRetry,
  onSaved,
  onRemoved,
}: PluginAccountsProps) {
  const scope = JSON.stringify([workspace, plugin.id, plugin.version]);
  const [editor, setEditor] = useState<{
    scope: string;
    account?: PluginAccount;
  } | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<{
    scope: string;
    account: PluginAccount;
  } | null>(null);

  useLayoutEffect(() => {
    setEditor(null);
    setDeleteTarget(null);
  }, [scope]);

  const activeEditor = editor?.scope === scope ? editor : null;
  const activeDeleteTarget = deleteTarget?.scope === scope
    ? deleteTarget
    : null;

  return (
    <section className="plugin-accounts" aria-label="共享账号">
      <div className="plugin-accounts-head">
        <div className="plugin-accounts-copy">
          <div className="plugin-accounts-title">
            <h4>共享账号</h4>
            {loading && accounts.length > 0 && (
              <Badge tone="muted">读取中…</Badge>
            )}
          </div>
          <p>
            独立保存一组账号内容；只有显式选用后才会替代工作区专用配置。
          </p>
        </div>
        <Button
          variant="secondary"
          size="sm"
          type="button"
          icon={<Plus size={14} strokeWidth={1.75} />}
          disabled={busy}
          onClick={() => setEditor({ scope })}
        >
          新建账号
        </Button>
      </div>

      {error && (
        <Banner
          tone="err"
          action={
            <Button
              variant="secondary"
              size="sm"
              type="button"
              disabled={loading}
              onClick={onRetry}
            >
              重试
            </Button>
          }
        >
          {error}
        </Banner>
      )}

      {loading && accounts.length === 0 ? (
        <p className="plugin-accounts-empty">正在读取共享账号…</p>
      ) : accounts.length === 0 ? (
        <p className="plugin-accounts-empty">
          还没有共享账号。新建后可在这里编辑并选用。
        </p>
      ) : (
        <ul className="plugin-config-list plugin-account-list">
          {accounts.map((account) => {
            const active = account.accountId === boundAccountId;
            const inUse = active || account.workspaceNames.length > 0;
            return (
              <li
                className={
                  "plugin-account-item" + (active ? " is-active" : "")
                }
                key={account.accountId}
              >
                <div className="plugin-account-copy">
                  <div className="plugin-account-title">
                    <strong>{account.name}</strong>
                    {active && <Badge tone="ok">当前工作区使用中</Badge>}
                    {!active && account.workspaceNames.length > 0 && (
                      <Badge tone="muted">
                        {account.workspaceNames.length} 个工作区
                      </Badge>
                    )}
                  </div>
                  <p className="plugin-account-scope">
                    影响范围：{accountScopeLabel(account)}
                  </p>
                </div>
                <div className="plugin-account-actions">
                  <Button
                    variant="ghost"
                    size="sm"
                    type="button"
                    icon={<Pencil size={14} strokeWidth={1.75} />}
                    disabled={busy || loading}
                    aria-label={`编辑共享账号 ${account.name}`}
                    onClick={() => setEditor({ scope, account })}
                  >
                    编辑
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    type="button"
                    icon={<Trash2 size={14} strokeWidth={1.75} />}
                    disabled={busy || loading || inUse}
                    aria-label={`删除共享账号 ${account.name}`}
                    disabledReason={
                      inUse
                        ? "账号正在被工作区使用，解除绑定后才能删除。"
                        : undefined
                    }
                    onClick={() => setDeleteTarget({ scope, account })}
                  >
                    删除
                  </Button>
                </div>
              </li>
            );
          })}
        </ul>
      )}

      {activeEditor && (
        <AccountEditorDialog
          key={`${scope}:${activeEditor.account?.accountId ?? "new"}`}
          workspace={workspace}
          plugin={plugin}
          account={activeEditor.account}
          onClose={() => setEditor(null)}
          onSaved={(saved) => {
            setEditor(null);
            onSaved(saved);
          }}
        />
      )}

      {activeDeleteTarget && (
        <DeleteAccountDialog
          key={`${scope}:${activeDeleteTarget.account.accountId}`}
          workspace={workspace}
          account={activeDeleteTarget.account}
          boundAccountId={boundAccountId}
          onClose={() => setDeleteTarget(null)}
          onRemoved={(accountId) => {
            setDeleteTarget(null);
            onRemoved(accountId);
          }}
        />
      )}
    </section>
  );
}
