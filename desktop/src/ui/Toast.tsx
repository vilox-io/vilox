import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { CircleCheck, CircleX, Info } from "lucide-react";

export type ToastTone = "ok" | "err" | "info";

interface ToastRecord {
  id: number;
  message: string;
  tone: ToastTone;
}

let nextToastId = 0;
const toastRecords: ToastRecord[] = [];
const toastListeners = new Set<() => void>();
const toastTimers = new Map<number, number>();

function notifyToastListeners() {
  for (const listener of toastListeners) listener();
}

function removeToast(id: number) {
  const timer = toastTimers.get(id);
  if (timer !== undefined) window.clearTimeout(timer);
  toastTimers.delete(id);
  const index = toastRecords.findIndex(item => item.id === id);
  if (index >= 0) toastRecords.splice(index, 1);
  notifyToastListeners();
}

export function toast(message: string, tone: ToastTone = "info") {
  const id = ++nextToastId;
  toastRecords.push({ id, message, tone });
  if (toastRecords.length > 3) {
    const removed = toastRecords.shift();
    if (removed) {
      const timer = toastTimers.get(removed.id);
      if (timer !== undefined) window.clearTimeout(timer);
      toastTimers.delete(removed.id);
    }
  }
  toastTimers.set(id, window.setTimeout(() => removeToast(id), 2000));
  notifyToastListeners();
  return id;
}

export function useToast() {
  return toast;
}

const icons = { ok: CircleCheck, err: CircleX, info: Info } as const;

export function Toaster() {
  const [items, setItems] = useState<ToastRecord[]>(() => [...toastRecords]);

  useEffect(() => {
    const sync = () => setItems([...toastRecords]);
    toastListeners.add(sync);
    sync();
    return () => { toastListeners.delete(sync); };
  }, []);

  useEffect(() => {
    function handleToast(event: Event) {
      const detail = (event as CustomEvent<{ message?: unknown; tone?: unknown }>).detail;
      if (!detail || typeof detail.message !== "string" || !detail.message) return;
      const tone = detail.tone === "ok" || detail.tone === "err" ? detail.tone : "info";
      toast(detail.message, tone);
    }
    window.addEventListener("vilox:toast", handleToast);
    return () => window.removeEventListener("vilox:toast", handleToast);
  }, []);

  if (!items.length) return null;
  return createPortal(
    <div className="ui-toaster" aria-live="polite" aria-atomic="false">
      {items.map(item => {
        const Icon = icons[item.tone];
        return (
          <div className={"ui-toast ui-toast--" + item.tone} role="status" key={item.id}>
            <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
            <span>{item.message}</span>
          </div>
        );
      })}
    </div>,
    document.body,
  );
}
