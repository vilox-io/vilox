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
      if (!host.contentDocument || host.contentDocument.URL !== step.expectedUrl) throw Error("FRAME_CHANGED_OR_UNAVAILABLE");
      root = host.contentDocument;
    }
  }
  return root;
}
function enabled(element) {
  if (element.matches(":disabled")) return false;
  for (let node = element; node; node = node.parentElement || node.getRootNode().host) {
    if (node.inert || node.getAttribute("aria-disabled") === "true") return false;
  }
  return true;
}
function rendered(element) {
  const box = element.getBoundingClientRect(), view = element.ownerDocument.defaultView;
  if (!element.isConnected || box.width <= 0 || box.height <= 0 || element.ownerDocument.visibilityState !== "visible") return false;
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
function live(document, root, config) {
  if (!document.defaultView || document.defaultView.document !== document || document.URL !== config.url || rootPath(document, config.rootPath) !== root) throw Error("DOCUMENT_OR_ROOT_CHANGED");
}
function rootVisible(document, path) {
  let root = document;
  for (const step of path) {
    const matches = root.querySelectorAll(step.selector);
    if (matches.length !== 1 || !visible(matches[0])) return false;
    const host = matches[0], box = host.getBoundingClientRect();
    const hit = (root.elementFromPoint ? root : host.ownerDocument).elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
    if (!hit || !(hit === host || host.contains(hit))) return false;
    root = step.kind === "shadow" ? host.shadowRoot : host.contentDocument;
    if (!root) return false;
  }
  return true;
}
function rootRendered(document, path) {
  let root = document;
  for (const step of path) {
    const matches = root.querySelectorAll(step.selector);
    if (matches.length !== 1 || !rendered(matches[0])) return false;
    root = step.kind === "shadow" ? matches[0].shadowRoot : matches[0].contentDocument;
    if (!root) return false;
  }
  return true;
}
function targetUncovered(document, path, root, element) {
  const box = element.getBoundingClientRect();
  let x = box.x + box.width / 2, y = box.y + box.height / 2;
  const hit = (root.elementFromPoint ? root : element.ownerDocument).elementFromPoint(x, y);
  if (!hit || !(hit === element || element.contains(hit))) return false;
  let parent = document;
  const hosts = [];
  for (const step of path) {
    const matches = parent.querySelectorAll(step.selector);
    if (matches.length !== 1) return false;
    const host = matches[0];
    hosts.push({ parent, host, kind: step.kind });
    parent = step.kind === "shadow" ? host.shadowRoot : host.contentDocument;
    if (!parent) return false;
  }
  for (const { parent, host, kind } of hosts.reverse()) {
    if (!visible(host)) return false;
    if (kind === "frame") {
      // Rotated or skewed iframe projection is not an axis-aligned DOM box.
      // Reject it rather than hit-testing an unrelated point on the host.
      const transform = host.ownerDocument.defaultView.getComputedStyle(host).transform;
      if (transform !== "none") return false;
      const frame = host.getBoundingClientRect();
      if (host.offsetWidth <= 0 || host.offsetHeight <= 0) return false;
      x = frame.x + (host.clientLeft + x) * frame.width / host.offsetWidth;
      y = frame.y + (host.clientTop + y) * frame.height / host.offsetHeight;
    }
    const outerHit = (parent.elementFromPoint ? parent : host.ownerDocument).elementFromPoint(x, y);
    if (!outerHit || !(outerHit === host || host.contains(outerHit))) return false;
  }
  return true;
}
function state(element) {
  const box = element.getBoundingClientRect(), type = String(element.type || "").toLowerCase();
  const sensitive = ["password", "hidden"].includes(type);
  const input = element.tagName === "TEXTAREA" || element.tagName === "INPUT" && !["button", "checkbox", "color", "file", "hidden", "image", "password", "radio", "range", "reset", "submit"].includes(type);
  const text = sensitive ? "" : (element.innerText || element.textContent || "");
  const check = ["checkbox", "radio"].includes(type) ? element.checked : ["true", "false"].includes(element.getAttribute("aria-checked")) ? element.getAttribute("aria-checked") === "true" : undefined;
  return { nodeId: "", tag: element.tagName, id: element.id || "", text: text.slice(0, 4096), textComplete: text.length <= 4096,
    ...(typeof element.value === "string" && !sensitive ? { value: element.value.slice(0, 10000) } : {}), valueAvailable: !sensitive && typeof element.value === "string" && element.value.length <= 10000,
    sensitive, enabled: enabled(element), visible: visible(element), editable: input && enabled(element) && !element.readOnly,
    ...(check === undefined ? {} : { checked: check }), focused: element.getRootNode().activeElement === element,
    bounds: { x: box.x, y: box.y, width: box.width, height: box.height } };
}
// BUILD_FUNCTION is replaced by Go with one of these Engine-owned bodies.
