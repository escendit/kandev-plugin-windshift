import test from "node:test";
import assert from "node:assert/strict";
import React from "react";
import TestRenderer, { act } from "react-test-renderer";

globalThis.IS_REACT_ACT_ENVIRONMENT = true;

let registered = null;
globalThis.window = {
  registerKandevPlugin(id, definition) {
    registered = { id, definition };
  },
};
const bundle = await import("../ui/bundle.js");

function fakeUI() {
  const el = (tag, extra = {}) =>
    function Fake({ children, ...props }) {
      return React.createElement(tag, { ...extra, ...props }, children);
    };
  return {
    Button: el("button", { type: "button" }),
    Input: el("input"),
    Label: el("label"),
    Textarea: el("textarea"),
    Badge: el("span"),
    Card: el("section"),
    CardHeader: el("header"),
    CardTitle: el("h3"),
    CardDescription: el("p"),
    CardContent: el("div"),
    Alert: el("div", { role: "alert" }),
    AlertTitle: el("strong"),
    AlertDescription: el("p"),
    // Stands in for the host's dropdown: one button per preset.
    IntegrationStartTaskMenu({ presets, onSelect, triggerLabel, triggerAriaLabel }) {
      return React.createElement(
        "div",
        { "data-menu": triggerLabel, "aria-label": triggerAriaLabel },
        presets.map((p) => React.createElement("button", { key: p.id, type: "button", "data-preset-id": p.id, onClick: () => onSelect(p) }, p.label)),
      );
    },
    TaskCreateDialog() {
      return React.createElement("div", { "data-dialog": "create" });
    },
    Switch({ checked, onCheckedChange, id, disabled, ...rest }) {
      return React.createElement("input", {
        ...rest, type: "checkbox", role: "switch", id, disabled, checked: !!checked,
        onChange: (e) => onCheckedChange(e.target.checked),
      });
    },
  };
}

const DRAFT = {
  item_id: 42, windshift_workspace_id: 7, key: "WEB-12", title: "Fix login", url: "https://w/42",
  description: "Users cannot log in.", type_name: "Bug", task_title: "WEB-12: Fix login", title_shortened: false,
};

const TASK_CONTEXT = {
  workspaceId: "ws-a", workflowId: "wf-1", defaultStepId: "step-1",
  steps: [{ id: "step-1", title: "Todo" }, { id: "step-2", title: "Doing" }],
  repositories: [{ id: "repo-1", name: "web" }, { id: "repo-2", name: "api" }],
};

function fakeHost(routes, { workspaceIds = ["ws-a"], saveBar = false, storage = null, taskContext = TASK_CONTEXT } = {}) {
  const calls = [];
  const navigations = [];
  const toasts = [];
  const published = [];
  const workspaceListeners = [];
  const ui = fakeUI();
  // Stands in for the host's native Save bar: it keeps the latest
  // contributor of every mounted component that registered one.
  const contributors = new Map();
  function useSettingsSaveContributor(contributor) {
    const key = React.useRef(Symbol("contributor")).current;
    contributors.set(key, contributor);
    React.useEffect(() => () => void contributors.delete(key), [key]);
  }
  const host = {
    pluginId: "kandev-plugin-windshift",
    React,
    jsx: React.createElement,
    ui,
    setIntegrationEnabled: (id, workspaceId, enabled) => published.push([id, workspaceId, enabled]),
    toast: { success: (m) => toasts.push(["success", m]), error: (m) => toasts.push(["error", m]) },
    context: {
      getActiveWorkspaceId: () => "ws-a",
      subscribeActiveWorkspace: () => () => {},
      getWorkspaceIds: () => workspaceIds,
      subscribeWorkspaces: (fn) => {
        workspaceListeners.push(fn);
        return () => {};
      },
      getTaskCreationContext: (workspaceId) => (taskContext && taskContext.workspaceId === workspaceId ? taskContext : null),
      subscribeTaskCreationContext: () => () => {},
    },
    navigate: (href) => navigations.push(href),
    ...(storage ? { storage } : {}),
    ...(saveBar ? { useSettingsSaveContributor } : {}),
    api: {
      async invokeAction(key, input = {}) {
        calls.push({ key, ...input });
        const handler = routes[key];
        if (!handler) throw new Error(`unexpected action ${key}`);
        return typeof handler === "function" ? handler(input) : handler;
      },
    },
  };
  const announceWorkspaces = (ids) => workspaceListeners.forEach((fn) => fn(ids));
  return { host, calls, toasts, published, announceWorkspaces, navigations, contributors };
}

function textOf(node) {
  if (typeof node === "string") return node;
  return (node.children || []).map(textOf).join("");
}

function button(root, label) {
  return root.find((n) => n.type === "button" && textOf(n).includes(label));
}

async function settle() {
  for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve(); });
}

async function render(element) {
  let renderer;
  await act(async () => { renderer = TestRenderer.create(element); });
  await settle();
  return renderer;
}

test("registers settings, task panel, and the browse page", async () => {
  const registrations = {};
  const registry = {
    registerIntegrationSettings: (r) => (registrations.settings = r),
    registerTaskPanel: (r) => (registrations.panel = r),
    registerRoute: (path, component, options) => {
      registrations.route = path;
      registrations.routeOptions = options;
    },
    registerNavItem: (item) => (registrations.nav = item),
  };
  assert.equal(registered.id, "kandev-plugin-windshift");
  registered.definition.initialize(registry, fakeHost({}).host);
  assert.equal(registrations.settings.id, "windshift");
  assert.equal(registrations.panel.id, "windshift");
  assert.equal(registrations.route, "/windshift");
  assert.equal(registrations.nav.section, "integrations");
  assert.equal(registrations.nav.integrationId, "windshift", "Kandev hides the entry where Windshift is off");

  const topbar = registrations.routeOptions.topbar;
  assert.equal(topbar.title, "Windshift");
  assert.equal(topbar.subtitle, "Tickets across your Windshift workspaces");
  assert.equal(typeof topbar.icon, "function", "a plugin-owned icon, since list-checks is not a host icon");
  assert.equal(registrations.nav.icon, topbar.icon);
  assert.equal(registrations.panel.icon, topbar.icon);
  const icon = (await render(React.createElement(topbar.icon, { className: "h-4 w-4" }))).root;
  const svg = icon.find((n) => n.type === "svg");
  assert.equal(svg.props.className, "h-4 w-4");
  assert.equal(svg.props.stroke, "currentColor");
});

test("helpers format minutes and build the save payload", () => {
  assert.equal(bundle.formatMinutes(0), "0m");
  assert.equal(bundle.formatMinutes(30), "30m");
  assert.equal(bundle.formatMinutes(95), "1h 35m");
  assert.equal(bundle.formatMinutes(120), "2h");

  const payload = bundle.buildSettingsPayload(
    { ...bundle.defaultDraft("Europe/Zurich"), base_url: " https://windshift.example.com/ ", windshift_workspace_id: "7", rounding_increment: "15" },
    "  ",
  );
  assert.equal(payload.token, "");
  assert.equal(payload.settings.base_url, "https://windshift.example.com");
  assert.equal(payload.settings.windshift_workspace_id, 7);
  assert.equal(payload.settings.rounding_increment, 15);
  assert.equal(payload.settings.timezone, "Europe/Zurich");
  assert.equal(payload.settings.rounding_mode, "up");
  assert.equal(payload.settings.comment_on_close, true);
});

const savedSettings = {
  configured: true,
  enabled: true,
  token_set: true,
  health: { ok: true, message: "Connected", checked_at: "2026-11-29T12:00:00Z" },
  settings: {
    base_url: "https://windshift.example.com", windshift_workspace_id: 7, windshift_workspace_name: "Web",
    auto_close: true, close_status_id: 0, comment_on_close: true, auto_book_time: false, time_source: "sessions",
    rounding_enabled: true, rounding_increment: 30, rounding_mode: "up", default_time_project_id: 0, timezone: "UTC",
  },
};

test("settings page loads per workspace and saves without resending the token", async () => {
  const { host, calls } = fakeHost({
    "settings.get": savedSettings,
    "windshift.statuses": { statuses: [{ id: 9, name: "Done" }] },
    "windshift.time_projects": { time_projects: [{ id: 4, name: "Acme" }] },
    "settings.save": (input) => ({ ...savedSettings, settings: input.body.settings }),
  });
  const Settings = bundle.makeSettingsPage(host);
  const renderer = await render(React.createElement(Settings, { workspaceId: "ws-b" }));
  const root = renderer.root;

  assert.deepEqual(calls[0], { key: "settings.get", workspaceId: "ws-b" });
  const url = root.find((n) => n.type === "input" && n.props.id === "windshift-url");
  assert.equal(url.props.value, "https://windshift.example.com");
  assert.ok(textOf(root).includes("Connected"));

  const autoBook = root.find((n) => n.props.role === "switch" && n.props.id === "windshift-auto-book");
  await act(async () => autoBook.props.onChange({ target: { checked: true } }));
  await act(async () => root.find((n) => n.type === "button" && textOf(n) === "Save").props.onClick());
  await settle();

  const save = calls.find((c) => c.key === "settings.save");
  assert.equal(save.workspaceId, "ws-b");
  assert.equal(save.body.token, "", "a stored token is not resent");
  assert.equal(save.body.settings.auto_book_time, true);
  assert.equal(save.body.settings.rounding_increment, 30);
});

test("task panel links an item, books time, and closes it", async () => {
  let link = null;
  const { host, calls, toasts } = fakeHost({
    "task.get": () => ({ link }),
    "items.list": { items: [{ id: 42, key: "WEB-12", title: "Fix login", status_name: "Open", url: "https://w/42" }], page: 1, total_pages: 1 },
    "task.link": () => {
      link = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
      return { link };
    },
    "task.book": { minutes: 30, entries: [{ Date: "2026-11-29", StartTime: "08:00", Minutes: 30 }] },
    "task.transitions": { current: "Open", options: [{ status_id: 9, name: "Done", is_done: true, requires_fields: false }] },
    "task.close": { closed: true, item_key: "WEB-12" },
  });
  const Panel = bundle.makeTaskPanel(host);
  const renderer = await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }));
  const root = renderer.root;

  assert.ok(textOf(root).includes("WEB-12"), "unlinked panel lists items");
  await act(async () => button(root, "Link").props.onClick());
  await settle();
  const linkCall = calls.find((c) => c.key === "task.link");
  assert.equal(linkCall.taskId, "task-1");
  assert.deepEqual(linkCall.body, { item_id: 42 });
  assert.ok(textOf(root).includes("Fix login"));

  await act(async () => button(root, "Book agent time").props.onClick());
  await settle();
  assert.deepEqual(toasts.at(-1), ["success", "Booked 30m on WEB-12"]);

  await act(async () => button(root, "Close in Windshift").props.onClick());
  await settle();
  const comment = root.find((n) => n.type === "textarea");
  await act(async () => comment.props.onChange({ target: { value: "Shipped" } }));
  await act(async () => button(root, "Confirm close").props.onClick());
  await settle();
  const close = calls.find((c) => c.key === "task.close");
  assert.deepEqual(close.body, { status_id: 9, comment: "Shipped" });
  assert.deepEqual(toasts.at(-1), ["success", "WEB-12 closed"]);
});

test("task panel shows why automatic close and booking were skipped until a booking runs", async () => {
  const note = "Automatic close and booking were skipped: the task's owner has not connected Windshift and no service token is set. Close or book it here once you are connected.";
  const link = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
  const { host } = fakeHost({
    "task.get": () => ({ link, skipped: note }),
    "task.book": { minutes: 30, entries: [] },
  });
  const root = (await render(React.createElement(bundle.makeTaskPanel(host), { taskId: "task-1", panelId: "p" }))).root;
  assert.ok(textOf(root).includes(note));
  await act(async () => button(root, "Book agent time").props.onClick());
  await settle();
  assert.ok(!textOf(root).includes(note), "a booking that ran clears the note");
});

test("task panel shows action errors", async () => {
  const { host } = fakeHost({
    "task.get": () => {
      throw Object.assign(new Error("Windshift is not configured for this workspace"), { status: 409 });
    },
  });
  const Panel = bundle.makeTaskPanel(host);
  const renderer = await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }));
  assert.ok(textOf(renderer.root).includes("not configured"));
  assert.ok(button(renderer.root, "Retry"));
});

test("task panel lists items from the task's workspace, not the active one", async () => {
  const { host, calls } = fakeHost({
    "task.get": () => ({ link: null, workspace_id: "ws-task" }),
    "items.list": () => ({ items: [{ id: 42, key: "WEB-12", title: "Fix login", url: "https://w/x" }], page: 1, total_pages: 1 }),
    "task.link": () => ({ link: { item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/x" } }),
  });
  const Panel = bundle.makeTaskPanel(host);
  const renderer = await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }));
  const lists = calls.filter((c) => c.key === "items.list");
  assert.ok(lists.length > 0);
  assert.ok(lists.every((c) => c.workspaceId === "ws-task"), "active workspace ws-a must not be used");

  await act(async () => { button(renderer.root, "Link").props.onClick(); });
  await settle();
  assert.ok(textOf(renderer.root).includes("Fix login"));
  assert.ok(button(renderer.root, "Unlink"));
});

