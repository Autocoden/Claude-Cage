import test from "node:test";
import assert from "node:assert/strict";
import { readWorkbenchResume, reconcileWorkbenchLayout, writeWorkbenchResume } from "./workbench-resume.mjs";

function memoryStorage() {
  const data = new Map();
  return { getItem: (key) => data.get(key), setItem: (key, value) => data.set(key, value), data };
}

const first = { mode: "local", desktop_gateway: true, local_environments: true, environment_id: "default", instance_id: "first", connection_id: "generation-1" };
const second = { ...first, environment_id: "cage-2", instance_id: "second" };
const terminal = { id: "terminal:task", kind: "terminal" };
const browser = { id: "browser", kind: "web" };

test("switching generations restores each live local instance's own workbench", () => {
  const store = memoryStorage();
  writeWorkbenchResume(first, { desktopOpen: true, desktop: { paneIDs: ["a", "b"], focusedID: "a" }, layout: {}, terminalGroups: [] }, [], store);
  writeWorkbenchResume(second, {
    selectedProject: "/work/project", home: false, layout: { active: terminal.id, other: browser.id, side: "right" }, terminalGroups: [],
    managementPage: "plugin-view", pluginView: "tool/page", floatingPluginViews: ["tool/popover"],
  }, [terminal, browser], store);

  const restoredFirst = readWorkbenchResume({ ...first, connection_id: "generation-3" }, store);
  assert.equal(restoredFirst.desktopOpen, true);
  assert.deepEqual(restoredFirst.desktop, { paneIDs: ["a", "b"], focusedID: "a" });
  const restoredSecond = readWorkbenchResume(second, store);
  assert.equal(restoredSecond.selectedProject, "/work/project");
  assert.deepEqual(restoredSecond.layout, { active: terminal.id, other: browser.id, side: "right" });
  assert.equal(restoredSecond.pluginView, "tool/page");
  assert.deepEqual(restoredSecond.floatingPluginViews, ["tool/popover"]);
  assert.equal(readWorkbenchResume({ ...first, instance_id: "recreated" }, store), null);
  assert.equal(readWorkbenchResume({ ...first, mode: "remote" }, store), null);
});

test("only live public tab references and known view fields are stored", () => {
  const store = memoryStorage();
  const privateBrowser = { id: "private", kind: "web", incognito: true };
  const login = { id: "terminal:login", kind: "terminal", terminalKind: "claude-login" };
  const child = { id: "terminal:other", kind: "terminal" };
  const tree = { id: "split", axis: "y", ratio: 0.65, first: terminal.id, second: child.id };
  const tabs = [terminal, browser, privateBrowser, login, child];
  writeWorkbenchResume(first, {
    layout: { active: privateBrowser.id, other: browser.id, side: "right" },
    terminalGroups: [{ id: "outer", axis: "x", ratio: 0.4, first: tree, second: login.id }],
    viewBeforeBrowser: { layout: { active: login.id }, home: true },
    managementPage: "plugins", pluginPage: { kind: "plugin", name: "tool", draft: "secret" },
    dialog: { password: "secret" },
  }, tabs, store);

  const restored = readWorkbenchResume(first, store);
  assert.deepEqual(restored.layout, { active: browser.id });
  assert.deepEqual(restored.terminalGroups, [tree]);
  assert.deepEqual(restored.viewBeforeBrowser.layout, { active: "" });
  assert.deepEqual(restored.pluginPage, { kind: "plugin", name: "tool" });
  assert.doesNotMatch([...store.data.values()][0], /private|terminal:login|secret/);
  assert.deepEqual(reconcileWorkbenchLayout({ active: "closed", other: terminal.id, side: "left" }, tabs), { active: terminal.id });
});
