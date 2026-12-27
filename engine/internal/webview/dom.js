// Fixed, Engine-owned inspector functions. Author input is JSON data; no author
// expression is evaluated. Remote object references retain the captured DOM
// node itself so an equal-looking replacement cannot receive a later action.
function rootPath(document, path) {
  let root = document;
  for (const step of path) {
    const matches = root.querySelectorAll(step.selector);
    if (matches.length !== 1) throw Error("ROOT_AMBIGUOUS");
    const host = matches[0];
    if (step.kind === "shadow") {
      if (!host.shadowRoot) throw Error("SHADOW_UNAVAILABLE");
      root = host.shadowRoot;
    } else {
      throw Error("FRAME_REQUIRES_PROTOCOL_CONTEXT");
    }
  }
  return root;
}
function verifyRoot(document, root, config) {
  if (config.url && document.location?.href !== config.url) throw Error("WEBVIEW_DOCUMENT_UNAVAILABLE");
  if (rootPath(document, config.rootPath) !== root) throw Error("ROOT_CHANGED");
}
function currentFrame(document, root, host, config) {
  verifyRoot(document, root, config);
  const matches = root.querySelectorAll(config.selector);
  return matches.length === 1 && matches[0] === host;
}
function currentTarget(document, root, capture, config) {
  verifyRoot(document, root, config);
  if (capture.nodes.length !== 1) throw Error("TARGET_CAPTURE_INCOMPLETE");
  const element = capture.nodes[0];
  if (!element.isConnected) throw Error("TARGET_REMOVED");
  const matches = query(root, config.selector);
  if (matches.length !== 1 || matches[0] !== element) throw Error("TARGET_CHANGED");
  return element;
}
function enabled(element) {
  if (element.matches(":disabled")) return false;
  for (let node = element; node; node = node.parentElement || node.getRootNode().host) {
    if (node.inert || node.getAttribute("aria-disabled") === "true") return false;
  }
  return true;
}
function rendered(element) {
  const box = element.getBoundingClientRect();
  if (!element.isConnected || box.width <= 0 || box.height <= 0 || element.ownerDocument.visibilityState !== "visible") return false;
  return displayed(element);
}
function displayed(element) {
  const view = element.ownerDocument.defaultView;
  if (!element.isConnected || element.ownerDocument.visibilityState !== "visible") return false;
  for (let node = element; node; node = node.parentElement || node.getRootNode().host) {
    const style = view.getComputedStyle(node);
    if (style.display === "none" || style.visibility === "hidden" || Number(style.opacity) === 0) return false;
  }
  return true;
}
function visible(element) {
  const box = element.getBoundingClientRect(), view = element.ownerDocument.defaultView;
  return rendered(element) && box.right > 0 && box.bottom > 0 && box.left < view.innerWidth && box.top < view.innerHeight;
}
function roleExposed(element) {
  if (!rendered(element)) return false;
  for (let node = element; node; node = node.parentElement || node.getRootNode().host) {
    if (node.getAttribute("aria-hidden") === "true") return false;
  }
  return true;
}
function role(element) {
  const explicit = element.getAttribute("role");
  if (explicit) return explicit.split(/\s+/)[0];
  const tag = element.tagName.toLowerCase(), type = String(element.type || "").toLowerCase();
  if (tag === "button" || tag === "input" && ["button", "submit", "reset"].includes(type)) return "button";
  if (tag === "a" && element.hasAttribute("href")) return "link";
  if (tag === "input" && ["checkbox", "radio"].includes(type)) return type;
  if (tag === "input" && !["hidden", "password", "file"].includes(type) || tag === "textarea") return "textbox";
  if (tag === "select") return "combobox";
  if (/^H[1-6]$/.test(element.tagName)) return "heading";
  return "";
}
function name(element) {
  const labels = element.labels ? [...element.labels].map(label => label.textContent || "").join(" ").trim() : "";
  const labelled = String(element.getAttribute("aria-labelledby") || "").split(/\s+/).filter(Boolean).map(id => element.ownerDocument.getElementById(id)?.textContent || "").join(" ").trim();
  return labelled || element.getAttribute("aria-label") || labels || element.getAttribute("alt") || element.getAttribute("title") || (element.innerText || element.textContent || "").trim();
}
function query(root, selector) {
  let nodes = [root];
  const compare = (actual, expected, exact) => exact ? actual === expected : actual.includes(expected);
  for (const step of selector.steps) {
    if (step.kind === "nth") { const index = step.index < 0 ? nodes.length + step.index : step.index; nodes = nodes[index] ? [nodes[index]] : []; continue; }
    const candidates = [...new Set(nodes.flatMap(node => [...node.querySelectorAll(step.kind === "css" ? step.value : "*")]))];
    if (step.kind === "css") nodes = candidates;
    else if (step.kind === "testId") nodes = candidates.filter(element => element.getAttribute("data-testid") === step.value);
    else if (step.kind === "text") {
      nodes = candidates.filter(element => compare((element.innerText || element.textContent || "").trim(), step.value, step.exact));
      nodes = nodes.filter(element => !nodes.some(child => child !== element && element.contains(child)));
    } else if (step.kind === "role") nodes = candidates.filter(element => role(element) === step.value && (step.includeHidden || roleExposed(element)) && (!step.name || compare(name(element), step.name, step.exact)));
    else if (step.kind === "label") nodes = candidates.filter(element => compare(name(element), step.value, step.exact) && (element.labels || element.getAttribute("aria-label") || element.getAttribute("aria-labelledby")));
    else throw Error("SELECTOR_UNSUPPORTED");
  }
  return nodes;
}
function rootVisible(document, path) {
  // A shadow host's box/center need not contain its rendered child. Frame
  // viewport projection is checked in each protocol-owned document instead.
  return rootRendered(document, path);
}
function rootRendered(document, path) {
  let root = document;
  for (const step of path) {
    const matches = root.querySelectorAll(step.selector);
    if (step.kind !== "shadow" || matches.length !== 1 || !displayed(matches[0])) return false;
    root = matches[0].shadowRoot;
    if (!root) return false;
  }
  return true;
}
function targetUncovered(document, path, root, element) {
  const box = element.getBoundingClientRect(), view = element.ownerDocument.defaultView;
  // A partly visible target can have its full-box center outside the viewport.
  // Hit-test the visible intersection; actual overlays still reject the input.
  const left = Math.max(0, box.left), top = Math.max(0, box.top);
  const right = Math.min(view.innerWidth, box.right), bottom = Math.min(view.innerHeight, box.bottom);
  if (right <= left || bottom <= top) return false;
  return targetPointUncovered(document, path, root, element, (left + right) / 2, (top + bottom) / 2);
}
function targetPointUncovered(document, path, root, element, x, y) {
  const hit = (root.elementFromPoint ? root : element.ownerDocument).elementFromPoint(x, y);
  if (!hit || !composedContains(element, hit)) return false;
  let parent = document;
  const hosts = [];
  for (const step of path) {
    const matches = parent.querySelectorAll(step.selector);
    if (step.kind !== "shadow" || matches.length !== 1) return false;
    const host = matches[0];
    hosts.push({ parent, host });
    parent = host.shadowRoot;
    if (!parent) return false;
  }
  for (const { parent, host } of hosts.reverse()) {
    if (!displayed(host)) return false;
    const outerHit = (parent.elementFromPoint ? parent : host.ownerDocument).elementFromPoint(x, y);
    if (!outerHit || !composedContains(host, outerHit)) return false;
  }
  return true;
}
function composedContains(ancestor, node) {
  for (; node; node = node.parentNode || node.host) if (node === ancestor) return true;
  return false;
}
function state(element) {
  const box = element.getBoundingClientRect(), type = String(element.type || "").toLowerCase();
  const input = element.tagName === "TEXTAREA" || element.tagName === "INPUT" && !["button", "checkbox", "color", "file", "hidden", "image", "radio", "range", "reset", "submit"].includes(type);
  const protectedInput = type === "password";
  const text = protectedInput ? "" : element.innerText || element.textContent || "";
  const value = protectedInput ? undefined : element.value;
  const check = ["checkbox", "radio"].includes(type) ? element.checked : ["true", "false"].includes(element.getAttribute("aria-checked")) ? element.getAttribute("aria-checked") === "true" : undefined;
  return { nodeId: "", tag: element.tagName, id: element.id || "", text: text.slice(0, 4096), textComplete: !protectedInput && text.length <= 4096,
    ...(["IFRAME", "FRAME"].includes(element.tagName) && element.src ? { frameUrl: element.src } : {}),
    ...(element.shadowRoot ? { shadowHost: true } : {}),
    ...(protectedInput ? { protected: true } : {}),
    ...(typeof value === "string" ? { value: value.slice(0, 10000) } : {}), valueAvailable: typeof value === "string" && value.length <= 10000,
    enabled: enabled(element), visible: visible(element), editable: input && enabled(element) && !element.readOnly,
    ...(check === undefined ? {} : { checked: check }), focused: element.getRootNode().activeElement === element,
    bounds: { x: box.x, y: box.y, width: box.width, height: box.height } };
}
// BUILD_FUNCTION is replaced by Go with one of these Engine-owned bodies.