test("task panel hides completed items and has no switch to show them", async () => {
  const { host, calls } = fakeHost({
    "task.get": () => ({ link: null }),
    "items.list": { items: [], page: 1, total_pages: 1 },
  });
  const root = (await render(React.createElement(bundle.makeTaskPanel(host), { taskId: "task-1", panelId: "p" }))).root;
  const lists = calls.filter((c) => c.key === "items.list");
  assert.ok(lists.length > 0);
  assert.ok(lists.every((c) => c.body.view.include_completed === false && c.body.view.statuses.length === 0), "the panel always hides completed items");
  assert.ok(textOf(root).includes("Completed items are hidden."));
  assert.equal(root.findAll((n) => n.props && n.props["aria-label"] === "Show completed").length, 0, "no Show completed switch");
  assert.throws(() => button(root, "Show completed items"), "no button to undo it in the panel");
});

// A colored badge is a plain span tinted with the color, plus a dot.
function coloredBadge(root, label) {
  return root.findAll((n) => n.type === "span" && n.props["data-color"] && textOf(n) === label)[0];
}

function fallbackBadge(root, label) {
  return root.findAll((n) => n.props.variant === "secondary" && textOf(n) === label)[0];
}

test("safeColor only lets #rrggbb through", () => {
  assert.equal(bundle.safeColor("#22c55e"), "#22c55e");
  assert.equal(bundle.safeColor("#22C55E"), "#22C55E");
  for (const bad of ["", null, undefined, 42, "green", "#abc", "#22c55e;color:red", "url(x)", "#22c55e80"]) {
    assert.equal(bundle.safeColor(bad), "", String(bad));
  }
});

test("item list shows status and priority in Windshift colors", async () => {
  const { host } = fakeHost({
    "settings.enabled": { enabled: true },
    "items.list": {
      items: [
        { id: 42, key: "WEB-12", title: "Fix login", status_name: "In Progress", status_color: "#3b82f6", priority_name: "High", priority_color: "#f97316", url: "https://w/42" },
        { id: 43, key: "WEB-13", title: "Plain", status_name: "Backlog", status_color: "", priority_name: "Low", url: "https://w/43" },
        { id: 44, key: "WEB-14", title: "Bad", status_name: "Weird", status_color: "red;background:url(x)", url: "https://w/44" },
      ],
      page: 1,
      total_pages: 1,
    },
  });
  const Browse = bundle.makeBrowsePage(host);
  const root = (await render(React.createElement(Browse))).root;

  const status = coloredBadge(root, "In Progress");
  assert.ok(status, "colored status badge");
  assert.equal(status.props.style.backgroundColor, "#3b82f61f");
  assert.equal(status.props.style.borderColor, "#3b82f666");
  const dot = status.findAll((n) => n.type === "span" && n.props["aria-hidden"] === "true")[0];
  assert.equal(dot.props.style.backgroundColor, "#3b82f6");
  assert.equal(coloredBadge(root, "High").props.style.backgroundColor, "#f973161f", "priority badge is colored");

  assert.ok(fallbackBadge(root, "Backlog"), "no color falls back to the muted badge");
  assert.ok(fallbackBadge(root, "Low"), "priority without a color is muted");
  assert.ok(fallbackBadge(root, "Weird"), "an unsafe color is ignored");
  assert.ok(!coloredBadge(root, "Weird"));
});

test("linked view shows the live status, close picker shows the target color, and close refreshes it", async () => {
  let status = { status_name: "Open", status_color: "#3b82f6", priority_name: "High", priority_color: "#f97316", done: false };
  const link = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
  const { host, calls } = fakeHost({
    "task.get": () => ({ link, item: status }),
    "task.transitions": {
      current: "Open",
      options: [
        { status_id: 5, name: "Review", is_done: false, requires_fields: false, color: "#a855f7" },
        { status_id: 9, name: "Done", is_done: true, requires_fields: false, color: "#22c55e" },
      ],
    },
    "task.close": () => {
      status = { ...status, status_name: "Done", status_color: "#22c55e", done: true };
      return { closed: true, item_key: "WEB-12" };
    },
  });
  const Panel = bundle.makeTaskPanel(host);
  const root = (await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }))).root;

  assert.ok(coloredBadge(root, "Open"), "linked view shows the status");
  assert.ok(coloredBadge(root, "High"), "linked view shows the priority");

  await act(async () => button(root, "Close in Windshift").props.onClick());
  await settle();
  assert.equal(coloredBadge(root, "Done").props.style.backgroundColor, "#22c55e1f", "the preselected done status is shown in color");
  const select = root.find((n) => n.type === "select" && n.props.id === "windshift-close-to");
  await act(async () => select.props.onChange({ target: { value: "5" } }));
  assert.ok(coloredBadge(root, "Review"), "the badge follows the selection");
  await act(async () => select.props.onChange({ target: { value: "9" } }));

  await act(async () => button(root, "Confirm close").props.onClick());
  await settle();
  assert.equal(calls.filter((c) => c.key === "task.get").length, 2, "task.get is reloaded after closing");
  assert.ok(coloredBadge(root, "Done"), "the new status is shown");
  assert.ok(!coloredBadge(root, "Open"));
});

test("linked view renders without badges when the live status is unavailable", async () => {
  const { host } = fakeHost({
    "task.get": () => ({ link: { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" }, item: null }),
  });
  const Panel = bundle.makeTaskPanel(host);
  const root = (await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }))).root;
  assert.ok(textOf(root).includes("Fix login"));
  assert.ok(button(root, "Close in Windshift"));
  assert.equal(root.findAll((n) => n.props["data-color"] || n.props.variant === "secondary").length, 0);
});

test("relinking shows the new item's status, not the previous one", async () => {
  let link = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
  let item = { status_name: "Open", status_color: "#3b82f6" };
  const { host } = fakeHost({
    "task.get": () => ({ link, item }),
    "task.unlink": () => {
      link = null;
      item = null;
      return { link: null };
    },
    "items.list": { items: [{ id: 43, key: "WEB-13", title: "Other", status_name: "Review", status_color: "#a855f7", url: "https://w/43" }], page: 1, total_pages: 1 },
    "task.link": () => {
      link = { item_id: 43, item_key: "WEB-13", item_title: "Other", item_url: "https://w/43" };
      item = { status_name: "Review", status_color: "#a855f7" };
      return { link };
    },
  });
  const Panel = bundle.makeTaskPanel(host);
  const root = (await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }))).root;
  assert.ok(coloredBadge(root, "Open"));

  await act(async () => button(root, "Unlink").props.onClick());
  await settle();
  await act(async () => button(root, "Link").props.onClick());
  await settle();
  assert.ok(textOf(root).includes("Other"));
  assert.ok(!coloredBadge(root, "Open"), "the old item's status is gone");
  assert.ok(coloredBadge(root, "Review"), "the new item's status is loaded");
});

test("a slow status read for a previous item does not overwrite the new item's status", async () => {
  const itemA = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
  const itemB = { item_id: 43, item_key: "WEB-13", item_title: "Other", item_url: "https://w/43" };
  let link = itemA;
  let releaseStale;
  let gets = 0;
  const { host } = fakeHost({
    "task.get": () => {
      gets++;
      if (gets === 2) {
        // The read after closing A is slow; it answers with A's status.
        const stale = { link: itemA, item: { status_name: "Done", status_color: "#22c55e" } };
        return new Promise((resolve) => { releaseStale = () => resolve(stale); });
      }
      return link === itemA
        ? { link, item: { status_name: "Open", status_color: "#3b82f6" } }
        : { link, item: { status_name: "Review", status_color: "#a855f7" } };
    },
    "task.transitions": { current: "Open", options: [{ status_id: 9, name: "Done", is_done: true, requires_fields: false, color: "#22c55e" }] },
    "task.close": { closed: true, item_key: "WEB-12" },
    "task.unlink": () => { link = null; return { link: null }; },
    "items.list": { items: [{ id: 43, key: "WEB-13", title: "Other", url: "https://w/43" }], page: 1, total_pages: 1 },
    "task.link": () => { link = itemB; return { link }; },
  });
  const Panel = bundle.makeTaskPanel(host);
  const root = (await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }))).root;

  await act(async () => button(root, "Close in Windshift").props.onClick());
  await settle();
  await act(async () => button(root, "Confirm close").props.onClick());
  await settle();
  await act(async () => button(root, "Unlink").props.onClick());
  await settle();
  await act(async () => button(root, "Link").props.onClick());
  await settle();
  assert.ok(coloredBadge(root, "Review"), "the new item's status is loaded");

  await act(async () => releaseStale());
  await settle();
  assert.ok(coloredBadge(root, "Review"), "the new item's status stays");
  assert.ok(!coloredBadge(root, "Done"), "the stale reply is ignored");
});

// ---------- Per-workspace enable toggle ----------

function initialize(host) {
  const registrations = {};
  const registry = {
    registerIntegrationSettings: (r) => (registrations.settings = r),
    registerTaskPanel: (r) => (registrations.panel = r),
    registerRoute: (path, Component) => (registrations.route = { path, Component }),
    registerNavItem: (item) => (registrations.nav = item),
  };
  registered.definition.initialize(registry, host);
  return registrations;
}

test("initialize publishes each workspace's enabled state to the host", async () => {
  const enabled = { "ws-a": true, "ws-b": false, "ws-c": true };
  const { host, calls, published, announceWorkspaces } = fakeHost(
    { "settings.enabled": (input) => ({ enabled: enabled[input.workspaceId] }) },
    { workspaceIds: ["ws-a", "ws-b"] },
  );
  initialize(host);
  await settle();
  assert.deepEqual(published, [["windshift", "ws-a", true], ["windshift", "ws-b", false]]);

  announceWorkspaces(["ws-a", "ws-b", "ws-c"]);
  await settle();
  assert.deepEqual(published.at(-1), ["windshift", "ws-c", true], "a new workspace is published");
  assert.equal(calls.filter((c) => c.key === "settings.enabled").length, 3, "known workspaces are not re-read");
});

test("a failing enabled read counts as disabled", async () => {
  const { host, published } = fakeHost({}, { workspaceIds: ["ws-a"] });
  const store = bundle.makeEnabledStore(host);
  assert.equal(await store.refresh("ws-a"), false);
  assert.deepEqual(published, [["windshift", "ws-a", false]]);
});

const disabledSettings = { ...savedSettings, enabled: false, health: { ok: false, message: "Windshift rejected the API token", checked_at: "" } };

function onlyContributor(contributors) {
  assert.equal(contributors.size, 1, "exactly one save-bar contributor");
  return [...contributors.values()][0];
}

function switchById(root, id) {
  return root.find((n) => n.type === "input" && n.props.role === "switch" && n.props.id === id);
}

async function flip(sw, checked) {
  await act(async () => sw.props.onChange({ target: { checked } }));
  await settle();
}

test("a disabled workspace's settings page shows only the toggle", async () => {
  const { host, calls } = fakeHost({ "settings.get": disabledSettings }, { saveBar: true });
  const Settings = bundle.makeSettingsPage(host);
  const root = (await render(React.createElement(Settings, { workspaceId: "ws-a" }))).root;

  assert.ok(textOf(root).includes("Enable Windshift for this workspace"));
  assert.equal(switchById(root, "windshift-enabled").props.checked, false);
  assert.equal(root.findAll((n) => n.props.role === "alert").length, 0, "no health or error messages");
  assert.ok(!textOf(root).includes("Connection"), "no connection section");
  assert.equal(root.findAll((n) => n.props.id === "windshift-url").length, 0);
  assert.ok(!calls.some((c) => c.key === "windshift.statuses" || c.key === "windshift.time_projects"), "no lookups");
});

// The settings page with its header action, as the host's detail route
// renders it: both share the plugin's store.
async function renderDetailPage(host, workspaceId) {
  const { settings, panel } = initialize(host);
  const page = React.createElement(
    "div",
    null,
    React.createElement(settings.action, { workspaceId, surface: "detail" }),
    React.createElement(settings.Component, { workspaceId }),
  );
  return { root: (await render(page)).root, panel };
}

const enableRoutes = (overrides = {}) => ({
  "settings.enabled": { enabled: false },
  "settings.get": disabledSettings,
  "settings.enable": (input) => ({ ...savedSettings, enabled: input.body.enabled }),
  "windshift.statuses": { statuses: [] },
  "windshift.time_projects": { time_projects: [] },
  ...overrides,
});

