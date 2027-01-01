import { useCallback, useEffect, useRef, useState } from "react";
import { callWithCursor } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { EngineStatus, UpdateStatus } from "../../generated/protocol";

export function useEngineStatus(view: "general" | "about") {
  const { online } = useStudio();
  const [status, setStatus] = useState<EngineStatus>();
  const [update, setUpdate] = useState<UpdateStatus>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef<AbortController | null>(null);

  const read = useCallback(async () => {
    if (!online) return;
    pending.current?.abort();
    const request = new AbortController();
    pending.current = request;
    const { signal } = request;
    setLoading(true);
    setError("");
    setStatus(undefined);
    setUpdate(undefined);
    try {
      const current = await callWithCursor(["engine.status"], signal);
      if (signal.aborted) return;
      setStatus(current.result);
      if (view === "about") {
        const next = await callWithCursor(["engine.updateStatus"], signal);
        if (!signal.aborted) setUpdate(next.result);
      }
    } catch (reason) {
      if (!signal.aborted) setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [online, view]);

  useEffect(() => {
    void read();
    return () => pending.current?.abort();
  }, [read]);
  return { online, status, update, error, loading, read, setStatus };
}
