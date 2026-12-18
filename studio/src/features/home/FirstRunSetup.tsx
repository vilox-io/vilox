import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  Apple,
  Bot,
  Check,
  Download,
  FolderPlus,
  Hexagon,
  Info,
  LoaderCircle,
  type LucideIcon,
} from "lucide-react";
import { platformLabel } from "../../device-display";
import type { LabInstallResult } from "../../generated/protocol";
import { useStudio } from "../../StudioContext";
import type { Platform } from "../../studio-state";
import { Badge, Banner, Button, PageHeader } from "../../ui";
import "./first-run.css";

export const RUN_PLATFORMS: Platform[] = ["android", "ios", "harmony"];

export const RUN_PLATFORM_META: Record<Platform, {
  description: string;
  start: string;
  tool: string;
}> = {
  android: {
    description: "Android 模拟器",
    start: "在 Android Studio 的 Device Manager 启动 Android 模拟器",
    tool: "Android SDK Platform-Tools 中的 adb",
  },
  ios: {
    description: "iOS 模拟器",
    start: "在 Xcode 中打开 Simulator 并启动 iOS 模拟器",
    tool: "Xcode 的 simctl 和 iOS 模拟器运行时",
  },
  harmony: {
    description: "HarmonyOS 模拟器",
    start: "在 DevEco Studio 的设备管理器启动 HarmonyOS 模拟器",
    tool: "HarmonyOS SDK 中的 hdc 和模拟器",
  },
};

const PLATFORM_ICONS: Record<Platform, LucideIcon> = {
  android: Bot,
  ios: Apple,
  harmony: Hexagon,
};

export function joinPlatformNames(platforms: Platform[]) {
  return RUN_PLATFORMS
    .filter(platform => platforms.includes(platform))
    .map(platformLabel)
    .join("、");
}

export function samePlatformSet(left: Platform[], right: Platform[]) {
  return left.length === right.length && right.every(platform => left.includes(platform));
}

export function LabPlatformCard({
  platform,
  selected,
  onSelectedChange,
  disabled = false,
  installed,
  status,
  children,
}: {
  platform: Platform;
  selected: boolean;
  onSelectedChange: (selected: boolean) => void;
  disabled?: boolean;
  installed?: boolean;
  status?: ReactNode;
  children?: ReactNode;
}) {
  const Icon = PLATFORM_ICONS[platform];
  const meta = RUN_PLATFORM_META[platform];
  return (
    <article
      className={[
        "first-run-platform-card",
        selected ? "is-selected" : "",
        disabled ? "is-disabled" : "",
      ].filter(Boolean).join(" ")}
    >
      <label className="first-run-platform-label">
        <input
          type="checkbox"
          checked={selected}
          disabled={disabled}
          aria-label={`${platformLabel(platform)} 模拟器`}
          onChange={event => onSelectedChange(event.target.checked)}
        />
        <span className="first-run-platform-icon" aria-hidden="true">
          <Icon size={16} strokeWidth={1.8} />
        </span>
        <span className="first-run-platform-copy">
          <strong>{platformLabel(platform)}</strong>
          <small>{meta.description}</small>
        </span>
        <span className="first-run-platform-check" aria-hidden="true">
          {selected && <Check size={13} strokeWidth={2.2} />}
        </span>
      </label>
      {(installed !== undefined || status) && (
        <div className="first-run-platform-meta">
          {installed !== undefined && (
            <Badge tone={installed ? "ok" : "muted"}>{installed ? "已安装" : "未安装"}</Badge>
          )}
          {status}
        </div>
      )}
      {selected && children && (
        <div className="first-run-platform-detail">{children}</div>
      )}
    </article>
  );
}

interface FirstRunSetupProps {
  variant?: "page" | "dialog";
  onUseOwnApp?: () => void;
  onCancel?: () => void;
  onInstalled?: (result: LabInstallResult) => void;
}

