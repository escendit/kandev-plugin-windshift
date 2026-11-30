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
    Switch({ checked, onCheckedChange, id, disabled }) {
      return React.createElement("input", {
        type: "checkbox", role: "switch", id, disabled, checked: !!checked,
        onChange: (e) => onCheckedChange(e.target.checked),
      });
    },
  };
}

function fakeHost(routes) {
  const calls = [];
  const toasts = [];
  const host = {
    pluginId: "kandev-plugin-windshift",
    React,
    jsx: React.createElement,
    ui: fakeUI(),
    toast: { success: (m) => toasts.push(["success", m]), error: (m) => toasts.push(["error", m]) },
    context: { getActiveWorkspaceId: () => "ws-a", subscribeActiveWorkspace: () => () => {} },
    navigate: () => {},
    api: {
      async invokeAction(key, input = {}) {
        calls.push({ key, ...input });
        const handler = routes[key];
        if (!handler) throw new Error(`unexpected action ${key}`);
        return typeof handler === "function" ? handler(input) : handler;
      },
    },
  };
  return { host, calls, toasts };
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

test("registers settings, task panel, and the browse page", () => {
  const registrations = {};
  const registry = {
    registerIntegrationSettings: (r) => (registrations.settings = r),
    registerTaskPanel: (r) => (registrations.panel = r),
    registerRoute: (path) => (registrations.route = path),
    registerNavItem: (item) => (registrations.nav = item),
  };
  assert.equal(registered.id, "kandev-plugin-windshift");
  registered.definition.initialize(registry, fakeHost({}).host);
  assert.equal(registrations.settings.id, "windshift");
  assert.equal(registrations.panel.id, "windshift");
  assert.equal(registrations.route, "/windshift");
  assert.equal(registrations.nav.section, "integrations");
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
  await act(async () => button(root, "Save").props.onClick());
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
