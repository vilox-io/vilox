import test from "node:test";
import assert from "node:assert/strict";
import { createNavigation, pageFromHash, PAGES, routeTarget } from "../src/navigation.ts";

function browser(hash = "") {
  const events = new EventTarget();
  const location = { hash };
  const stack = [hash];
  let current = 0;
  const update = (url, replace) => {
    location.hash = url;
    if (replace) stack[current] = url;
    else { stack.splice(++current); stack.push(url); }
  };
  return {
    location,
    history: {
      pushState: (_state, _unused, url) => update(url, false),
      replaceState: (_state, _unused, url) => update(url, true),
    },
    addEventListener: events.addEventListener.bind(events),
    removeEventListener: events.removeEventListener.bind(events),
    back() { if (current > 0) { location.hash = stack[--current]; events.dispatchEvent(new Event("popstate")); } },
    external(hash) { location.hash = hash; events.dispatchEvent(new Event("hashchange")); },
    stack,
  };
}

test("task workbench keeps the existing durable overview route independently of its new label", () => {
  assert.equal(PAGES[0].id, "overview");
  assert.equal(PAGES[0].label, "任务工作台");
  assert.equal(pageFromHash("#/overview"), "overview");
});

test("page identity is independent of translated labels and survives a fresh view", () => {
  for (const page of PAGES) {
    const first = browser("#/" + page.id);
    const navigation = createNavigation(first);
    assert.equal(navigation.read(), page.id);
    assert.equal(createNavigation(browser(first.location.hash)).read(), page.id);
  }
  for (const hash of ["", "#devices", "#/设备", "#/devices/extra", "#/unknown"])
    assert.equal(pageFromHash(hash), "overview");
});

test("navigation owns history, reports external traversal and releases its listeners", () => {
  const surface = browser();
  const navigation = createNavigation(surface);
  const changes = [];
  const unsubscribe = navigation.subscribe(() => changes.push(navigation.read()));
  assert.deepEqual(surface.stack, ["#/overview"]);
  navigation.navigate("devices");
  navigation.navigate("devices");
  navigation.navigate("network");
  surface.back();
  surface.external("#/invalid");
  assert.deepEqual(changes, ["devices", "network", "devices", "overview"]);
  assert.equal(surface.location.hash, "#/overview");
  unsubscribe();
  surface.external("#/runs");
  assert.equal(changes.length, 4);
});

test("CLI inspect/record/debug links retain only explicit workspace and device/run identities", () => {
  for (const page of ["inspect","record","debug"]) {
    const surface = browser(`#/${page}?workspaceId=A&deviceId=phone%2Ftwo&runId=run-1&command=stop`);
    const navigation = createNavigation(surface), stop = navigation.subscribe(() => {});
    assert.deepEqual(routeTarget(surface.location.hash), {page,workspaceId:"A",deviceId:"phone/two",runId:"run-1"});
    assert.ok(!surface.location.hash.includes("command="));
    navigation.navigate("devices"); assert.equal(surface.location.hash,"#/devices"); stop();
  }
});