test("the header switch and the card switch share one draft, saved once by the host save bar", async () => {
  const { host, calls, published, contributors } = fakeHost(enableRoutes(), { workspaceIds: ["ws-b"], saveBar: true });
  const { root } = await renderDetailPage(host, "ws-b");
  const header = () => switchById(root, "windshift-enabled-detail");
  const card = () => switchById(root, "windshift-enabled");
  assert.equal(header().props["aria-label"], "Enable Windshift for this workspace");
  assert.equal(onlyContributor(contributors).isDirty, false);

  await flip(header(), true);
  assert.equal(card().props.checked, true, "the card follows the header");
  assert.equal(header().props["data-settings-dirty"], true);
  const contributor = onlyContributor(contributors);
  assert.equal(contributor.id, "windshift-enabled-ws-b");
  assert.equal(contributor.isDirty, true);
  assert.ok(!calls.some((c) => c.key === "settings.enable"), "nothing is saved before the native Save");

  await act(async () => contributor.save(contributor.revision));
  await settle();
  assert.deepEqual(calls.filter((c) => c.key === "settings.enable"), [{ key: "settings.enable", workspaceId: "ws-b", body: { enabled: true } }]);
  assert.deepEqual(published.at(-1), ["windshift", "ws-b", true]);
  assert.equal(onlyContributor(contributors).isDirty, false);
  assert.ok(root.find((n) => n.type === "input" && n.props.id === "windshift-url"), "connection fields appear without a reload");
  assert.ok(calls.some((c) => c.key === "windshift.statuses"), "lookups load once enabled");
  assert.equal(header().props.checked, true);
});

test("discarding the draft restores both switches", async () => {
  const { host, calls, contributors } = fakeHost(enableRoutes(), { workspaceIds: ["ws-b"], saveBar: true });
  const { root } = await renderDetailPage(host, "ws-b");
  await flip(switchById(root, "windshift-enabled"), true);
  assert.equal(switchById(root, "windshift-enabled-detail").props.checked, true, "the header follows the card");

  await act(async () => onlyContributor(contributors).discard());
  await settle();
  assert.equal(switchById(root, "windshift-enabled").props.checked, false);
  assert.equal(switchById(root, "windshift-enabled-detail").props.checked, false);
  assert.equal(onlyContributor(contributors).isDirty, false);
  assert.ok(!calls.some((c) => c.key === "settings.enable"));
});

test("a rejected save is reported to the save bar and changes nothing", async () => {
  const { host, published, contributors } = fakeHost(
    enableRoutes({
      "settings.enable": () => {
        throw Object.assign(new Error("forbidden"), { status: 403 });
      },
    }),
    { workspaceIds: ["ws-a"], saveBar: true },
  );
  const { root } = await renderDetailPage(host, "ws-a");
  await flip(switchById(root, "windshift-enabled-detail"), true);
  const contributor = onlyContributor(contributors);
  await act(async () => {
    await assert.rejects(contributor.save(contributor.revision), /forbidden/, "the host save bar reports the failure");
  });
  await settle();
  assert.equal(root.findAll((n) => n.props.id === "windshift-url").length, 0);
  assert.ok(!published.some(([, , enabled]) => enabled === true));
  assert.equal(onlyContributor(contributors).isDirty, true, "the draft is kept to retry or discard");
});

test("without the host save bar the toggle saves at once and reverts on failure", async () => {
  let allow = false;
  const { host, calls, toasts } = fakeHost({
    "settings.get": disabledSettings,
    "settings.enable": (input) => {
      if (!allow) throw Object.assign(new Error("Only administrators can change this"), { status: 403 });
      return { ...savedSettings, enabled: input.body.enabled };
    },
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
  });
  const Settings = bundle.makeSettingsPage(host);
  const root = (await render(React.createElement(Settings, { workspaceId: "ws-a" }))).root;
  const toggle = () => switchById(root, "windshift-enabled");

  await flip(toggle(), true);
  assert.equal(toggle().props.checked, false, "reverted");
  assert.deepEqual(toasts.at(-1), ["error", "Only administrators can change this"]);

  allow = true;
  await flip(toggle(), true);
  assert.equal(toggle().props.checked, true);
  assert.equal(calls.filter((c) => c.key === "settings.enable").length, 2);
  assert.ok(root.find((n) => n.type === "input" && n.props.id === "windshift-url"));
});

test("without the host save bar the header switch saves at once and the page follows", async () => {
  const { host, calls } = fakeHost(enableRoutes(), { workspaceIds: ["ws-a"] });
  const { root } = await renderDetailPage(host, "ws-a");
  await flip(switchById(root, "windshift-enabled-detail"), true);
  assert.equal(calls.filter((c) => c.key === "settings.enable").length, 1);
  assert.equal(switchById(root, "windshift-enabled").props.checked, true);
  assert.ok(root.find((n) => n.type === "input" && n.props.id === "windshift-url"));
});

test("the integration card has an on/off switch saved by the host save bar", async () => {
  const { host, calls, published, contributors } = fakeHost(
    {
      "settings.enabled": (input) => (input.workspaceId === "ws-c" ? new Promise(() => {}) : { enabled: input.workspaceId === "ws-a" }),
      "settings.enable": (input) => ({ ...savedSettings, enabled: input.body.enabled }),
    },
    { workspaceIds: [], saveBar: true },
  );
  const { settings } = initialize(host);
  assert.ok(settings.action, "an action is registered for the card and header");

  const card = (await render(React.createElement(settings.action, { workspaceId: "ws-a", surface: "index" }))).root;
  assert.equal(switchById(card, "windshift-enabled-index").props.checked, true);
  await flip(switchById(card, "windshift-enabled-index"), false);
  const contributor = onlyContributor(contributors);
  assert.equal(contributor.isDirty, true, "the card registers its own contributor");
  await act(async () => contributor.save(contributor.revision));
  await settle();
  assert.deepEqual(calls.filter((c) => c.key === "settings.enable"), [{ key: "settings.enable", workspaceId: "ws-a", body: { enabled: false } }]);
  assert.deepEqual(published.at(-1), ["windshift", "ws-a", false]);
  assert.equal(switchById(card, "windshift-enabled-index").props.checked, false);

  const loading = (await render(React.createElement(settings.action, { workspaceId: "ws-c", surface: "index" }))).root;
  assert.equal(switchById(loading, "windshift-enabled-index").props.disabled, true, "disabled until the flag is read");
  const none = await render(React.createElement(settings.action, { surface: "index" }));
  assert.equal(none.toJSON(), null, "nothing outside a workspace");
});

test("the task panel is only offered where Windshift is enabled", async () => {
  const state = { "ws-a": false };
  const { host } = fakeHost({ "settings.enabled": (input) => ({ enabled: state[input.workspaceId] }) });
  const { panel } = initialize(host);
  await settle();
  assert.equal(panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }), false);

  state["ws-a"] = true;
  const fresh = initialize(host); // e.g. after a plugin reload
  await settle();
  assert.equal(fresh.panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }), true);
});

test("the task panel follows the task's workspace, not the active one", async () => {
  // The active workspace is ws-b, where Windshift is on; it is off in ws-a.
  const state = { "ws-a": false, "ws-b": true };
  const { host } = fakeHost({ "settings.enabled": (input) => ({ enabled: state[input.workspaceId] }) }, { workspaceIds: ["ws-a", "ws-b"] });
  host.context.getActiveWorkspaceId = () => "ws-b";
  const { panel } = initialize(host);
  await settle();
  assert.equal(panel.visible({ taskId: "t", workspaceId: "ws-b", sessionId: null, presentation: "desktop" }), true);
  assert.equal(panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }), false, "a ws-a task while ws-b is active");
});

test("the task panel lists the task's workspace, not the active one, when task.get has none", async () => {
  const { host, calls } = fakeHost({ "task.get": { enabled: true, link: null }, "items.list": { items: [], page: 1, total_pages: 1 } });
  await render(React.createElement(bundle.makeTaskPanel(host), { taskId: "task-1", workspaceId: "ws-b", panelId: "p" }));
  await settle();
  const lists = calls.filter((c) => c.key === "items.list");
  assert.ok(lists.length > 0, "the panel lists items");
  assert.ok(lists.every((c) => c.workspaceId === "ws-b"), lists.map((c) => c.workspaceId).join(", "));
});

test("an open task panel renders nothing once Windshift is disabled", async () => {
  const { host } = fakeHost({ "task.get": { enabled: false, link: null, workspace_id: "ws-a" } });
  const Panel = bundle.makeTaskPanel(host);
  const renderer = await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }));
  assert.equal(renderer.toJSON(), null);
});

test("the browse page shows one neutral line when Windshift is disabled", async () => {
  const { host, calls } = fakeHost({ "settings.enabled": { enabled: false } });
  const Browse = bundle.makeBrowsePage(host);
  const root = (await render(React.createElement(Browse))).root;
  assert.equal(textOf(root), "Windshift isn't enabled for this workspace.");
  assert.equal(root.findAll((n) => n.props.role === "alert").length, 0);
  assert.ok(!calls.some((c) => c.key === "items.list"));
});

test("a failed enabled read is retried, so a backend that was still starting recovers", async () => {
  let ready = false;
  const { host, calls, published } = fakeHost({
    "settings.enabled": () => {
      if (!ready) throw Object.assign(new Error("plugin host is not ready"), { status: 503 });
      return { enabled: true };
    },
    "items.list": { items: [], total: 0 },
  });
  const { panel, route } = initialize(host);
  await settle();
  assert.deepEqual(published, [["windshift", "ws-a", false]]);
  assert.equal(panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }), false);
  await settle();

  ready = true;
  panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }); // the host's next evaluation retries the read
  await settle();
  assert.equal(panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }), true, "the panel re-reads after a failure");
  const root = (await render(React.createElement(route.Component))).root;
  assert.ok(!textOf(root).includes("isn't enabled"));
  assert.deepEqual(published.at(-1), ["windshift", "ws-a", true]);
  assert.equal(calls.filter((c) => c.key === "settings.enabled").length, 3, "a successful read is not repeated");
});

test("a slow enabled read does not overwrite a toggle saved after it started", async () => {
  let resolveRead;
  const { host, published, contributors } = fakeHost(
    enableRoutes({ "settings.enabled": () => new Promise((resolve) => (resolveRead = resolve)) }),
    { saveBar: true },
  );
  const { root, panel } = await renderDetailPage(host, "ws-a");
  await flip(switchById(root, "windshift-enabled"), true);
  const contributor = onlyContributor(contributors);
  await act(async () => contributor.save(contributor.revision));
  await settle();

  resolveRead({ enabled: false }); // answered before the toggle was saved
  await settle();
  assert.deepEqual(published.at(-1), ["windshift", "ws-a", true]);
  assert.equal(panel.visible({ taskId: "t", workspaceId: "ws-a", sessionId: null, presentation: "desktop" }), true);
});

// ---------- Browsing: layout, rows, filters, sort, persistence ----------

const DEFAULT_VIEW = { scope: "configured", assignee: "me", types: [], statuses: [], priorities: [], include_completed: false, sort: "updated", order: "desc", search: "" };

const FACETS = {
  workspaces: [{ id: 7, key: "WEB", name: "Web" }, { id: 8, key: "OPS", name: "Ops" }],
  configured_workspace_id: 7,
  types: [{ name: "Bug", icon: "Bug", color: "#ef4444" }, { name: "Story", icon: "BookOpen", color: "" }],
  statuses: [{ name: "Open", color: "#3b82f6" }, { name: "Done", color: "#22c55e", done: true }],
  priorities: [{ name: "High", icon: "ChevronUp", color: "#f97316" }],
  users: [{ id: 5, name: "Ada Lovelace", avatar_url: "" }],
  users_available: true,
  me: { id: 5, name: "Ada Lovelace" },
  base_url: "https://windshift.example.com",
};

const RICH_ITEM = {
  id: 42, key: "WEB-12", title: "Fix login", url: "https://w/42", status_name: "Open", status_color: "#3b82f6",
  priority_name: "High", priority_color: "#f97316", priority_icon: "ChevronUp", type_name: "Bug", type_icon: "Bug", type_color: "#ef4444",
  assignee: { id: 5, name: "Ada Lovelace", avatar_url: "https://w/a/5.png" }, labels: [{ id: 1, name: "frontend", color: "#3b82f6" }, { id: 2, name: "plain", color: "" }],
  created_at: "2026-11-01T10:00:00Z", updated_at: "2026-11-30T09:00:00Z", workspace_key: "WEB", workspace_name: "Web", importable: true,
};

function browseHost(extra = {}, options = {}) {
  // Node may provide a real sessionStorage, the bundle's fallback store;
  // start every browsing test from an empty one.
  globalThis.sessionStorage?.clear?.();
  return fakeHost({
    "settings.enabled": { enabled: true },
    "items.facets": FACETS,
    "items.list": { items: [RICH_ITEM], page: 1, total_pages: 1 },
    "items.draft": DRAFT,
    "task.link": (input) => ({ link: { item_id: input.body.item_id } }),
    ...extra,
  }, options);
}

const listCalls = (calls) => calls.filter((c) => c.key === "items.list");
const byLabel = (root, label) => root.find((n) => n.props && n.props["aria-label"] === label && typeof n.type === "string");

