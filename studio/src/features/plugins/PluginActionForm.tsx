import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { Check, Copy } from "lucide-react";
import { CodeEditor } from "../../ui/CodeEditor";
import { StudioError, call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import {
  deviceKindLabel,
  deviceName,
  platformLabel,
} from "../../device-display";
import type {
  InstalledPlugin,
  PluginAction,
  PluginUIField,
} from "../../generated/protocol";
import type { DeviceView } from "../../studio-state";
import { Badge, Banner, Button, Drawer, Field, Input, Select } from "../../ui";
import {
  applicationsForDevice,
  type DeviceApplication,
} from "../device/app-context";
import { effectLabel } from "./market";
import "./PluginActionForm.css";

type ActionContext = Record<string, string | number | undefined>;
type FormValue = string | boolean;
type ScalarType = "string" | "number" | "integer" | "boolean";
type CopyStatus = "idle" | "copied" | "error";

interface InvokeError {
  code?: string;
  message: string;
}

interface FieldSpec {
  field: PluginUIField;
  required: boolean;
  valueType?: ScalarType;
  integerOnly: boolean;
  enumValues: unknown[];
  defaultValue?: unknown;
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
}

interface FieldValidation {
  error?: string;
  include: boolean;
  value?: unknown;
}

interface ActionDeviceTarget {
  device: DeviceView;
  application: DeviceApplication;
}

type PluginInvokeParams = {
  pluginId: string;
  action: string;
  expectedVersion?: string;
  deviceId?: string;
  appId?: string;
  input: Record<string, unknown>;
  confirm?: true;
};

interface PreparedInvocation {
  key: string;
  workspace: string;
  target?: ActionDeviceTarget;
  request: PluginInvokeParams;
}

const SOURCE_LABELS: Record<NonNullable<PluginUIField["source"]>, string> = {
  version: "版本",
  platform: "平台",
  deviceKind: "设备类型",
  runId: "运行 ID",
  caseTitle: "用例标题",
  step: "步骤",
  errorCode: "错误码",
  method: "请求方法",
  host: "主机",
  statusCode: "状态码",
};

export interface PluginActionFormProps {
  workspace: string;
  workspaceName?: string;
  plugin: InstalledPlugin;
  action: PluginAction;
  context?: ActionContext;
  onClose: () => void;
  embedded?: boolean;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function actionUsesDevice(action: PluginAction) {
  if ((action.deviceEndpoints?.length ?? 0) > 0) return true;
  const input = isRecord(action.input) ? action.input : {};
  const properties = isRecord(input.properties) ? input.properties : {};
  return Object.prototype.hasOwnProperty.call(properties, "device");
}

function deviceOptionLabel(device: DeviceView) {
  return `${deviceName(device)} · ${platformLabel(device.platform)} · ${deviceKindLabel(device.kind)}`;
}

function applicationName(application: DeviceApplication) {
  const name = application.name.trim() || application.packageId;
  const logicalId = application.appId.trim();
  return logicalId && logicalId !== name && logicalId !== application.packageId
    ? `${name} · ${logicalId}`
    : name;
}

function applicationOptionLabel(application: DeviceApplication) {
  const name = applicationName(application);
  return name === application.packageId
    ? name
    : `${name} · ${application.packageId}`;
}

function displayedVersion(plugin: InstalledPlugin) {
  return plugin.version?.trim() ? plugin.version : undefined;
}

function finiteNumber(value: unknown) {
  return typeof value === "number" && Number.isFinite(value)
    ? value
    : undefined;
}

function explicitScalarType(rawType: unknown): {
  present: boolean;
  value?: ScalarType;
} {
  if (rawType === undefined) return { present: false };
  const candidates = Array.isArray(rawType) ? rawType : [rawType];
  const scalar = candidates.find((candidate) =>
    candidate === "string"
    || candidate === "number"
    || candidate === "integer"
    || candidate === "boolean"
  );
  return { present: true, value: scalar as ScalarType | undefined };
}

function inferredScalarType(
  field: PluginUIField,
  enumValues: unknown[],
): ScalarType | undefined {
  if (field.source === "step" || field.source === "statusCode") return "integer";
  if (field.control === "checkbox") return "boolean";
  if (field.control === "number") return "number";
  if (field.control === "select" && enumValues.length > 0) {
    if (enumValues.every((value) =>
      typeof value === "number" && Number.isInteger(value)
    )) {
      return "integer";
    }
    if (enumValues.every((value) => typeof value === "number")) return "number";
    if (enumValues.every((value) => typeof value === "boolean")) return "boolean";
    if (enumValues.every((value) => typeof value === "string")) return "string";
    return undefined;
  }
  return "string";
}

function fieldSpecsFor(action: PluginAction): FieldSpec[] {
  const fields = action.ui?.fields ?? [];
  const input = isRecord(action.input) ? action.input : {};
  const properties = isRecord(input.properties) ? input.properties : {};
  const requiredKeys = new Set(
    Array.isArray(input.required)
      ? input.required.filter((key): key is string => typeof key === "string")
      : [],
  );
  return fields.map((field) => {
    const rawProperty = properties[field.key];
    const property = isRecord(rawProperty) ? rawProperty : {};
    const enumValues = Array.isArray(property.enum)
      ? property.enum
      : property.const !== undefined
        ? [property.const]
        : [];
    const explicitType = explicitScalarType(property.type);
    const valueType = explicitType.present
      ? explicitType.value
      : inferredScalarType(field, enumValues);
    const integerSource =
      field.source === "step" || field.source === "statusCode";
    return {
      field,
      required: requiredKeys.has(field.key),
      valueType,
      integerOnly:
        valueType === "integer"
        || (integerSource && valueType === "number"),
      enumValues,
      defaultValue: property.default,
      minLength: finiteNumber(property.minLength),
      maxLength: finiteNumber(property.maxLength),
      minimum: finiteNumber(property.minimum),
      maximum: finiteNumber(property.maximum),
    };
  });
}

function formatOption(value: unknown) {
  if (typeof value === "string") return value || "（空字符串）";
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  if (value === null) return "null";
  return JSON.stringify(value) ?? String(value);
}

function formatJson(value: unknown) {
  return JSON.stringify(value, null, 2) ?? String(value);
}

function matchesOption(
  candidate: unknown,
  option: unknown,
  valueType?: ScalarType,
) {
  if (Object.is(candidate, option)) return true;
  if (valueType === "number" || valueType === "integer") {
    const parsed =
      typeof candidate === "number" ? candidate : Number(String(candidate));
    return typeof option === "number" && Number.isFinite(parsed) && parsed === option;
  }
  if (valueType === "boolean") {
    const parsed =
      candidate === true
      || candidate === "true"
      || candidate === 1
      || candidate === "1";
    return typeof option === "boolean" && parsed === option;
  }
  if (valueType === "string") {
    return typeof option === "string" && String(candidate) === option;
  }
  return String(candidate) === String(option);
}

function initialFieldValue(
  spec: FieldSpec,
  context?: ActionContext,
): FormValue {
  const sourceValue = spec.field.source
    ? context?.[spec.field.source]
    : undefined;
  const candidate =
    sourceValue !== undefined ? sourceValue : spec.defaultValue;
  if (spec.field.control === "json") return candidate === undefined ? "" : formatJson(candidate);
  if (spec.field.control === "checkbox") {
    if (typeof candidate === "boolean") return candidate;
    if (typeof candidate === "number") return candidate !== 0;
    if (typeof candidate === "string") {
      return candidate.toLowerCase() === "true" || candidate === "1";
    }
    return false;
  }
  if (spec.field.control === "select") {
    if (candidate === undefined || candidate === null) return "";
    const index = spec.enumValues.findIndex((option) =>
      matchesOption(candidate, option, spec.valueType)
    );
    return index >= 0 ? String(index) : "";
  }
  if (candidate === undefined || candidate === null) return "";
  return String(candidate);
}

function initialFormValues(
  specs: FieldSpec[],
  context?: ActionContext,
): Record<string, FormValue> {
  const values: Record<string, FormValue> = {};
  for (const spec of specs) {
    values[spec.field.key] = initialFieldValue(spec, context);
  }
  return values;
}

function scalarTypeError(
  valueType: ScalarType | undefined,
  value: unknown,
): string | undefined {
  if (!valueType) return undefined;
  if (valueType === "string") {
    return typeof value === "string" ? undefined : "请输入文本";
  }
  if (valueType === "boolean") {
    return typeof value === "boolean" ? undefined : "请输入 true 或 false";
  }
  if (typeof value !== "number" || !Number.isFinite(value)) {
    return "请输入有效数字";
  }
  if (valueType === "integer" && !Number.isInteger(value)) {
    return "请输入整数";
  }
  return undefined;
}

function rangeError(spec: FieldSpec, value: unknown): string | undefined {
  if (typeof value === "string") {
    const length = Array.from(value).length;
    if (spec.minLength !== undefined && length < spec.minLength) {
      return `至少输入 ${spec.minLength} 个字符`;
    }
    if (spec.maxLength !== undefined && length > spec.maxLength) {
      return `最多输入 ${spec.maxLength} 个字符`;
    }
  }
  if (typeof value === "number") {
    if (spec.minimum !== undefined && value < spec.minimum) {
      return `不得小于 ${spec.minimum}`;
    }
    if (spec.maximum !== undefined && value > spec.maximum) {
      return `不得大于 ${spec.maximum}`;
    }
  }
  return undefined;
}

function validateFieldValue(
  spec: FieldSpec,
  raw: FormValue | undefined,
): FieldValidation {
  if (spec.field.control === "json") {
    if (typeof raw !== "string" || !raw.trim()) {
      return spec.required ? { include: false, error: "请输入 JSON" } : { include: false };
    }
    try {
      const value = JSON.parse(raw);
      return { include: true, value };
    } catch {
      return { include: false, error: "JSON 格式有误，请检查引号、逗号和括号" };
    }
  }
  if (spec.field.control === "checkbox") {
    const checked = raw === true;
    if (
      spec.enumValues.length > 0
      && !spec.enumValues.some((option) => Object.is(option, checked))
    ) {
      return {
        error:
          "该字段只能为 " + spec.enumValues.map(formatOption).join("、"),
        include: false,
      };
    }
    return { include: true, value: checked };
  }
  if (spec.field.control === "select") {
    if (spec.enumValues.length === 0) {
      return {
        error: "操作输入 schema 未为该字段声明可选项",
        include: false,
      };
    }
    if (typeof raw !== "string" || raw === "") {
      return spec.required
        ? { error: "请选择一项", include: false }
        : { include: false };
    }
    const index = Number(raw);
    if (
      !Number.isInteger(index)
      || index < 0
      || index >= spec.enumValues.length
    ) {
      return { error: "请选择有效选项", include: false };
    }
    const option = spec.enumValues[index];
    const typeError = scalarTypeError(spec.valueType, option);
    if (typeError) return { error: typeError, include: false };
    if (
      spec.integerOnly
      && typeof option === "number"
      && !Number.isInteger(option)
    ) {
      return { error: "请选择整数", include: false };
    }
    const invalidRange = rangeError(spec, option);
    if (invalidRange) return { error: invalidRange, include: false };
    return { include: true, value: option };
  }
  const text = typeof raw === "string" ? raw : "";
  if (text.trim() === "") {
    return spec.required
      ? { error: "此项为必填", include: false }
      : { include: false };
  }
  let value: unknown = text;
  if (spec.valueType === "number" || spec.valueType === "integer") {
    const parsed = Number(text.trim());
    if (!Number.isFinite(parsed)) {
      return { error: "请输入有效数字", include: false };
    }
    if (spec.integerOnly && !Number.isInteger(parsed)) {
      return { error: "请输入整数", include: false };
    }
    value = parsed;
  } else if (spec.valueType === "boolean") {
    const normalized = text.trim().toLowerCase();
    if (normalized !== "true" && normalized !== "false") {
      return { error: "请输入 true 或 false", include: false };
    }
    value = normalized === "true";
  }
  const typeError = scalarTypeError(spec.valueType, value);
  if (typeError) return { error: typeError, include: false };
  if (
    spec.enumValues.length > 0
    && !spec.enumValues.some((option) => Object.is(option, value))
  ) {
    return {
      error:
        "请输入以下可选值之一："
        + spec.enumValues.map(formatOption).join("、"),
      include: false,
    };
  }
  const invalidRange = rangeError(spec, value);
  if (invalidRange) return { error: invalidRange, include: false };
  return { include: true, value };
}

function validateForm(
  specs: FieldSpec[],
  values: Record<string, FormValue>,
) {
  const input: Record<string, unknown> = {};
  const errors: Record<string, string> = {};
  for (const spec of specs) {
    const result = validateFieldValue(spec, values[spec.field.key]);
    if (result.error) {
      errors[spec.field.key] = result.error;
    } else if (result.include) {
      input[spec.field.key] = result.value;
    }
  }
  return { input, errors };
}

function sourceHint(
  field: PluginUIField,
  context?: ActionContext,
): string | undefined {
  if (!field.source) return undefined;
  const label = SOURCE_LABELS[field.source];
  return context?.[field.source] === undefined ? undefined : `已带入${label}，可修改`;
}

function effectWarning(effect: PluginAction["effect"]) {
  if (effect === "write") {
    return "此操作将写入或修改数据，请核对参数后确认。";
  }
  if (effect === "execute") {
    return "此操作将执行插件动作，可能产生外部影响，请核对参数后确认。";
  }
  if (effect === "admin") {
    return "此操作具有管理影响，请核对参数后确认。";
  }
  return "请核对参数后确认。";
}

function formatPreparedValue(
  spec: FieldSpec,
  input: Record<string, unknown>,
) {
  if (!Object.prototype.hasOwnProperty.call(input, spec.field.key)) {
    return "未填写";
  }
  const value = input[spec.field.key];
  if (typeof value === "boolean") return value ? "是" : "否";
  if (spec.field.control === "select") {
    const optionIndex = spec.enumValues.findIndex((option) => option === value);
    return optionIndex >= 0
      ? formatOption(spec.enumValues[optionIndex])
      : formatOption(value);
  }
  if (typeof value === "string") return value === "" ? "（空字符串）" : value;
  if (typeof value === "number") return String(value);
  return formatJson(value);
}

function invokeErrorFrom(reason: unknown): InvokeError {
  if (reason instanceof StudioError) {
    return {
      code: reason.code,
      message: reason.message || "插件调用失败",
    };
  }
  if (reason instanceof Error) {
    return { message: reason.message || "插件调用失败" };
  }
  return {
    message:
      typeof reason === "string" && reason ? reason : "插件调用失败",
  };
}

function contextSignature(context?: ActionContext) {
  if (!context) return "";
  return JSON.stringify(
    Object.entries(context)
      .flatMap(([key, value]) =>
        value === undefined
          ? []
          : [[key, typeof value, String(value)]]
      )
      .sort((left, right) => String(left[0]).localeCompare(String(right[0]))),
  );
}

function invokeParams({
  plugin,
  action,
  input,
  target,
}: {
  plugin: InstalledPlugin;
  action: PluginAction;
  input: Record<string, unknown>;
  target?: ActionDeviceTarget;
}): PluginInvokeParams {
  const expectedVersion = displayedVersion(plugin);
  return {
    pluginId: plugin.id,
    action: action.id,
    ...(expectedVersion ? { expectedVersion } : {}),
    ...(target
      ? {
          deviceId: target.device.deviceId,
          appId: target.application.packageId,
        }
      : {}),
    input,
  };
}

function definitionFacts(plugin: InstalledPlugin, action: PluginAction) {
  return [
    plugin.id,
    plugin.name,
    displayedVersion(plugin) ?? "",
    plugin.command ?? "",
    action.id,
    action.name,
    action.description ?? "",
    action.effect,
    action.guard ?? "",
    action.command,
    action.ui ?? null,
    action.input ?? null,
    action.deviceEndpoints ?? null,
  ];
}

function approvalKey({
  workspace,
  workspaceName,
  plugin,
  action,
  input,
  target,
}: {
  workspace: string;
  workspaceName?: string;
  plugin: InstalledPlugin;
  action: PluginAction;
  input: Record<string, unknown>;
  target?: ActionDeviceTarget;
}) {
  return JSON.stringify([
    workspace,
    workspaceName ?? "",
    ...definitionFacts(plugin, action),
    target
      ? [
          target.device.deviceId,
          target.device.name,
          target.device.platform,
          target.device.kind,
          target.application.key,
          target.application.workspaceId,
          target.application.appId,
          target.application.name,
          target.application.packageId,
        ]
      : null,
    invokeParams({
      plugin,
      action,
      input,
      target,
    }),
  ]);
}

function ActionIntro({
  plugin,
  action,
  workspaceName,
}: {
  plugin: InstalledPlugin;
  action: PluginAction;
  workspaceName?: string;
}) {
  const description = action.description?.trim();
  const effect = effectLabel(action.effect) || action.effect;
  const version = displayedVersion(plugin);
  return (
    <header className="plugin-action-intro">
      {description && (
        <p className="plugin-action-description">{description}</p>
      )}
      <div className="plugin-action-meta">
        <span>{plugin.name}</span>
        {workspaceName && <span>工作区：{workspaceName}</span>}
        {version && <span>v{version}</span>}
        <Badge tone={action.effect === "read" ? "muted" : "warn"}>
          {effect}
        </Badge>
      </div>
    </header>
  );
}

function ConfirmationView({
  action,
  plugin,
  workspace,
  workspaceName,
  specs,
  input,
  target,
  request,
}: {
  action: PluginAction;
  plugin: InstalledPlugin;
  workspace: string;
  workspaceName?: string;
  specs: FieldSpec[];
  input: Record<string, unknown>;
  target?: ActionDeviceTarget;
  request: PluginInvokeParams;
}) {
  const version = displayedVersion(plugin);
  const parameters = specs
    .filter(spec => Object.prototype.hasOwnProperty.call(input, spec.field.key))
    .map((spec) => ({
      key: spec.field.key,
      label: spec.field.label,
      value: formatPreparedValue(spec, input),
    }));
  return (
    <section className="plugin-action-confirm" aria-label="确认操作">
      <Banner tone="warn" className="plugin-action-banner">
        {effectWarning(action.effect)}
      </Banner>
      <dl className="plugin-action-summary">
        <div className="plugin-action-summary-row">
          <dt>插件</dt>
          <dd>
            {plugin.name} <code>{plugin.id}</code>
          </dd>
        </div>
        <div className="plugin-action-summary-row">
          <dt>插件版本</dt>
          <dd>{version ? `v${version}` : "未声明"}</dd>
        </div>
        <div className="plugin-action-summary-row">
          <dt>操作</dt>
          <dd>
            {action.name} <code>{action.id}</code>
          </dd>
        </div>
        <div className="plugin-action-summary-row">
          <dt>工作区</dt>
          <dd>
            {workspaceName || "当前工作区"}
            {workspace && workspace !== workspaceName && (
              <>
                {" "}
                <code>{workspace}</code>
              </>
            )}
          </dd>
        </div>
        {target && (
          <>
            <div className="plugin-action-summary-row">
              <dt>设备</dt>
              <dd>
                {deviceOptionLabel(target.device)}{" "}
                <code>{target.device.deviceId}</code>
              </dd>
            </div>
            <div className="plugin-action-summary-row">
              <dt>App</dt>
              <dd>
                {applicationName(target.application)}
                {applicationName(target.application) !== target.application.packageId && (
                  <>
                    {" "}
                    <code>{target.application.packageId}</code>
                  </>
                )}
              </dd>
            </div>
          </>
        )}
        <div className="plugin-action-summary-row">
          <dt>效果</dt>
          <dd>{effectLabel(action.effect) || action.effect}</dd>
        </div>
      </dl>
      <section className="plugin-action-confirm-section">
        <h3>将提交的参数</h3>
        {parameters.length > 0 ? (
          <dl className="plugin-action-summary">
            {parameters.map((parameter) => (
              <div
                className="plugin-action-summary-row"
                key={parameter.key}
              >
                <dt>{parameter.label}</dt>
                <dd>{parameter.value}</dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className="plugin-action-muted">此操作没有输入参数。</p>
        )}
      </section>
      <details className="plugin-action-json">
        <summary>查看提交 JSON</summary>
        <pre tabIndex={0}>{JSON.stringify(request, null, 2)}</pre>
      </details>
    </section>
  );
}

function ResultPanel({
  action,
  output,
}: {
  action: PluginAction;
  output: unknown;
}) {
  const [copyStatus, setCopyStatus] = useState<CopyStatus>("idle");
  const resultKey = action.ui?.resultKey;
  const textValue =
    resultKey && isRecord(output) && typeof output[resultKey] === "string"
      ? output[resultKey]
      : undefined;
  const hasTextResult = typeof textValue === "string";
  const displayText = hasTextResult ? textValue : formatJson(output);
  const missingResultKey = resultKey && !hasTextResult ? resultKey : undefined;

  async function copyResult() {
    if (!displayText) return;
    try {
      await navigator.clipboard.writeText(displayText);
      setCopyStatus("copied");
    } catch {
      setCopyStatus("error");
    }
  }

  return (
    <section className="plugin-action-result" aria-label="执行结果">
      <div className="plugin-action-result-head">
        <div className="plugin-action-result-title">
          <h3>{hasTextResult ? "结果文本" : "结构化结果"}</h3>

        </div>
        <Button
          type="button"
          size="sm"
          variant="secondary"
          icon={
            copyStatus === "copied"
              ? <Check size={14} strokeWidth={1.75} aria-hidden="true" />
              : <Copy size={14} strokeWidth={1.75} aria-hidden="true" />
          }
          disabled={!displayText}
          onClick={() => void copyResult()}
        >
          {copyStatus === "copied"
            ? "已复制"
            : hasTextResult
              ? "复制文本"
              : "复制 JSON"}
        </Button>
      </div>
      {missingResultKey && (
        <Banner tone="warn" className="plugin-action-banner">
          结果字段 <code>{missingResultKey}</code>{" "}
          未返回字符串，已显示完整结构化结果。
        </Banner>
      )}
      <pre className="plugin-action-result-text" tabIndex={0}>
        {displayText || "（空）"}
      </pre>
      {copyStatus === "error" && (
        <Banner tone="err" className="plugin-action-banner">
          复制失败，请手动选择上方文本复制。
        </Banner>
      )}
    </section>
  );
}

function PluginActionFormBody({
  workspace,
  workspaceName,
  plugin,
  action,
  context,
  onClose,
  embedded = false,
}: PluginActionFormProps) {
  const specs = fieldSpecsFor(action);
  const deviceScoped = actionUsesDevice(action);
  const { workspaceInfo, devices, devicesStatus } = useStudio();
  const formId = useId();
  const formRef = useRef<HTMLFormElement>(null);
  const requestSeq = useRef(0);
  const resultSeq = useRef(0);
  const resultAnchor = useRef<HTMLDivElement>(null);
  const inFlight = useRef(false);

  const [values, setValues] = useState<Record<string, FormValue>>(() =>
    initialFormValues(specs, context)
  );
  const [touched, setTouched] = useState<Record<string, boolean>>({});
  const [submitted, setSubmitted] = useState(false);
  const [phase, setPhase] = useState<"form" | "confirm" | "done">("form");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<InvokeError | undefined>(undefined);
  const [selectedDeviceId, setSelectedDeviceId] = useState("");
  const [selectedApplicationKey, setSelectedApplicationKey] = useState("");
  const [deviceTouched, setDeviceTouched] = useState(false);
  const [applicationTouched, setApplicationTouched] = useState(false);
  const [prepared, setPrepared] = useState<PreparedInvocation | null>(null);
  const [approvalNotice, setApprovalNotice] = useState("");
  const [result, setResult] = useState<
    { value: unknown; sequence: number } | null
  >(null);

  useEffect(() => {
    return () => {
      requestSeq.current += 1;
    };
  }, []);

  useEffect(() => {
    if (result) resultAnchor.current?.scrollIntoView({ block: "nearest" });
  }, [result]);

  const deviceCandidates = useMemo(
    () => deviceScoped
      ? devices.filter(device =>
        applicationsForDevice(workspaceInfo, device).length > 0
      )
      : [],
    [deviceScoped, devices, workspaceInfo],
  );
  const selectedDevice = deviceCandidates.find(
    device => device.deviceId === selectedDeviceId,
  ) ?? (deviceCandidates.length === 1 ? deviceCandidates[0] : undefined);
  const applicationCandidates = useMemo(
    () => selectedDevice
      ? applicationsForDevice(workspaceInfo, selectedDevice)
      : [],
    [workspaceInfo, selectedDevice],
  );
  const selectedApplication = applicationCandidates.find(
    application => application.key === selectedApplicationKey,
  ) ?? (applicationCandidates.length === 1
    ? applicationCandidates[0]
    : undefined);

  const validation = validateForm(specs, values);
  const selectedTarget: ActionDeviceTarget | undefined = deviceScoped
    ? selectedDevice && selectedApplication
      ? { device: selectedDevice, application: selectedApplication }
      : undefined
    : undefined;
  const approvalFacts = approvalKey({
    workspace,
    workspaceName,
    plugin,
    action,
    input: validation.input,
    target: selectedTarget,
  });
  const preparedCurrent = Boolean(prepared && prepared.key === approvalFacts);

  useEffect(() => {
    if (phase !== "confirm" || !prepared || prepared.key === approvalFacts) return;
    setPrepared(null);
    setPhase("form");
    setApprovalNotice("操作对象或参数已发生变化，请重新核对后再确认。");
  }, [approvalFacts, phase, prepared]);

  const canInvoke = Boolean(workspace.trim() && action.ui);
  const configError = !action.ui
    ? "该操作未声明界面配置，无法显示表单。"
    : !workspace.trim()
      ? "请先选择工作区后再执行此操作。"
      : "";
  const deviceError = deviceScoped && !selectedDevice
    ? deviceCandidates.length === 0
      ? devicesStatus === "loading"
        ? "正在读取设备列表"
        : "当前工作区没有可用的匹配设备"
      : "请选择设备"
    : undefined;
  const applicationError = deviceScoped && selectedDevice && !selectedApplication
    ? applicationCandidates.length === 0
      ? "该设备没有已授权的应用"
      : "请选择 App"
    : undefined;
  const showDeviceError = submitted || deviceTouched;
  const showApplicationError = submitted || applicationTouched;
  const deviceHint = !deviceScoped
    ? undefined
    : devicesStatus === "error" && deviceCandidates.length === 0
      ? "设备列表读取失败，请刷新设备后重试。"
      : devicesStatus === "loading" && deviceCandidates.length === 0
        ? "正在读取当前工作区的在线设备…"
        : !workspaceInfo
          ? "正在读取工作区应用配置…"
          : deviceCandidates.length === 0
            ? "当前工作区没有匹配的在线设备，请先连接设备并为该平台配置应用包名。"
            : deviceCandidates.length === 1
              ? "已自动带入当前工作区唯一匹配的设备。"
              : "仅显示当前工作区已配置应用的设备，请选择一台。";
  const applicationHint = !deviceScoped
    ? undefined
    : selectedDevice
      ? applicationCandidates.length === 0
        ? "该设备没有当前工作区已授权的应用。"
        : applicationCandidates.length === 1
          ? "已自动带入该设备唯一匹配的授权应用。"
          : "该设备在当前工作区有多个授权应用，请选择目标应用。"
      : "选择设备后，从当前工作区已授权的应用中选择目标。";
  const busyLabel = action.effect === "read" ? "正在查询…" : "正在执行…";
  const submitLabel =
    action.ui?.submitLabel
    || (action.effect === "read" ? "执行" : "预览并确认");

  function updateField(key: string, value: FormValue) {
    setValues((current) => ({ ...current, [key]: value }));
    setError(undefined);
    setApprovalNotice("");
    if (result) setResult(null);
  }

  function markTouched(key: string) {
    setTouched((current) =>
      current[key] ? current : { ...current, [key]: true }
    );
  }

  function chooseDevice(deviceId: string) {
    setSelectedDeviceId(deviceId);
    setSelectedApplicationKey("");
    setPrepared(null);
    setError(undefined);
    setApprovalNotice("");
    if (result) setResult(null);
  }

  function chooseApplication(key: string) {
    setSelectedApplicationKey(key);
    setPrepared(null);
    setError(undefined);
    setApprovalNotice("");
    if (result) setResult(null);
  }

  function returnToForm() {
    setPrepared(null);
    setApprovalNotice("");
    setPhase("form");
  }

  function handleClose() {
    if (!inFlight.current) onClose();
  }

  async function invoke(workspaceId: string, params: PluginInvokeParams) {
    if (inFlight.current || !workspaceId.trim() || !action.ui) return;
    if (deviceScoped && !params.deviceId) return;
    if (action.effect !== "read" && params.confirm !== true) return;
    inFlight.current = true;
    const request = ++requestSeq.current;
    setBusy(true);
    setError(undefined);
    setResult(null);
    try {
      const output = await call("plugin.invoke", workspaceId, params);
      if (request !== requestSeq.current) return;
      resultSeq.current += 1;
      setResult({
        value: output,
        sequence: resultSeq.current,
      });
      setPrepared(null);
      setApprovalNotice("");
      setPhase(action.effect === "read" ? "form" : "done");
    } catch (reason) {
      if (request !== requestSeq.current) return;
      setError(invokeErrorFrom(reason));
      setPrepared(null);
      setPhase("form");
    } finally {
      if (request === requestSeq.current) {
        inFlight.current = false;
        setBusy(false);
      }
    }
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current || !canInvoke) return;
    const current = validateForm(specs, values);
    if (
      Object.keys(current.errors).length > 0
      || (deviceScoped && !selectedTarget)
    ) {
      setSubmitted(true);
      requestAnimationFrame(() => {
        formRef.current
          ?.querySelector<HTMLElement>('[aria-invalid="true"]')
          ?.focus();
      });
      return;
    }
    setError(undefined);
    setApprovalNotice("");
    if (action.effect === "read") {
      void invoke(
        workspace,
        invokeParams({
          plugin,
          action,
          input: current.input,
          target: selectedTarget,
        }),
      );
      return;
    }
    setPrepared({
      key: approvalKey({
        workspace,
        workspaceName,
        plugin,
        action,
        input: current.input,
        target: selectedTarget,
      }),
      workspace,
      target: selectedTarget,
      request: invokeParams({
        plugin,
        action,
        input: current.input,
        target: selectedTarget,
      }),
    });
    setPhase("confirm");
  }

  function handleConfirm() {
    if (inFlight.current || !prepared) return;
    if (prepared.key !== approvalFacts) {
      setPrepared(null);
      setPhase("form");
      setApprovalNotice("操作对象或参数已发生变化，请重新核对后再确认。");
      return;
    }
    void invoke(prepared.workspace, {
      ...prepared.request,
      confirm: true,
    });
  }

  function renderControl(spec: FieldSpec) {
    const value = values[spec.field.key];
    const placeholder = spec.field.placeholder;
    if (spec.field.control === "json") {
      return <CodeEditor value={typeof value === "string" ? value : ""}
        ariaLabel={spec.field.label} minHeight={144} readOnly={busy}
        onChange={next => updateField(spec.field.key, next)}
        onBlur={() => markTouched(spec.field.key)} />;
    }
    if (spec.field.control === "textarea") {
      return (
        <textarea
          name={spec.field.key}
          className="plugin-action-textarea"
          rows={4}
          value={typeof value === "string" ? value : ""}
          placeholder={placeholder}
          disabled={busy}
          onChange={(event) => updateField(spec.field.key, event.target.value)}
          onBlur={() => markTouched(spec.field.key)}
        />
      );
    }
    if (spec.field.control === "number") {
      return (
        <Input
          type="number"
          name={spec.field.key}
          value={typeof value === "string" ? value : ""}
          placeholder={placeholder}
          inputMode={spec.integerOnly ? "numeric" : "decimal"}
          step={spec.integerOnly ? 1 : "any"}
          disabled={busy}
          onChange={(event) => updateField(spec.field.key, event.target.value)}
          onBlur={() => markTouched(spec.field.key)}
        />
      );
    }
    if (spec.field.control === "select") {
      return (
        <Select
          name={spec.field.key}
          value={typeof value === "string" ? value : ""}
          disabled={busy}
          onChange={(event) => updateField(spec.field.key, event.target.value)}
          onBlur={() => markTouched(spec.field.key)}
        >
          <option value="">{placeholder ?? "请选择"}</option>
          {spec.enumValues.map((option, index) => (
            <option key={index} value={String(index)}>
              {formatOption(option)}
            </option>
          ))}
        </Select>
      );
    }
    if (spec.field.control === "checkbox") {
      return (
        <input
          type="checkbox"
          name={spec.field.key}
          className="plugin-action-checkbox"
          checked={value === true}
          disabled={busy}
          onChange={(event) =>
            updateField(spec.field.key, event.target.checked)
          }
          onBlur={() => markTouched(spec.field.key)}
        />
      );
    }
    return (
      <Input
        type="text"
        name={spec.field.key}
        autoComplete="off"
        value={typeof value === "string" ? value : ""}
        placeholder={placeholder}
        disabled={busy}
        onChange={(event) => updateField(spec.field.key, event.target.value)}
        onBlur={() => markTouched(spec.field.key)}
      />
    );
  }

  let footer;
  if (phase === "confirm" && prepared) {
    footer = (
      <>
        <Button
          variant="secondary"
          disabled={busy}
          onClick={returnToForm}
        >
          返回修改
        </Button>
        <Button
          variant="primary"
          disabled={busy || !workspace.trim() || !preparedCurrent}
          onClick={handleConfirm}
        >
          {busy ? busyLabel : "确认执行"}
        </Button>
      </>
    );
  } else if (phase === "done") {
    footer = (
      <Button variant="primary" onClick={onClose}>
        完成
      </Button>
    );
  } else {
    const showResult = action.effect === "read" && Boolean(result);
    const closeLabel = embedded
      ? "返回"
      : showResult
        ? "关闭"
        : "取消";
    footer = (
      <>
        <Button
          variant="secondary"
          disabled={busy}
          onClick={handleClose}
        >
          {closeLabel}
        </Button>
        <Button
          variant="primary"
          type="submit"
          form={formId}
          disabled={busy || !canInvoke}
        >
          {busy ? busyLabel : submitLabel}
        </Button>
      </>
    );
  }

  function renderField(spec: FieldSpec) {
              const showError = submitted || touched[spec.field.key];
              return (
                <div
                  key={spec.field.key}
                  className={
                    "plugin-action-field plugin-action-field--"
                    + spec.field.control
                  }
                >
                  <Field
                    label={
                      <span className="plugin-action-label">
                        <span>{spec.field.label}</span>
                        {spec.required && (
                          <span className="plugin-action-required">必填</span>
                        )}
                      </span>
                    }
                    hint={sourceHint(spec.field, context)}
                    error={
                      showError
                        ? validation.errors[spec.field.key]
                        : undefined
                    }
                  >
                    {renderControl(spec)}
                  </Field>
                </div>
              );
              }

  function renderTargetFields() {
    if (!deviceScoped) return null;
    return (
      <div className="plugin-action-targets">
        <Field
          label={
            <span className="plugin-action-label">
              <span>设备</span>
              <span className="plugin-action-required">必填</span>
            </span>
          }
          hint={deviceHint}
          error={showDeviceError ? deviceError : undefined}
        >
          <Select
            value={selectedDevice?.deviceId ?? ""}
            invalid={Boolean(showDeviceError && deviceError)}
            disabled={busy || deviceCandidates.length === 0}
            onChange={(event) => chooseDevice(event.target.value)}
            onBlur={() => setDeviceTouched(true)}
          >
            <option value="">
              {deviceCandidates.length > 0 ? "请选择设备" : "暂无可选设备"}
            </option>
            {deviceCandidates.map(device => (
              <option key={device.deviceId} value={device.deviceId}>
                {deviceOptionLabel(device)}
              </option>
            ))}
          </Select>
        </Field>
        <Field
          label={
            <span className="plugin-action-label">
              <span>App</span>
              <span className="plugin-action-required">必填</span>
            </span>
          }
          hint={applicationHint}
          error={showApplicationError ? applicationError : undefined}
        >
          <Select
            value={selectedApplication?.key ?? ""}
            invalid={Boolean(showApplicationError && applicationError)}
            disabled={busy || !selectedDevice || applicationCandidates.length === 0}
            onChange={(event) => chooseApplication(event.target.value)}
            onBlur={() => setApplicationTouched(true)}
          >
            <option value="">
              {!selectedDevice
                ? "先选择设备"
                : applicationCandidates.length > 0
                  ? "请选择 App"
                  : "暂无可选 App"}
            </option>
            {applicationCandidates.map(application => (
              <option key={application.key} value={application.key}>
                {applicationOptionLabel(application)}
              </option>
            ))}
          </Select>
        </Field>
      </div>
    );
  }

  const optionalContext = specs.filter(spec => spec.field.source && !spec.required);
  const mainFields = specs.filter(spec => !spec.field.source || spec.required);
  const populated = optionalContext.filter(spec => context?.[spec.field.source!] !== undefined).length;

  const content = (
    <div className="plugin-action-layout">
      <ActionIntro plugin={plugin} action={action} workspaceName={workspaceName} />
      {phase === "confirm" && prepared ? (
        <ConfirmationView
          action={action}
          plugin={plugin}
          workspace={prepared.workspace}
          workspaceName={workspaceName}
          specs={specs}
          input={prepared.request.input}
          target={prepared.target}
          request={{ ...prepared.request, confirm: true }}
        />
      ) : phase === "done" && result ? (
        <>
          <Banner tone="ok" className="plugin-action-banner">
            操作已完成。
          </Banner>
          <ResultPanel
            key={result.sequence}
            action={action}
            output={result.value}
          />
        </>
      ) : (
        <>
          <form
            id={formId}
            ref={formRef}
            className="plugin-action-form"
            noValidate
            aria-busy={busy || undefined}
            onSubmit={handleSubmit}
          >
            {configError && (
              <Banner tone="err" className="plugin-action-banner">
                {configError}
              </Banner>
            )}
            {approvalNotice && (
              <Banner tone="warn" className="plugin-action-banner">
                {approvalNotice}
              </Banner>
            )}
            {error && (
              <Banner tone="err" className="plugin-action-banner">
                <span className="plugin-action-error">
                  {error.code && <code>{error.code}</code>}
                  <span>{error.message}</span>
                </span>
              </Banner>
            )}
            {renderTargetFields()}
            {mainFields.map(renderField)}
            {optionalContext.length > 0 && (
              <details className="plugin-context-fields" open={submitted && optionalContext.some(item => validation.errors[item.field.key]) || undefined}>
                <summary>附加信息{populated > 0 ? ` · 已带入 ${populated} 项` : " · 可选"}</summary>
                <div className="plugin-action-form">{optionalContext.map(renderField)}</div>
              </details>
            )}
            {action.ui && !deviceScoped && specs.length === 0 && (
              <p className="plugin-action-empty">
                此操作无需填写参数。
              </p>
            )}
          </form>
          {action.effect === "read" && result && (
            <div ref={resultAnchor}><ResultPanel
              key={result.sequence}
              action={action}
              output={result.value}
            /></div>
          )}
        </>
      )}
    </div>
  );

  if (embedded) {
    return (
      <section
        className="plugin-action-page"
        aria-label={action.name || action.id}
      >
        {content}
        <div className="plugin-action-footer">{footer}</div>
      </section>
    );
  }

  return (
    <Drawer
      open
      onClose={handleClose}
      title={action.name || action.id}
      width={560}
      className="plugin-action-drawer"
      footer={footer}
    >
      {content}
    </Drawer>
  );
}

export function PluginActionForm(props: PluginActionFormProps) {
  const identity = JSON.stringify([
    props.workspace,
    props.workspaceName ?? "",
    ...definitionFacts(props.plugin, props.action),
    contextSignature(props.context),
  ]);
  return <PluginActionFormBody key={identity} {...props} />;
}
