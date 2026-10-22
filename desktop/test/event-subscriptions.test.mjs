import test from "node:test";
import assert from "node:assert/strict";
import { createNativeEventSubscriptions } from "../src/event-subscriptions.ts";

function deferred() {
  let resolve;
  const promise = new Promise((done) => { resolve = done; });
  return { promise, resolve };
}
function native(invokeHook = async () => {}) {
  const listeners = new Map();
  const commands = [];
  let active = "";
  const bridge = {
    async listen(name, callback) {
      const values = listeners.get(name) ?? new Set();
      values.add(callback); listeners.set(name, values);
      return () => values.delete(callback);
    },
    async invoke(command, args) {
      commands.push([command, args]);
      await invokeHook(command, args);
      if (command === "events_start") active = args.subscriptionId;
      else if (command === "events_stop" && active === args.subscriptionId) active = "";
    },
  };
  return { bridge, commands, listeners, active: () => active,
    emit(name, payload) { for (const callback of listeners.get(name) ?? []) callback({ payload }); } };
}
const flush = () => new Promise((resolve) => setImmediate(resolve));

test("late workspace A start/cleanup cannot terminate B or deliver stale offline events", async () => {
  const firstStarted = deferred();
  const allowFirst = deferred();
  const engine = native(async (command, args) => {
    if (command === "events_start" && args.workspaceId === "a") { firstStarted.resolve(); await allowFirst.promise; }
  });
  const subscribe = createNativeEventSubscriptions(async () => engine.bridge);
  const received = [];
  const a = subscribe("a", "10", () => received.push("a-change"), () => received.push("a-offline"));
  await firstStarted.promise;
  const b = subscribe("b", "20", (event) => received.push(event.kind), () => received.push("b-offline"));
  allowFirst.resolve();
  const [stopA, stopB] = await Promise.all([a, b]);
  stopA();
  await flush();
  const starts = engine.commands.filter(([name]) => name === "events_start");
  const aID = starts[0][1].subscriptionId, bID = starts[1][1].subscriptionId;
  assert.equal(engine.active(), bID);
  engine.emit("vilox:change", { subscriptionId: aID, event: { kind: "old-change" } });
  engine.emit("vilox:offline", { subscriptionId: aID });
  engine.emit("vilox:change", { subscriptionId: bID, event: { kind: "new-change" } });
  assert.deepEqual(received, ["new-change"]);
  stopB(); await flush();
  assert.equal(engine.active(), "");
  assert.equal([...engine.listeners.values()].reduce((n, values) => n + values.size, 0), 0);
});

test("a deferred bridge load never starts its obsolete workspace", async () => {
  const oldLoad = deferred();
  const engine = native();
  let loads = 0;
  const subscribe = createNativeEventSubscriptions(() => ++loads === 1 ? oldLoad.promise : Promise.resolve(engine.bridge));
  const old = subscribe("a", "0", () => {}, () => {});
  const stopB = await subscribe("b", "0", () => {}, () => {});
  oldLoad.resolve(engine.bridge);
  const stopA = await old;
  stopA(); await flush();
  assert.deepEqual(engine.commands.filter(([name]) => name === "events_start").map(([, args]) => args.workspaceId), ["b"]);
  assert.notEqual(engine.active(), "");
  stopB(); await flush();
});

test("failed native start removes both listeners and closes only its own stream", async () => {
  const engine = native(async (command) => { if (command === "events_start") throw new Error("start failed"); });
  const subscribe = createNativeEventSubscriptions(async () => engine.bridge);
  await assert.rejects(subscribe("a", "0", () => {}, () => {}), /start failed/);
  await flush();
  assert.equal([...engine.listeners.values()].reduce((n, values) => n + values.size, 0), 0);
  assert.deepEqual(engine.commands.map(([name]) => name), ["events_start", "events_stop"]);
});