async function wait(ms) {
  await act(async () => { await new Promise((r) => setTimeout(r, ms)); });
  await settle();
}

test("the browse page fills the content pane", async () => {
  const { host } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const classes = root.findAll((n) => typeof n.props?.className === "string").map((n) => n.props.className);
  assert.ok(!classes.some((c) => c.includes("max-w-")), "no max-width container");
  assert.ok(classes.some((c) => c.split(" ").includes("w-full")));
});

test("an item row shows key, type, priority, title, status, assignee, updated time and labels", async () => {
  const { host } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const row = root.find((n) => n.type === "li");
  const text = textOf(row);
  for (const part of ["WEB-12", "Bug", "High", "Fix login", "Open", "Ada Lovelace", "updated", "frontend", "plain"]) {
    assert.ok(text.includes(part), `row shows ${part}: ${text}`);
  }
  const updated = row.find((n) => n.type === "time");
  assert.equal(updated.props.dateTime, "2026-11-30T09:00:00Z");
  assert.ok(updated.props.title.length > 0, "the exact time is on hover");
  const avatar = row.find((n) => n.type === "img");
  assert.equal(avatar.props.src, "https://w/a/5.png");
  assert.equal(avatar.props.referrerPolicy, "no-referrer");
  const chip = row.find((n) => n.props["data-label"] === "frontend");
  assert.equal(chip.props.style.backgroundColor, "#3b82f61f");
  assert.ok(row.find((n) => n.type === "svg" && n.props["aria-label"] === "Bug"), "type icon");
});

test("an item row shows Unassigned, falls back to initials and disables + Task outside the configured workspace", async () => {
  const other = { ...RICH_ITEM, id: 43, key: "OPS-1", assignee: null, importable: false, labels: [] };
  const { host, calls } = browseHost({ "items.list": { items: [RICH_ITEM, other], page: 1, total_pages: 1 } });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const rows = root.findAll((n) => n.type === "li");
  assert.ok(textOf(rows[1]).includes("Unassigned"));

  const img = rows[0].find((n) => n.type === "img");
  await act(async () => img.props.onError());
  assert.ok(textOf(rows[0]).includes("AL"), "initials when the avatar fails");

  assert.throws(() => rows[0].find((n) => n.type === "button" && textOf(n) === "Import"), "Import is gone");
  const menu = rows[0].find((n) => n.props["data-menu"] === "Task");
  assert.equal(menu.props["aria-label"], "Start a task from WEB-12");
  assert.throws(() => rows[1].find((n) => n.props["data-menu"]), "no preset menu for another workspace's item");
  const blocked = rows[1].find((n) => n.type === "button" && textOf(n).includes("Task"));
  assert.equal(blocked.props.disabled, true);
  assert.match(blocked.props.title, /only items/i);
  assert.ok(!calls.some((c) => c.key === "items.draft"), "nothing is read until a preset is picked");
});

test("the browse page lists my items, newest first, by default", async () => {
  const { host, calls } = browseHost();
  await render(React.createElement(bundle.makeBrowsePage(host)));
  const lists = listCalls(calls);
  assert.equal(lists.length, 1, "one load, after the stored view is read");
  assert.deepEqual(lists[0].body, { view: DEFAULT_VIEW, page: 1 });
  assert.ok(calls.some((c) => c.key === "items.facets" && c.body.scope === "configured"));
});

test("workspace, assignee, type, status, priority and sort filters combine", async () => {
  const { host, calls } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;

  await act(async () => byLabel(root, "Windshift workspace").props.onChange({ target: { value: "all" } }));
  await settle();
  assert.ok(calls.some((c) => c.key === "items.facets" && c.body.scope === "all"), "facets follow the scope");
  await act(async () => byLabel(root, "Assignee").props.onChange({ target: { value: "user:5" } }));
  await act(async () => byLabel(root, "Type: Bug").props.onChange({ target: { checked: true } }));
  await act(async () => byLabel(root, "Status: Open").props.onChange({ target: { checked: true } }));
  await act(async () => byLabel(root, "Status: Done").props.onChange({ target: { checked: true } }));
  await act(async () => byLabel(root, "Priority: High").props.onChange({ target: { checked: true } }));
  await act(async () => byLabel(root, "Sort by").props.onChange({ target: { value: "due" } }));
  await act(async () => byLabel(root, "Descending").props.onClick());
  await settle();

  assert.deepEqual(listCalls(calls).at(-1).body, {
    view: { scope: "all", assignee: "user:5", types: ["Bug"], statuses: ["Open", "Done"], priorities: ["High"], include_completed: false, sort: "due", order: "asc", search: "" },
    page: 1,
  });
  assert.ok(textOf(root).includes("Status: 2"), "the trigger counts the selection");

  await act(async () => byLabel(root, "Status: Open").props.onChange({ target: { checked: false } }));
  await settle();
  assert.deepEqual(listCalls(calls).at(-1).body.view.statuses, ["Done"]);

  await act(async () => button(root, "Reset").props.onClick());
  await settle();
  assert.deepEqual(listCalls(calls).at(-1).body.view, DEFAULT_VIEW);
});

test("completed items are hidden until Show completed is on", async () => {
  const { host, calls } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  assert.equal(listCalls(calls)[0].body.view.include_completed, false, "hidden by default");
  const toggle = byLabel(root, "Show completed");
  assert.equal(toggle.props.checked, false);
  assert.equal(toggle.props.disabled, false);

  await act(async () => toggle.props.onChange({ target: { checked: true } }));
  await settle();
  assert.equal(listCalls(calls).at(-1).body.view.include_completed, true);
  assert.equal(byLabel(root, "Show completed").props.checked, true);

  await act(async () => button(root, "Reset").props.onClick());
  await settle();
  assert.deepEqual(listCalls(calls).at(-1).body.view, DEFAULT_VIEW, "Reset hides them again");
});

test("chosen statuses decide, so Show completed is disabled while statuses are picked", async () => {
  const { host, calls } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await act(async () => byLabel(root, "Status: Done").props.onChange({ target: { checked: true } }));
  await settle();
  assert.deepEqual(listCalls(calls).at(-1).body.view.statuses, ["Done"], "a done status can be picked");
  const toggle = byLabel(root, "Show completed");
  assert.equal(toggle.props.disabled, true);
  assert.match(toggle.props.title, /status selection/i);
});

test("the status filter marks done statuses", async () => {
  const { host } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const marked = root.findAll((n) => n.props && n.props["data-done-status"] !== undefined && typeof n.type === "string");
  assert.deepEqual(marked.map((n) => n.props["data-done-status"]), ["Done"]);
});

test("an empty list says completed items are hidden and offers to show them", async () => {
  const { host, calls } = browseHost({ "items.list": { items: [], page: 1, total_pages: 1 } });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  assert.ok(textOf(root).includes("Completed items are hidden."));
  await act(async () => button(root, "Show completed items").props.onClick());
  await settle();
  assert.equal(listCalls(calls).at(-1).body.view.include_completed, true);
  assert.ok(!textOf(root).includes("Completed items are hidden."), "no hint once they are shown");
});

test("searching by key sends the key after a short pause", async () => {
  const { host, calls } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const before = listCalls(calls).length;
  await act(async () => byLabel(root, "Search Windshift items").props.onChange({ target: { value: "WEB-12" } }));
  assert.equal(listCalls(calls).length, before, "debounced");
  await wait(350);
  assert.equal(listCalls(calls).at(-1).body.view.search, "WEB-12");
  assert.ok(bundle.isKeyQuery("web-12") && bundle.isKeyQuery("WEB-") && !bundle.isKeyQuery("fix login"));
});

test("a slow, older list answer never replaces a newer one", async () => {
  const pending = [];
  const { host } = browseHost({
    "items.list": (input) => new Promise((resolve) => pending.push({ input, resolve })),
  });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await act(async () => byLabel(root, "Assignee").props.onChange({ target: { value: "anyone" } }));
  assert.equal(pending.length, 2);
  const [older, newer] = pending;
  await act(async () => newer.resolve({ items: [{ ...RICH_ITEM, id: 2, key: "WEB-2", title: "Newer" }], page: 1, total_pages: 1 }));
  await act(async () => older.resolve({ items: [{ ...RICH_ITEM, id: 1, key: "WEB-1", title: "Older" }], page: 1, total_pages: 1 }));
  await settle();
  const titles = root.findAll((n) => n.type === "a").map(textOf);
  assert.ok(titles.includes("Newer") && !titles.includes("Older"), titles.join(", "));
});

test("the assignee filter offers only Me, Unassigned and Anyone without users:read", async () => {
  const { host } = browseHost({ "items.facets": { ...FACETS, users: [], users_available: false, me: null } });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const select = byLabel(root, "Assignee");
  const options = select.findAll((n) => n.type === "option").map((n) => n.props.value);
  assert.deepEqual(options, ["me", "unassigned", "anyone"]);
  assert.match(select.props.title, /users:read/);
});

// ---------- Who "Me" is (#27) ----------

function meStorage(identity, sets = []) {
  return {
    get: async (scope, scopeId, key) => (scope === "workspace" && key === "me.identity" && identity ? { key, value: identity, updatedAt: "x" } : undefined),
    set: async (...args) => { sets.push(args); return { updatedAt: "y" }; },
  };
}

const GRACE = { v: 1, base_url: "https://windshift.example.com", id: 9, name: "Grace Hopper" };

