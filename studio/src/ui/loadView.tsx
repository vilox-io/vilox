import { useLayoutEffect, useState, type ComponentType } from "react";
import { Skeleton } from "./Skeleton";

// Commit on module arrival. Suspending the route can delay its first data
// request until React's fallback interval expires, even for a local chunk.
export function loadView<Props extends object>(load: () => Promise<ComponentType<Props>>) {
  let loaded: ComponentType<Props> | undefined;
  return function View(props: Props) {
    const [Content, setContent] = useState(() => loaded);
    const [error, setError] = useState<string>();
    useLayoutEffect(() => {
      if (Content) return;
      let current = true;
      load().then(component => {
        loaded = component;
        if (current) setContent(() => component);
      }, reason => {
        if (current) setError(reason instanceof Error ? reason.message : String(reason));
      });
      return () => { current = false; };
    }, [Content]);
    if (Content) return <Content {...props} />;
    if (error !== undefined) return (
      <div role="alert" className="error-banner">
        <span>页面加载失败 · {error}</span>
        <button type="button" onClick={() => window.location.reload()}>重新加载页面</button>
      </div>
    );
    return <Skeleton lines={4} />;
  };
}
