import { useMemo, useRef, useState } from "react";
import { Camera, Copy, Download, Film } from "lucide-react";
import type { RunCell, RunStep } from "../run-submission";
import { cellDirectory } from "../run-submission";
import { downloadEngineFile, engineFileUrl } from "../report-download";
import {
  copyImageBlobToClipboard,
  downloadBlob,
  screenshotFilename,
  videoFrameToPngBlob,
} from "../screenshot-actions";
import { Button, EmptyState, Skeleton, toast } from "../ui";
import { useEngineFile } from "./RunTrace";

type ReplayMetadata = {
  startedAt?: string;
  endedAt?: string;
  durationMs?: number;
  frames?: number;
  width?: number;
  height?: number;
  windowSeconds?: number;
};

export function RunReplayView({
  workspace,
  runId,
  cell,
  selectedStep,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  selectedStep?: RunStep;
}) {
  const directory = cellDirectory(runId, cell);
  const metaPath = directory + "/replay.json";
  const mp4Path = directory + "/replay.mp4";
  const metadata = useEngineFile(workspace, metaPath, "text");
  const videoRef = useRef<HTMLVideoElement>(null);
  const [busy, setBusy] = useState(false);

  const parsed = useMemo<ReplayMetadata | undefined>(() => {
    if (!metadata.text) return undefined;
    try {
      return JSON.parse(metadata.text) as ReplayMetadata;
    } catch {
      return undefined;
    }
  }, [metadata.text]);

  const stepOffsetSeconds = useMemo(() => {
    if (!parsed?.startedAt || !selectedStep?.startedAt) return undefined;
    const base = Date.parse(parsed.startedAt);
    const target = Date.parse(selectedStep.startedAt);
    if (!Number.isFinite(base) || !Number.isFinite(target)) return undefined;
    const offset = (target - base) / 1000;
    const maxSec = (parsed.durationMs ?? 0) / 1000;
    if (offset < 0 || (maxSec > 0 && offset > maxSec + 0.5)) return undefined;
    return Math.max(0, Math.min(offset, maxSec || offset));
  }, [parsed?.startedAt, parsed?.durationMs, selectedStep?.startedAt]);

  if (metadata.loading) return <Skeleton lines={6} />;
  if (metadata.error && metadata.error !== "文件不存在") {
    return <p className="s4-inline-error" role="alert">{metadata.error}</p>;
  }
  if (!parsed) {
    return (
      <EmptyState
        icon={<Film size={28} strokeWidth={1.75} />}
        title="没有失败回溯视频"
        description="开启实验性「失败视频回溯」后，仅在支持 H.264 画面流的设备执行失败时保存回溯 MP4（JPEG 设备不处理）。"
      />
    );
  }

  const videoUrl = engineFileUrl(workspace, mp4Path);
  const durationLabel = parsed.durationMs ? `${(parsed.durationMs / 1000).toFixed(1)}s` : "";

  async function saveCurrentFrame() {
    const video = videoRef.current;
    if (!video || busy) return;
    setBusy(true);
    try {
      const blob = await videoFrameToPngBlob(video);
      downloadBlob(blob, screenshotFilename(`${cell.caseId}-replay`));
      toast("当前视频帧已保存", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "截取视频帧失败。", "err");
    } finally {
      setBusy(false);
    }
  }

  async function copyCurrentFrame() {
    const video = videoRef.current;
    if (!video || busy) return;
    setBusy(true);
    try {
      const blob = await videoFrameToPngBlob(video);
      await copyImageBlobToClipboard(blob);
      toast("已复制当前视频帧到剪贴板", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "复制视频帧失败。", "err");
    } finally {
      setBusy(false);
    }
  }

  async function downloadVideo() {
    if (busy) return;
    setBusy(true);
    try {
      await downloadEngineFile(workspace, mp4Path, `${cell.caseId}-${cell.deviceId.slice(-6)}-replay.mp4`);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "下载回溯视频失败。", "err");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
      <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
        <span className="settings-note">
          {[
            durationLabel && `时长 ${durationLabel}`,
            parsed.width && parsed.height ? `${parsed.width} × ${parsed.height}` : "",
            parsed.frames ? `${parsed.frames} 帧` : "",
            parsed.windowSeconds ? `窗口 ${parsed.windowSeconds}s` : "",
          ].filter(Boolean).join(" · ")}
        </span>
        <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
          {selectedStep && stepOffsetSeconds !== undefined && (
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                if (videoRef.current) videoRef.current.currentTime = stepOffsetSeconds;
              }}
            >
              跳到步骤 {selectedStep.index}（{stepOffsetSeconds.toFixed(1)}s）
            </Button>
          )}
          <Button
            size="sm"
            variant="ghost"
            icon={<Camera size={14} strokeWidth={1.75} />}
            disabled={busy}
            onClick={() => void saveCurrentFrame()}
          >
            截当前帧
          </Button>
          <Button
            size="sm"
            variant="ghost"
            icon={<Copy size={14} strokeWidth={1.75} />}
            disabled={busy}
            onClick={() => void copyCurrentFrame()}
          >
            复制当前帧
          </Button>
          <Button
            size="sm"
            variant="secondary"
            icon={<Download size={14} strokeWidth={1.75} />}
            disabled={busy}
            onClick={() => void downloadVideo()}
          >
            下载 MP4
          </Button>
        </div>
      </div>
      <video
        ref={videoRef}
        src={videoUrl}
        controls
        playsInline
        preload="metadata"
        style={{
          width: "100%",
          maxHeight: "60vh",
          borderRadius: 8,
          background: "#000",
          objectFit: "contain",
        }}
      />
    </div>
  );
}
