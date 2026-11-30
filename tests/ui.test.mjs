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
