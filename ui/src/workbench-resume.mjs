import { clientStorageKey } from "./client-context.mjs";
import { reconcileSplits } from "./terminal-splits.mjs";

const version = 1;
const text = (value) => typeof value === "string" ? value : "";
const ids = (value) => Array.isArray(value) ? [...new Set(value.filter(id => typeof id === "string" && id))] : [];

function storageKey(context) {
  if (context.desktop_gateway && context.local_environments && context.mode === "local" && context.instance_id) {
    return clientStorageKey("cage-workbench-resume", context);
  }
  return "";
}

export const isRestorableTab = (tab) => Boolean(tab && !tab.incognito && !tab.login && tab.terminalKind !== "claude-login");

export function reconcileWorkbenchLayout(layout, tabs) {
  const available = new Set(tabs.filter(isRestorableTab).map(tab => tab.id));
  if (!available.has(layout?.active)) return { active: available.has(layout?.other) ? layout.other : "" };
  if (layout.active !== layout.other && available.has(layout.other) && ["left", "right"].includes(layout.side)) {
    return { active: layout.active, other: layout.other, side: layout.side };
  }
  return { active: layout.active };
}

export function reconcileWorkbenchTerminals(groups, tabs) {
  return reconcileSplits(groups, new Set(tabs.filter(tab => tab.kind === "terminal" && isRestorableTab(tab)).map(tab => tab.id)));
}

function terminalTree(node, depth = 0) {
  if (typeof node === "string" && node.startsWith("terminal:")) return node;
  if (!node || depth >= 12 || !["x", "y"].includes(node.axis) || !text(node.id) ||
      !Number.isFinite(node.ratio) || node.ratio < 0 || node.ratio > 1) return null;
  const first = terminalTree(node.first, depth + 1), second = terminalTree(node.second, depth + 1);
  return first && second ? { id: node.id, axis: node.axis, ratio: node.ratio, first, second } : null;
}

function viewState(value) {
  const active = text(value.layout?.active);
  const other = text(value.layout?.other);
  const side = value.layout?.side;
  return {
    layout: active && other && active !== other && ["left", "right"].includes(side) ? { active, other, side } : { active },
    home: value.home === true,
    desktopOpen: value.desktopOpen === true,
    selectedProject: text(value.selectedProject),
  };
}

function normalize(value) {
  const paneIDs = ids(value.desktop?.paneIDs);
  const pluginView = text(value.pluginView);
  const pluginKind = value.pluginPage?.kind;
  const pluginPage = ["settings", "market", "drafts"].includes(pluginKind) ? { kind: pluginKind }
    : pluginKind === "plugin" && text(value.pluginPage.name) ? { kind: pluginKind, name: value.pluginPage.name } : null;
  const managementPage = value.managementPage;
  const view = viewState(value);
  return {
    ...view,
    terminalGroups: Array.isArray(value.terminalGroups) ? value.terminalGroups.map(tree => terminalTree(tree)).filter(tree => tree && typeof tree !== "string") : [],
    desktop: view.desktopOpen ? { paneIDs, focusedID: paneIDs.includes(value.desktop?.focusedID) ? value.desktop.focusedID : "" } : null,
    managementPage: ["tailscale", "claude-accounts"].includes(managementPage) ||
      (managementPage === "plugins" && pluginPage) || (managementPage === "plugin-view" && pluginView) ? managementPage : "",
    pluginSidebar: value.pluginSidebar === true,
    pluginPage,
    pluginView,
    floatingPluginViews: ids(value.floatingPluginViews),
    viewBeforeBrowser: value.viewBeforeBrowser ? viewState(value.viewBeforeBrowser) : null,
    hostCLIFocus: text(value.hostCLIFocus),
  };
}

export function readWorkbenchResume(context, storage) {
  const key = storageKey(context);
  if (!key) return null;
  try {
    const value = JSON.parse((storage ?? globalThis.sessionStorage).getItem(key));
    return value?.version === version && value.instance === context.instance_id ? normalize(value) : null;
  } catch {
    return null;
  }
}

export function writeWorkbenchResume(context, value, tabs, storage) {
  const key = storageKey(context);
  if (!key) return;
  try {
    const store = storage ?? globalThis.sessionStorage;
    const allowed = normalize({
      ...value,
      layout: reconcileWorkbenchLayout(value.layout, tabs),
      terminalGroups: reconcileWorkbenchTerminals(value.terminalGroups, tabs),
      viewBeforeBrowser: value.viewBeforeBrowser && {
        ...value.viewBeforeBrowser,
        layout: reconcileWorkbenchLayout(value.viewBeforeBrowser.layout, tabs),
      },
    });
    const serialized = JSON.stringify({ version, instance: context.instance_id, ...allowed });
    if (store.getItem(key) !== serialized) store.setItem(key, serialized);
  } catch {
    // A workbench can still run when session storage is unavailable.
  }
}