test("Me is the token owner until the user chooses, and the filter says so", async () => {
  const { host, calls } = browseHost();
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  assert.deepEqual(listCalls(calls)[0].body, { view: DEFAULT_VIEW, page: 1 }, "no Me choice is sent");
  const select = byLabel(root, "Assignee");
  const me = select.find((n) => n.type === "option" && n.props.value === "me");
  assert.equal(textOf(me), "Me (token owner: Ada Lovelace)");
  assert.match(select.props.title, /token's owner/);
  assert.match(select.props.title, /Your Windshift connection/);
});

test("a chosen Windshift user is sent with the list and named in the filter", async () => {
  const { host, calls } = browseHost({}, { storage: meStorage(GRACE) });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const lists = listCalls(calls);
  assert.equal(lists.length, 1, "one load, after the choice is read");
  assert.deepEqual(lists[0].body, { view: DEFAULT_VIEW, page: 1, me_user_id: 9, me_base_url: "https://windshift.example.com" });
  const me = byLabel(root, "Assignee").find((n) => n.type === "option" && n.props.value === "me");
  assert.equal(textOf(me), "Me (Grace Hopper)");
});

test("a choice made for another Windshift URL is not shown as Me", async () => {
  const { host } = browseHost({}, { storage: meStorage({ ...GRACE, base_url: "https://old.example.com" }) });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const me = byLabel(root, "Assignee").find((n) => n.type === "option" && n.props.value === "me");
  assert.equal(textOf(me), "Me (token owner: Ada Lovelace)");
});

test("normalizeMeIdentity only accepts a well-formed choice for the current URL", () => {
  assert.deepEqual(bundle.normalizeMeIdentity(GRACE, "https://windshift.example.com"), { id: 9, name: "Grace Hopper", base_url: "https://windshift.example.com" });
  assert.deepEqual(bundle.normalizeMeIdentity(GRACE, undefined), { id: 9, name: "Grace Hopper", base_url: "https://windshift.example.com" }, "URL not known yet");
  assert.equal(bundle.normalizeMeIdentity(GRACE, "https://other.example.com"), null);
  assert.equal(bundle.normalizeMeIdentity({ ...GRACE, v: 2 }, undefined), null);
  assert.equal(bundle.normalizeMeIdentity({ ...GRACE, id: 0 }, undefined), null);
  assert.equal(bundle.normalizeMeIdentity({ ...GRACE, id: "9" }, undefined), null);
  assert.equal(bundle.normalizeMeIdentity(null, undefined), null);
});

test("settings let each user choose who Me is, or go back to the token owner", async () => {
  const sets = [];
  const { host } = fakeHost({
    "settings.get": savedSettings,
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "items.facets": { ...FACETS, users: [{ id: 5, name: "Ada Lovelace" }, { id: 9, name: "Grace Hopper" }] },
  }, { storage: meStorage(null, sets) });
  const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-b" }))).root;
  const select = byLabel(root, "Your Windshift user");
  const options = select.findAll((n) => n.type === "option").map((n) => [n.props.value, textOf(n)]);
  assert.deepEqual(options, [["", "Token owner (Ada Lovelace)"], ["5", "Ada Lovelace"], ["9", "Grace Hopper"]]);
  assert.equal(select.props.value, "");

  await act(async () => select.props.onChange({ target: { value: "9" } }));
  await settle();
  assert.deepEqual(sets.at(-1), ["workspace", "ws-b", "me.identity", GRACE]);
  assert.equal(byLabel(root, "Your Windshift user").props.value, "9");

  await act(async () => byLabel(root, "Your Windshift user").props.onChange({ target: { value: "" } }));
  await settle();
  assert.deepEqual(sets.at(-1), ["workspace", "ws-b", "me.identity", null], "the token owner clears the choice");
});

test("without users:read the settings explain that Me is the token owner", async () => {
  const { host } = fakeHost({
    "settings.get": savedSettings,
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "items.facets": { ...FACETS, users: [], users_available: false, me: null },
  }, { storage: meStorage(null) });
  const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-b" }))).root;
  assert.throws(() => byLabel(root, "Your Windshift user"), "no picker without users:read");
  assert.match(textOf(root), /users:read/);
  assert.match(textOf(root), /Me shows the token owner's items/);
});

// ---------- Connection modes ----------

test("the save payload carries the connection mode and an explicit service-token removal", () => {
  const draft = { ...bundle.defaultDraft("UTC"), base_url: "https://w", windshift_workspace_id: 7 };
  assert.equal(draft.auth_mode, "shared");
  assert.equal(bundle.buildSettingsPayload(draft, "").remove_service_token, undefined);
  const payload = bundle.buildSettingsPayload({ ...draft, auth_mode: "user_token" }, "", { removeServiceToken: true });
  assert.equal(payload.settings.auth_mode, "user_token");
  assert.equal(payload.remove_service_token, true);
});

test("admins choose the connection mode; the token becomes an optional service token", async () => {
  const { host, calls } = fakeHost({
    "settings.get": savedSettings,
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "settings.save": (input) => ({ ...savedSettings, settings: input.body.settings }),
  });
  const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-a" }))).root;
  const mode = root.find((n) => n.type === "select" && n.props.id === "windshift-auth-mode");
  assert.deepEqual(mode.findAll((n) => n.type === "option").map((n) => n.props.value), ["shared", "user_token", "user_oauth"]);
  assert.match(textOf(root), /API token/);

  await act(async () => mode.props.onChange({ target: { value: "user_token" } }));
  await settle();
  assert.match(textOf(root), /Service token \(optional\)/);
  const remove = root.find((n) => n.props.role === "switch" && n.props.id === "windshift-remove-service-token");
  await act(async () => remove.props.onChange({ target: { checked: true } }));
  await act(async () => root.find((n) => n.type === "button" && textOf(n) === "Save").props.onClick());
  await settle();
  const save = calls.find((c) => c.key === "settings.save");
  assert.equal(save.body.settings.auth_mode, "user_token");
  assert.equal(save.body.remove_service_token, true);
});

test("in per-user token mode each user saves and disconnects their own token", async () => {
  let connected = false;
  const { host, calls } = fakeHost({
    "settings.get": { ...savedSettings, settings: { ...savedSettings.settings, auth_mode: "user_token" } },
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "me.connection.get": () => ({ auth_mode: "user_token", configured: true, connected }),
    "me.token.save": () => { connected = true; return { auth_mode: "user_token", configured: true, connected: true, kind: "token", name: "Ada" }; },
    "me.disconnect": () => { connected = false; return { auth_mode: "user_token", configured: true, connected: false }; },
  });
  const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-a" }))).root;
  assert.match(textOf(root), /Not connected/);
  assert.throws(() => byLabel(root, "Your Windshift user"), "no Me picker: the token decides who Me is");

  const input = byLabel(root, "Your Windshift API token");
  await act(async () => input.props.onChange({ target: { value: " crw_ada " } }));
  await act(async () => button(root, "Save my token").props.onClick());
  await settle();
  assert.deepEqual(calls.find((c) => c.key === "me.token.save").body, { token: "crw_ada" });
  assert.match(textOf(root), /Connected as Ada/);
  assert.equal(byLabel(root, "Your Windshift API token").props.value, "", "the field is cleared");

  await act(async () => button(root, "Disconnect my account").props.onClick());
  await settle();
  assert.ok(calls.some((c) => c.key === "me.disconnect"));
  assert.match(textOf(root), /Not connected/);
});

test("the browser asks a user without a connection to connect, and lists nothing", async () => {
  const { host, calls } = browseHost({ "me.connection.get": { auth_mode: "user_token", configured: true, connected: false } });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  assert.equal(listCalls(calls).length, 0);
  assert.match(textOf(root), /Connect your Windshift account/);
  assert.match(textOf(root), /Your Windshift connection/);
});

test("with their own connection a user's list sends no Me choice", async () => {
  const { host, calls } = browseHost(
    { "me.connection.get": { auth_mode: "user_token", configured: true, connected: true, kind: "token", name: "Grace Hopper" } },
    { storage: meStorage(GRACE) },
  );
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  assert.deepEqual(listCalls(calls)[0].body, { view: DEFAULT_VIEW, page: 1 });
  const me = byLabel(root, "Assignee").find((n) => n.type === "option" && n.props.value === "me");
  assert.equal(textOf(me), "Me (Grace Hopper)");
});

// ---------- OAuth ----------

const REDIRECT_SUFFIX = "/api/plugins/kandev-plugin-windshift/webhooks/oauth-callback";

test("admins set up OAuth with the redirect address Kandev shows", async () => {
  const { host, calls } = fakeHost({
    "settings.get": savedSettings,
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "settings.save": (input) => ({ ...savedSettings, settings: input.body.settings, oauth_secret_set: true }),
  });
  host.api.baseUrl = "https://kandev.example.com/";
  const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-a" }))).root;
  await act(async () => root.find((n) => n.type === "select" && n.props.id === "windshift-auth-mode").props.onChange({ target: { value: "user_oauth" } }));
  await settle();
  const redirect = root.find((n) => n.type === "input" && n.props.id === "windshift-oauth-redirect");
  assert.equal(redirect.props.value, "https://kandev.example.com" + REDIRECT_SUFFIX);
  assert.equal(redirect.props.readOnly, true);
  assert.match(textOf(root), /OAuth clients/);
  await act(async () => root.find((n) => n.type === "input" && n.props.id === "windshift-oauth-client-id").props.onChange({ target: { value: " kandev " } }));
  await act(async () => root.find((n) => n.type === "input" && n.props.id === "windshift-oauth-client-secret").props.onChange({ target: { value: "s3cret" } }));
  await act(async () => root.find((n) => n.type === "button" && textOf(n) === "Save").props.onClick());
  await settle();
  const save = calls.find((c) => c.key === "settings.save");
  assert.equal(save.body.settings.auth_mode, "user_oauth");
  assert.equal(save.body.settings.oauth_client_id, "kandev");
  assert.equal(save.body.settings.oauth_redirect_uri, "https://kandev.example.com" + REDIRECT_SUFFIX);
  assert.equal(save.body.oauth_client_secret, "s3cret");
  assert.equal(root.find((n) => n.type === "input" && n.props.id === "windshift-oauth-client-secret").props.value, "", "the secret field is cleared after saving");
});

function oauthSettingsHost(connection, extra = {}) {
  return fakeHost({
    "settings.get": { ...savedSettings, settings: { ...savedSettings.settings, auth_mode: "user_oauth", oauth_client_id: "kandev", oauth_redirect_uri: "https://k" + REDIRECT_SUFFIX } },
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "items.facets": { ...FACETS, me: { id: 31, name: "Ada's Kandev agent" } },
    "me.connection.get": connection,
    ...extra,
  }, { storage: meStorage(null) });
}

test("users connect through Windshift sign-in in a new tab", async () => {
  let connected = false;
  const opened = [];
  globalThis.window.open = (...args) => { opened.push(args); return null; };
  try {
    const { host, calls } = oauthSettingsHost(() => ({ auth_mode: "user_oauth", configured: true, oauth_ready: true, connected, ...(connected ? { kind: "oauth", name: "Ada's Kandev agent" } : {}) }), {
      "me.oauth.start": { authorize_url: "https://windshift.example.com/oauth/authorize?state=x" },
    });
    const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-a" }))).root;
    assert.match(textOf(root), /Not connected/);
    await act(async () => button(root, "Connect Windshift").props.onClick());
    await settle();
    assert.ok(calls.some((c) => c.key === "me.oauth.start"));
    assert.deepEqual(opened[0], ["https://windshift.example.com/oauth/authorize?state=x", "_blank", "noopener,noreferrer"]);

    connected = true;
    await act(async () => button(root, "I have signed in").props.onClick());
    await settle();
    assert.match(textOf(root), /Connected as Ada's Kandev agent/);
    assert.ok(byLabel(root, "Your Windshift user"), "Me is chosen here: an OAuth token's own user is the agent");
  } finally {
    delete globalThis.window.open;
  }
});

test("users are told when OAuth is not set up yet", async () => {
  const { host } = oauthSettingsHost({ auth_mode: "user_oauth", configured: true, oauth_ready: false, connected: false });
  const root = (await render(React.createElement(bundle.makeSettingsPage(host), { workspaceId: "ws-a" }))).root;
  assert.match(textOf(root), /administrator/);
  assert.throws(() => button(root, "Connect Windshift"));
});

test("in OAuth mode the filter names the agent until the user chooses who Me is", async () => {
  const conn = { "me.connection.get": { auth_mode: "user_oauth", configured: true, oauth_ready: true, connected: true, kind: "oauth", name: "Ada's Kandev agent" } };
  const facets = { "items.facets": { ...FACETS, me: { id: 31, name: "Ada's Kandev agent" } } };
  let { host, calls } = browseHost({ ...conn, ...facets });
  let root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  let me = byLabel(root, "Assignee").find((n) => n.type === "option" && n.props.value === "me");
  assert.equal(textOf(me), "Me (OAuth agent: Ada's Kandev agent)");
  assert.deepEqual(listCalls(calls)[0].body, { view: DEFAULT_VIEW, page: 1 });

  ({ host, calls } = browseHost({ ...conn, ...facets }, { storage: meStorage(GRACE) }));
  root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  assert.deepEqual(listCalls(calls)[0].body, { view: DEFAULT_VIEW, page: 1, me_user_id: 9, me_base_url: "https://windshift.example.com" });
  me = byLabel(root, "Assignee").find((n) => n.type === "option" && n.props.value === "me");
  assert.equal(textOf(me), "Me (Grace Hopper)");
});

test("the view persists per user through host storage, without the search", async () => {
  const stored = { v: 1, view: { ...DEFAULT_VIEW, assignee: "anyone", sort: "created", search: "ignored" } };
  const sets = [];
  const storage = {
    get: async (scope, scopeId, key) => (scope === "workspace" && scopeId === "ws-a" && key === "browse.view" ? { key, value: stored, updatedAt: "x" } : undefined),
    set: async (...args) => { sets.push(args); return { updatedAt: "y" }; },
  };
  const { host, calls } = browseHost({}, { storage });
  const renderer = await render(React.createElement(bundle.makeBrowsePage(host)));
  const lists = listCalls(calls);
  assert.equal(lists.length, 1);
  assert.deepEqual(lists[0].body.view, { ...DEFAULT_VIEW, assignee: "anyone", sort: "created" }, "the stored view is used; search is not restored");

  await act(async () => byLabel(renderer.root, "Assignee").props.onChange({ target: { value: "unassigned" } }));
  await act(async () => byLabel(renderer.root, "Search Windshift items").props.onChange({ target: { value: "secret" } }));
  await act(async () => renderer.unmount());
  await settle();
  const [scope, scopeId, key, value] = sets.at(-1);
  assert.deepEqual([scope, scopeId, key], ["workspace", "ws-a", "browse.view"]);
  assert.deepEqual(value, { v: 1, view: { ...DEFAULT_VIEW, assignee: "unassigned", sort: "created" } });
});

test("a broken stored view falls back to the defaults", async () => {
  assert.deepEqual(bundle.normalizeView({ v: 1, view: { scope: 5, assignee: "boss", types: "Bug", sort: "title", order: "up" } }), DEFAULT_VIEW);
  assert.deepEqual(bundle.normalizeView(null), DEFAULT_VIEW);
  assert.deepEqual(bundle.normalizeView({ v: 1, view: { scope: "8", assignee: "user:5", types: ["Bug", 3] } }).types, ["Bug"]);
  assert.equal(bundle.normalizeView({ v: 1, view: { include_completed: true } }).include_completed, true);
  assert.equal(bundle.normalizeView({ v: 1, view: { include_completed: "yes" } }).include_completed, false, "only true shows completed items");
  assert.equal(bundle.normalizeView({ v: 1, view: { sort: "due" } }).include_completed, false, "a view stored before the toggle hides completed items");
  const storage = { get: async () => { throw new Error("offline"); }, set: async () => { throw new Error("offline"); } };
  const { host, calls } = browseHost({}, { storage });
  await render(React.createElement(bundle.makeBrowsePage(host)));
  assert.deepEqual(listCalls(calls)[0].body.view, DEFAULT_VIEW);
});

test("the task panel has a compact toolbar: search, assignee and sort", async () => {
  const { host, calls } = browseHost({ "task.get": () => ({ link: null, workspace_id: "ws-a" }) });
  const root = (await render(React.createElement(bundle.makeTaskPanel(host), { taskId: "task-1", panelId: "p" }))).root;
  assert.ok(byLabel(root, "Search Windshift items"));
  assert.ok(byLabel(root, "Assignee"));
  assert.ok(byLabel(root, "Sort by"));
  assert.throws(() => byLabel(root, "Windshift workspace"), "no workspace picker in the panel");
  assert.throws(() => byLabel(root, "Type: Bug"), "no type filter in the panel");
  assert.equal(listCalls(calls).at(-1).body.view.scope, "configured");
  assert.ok(textOf(root.find((n) => n.type === "li")).includes("Ada Lovelace"), "the panel uses the rich rows");
});

// ---------- "+ Task" presets ----------

test("templates fill key, title, url and description and keep unknown placeholders", () => {
  const values = { key: "WEB-12", title: "Fix login", url: "https://w/42", description: "Broken." };
  assert.equal(
    bundle.interpolateTemplate("{{key}} {{ title }} {{url}}\n{{description}} {{assignee}}", values),
    "WEB-12 Fix login https://w/42\nBroken. {{assignee}}",
  );
  assert.equal(bundle.interpolateTemplate("{{description}}", { ...values, description: "  " }), "(no description)");
  assert.equal(bundle.interpolateTemplate("$& {{title}}", { ...values, title: "a $1 b" }), "$& a $1 b", "replacement patterns stay literal");
});

test("default presets: Implement, Investigate, Fix bug and Plan, each using the item", () => {
  const presets = bundle.DEFAULT_PRESETS;
  assert.deepEqual(presets.map((p) => p.label), ["Implement", "Investigate", "Fix bug", "Plan"]);
  for (const p of presets) {
    assert.ok(p.id && p.hint && bundle.PRESET_ICONS.includes(p.icon), p.id);
    assert.match(p.prompt_template, /\{\{key\}\}/);
    assert.match(p.prompt_template, /\{\{description\}\}/);
  }
});

test("stored presets are validated and fall back to the defaults", () => {
  assert.deepEqual(bundle.normalizePresets(null), bundle.DEFAULT_PRESETS);
  assert.deepEqual(bundle.normalizePresets({ v: 2, presets: [] }), bundle.DEFAULT_PRESETS, "unknown version");
  assert.deepEqual(bundle.normalizePresets({ v: 1, presets: [{ id: "x", label: " ", prompt_template: "t" }] }), bundle.DEFAULT_PRESETS, "nothing valid left");
  const presets = bundle.normalizePresets({ v: 1, presets: [
    { id: "a", label: " Review ", hint: 3, icon: "nope", prompt_template: " Review {{key}} " },
    { id: "a", label: "Dup", prompt_template: "x" },
    { label: "No id", prompt_template: "y" },
    "junk",
  ] });
  assert.equal(presets.length, 3, "junk is dropped");
  assert.deepEqual(presets[0], { id: "a", label: "Review", hint: "", icon: "sparkle", prompt_template: "Review {{key}}" });
  assert.deepEqual(presets.slice(1).map((p) => p.label), ["Dup", "No id"]);
  const ids = presets.map((p) => p.id);
  assert.equal(new Set(ids).size, 3, "a missing or duplicate id gets a fresh one");
});

test("dialog values: title, prompt, link and the remembered repositories that still exist", () => {
  const preset = { id: "p", label: "Implement", hint: "", icon: "code", prompt_template: "Implement {{key}}: {{title}}\n\n{{description}}" };
  const context = { workspaceId: "ws-a", workflowId: "wf", defaultStepId: "s1", steps: [], repositories: [{ id: "r1" }, { id: "r2" }] };
  const values = bundle.buildDialogValues(DRAFT, preset, [{ repository_id: "gone", base_branch: "main" }, { repository_id: "r2", base_branch: "dev" }], context);
  assert.equal(values.title, "WEB-12: Fix login");
  assert.equal(values.description, "Implement WEB-12: Fix login\n\nUsers cannot log in.\n\nWindshift: [WEB-12](https://w/42)");
  assert.deepEqual(values.repositories, [{ repository_id: "r2", base_branch: "dev" }]);
  assert.equal(values.repositoryId, "r2", "older hosts read the single repository");
  assert.equal(values.branch, "dev");

  const none = bundle.buildDialogValues(DRAFT, preset, [], context);
  assert.equal(none.repositories, undefined, "nothing preselected");
  assert.equal(none.repositoryId, undefined);
  assert.equal(none.branch, undefined);
});

test("a shortened title is kept whole in the prompt unless the template already has it", () => {
  const long = { ...DRAFT, title: "A very long title", task_title: "WEB-12: A very…", title_shortened: true };
  const context = { repositories: [] };
  const without = bundle.buildDialogValues(long, { prompt_template: "Do {{key}}" }, [], context);
  assert.equal(without.description, "A very long title\n\nDo WEB-12\n\nWindshift: [WEB-12](https://w/42)");
  const withTitle = bundle.buildDialogValues(long, { prompt_template: "Do {{title}}" }, [], context);
  assert.equal(withTitle.description, "Do A very long title\n\nWindshift: [WEB-12](https://w/42)");
});

test("repository URLs normalise across https, ssh, scp, .git, ports, credentials and case", () => {
  const n = bundle.normalizeRepoURL;
  assert.equal(n("https://github.com/Acme/Web"), "github.com/acme/web");
  assert.equal(n("https://github.com/acme/web.git/"), "github.com/acme/web");
  assert.equal(n("http://user:pw@GitHub.com:443/acme/web"), "github.com/acme/web");
  assert.equal(n("ssh://git@github.com:22/acme/web.git"), "github.com/acme/web");
  assert.equal(n("git@github.com:acme/web.git"), "github.com/acme/web");
  assert.equal(n("git@gitlab.example.com:group/sub/web.git"), "gitlab.example.com/group/sub/web", "GitLab subgroups keep their path");
  assert.equal(n(" https://gitlab.example.com/group/sub/web "), "gitlab.example.com/group/sub/web");
  for (const bad of ["", null, undefined, "web", "/home/me/web", "file:///home/me/web", "https://github.com", "javascript:alert(1)"]) {
    assert.equal(n(bad), "", String(bad));
  }
});

const WEB = { id: "r-web", provider: "github", provider_owner: "acme", provider_name: "web", source_type: "local" };
const API = { id: "r-api", provider: "gitlab", remote_url: "git@gitlab.example.com:acme/api.git" };
const link = (type, id, extra = {}) => ({
  link_type: type, external_id: id, repository_name: "acme/web", repository_url: "https://github.com/acme/web",
  provider_type: "github", updated_at: "2026-12-01T10:00:00Z", ...extra,
});
const apiLink = (type, id, extra = {}) =>
  link(type, id, { repository_name: "acme/api", repository_url: "https://gitlab.example.com/acme/api", provider_type: "gitlab", ...extra });

test("SCM prefill matches workspace repositories by provider fields or remote URL", () => {
  const p = bundle.scmPrefill([link("branch", "feature/WEB-12"), apiLink("branch", "WEB-12-api", { updated_at: "2026-12-01T11:00:00Z" })], [WEB, API, { id: "r-other", remote_url: "https://github.com/acme/other" }]);
  assert.deepEqual(p.rows, [
    { repository_id: "r-api", base_branch: "WEB-12-api" },
    { repository_id: "r-web", base_branch: "feature/WEB-12" },
  ], "several repositories, most recently active first");
  assert.equal(p.checkoutBranch, "WEB-12-api");
  assert.equal(p.remoteUrl, undefined);

  const hosted = { id: "r-hosted", provider: "github", provider_owner: "acme", provider_name: "web", source_type: "remote" };
  assert.deepEqual(bundle.scmPrefill([link("branch", "b")], [WEB, hosted]).rows, [{ repository_id: "r-hosted", base_branch: "b" }], "a non-local repository wins, as in Kandev's launcher");
  const ghe = { id: "r-ghe", provider: "github", provider_host: "https://ghe.example.com", provider_owner: "acme", provider_name: "web" };
  assert.deepEqual(bundle.scmPrefill([link("branch", "b")], [ghe]).rows, [], "same owner and name on another host does not match");
  assert.deepEqual(bundle.scmPrefill([link("branch", "b", { repository_url: "https://ghe.example.com/acme/web" })], [ghe]).rows, [{ repository_id: "r-ghe", base_branch: "b" }]);
});

test("SCM prefill picks the branch with the open-PR-aware rule", () => {
  const repos = [WEB];
  const branch = (links) => bundle.scmPrefill(links, repos).rows[0].base_branch;
  assert.equal(branch([link("branch", "old", { updated_at: "2026-11-01T00:00:00Z" }), link("branch", "new")]), "new", "no pull requests: newest linked branch");
  assert.equal(branch([link("branch", "b"), link("pull_request", "17", { state: "merged" }), link("pull_request", "18", { state: "open" })]), "b", "an open pull request keeps the branch");
  assert.equal(branch([link("branch", "b"), link("pull_request", "17", { state: "merged" }), link("pull_request", "16", { state: "closed" })]), "", "only finished pull requests: no branch");
  assert.equal(branch([link("pull_request", "17", { state: "open" }), link("commit", "abc")]), "", "pull requests never supply a branch");
  const p = bundle.scmPrefill([link("pull_request", "17", { state: "merged" })], repos);
  assert.deepEqual(p.rows, [{ repository_id: "r-web", base_branch: "" }], "the repository is still preselected");
  assert.equal(p.checkoutBranch, undefined);
});

test("SCM prefill falls back to one remote URL when no workspace repository matches", () => {
  const p = bundle.scmPrefill([link("branch", "feature/WEB-12", { updated_at: "2026-11-30T00:00:00Z" }), apiLink("branch", "api-branch")], []);
  assert.deepEqual(p.rows, []);
  assert.equal(p.remoteUrl, "https://gitlab.example.com/acme/api", "the most recently active repository");
  assert.equal(p.checkoutBranch, "api-branch");
  const none = bundle.scmPrefill([], [WEB]);
  assert.deepEqual(none, { rows: [], checkoutBranch: undefined, remoteUrl: undefined });
  assert.deepEqual(bundle.scmPrefill(undefined, undefined), none);
  assert.deepEqual(bundle.scmPrefill([link("branch", "b", { repository_url: "" , repository_name: "" })], []), none, "links without a repository are ignored");
});

test("dialog values: SCM links come before remembered repositories", () => {
  const preset = { prompt_template: "Do {{key}}" };
  const context = { repositories: [WEB, API, { id: "r3" }] };
  const remembered = [{ repository_id: "r3", base_branch: "main" }, { repository_id: "r-api", base_branch: "develop" }];
  const draft = { ...DRAFT, scm_links: [link("branch", "feature/WEB-12"), apiLink("commit", "abc1234", { updated_at: "2026-11-01T00:00:00Z" })] };
  const values = bundle.buildDialogValues(draft, preset, remembered, context);
  assert.deepEqual(values.repositories, [
    { repository_id: "r-web", base_branch: "feature/WEB-12" },
    { repository_id: "r-api", base_branch: "develop" },
  ], "a matched repository without a linked branch keeps its remembered branch");
  assert.equal(values.repositoryId, "r-web");
  assert.equal(values.branch, "feature/WEB-12");
  assert.equal(values.checkoutBranch, "feature/WEB-12");
  assert.equal(values.remoteUrl, undefined);

  const unmatched = bundle.buildDialogValues({ ...DRAFT, scm_links: [link("branch", "b")] }, preset, remembered, { repositories: [{ id: "r3" }] });
  assert.equal(unmatched.remoteUrl, "https://github.com/acme/web");
  assert.equal(unmatched.checkoutBranch, "b");
  assert.equal(unmatched.repositories, undefined, "remote mode replaces workspace rows");

  const noLinks = bundle.buildDialogValues({ ...DRAFT, scm_links: [] }, preset, remembered, context);
  assert.deepEqual(noLinks.repositories, remembered, "no links: remembered choices");
  assert.equal(noLinks.checkoutBranch, undefined);
});

test("dialog description lists the item's development links", () => {
  const links = [
    link("commit", "abc1234def5678", { title: "Fix the login\n\nLonger body", external_url: "https://github.com/acme/web/commit/abc1234def5678", updated_at: "2026-12-01T12:00:00Z" }),
    link("branch", "feature/WEB-12"),
    link("pull_request", "16", { state: "closed", title: "First try", external_url: "https://github.com/acme/web/pull/16" }),
    link("pull_request", "17", { state: "open", title: "Fix login", external_url: "https://github.com/acme/web/pull/17", updated_at: "2026-11-01T00:00:00Z" }),
  ];
  const values = bundle.buildDialogValues({ ...DRAFT, scm_links: links }, { prompt_template: "Do {{key}}" }, [], { repositories: [] });
  assert.equal(values.description, [
    "Do WEB-12",
    "Development:\n" +
      "- Pull request acme/web#17 (open): Fix login: https://github.com/acme/web/pull/17\n" +
      "- Pull request acme/web#16 (closed): First try: https://github.com/acme/web/pull/16\n" +
      "- Branch feature/WEB-12 (acme/web)\n" +
      "- Commit abc1234 (acme/web): Fix the login: https://github.com/acme/web/commit/abc1234def5678",
    "Windshift: [WEB-12](https://w/42)",
  ].join("\n\n"));

  const placed = bundle.buildDialogValues({ ...DRAFT, scm_links: [link("branch", "b")] }, { prompt_template: "Links:\n{{development}}\n\nDo {{key}}" }, [], { repositories: [] });
  assert.equal(placed.description, "Links:\nDevelopment:\n- Branch b (acme/web)\n\nDo WEB-12\n\nWindshift: [WEB-12](https://w/42)", "{{development}} places the section");
  const empty = bundle.buildDialogValues({ ...DRAFT, scm_links: [] }, { prompt_template: "A{{development}}B" }, [], { repositories: [] });
  assert.equal(empty.description, "AB\n\nWindshift: [WEB-12](https://w/42)");

  const many = Array.from({ length: 14 }, (_, i) => link("commit", `sha${i}xxxxxx`, { title: `c${i}`, external_url: "" }));
  const capped = bundle.buildDialogValues({ ...DRAFT, scm_links: many }, { prompt_template: "x" }, [], { repositories: [] });
  const lines = capped.description.split("\n").filter((l) => l.startsWith("- "));
  assert.equal(lines.length, 11);
  assert.equal(lines[10], "- … and 4 more");

  const inherited = bundle.buildDialogValues(
    { ...DRAFT, scm_links: [link("toString", "x"), link("constructor", "y"), link("pull_request", "2", { state: "constructor" }), link("pull_request", "1", { state: "open" })] },
    { prompt_template: "x" }, [], { repositories: [] },
  );
  assert.equal(
    inherited.description.split("\n").filter((l) => l.startsWith("- ")).join("\n"),
    "- Pull request acme/web#1 (open)\n- Pull request acme/web#2 (constructor)",
    "Object.prototype keys are neither link types nor pull request states",
  );
});

test("the last repositories are remembered per Windshift workspace and item type", () => {
  const task = { id: "t1", repositories: [{ repository_id: "r1", base_branch: "main", checkout_branch: "x" }, { repository_id: "r2" }] };
  let record = bundle.rememberLaunch(null, 7, "Bug", task);
  const rows = [{ repository_id: "r1", base_branch: "main" }, { repository_id: "r2", base_branch: "" }];
  assert.deepEqual(record, { v: 1, windshift_workspace_id: 7, default: rows, by_type: { Bug: rows } });
  assert.deepEqual(bundle.rememberedRepositories(record, 7, "Bug"), rows);
  assert.deepEqual(bundle.rememberedRepositories(record, 7, "Story"), rows, "other types use the last choice");

  record = bundle.rememberLaunch(record, 7, "Story", { repositories: [{ repository_id: "r3", base_branch: "dev" }] });
  assert.deepEqual(bundle.rememberedRepositories(record, 7, "Bug"), rows, "Bug keeps its own");
  assert.deepEqual(bundle.rememberedRepositories(record, 7, "Task"), [{ repository_id: "r3", base_branch: "dev" }]);
  assert.deepEqual(bundle.rememberedRepositories(record, 8, "Bug"), [], "another Windshift workspace starts clean");
  assert.deepEqual(bundle.rememberedRepositories({ v: 9 }, 7, "Bug"), []);
  assert.deepEqual(bundle.rememberLaunch(record, 8, "Bug", { repositories: [] }), { v: 1, windshift_workspace_id: 8, default: [], by_type: { Bug: [] } }, "switching workspaces drops the old record");
});

function memoryStorage(initial = {}) {
  const data = new Map(Object.entries(initial));
  const sets = [];
  return {
    sets,
    data,
    get: async (scope, scopeId, key) => {
      const k = `${scope}/${scopeId}/${key}`;
      return data.has(k) ? { key, value: data.get(k), updatedAt: "x" } : undefined;
    },
    set: async (scope, scopeId, key, value) => {
      sets.push([scope, scopeId, key, value]);
      data.set(`${scope}/${scopeId}/${key}`, value);
      return { updatedAt: "y" };
    },
  };
}

async function pickPreset(root, presetId) {
  const row = root.find((n) => n.type === "li");
  const item = row.find((n) => n.type === "button" && n.props["data-preset-id"] === presetId);
  await act(async () => item.props.onClick());
  await settle();
}

const dialogOf = (host, root) => root.findAllByType(host.ui.TaskCreateDialog)[0];

test("picking a preset opens Kandev's create-task dialog, prefilled", async () => {
  const storage = memoryStorage({
    "workspace/ws-a/launch.last": { v: 1, windshift_workspace_id: 7, default: [{ repository_id: "repo-2", base_branch: "dev" }], by_type: {} },
  });
  const { host, calls } = browseHost({}, { storage });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const menu = root.find((n) => n.props["data-menu"] === "Task");
  assert.deepEqual(menu.findAll((n) => n.type === "button").map(textOf), ["Implement", "Investigate", "Fix bug", "Plan"]);
  assert.equal(dialogOf(host, root), undefined, "no dialog before a pick");

  await pickPreset(root, "fix-bug");
  assert.deepEqual(calls.find((c) => c.key === "items.draft"), { key: "items.draft", workspaceId: "ws-a", body: { item_id: 42 } });
  const dialog = dialogOf(host, root);
  assert.ok(dialog, "the native dialog is open");
  const props = dialog.props;
  assert.equal(props.open, true);
  assert.equal(props.mode, "create");
  assert.equal(props.workspaceId, "ws-a");
  assert.equal(props.workflowId, "wf-1");
  assert.equal(props.defaultStepId, "step-1");
  assert.deepEqual(props.steps, TASK_CONTEXT.steps);
  assert.equal(props.initialValues.title, "WEB-12: Fix login");
  assert.match(props.initialValues.description, /^Fix the bug in Windshift item WEB-12: Fix login\n\nUsers cannot log in\./);
  assert.match(props.initialValues.description, /Windshift: \[WEB-12\]\(https:\/\/w\/42\)$/);
  assert.deepEqual(props.initialValues.repositories, [{ repository_id: "repo-2", base_branch: "dev" }]);
  assert.ok(!calls.some((c) => c.key === "task.link"), "nothing is linked until the user confirms");
});

test("confirming the dialog links the task, remembers the repositories and opens the task", async () => {
  const storage = memoryStorage();
  const { host, calls, toasts, navigations } = browseHost({}, { storage });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  assert.equal(dialogOf(host, root).props.initialValues.repositories, undefined, "nothing remembered yet");

  const task = { id: "task-9", repositories: [{ repository_id: "repo-1", base_branch: "main" }] };
  await act(async () => dialogOf(host, root).props.onSuccess(task, "create", { autoFocus: true }));
  await settle();
  assert.deepEqual(calls.find((c) => c.key === "task.link"), { key: "task.link", taskId: "task-9", body: { item_id: 42 } });
  assert.deepEqual(storage.sets.find((s) => s[2] === "launch.last"), [
    "workspace", "ws-a", "launch.last",
    { v: 1, windshift_workspace_id: 7, default: [{ repository_id: "repo-1", base_branch: "main" }], by_type: { Bug: [{ repository_id: "repo-1", base_branch: "main" }] } },
  ]);
  assert.deepEqual(toasts.at(-1), ["success", "Created a task for WEB-12"]);
  assert.deepEqual(navigations, ["/t/task-9"]);
  assert.equal(dialogOf(host, root), undefined, "the dialog closes");

  // The next launch preselects what was used.
  await pickPreset(root, "plan");
  assert.deepEqual(dialogOf(host, root).props.initialValues.repositories, [{ repository_id: "repo-1", base_branch: "main" }]);
});

test("the dialog preselects the item's linked repository and branch over remembered ones", async () => {
  const storage = memoryStorage({
    "workspace/ws-a/launch.last": { v: 1, windshift_workspace_id: 7, default: [{ repository_id: "repo-2", base_branch: "dev" }], by_type: {} },
  });
  const taskContext = { ...TASK_CONTEXT, repositories: [{ id: "repo-1", name: "web", remote_url: "git@github.com:acme/web.git" }, { id: "repo-2", name: "api" }] };
  const draft = { ...DRAFT, scm_links: [
    { link_type: "branch", external_id: "feature/WEB-12", repository_name: "acme/web", repository_url: "https://github.com/acme/web", updated_at: "2026-12-01T10:00:00Z" },
    { link_type: "pull_request", external_id: "17", state: "open", title: "Fix login", external_url: "https://github.com/acme/web/pull/17",
      repository_name: "acme/web", repository_url: "https://github.com/acme/web", updated_at: "2026-12-01T09:00:00Z" },
  ] };
  const { host } = browseHost({ "items.draft": draft }, { storage, taskContext });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  const values = dialogOf(host, root).props.initialValues;
  assert.deepEqual(values.repositories, [{ repository_id: "repo-1", base_branch: "feature/WEB-12" }]);
  assert.equal(values.checkoutBranch, "feature/WEB-12");
  assert.match(values.description, /Development:\n- Pull request acme\/web#17 \(open\): Fix login: https:\/\/github.com\/acme\/web\/pull\/17\n- Branch feature\/WEB-12 \(acme\/web\)\n\nWindshift:/);
});

test("the dialog can stay put, and a failed link still reports the created task", async () => {
  const { host, toasts, navigations } = browseHost({ "task.link": () => { throw new Error("Windshift is down"); } }, { storage: memoryStorage() });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  await act(async () => dialogOf(host, root).props.onSuccess({ id: "task-9", repositories: [] }, "create", { autoFocus: false }));
  await settle();
  assert.deepEqual(toasts.at(-1), ["error", "Created the task, but linking it to WEB-12 failed: Windshift is down"]);
  assert.deepEqual(navigations, [], "autoFocus false keeps the user on the list");
});

test("cancelling the dialog creates and links nothing", async () => {
  const { host, calls } = browseHost({}, { storage: memoryStorage() });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  await act(async () => dialogOf(host, root).props.onOpenChange(false));
  assert.equal(dialogOf(host, root), undefined);
  assert.ok(!calls.some((c) => c.key === "task.link"));
});

test("without a loaded workflow the dialog does not open", async () => {
  const { host, calls, toasts } = browseHost({}, { storage: memoryStorage(), taskContext: null });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  assert.equal(dialogOf(host, root), undefined);
  assert.ok(!calls.some((c) => c.key === "items.draft"));
  assert.equal(toasts.at(-1)[0], "error");
  assert.match(toasts.at(-1)[1], /workflow/i);
});

test("a failed item read shows the error and opens no dialog", async () => {
  const { host, toasts } = browseHost({ "items.draft": () => { throw new Error("that item is not in the configured Windshift workspace"); } }, { storage: memoryStorage() });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  assert.equal(dialogOf(host, root), undefined);
  assert.deepEqual(toasts.at(-1), ["error", "that item is not in the configured Windshift workspace"]);
});

test("the menu offers the user's own presets", async () => {
  const storage = memoryStorage({
    "instance/user/task.presets": { v: 1, presets: [{ id: "review", label: "Review", hint: "Read it", icon: "eye", prompt_template: "Review {{key}}" }] },
  });
  const { host } = browseHost({}, { storage });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const menu = root.find((n) => n.props["data-menu"] === "Task");
  assert.deepEqual(menu.findAll((n) => n.type === "button").map(textOf), ["Review"]);
  await pickPreset(root, "review");
  assert.match(dialogOf(host, root).props.initialValues.description, /^Review WEB-12\n\n/);
});

// ---------- Settings: Task presets ----------

async function renderPresetSettings(storage) {
  const env = fakeHost({
    "settings.get": savedSettings,
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
  }, { storage });
  const renderer = await render(React.createElement(bundle.makeSettingsPage(env.host), { workspaceId: "ws-a" }));
  return { ...env, root: renderer.root };
}

const field = (root, label) => byLabel(root, label);
const savedPresets = (storage) => storage.sets.filter((s) => s[2] === "task.presets").map((s) => s[3]);

test("the settings page edits, reorders, adds and saves the user's presets", async () => {
  const storage = memoryStorage();
  const { root, toasts } = await renderPresetSettings(storage);
  assert.ok(textOf(root).includes("Task presets"));
  assert.equal(field(root, "Preset 1 name").props.value, "Implement");
  assert.equal(field(root, "Preset 4 name").props.value, "Plan");

  await act(async () => field(root, "Preset 1 name").props.onChange({ target: { value: "Build" } }));
  await act(async () => field(root, "Preset 1 icon").props.onChange({ target: { value: "tool" } }));
  await act(async () => byLabel(root, "Move Plan up").props.onClick());
  await act(async () => byLabel(root, "Remove Investigate").props.onClick());
  await act(async () => button(root, "Add preset").props.onClick());
  await act(async () => field(root, "Preset 4 name").props.onChange({ target: { value: "Review" } }));
  await act(async () => field(root, "Preset 4 prompt").props.onChange({ target: { value: "Review {{key}}" } }));
  assert.equal(savedPresets(storage).length, 0, "nothing is saved before Save presets");

  await act(async () => button(root, "Save presets").props.onClick());
  await settle();
  const [scope, scopeId] = storage.sets.at(-1);
  assert.deepEqual([scope, scopeId], ["instance", "user"], "per user, for every workspace");
  const record = savedPresets(storage).at(-1);
  assert.equal(record.v, 1);
  assert.deepEqual(record.presets.map((p) => p.label), ["Build", "Plan", "Fix bug", "Review"]);
  assert.equal(record.presets[0].icon, "tool");
  assert.equal(record.presets[3].prompt_template, "Review {{key}}");
  assert.deepEqual(toasts.at(-1), ["success", "Task presets saved"]);
});

test("presets need a name and a prompt, and reset restores the defaults on save", async () => {
  const storage = memoryStorage({
    "instance/user/task.presets": { v: 1, presets: [{ id: "review", label: "Review", hint: "", icon: "eye", prompt_template: "Review {{key}}" }] },
  });
  const { root } = await renderPresetSettings(storage);
  assert.equal(field(root, "Preset 1 name").props.value, "Review", "the stored presets load");

  await act(async () => field(root, "Preset 1 prompt").props.onChange({ target: { value: "  " } }));
  await act(async () => button(root, "Save presets").props.onClick());
  await settle();
  assert.equal(savedPresets(storage).length, 0);
  assert.ok(textOf(root).includes("Each preset needs a name and a prompt."));

  await act(async () => button(root, "Reset to defaults").props.onClick());
  assert.equal(field(root, "Preset 1 name").props.value, "Implement");
  await act(async () => button(root, "Save presets").props.onClick());
  await settle();
  assert.deepEqual(savedPresets(storage).at(-1), { v: 1, presets: bundle.DEFAULT_PRESETS });
  assert.equal(byLabel(root, "Move Implement up").props.disabled, true, "the first preset cannot move up");
  assert.equal(byLabel(root, "Move Plan down").props.disabled, true, "the last preset cannot move down");
});

test("a preset save that only reaches this browser says so", async () => {
  const storage = { get: async () => undefined, set: async () => { throw new Error("offline"); } };
  const { root, toasts } = await renderPresetSettings(storage);
  await act(async () => button(root, "Save presets").props.onClick());
  await settle();
  assert.equal(toasts.at(-1)[0], "error");
  assert.match(toasts.at(-1)[1], /this browser session/);
});

test("switching workspaces while an item draft loads opens no dialog", async () => {
  let release;
  const { host } = browseHost({ "items.draft": () => new Promise((r) => { release = () => r(DRAFT); }) }, { storage: memoryStorage() });
  let active = "ws-a";
  const listeners = [];
  host.context.getActiveWorkspaceId = () => active;
  host.context.subscribeActiveWorkspace = (fn) => { listeners.push(fn); return () => {}; };
  host.context.getTaskCreationContext = (id) => ({ ...TASK_CONTEXT, workspaceId: id, workflowId: `wf-${id}` });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  const item = root.find((n) => n.type === "li").find((n) => n.type === "button" && n.props["data-preset-id"] === "implement");
  act(() => { item.props.onClick(); });
  await settle();
  active = "ws-b";
  await act(async () => listeners.forEach((fn) => fn("ws-b")));
  await settle();
  await act(async () => release());
  await settle();
  assert.equal(dialogOf(host, root), undefined, "ws-a's draft must not open a dialog in ws-b with ws-a's workflow");
});

test("switching workspaces closes an open create-task dialog", async () => {
  const { host } = browseHost({}, { storage: memoryStorage() });
  let active = "ws-a";
  const listeners = [];
  host.context.getActiveWorkspaceId = () => active;
  host.context.subscribeActiveWorkspace = (fn) => { listeners.push(fn); return () => {}; };
  host.context.getTaskCreationContext = (id) => ({ ...TASK_CONTEXT, workspaceId: id });
  const root = (await render(React.createElement(bundle.makeBrowsePage(host)))).root;
  await pickPreset(root, "implement");
  assert.ok(dialogOf(host, root));
  active = "ws-b";
  await act(async () => listeners.forEach((fn) => fn("ws-b")));
  await settle();
  assert.equal(dialogOf(host, root), undefined);
});

test("the preset editor waits for the stored presets, so early edits are not lost", async () => {
  let release;
  const storage = memoryStorage();
  const get = storage.get;
  storage.get = (...a) => (a[2] === "task.presets"
    ? new Promise((r) => { release = () => r({ key: "task.presets", value: { v: 1, presets: [{ id: "x", label: "Stored", hint: "", icon: "eye", prompt_template: "p" }] }, updatedAt: "x" }); })
    : get(...a));
  const { root } = await renderPresetSettings(storage);
  assert.equal(root.findAll((n) => n.props && n.props["aria-label"] === "Preset 1 name" && typeof n.type === "string").length, 0, "no editor before the presets load");
  await act(async () => release());
  await settle();
  assert.equal(field(root, "Preset 1 name").props.value, "Stored");
});

function timeSourceSelect(root) {
  return root.find((n) => n.type === "select" && n.props.id === "windshift-time-source");
}

test("agent turns can be chosen and shows why it is unavailable", async () => {
  const unavailable = { ...savedSettings, turns: { available: false, reason: "Allow the Windshift plugin to read session turn timing (host.v2.read:session_turns)." } };
  const { host, calls } = fakeHost({
    "settings.get": unavailable,
    "windshift.statuses": { statuses: [] },
    "windshift.time_projects": { time_projects: [] },
    "settings.save": (input) => ({ ...unavailable, settings: input.body.settings }),
  });
  const Settings = bundle.makeSettingsPage(host);
  const root = (await render(React.createElement(Settings, { workspaceId: "ws-a" }))).root;

  const turnsOption = timeSourceSelect(root).findAll((n) => n.type === "option" && n.props.value === "turns")[0];
  assert.equal(turnsOption.props.disabled, undefined, "agent turns is selectable");
  assert.ok(!textOf(root).includes("host.v2.read:session_turns"), "no warning while sessions is chosen");

  await act(async () => timeSourceSelect(root).props.onChange({ target: { value: "turns" } }));
  assert.ok(textOf(root).includes("host.v2.read:session_turns"), "the reason is shown");
  assert.ok(textOf(root).includes("Sessions are used until then"));

  await act(async () => root.find((n) => n.type === "button" && textOf(n) === "Save").props.onClick());
  await settle();
  assert.equal(calls.find((c) => c.key === "settings.save").body.settings.time_source, "turns");
});

test("a new workspace starts on the time source the backend suggests", async () => {
  const { host } = fakeHost({
    "settings.get": { configured: false, enabled: true, token_set: false, settings: { ...savedSettings.settings, time_source: "turns" }, turns: { available: true } },
  });
  const Settings = bundle.makeSettingsPage(host);
  const root = (await render(React.createElement(Settings, { workspaceId: "ws-a" }))).root;
  assert.equal(timeSourceSelect(root).props.value, "turns");
  assert.equal(root.find((n) => n.type === "input" && n.props.id === "windshift-url").props.value, "", "the rest stays blank");
});

test("the task panel warns when booking falls back to sessions", async () => {
  const link = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
  const { host, toasts } = fakeHost({
    "task.get": { link, time_source: "turns", turns: { available: false, reason: "Agent turns need Kandev 0.106.0 or later." } },
    "task.book": { minutes: 30, entries: [], source: "sessions", warning: "Booked session time instead of agent turns. Agent turns need Kandev 0.106.0 or later." },
  });
  const Panel = bundle.makeTaskPanel(host);
  const root = (await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }))).root;
  assert.ok(textOf(root).includes("Agent turns need Kandev 0.106.0 or later."));

  await act(async () => button(root, "Book agent time").props.onClick());
  await settle();
  assert.deepEqual(toasts.map((t) => t[0]), ["success", "error"]);
  assert.ok(toasts[1][1].includes("Booked session time instead of agent turns"));
});

test("the task panel explains why Kandev cannot use the linked item", async () => {
  const base = { item_id: 42, item_key: "WEB-12", item_title: "Fix login", item_url: "https://w/42" };
  const cases = [
    { host_link: { status: "conflict", item_id: 42, reason: "Kandev already has a source issue for this task." }, shown: "Kandev already has a source issue" },
    { host_link: { status: "needs_permission", item_id: 42, reason: "Allow host.v2.write:source_issues." }, shown: "host.v2.write:source_issues" },
    { host_link: { status: "linked", item_id: 42, reason: "Allow host.v2.read:source_issues." }, shown: "host.v2.read:source_issues" },
    { host_link: { status: "linked", item_id: 42 }, shown: null },
    { host_link: { status: "unavailable", item_id: 42, reason: "Needs Kandev 0.106.0 or later." }, shown: null },
    { host_link: { status: "error", item_id: 42, reason: "linking in Kandev failed: down" }, shown: null },
    { host_link: undefined, shown: null },
  ];
  for (const c of cases) {
    const { host } = fakeHost({ "task.get": { link: { ...base, host_link: c.host_link } } });
    const Panel = bundle.makeTaskPanel(host);
    const root = (await render(React.createElement(Panel, { taskId: "task-1", panelId: "p" }))).root;
    const text = textOf(root);
    assert.ok(text.includes("Fix login"), "the linked view renders");
    if (c.shown) {
      assert.ok(text.includes(c.shown), `${c.host_link.status}: the reason is shown`);
    } else {
      assert.ok(!text.includes(c.host_link?.reason ?? "\u0000"), `${c.host_link?.status}: nothing is shown`);
    }
  }
});

test("settings explain which grants Kandev source issues still need", async () => {
  const reason = "Allow the Windshift plugin to link tasks (host.v2.write:source_issues) and read them (host.v2.read:source_issues).";
  for (const [sourceIssues, shown] of [
    [{ available: false, reason }, true],
    [{ available: true }, false],
    [undefined, false],
  ]) {
    const { host } = fakeHost({
      "settings.get": { ...savedSettings, source_issues: sourceIssues },
      "windshift.statuses": { statuses: [] },
      "windshift.time_projects": { time_projects: [] },
    });
    const Settings = bundle.makeSettingsPage(host);
    const root = (await render(React.createElement(Settings, { workspaceId: "ws-a" }))).root;
    assert.equal(textOf(root).includes("host.v2.write:source_issues"), shown, JSON.stringify(sourceIssues));
  }
});

test("an unsaved card draft is dropped when the card unmounts", async () => {
  const { host, contributors } = fakeHost(enableRoutes(), { workspaceIds: ["ws-a"], saveBar: true });
  const { settings } = initialize(host);
  const r = await render(React.createElement(settings.action, { workspaceId: "ws-a", surface: "index" }));
  await flip(switchById(r.root, "windshift-enabled-index"), true);
  await act(async () => r.unmount());
  assert.equal(contributors.size, 0);
  const page = await render(React.createElement(settings.Component, { workspaceId: "ws-a" }));
  assert.equal(switchById(page.root, "windshift-enabled").props.checked, false, "page shows the saved value");
  assert.equal(onlyContributor(contributors).isDirty, false, "nothing to save");
});

test("a flip made while a save runs is kept as the next draft", async () => {
  let release;
  const { host, contributors } = fakeHost(
    enableRoutes({ "settings.enable": (input) => new Promise((res) => { release = () => res({ ...savedSettings, enabled: input.body.enabled }); }) }),
    { workspaceIds: ["ws-a"], saveBar: true },
  );
  const { root } = await renderDetailPage(host, "ws-a");
  await flip(switchById(root, "windshift-enabled-detail"), true);
  const c = onlyContributor(contributors);
  let p;
  await act(async () => { p = c.save(c.revision); });
  await flip(switchById(root, "windshift-enabled-detail"), false);
  await act(async () => { release(); await p; });
  await settle();
  assert.equal(switchById(root, "windshift-enabled-detail").props.checked, false, "the newer choice stays");
  assert.equal(onlyContributor(contributors).isDirty, true, "and is still unsaved");
});

test("a failed save after flipping back leaves nothing to save", async () => {
  let reject;
  const { host, contributors } = fakeHost(
    enableRoutes({ "settings.enable": () => new Promise((_, rej) => { reject = () => rej(new Error("forbidden")); }) }),
    { workspaceIds: ["ws-a"], saveBar: true },
  );
  const { root } = await renderDetailPage(host, "ws-a");
  await flip(switchById(root, "windshift-enabled-detail"), true);
  const c = onlyContributor(contributors);
  let p;
  await act(async () => { p = c.save(c.revision); });
  await flip(switchById(root, "windshift-enabled-detail"), false);
  await act(async () => { reject(); await assert.rejects(p, /forbidden/); });
  await settle();
  assert.equal(switchById(root, "windshift-enabled-detail").props.checked, false);
  assert.equal(onlyContributor(contributors).isDirty, false);
});