export function FirstRunSetup({
  variant = "page",
  onUseOwnApp,
  onCancel,
  onInstalled,
}: FirstRunSetupProps) {
  const { online, busy, error, setError, installLab, workspace, navigate } = useStudio();
  const [selected, setSelected] = useState<Platform[]>(["android", "ios"]);
  const [installing, setInstalling] = useState(false);
  const working = installing || busy;
  const mounted = useRef(true);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  function changeSelection(next: Platform[]) {
    setError("");
    setSelected(RUN_PLATFORMS.filter(platform => next.includes(platform)));
  }

  function togglePlatform(platform: Platform, checked: boolean) {
    changeSelection(checked
      ? [...selected, platform]
      : selected.filter(item => item !== platform));
  }

  async function install() {
    if (!online || working || selected.length === 0) return;
    setError("");
    const sourceWorkspace = workspace;
    setInstalling(true);
    try {
      const result = await installLab(selected);
      if (!result || !mounted.current) return;
      if (workspaceRef.current !== sourceWorkspace && workspaceRef.current !== result.workspace.workspaceId) return;
      if (onInstalled) {
        onInstalled(result);
      } else {
        navigate("overview", { workspaceId: result.workspace.workspaceId });
      }
    } finally {
      if (mounted.current) setInstalling(false);
    }
  }

  const allSelected = samePlatformSet(selected, RUN_PLATFORMS);
  const androidIosSelected = samePlatformSet(selected, ["android", "ios"]);
  const content = (
    <>
      {variant === "page" && (
        <h2 id="first-run-setup-title">选择要验证的平台</h2>
      )}
      <p className="first-run-summary">
        {variant === "page"
          ? "选择一个或多个平台。Vilox 会把它们装进同一个 Lab 工作区，之后可继续添加平台，不会每个平台新建一个 Lab。"
          : "选择要下载的平台。会合并进同一个 Lab 工作区，保留已有平台与运行记录，之后可继续添加。"}
      </p>

      <div className="first-run-presets" role="group" aria-label="快捷预设">
        <span className="first-run-presets-label">快捷预设</span>
        <Button
          size="sm"
          variant="ghost"
          className={"first-run-preset" + (allSelected ? " is-selected" : "")}
          aria-pressed={allSelected}
          disabled={!online || working}
          disabledReason={!online ? "引擎未连接" : working ? "正在安装 Lab" : undefined}
          onClick={() => changeSelection(RUN_PLATFORMS)}
        >
          三端模拟器
        </Button>
        <Button
          size="sm"
          variant="ghost"
          className={"first-run-preset" + (androidIosSelected ? " is-selected" : "")}
          aria-pressed={androidIosSelected}
          disabled={!online || working}
          disabledReason={!online ? "引擎未连接" : working ? "正在安装 Lab" : undefined}
          onClick={() => changeSelection(["android", "ios"])}
        >
          Android + iOS
        </Button>
      </div>

      <div className="first-run-platform-grid" role="group" aria-label="验证平台">
        {RUN_PLATFORMS.map(platform => (
          <LabPlatformCard
            key={platform}
            platform={platform}
            selected={selected.includes(platform)}
            disabled={working}
            onSelectedChange={checked => togglePlatform(platform, checked)}
          />
        ))}
      </div>

      <div className="first-run-install-note">
        <Info size={15} strokeWidth={1.75} aria-hidden="true" />
        <span>所有平台共用一个 Lab 工作区。之后添加平台时，只下载缺少的平台，不重新下载已安装平台。</span>
      </div>

      {error && <Banner tone="err">{error}</Banner>}

      <div className="first-run-setup-actions">
        <Button
          variant="primary"
          icon={working
            ? <LoaderCircle size={16} className="home-send-spinner" />
            : <Download size={16} />}
          disabled={!online || working || selected.length === 0}
          disabledReason={!online
            ? "引擎未连接"
            : working
              ? "正在安装 Lab"
              : selected.length === 0
                ? "请至少选择一个平台"
                : undefined}
          onClick={() => void install()}
        >
          {working ? "正在下载并安装…" : "下载并安装 Lab"}
        </Button>
        {variant === "page" && onUseOwnApp && (
          <Button
            variant="ghost"
            icon={<FolderPlus size={15} />}
            disabled={!online || working}
            disabledReason={!online ? "引擎未连接" : working ? "正在安装 Lab" : undefined}
            onClick={onUseOwnApp}
          >
            使用自己的 App
          </Button>
        )}
        {variant === "dialog" && onCancel && (
          <Button
            variant="ghost"
            disabled={working}
            disabledReason={working ? "正在安装 Lab，完成前不可关闭" : undefined}
            onClick={onCancel}
          >
            取消
          </Button>
        )}
      </div>

      {working ? (
        <div className="first-run-stage" role="status">
          <LoaderCircle size={14} className="home-send-spinner" aria-hidden="true" />
          <span>
            {variant === "dialog"
              ? `正在下载并安装 ${joinPlatformNames(selected)}，完成后会自动打开 Lab 工作区。安装完成前不可关闭对话框。`
              : `正在下载并安装 ${joinPlatformNames(selected)}，完成后会打开 Lab 工作区…`}
          </span>
        </div>
      ) : (
        <p className="first-run-selection-note">
          {selected.length > 0
            ? `只下载所选平台：${joinPlatformNames(selected)}`
            : "请至少选择一个平台"}
        </p>
      )}
    </>
  );

  if (variant === "dialog") {
    return <div className="first-run-setup is-dialog">{content}</div>;
  }

  return (
    <div className="home first-run first-run-setup">
      <PageHeader title="首页" />
      <div className="first-run-body">
        <section className="first-run-content" aria-labelledby="first-run-setup-title">
          {content}
        </section>
      </div>
    </div>
  );
}
