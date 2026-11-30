// Windshift plugin UI: a hand-written, no-build ES module served verbatim
// from the package. It uses only the host's shared React (`host.React`,
// `host.jsx`) and curated components (`host.ui`); never bundle another React.
//
// Contributions:
//   - Integrations > Windshift: per-workspace on/off toggle, connection and
//     automation settings; the card and header show an "Enabled" badge.
//   - Task panel "Windshift": link the task to an item, close it, book time.
//   - Page /windshift: browse the workspace's Windshift items and import them.
// Every backend call goes through host.api.invokeAction, which Kandev
// authenticates and scopes to the workspace or task.

const PLUGIN_ID = "kandev-plugin-windshift";
const INTEGRATION_ID = "windshift";
const ENABLE_LABEL = "Enable Windshift for this workspace";
const INCREMENTS = [5, 10, 15, 30, 60];
const SELECT_CLASS =
  "border-input bg-transparent h-9 w-full rounded-md border px-3 text-sm disabled:opacity-50";

// ---------- Pure helpers (exported for tests) ----------

export function formatMinutes(total) {
  const minutes = Math.max(0, Math.round(Number(total) || 0));
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  if (h === 0) return `${m}m`;
  return m === 0 ? `${h}h` : `${h}h ${m}m`;
}

export function defaultDraft(timezone) {
  return {
    base_url: "",
    windshift_workspace_id: 0,
    windshift_workspace_name: "",
    auto_close: false,
    close_status_id: 0,
    comment_on_close: true,
    auto_book_time: false,
    time_source: "sessions",
    rounding_enabled: true,
    rounding_increment: 30,
    rounding_mode: "up",
    default_time_project_id: 0,
    timezone: timezone || "UTC",
  };
}

export function buildSettingsPayload(draft, token) {
  const toInt = (v) => Number.parseInt(v, 10) || 0;
  return {
    token: String(token || "").trim(),
    settings: {
      ...draft,
      base_url: String(draft.base_url || "").trim().replace(/\/+$/, ""),
      windshift_workspace_id: toInt(draft.windshift_workspace_id),
      close_status_id: toInt(draft.close_status_id),
      rounding_increment: toInt(draft.rounding_increment),
      default_time_project_id: toInt(draft.default_time_project_id),
      timezone: String(draft.timezone || "").trim(),
    },
  };
}

// safeColor returns a #rrggbb color, or "" for anything else. The backend
// already normalizes Windshift colors; this guards what reaches a style.
export function safeColor(value) {
  return typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value) ? value : "";
}

function browserTimezone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

function errorMessage(err) {
  return (err && err.message) || "Something went wrong.";
}

// ---------- Per-workspace enabled state ----------

// makeEnabledStore caches whether Windshift is turned on for each workspace.
// The backend holds the durable flag; every value that reaches the cache is
// also published to the host (sidebar "Enabled" badge and "hide disabled
// integrations"), which keeps it in memory only. A failed read counts as off
// until the next ensure retries it (e.g. the backend was still starting).
export function makeEnabledStore(host) {
  const values = new Map();
  const pending = new Map();
  const failed = new Set();
  // versions counts authoritative writes (set) per workspace, so a read that
  // started before one cannot overwrite it when it lands late.
  const versions = new Map();
  const listeners = new Set();

  function get(workspaceId) {
    return values.get(workspaceId);
  }

  function publish(workspaceId, value) {
    if (values.get(workspaceId) === value) return;
    values.set(workspaceId, value);
    host.setIntegrationEnabled?.(INTEGRATION_ID, workspaceId, value);
    listeners.forEach((fn) => fn());
  }

  function set(workspaceId, enabled) {
    if (!workspaceId) return;
    versions.set(workspaceId, (versions.get(workspaceId) || 0) + 1);
    failed.delete(workspaceId);
    publish(workspaceId, enabled === true);
  }

  function refresh(workspaceId) {
    if (!workspaceId) return Promise.resolve(false);
    if (pending.has(workspaceId)) return pending.get(workspaceId);
    const version = versions.get(workspaceId) || 0;
    const read = host.api
      .invokeAction("settings.enabled", { workspaceId })
      .then(
        (result) => ({ ok: true, value: !!result && result.enabled === true }),
        () => ({ ok: false, value: false }),
      )
      .then(({ ok, value }) => {
        pending.delete(workspaceId);
        if ((versions.get(workspaceId) || 0) !== version) return values.get(workspaceId) === true;
        if (ok) failed.delete(workspaceId);
        else failed.add(workspaceId);
        publish(workspaceId, value);
        return value;
      });
    pending.set(workspaceId, read);
    return read;
  }

  // ensure reads a workspace's flag once, and again after a failed read;
  // later changes arrive through set.
  function ensure(workspaceId) {
    if (workspaceId && (!values.has(workspaceId) || failed.has(workspaceId))) refresh(workspaceId);
  }

  function subscribe(fn) {
    listeners.add(fn);
    return () => listeners.delete(fn);
  }

  // useEnabled returns true/false, or undefined while the first read runs.
  function useEnabled(workspaceId) {
    const value = host.React.useSyncExternalStore(subscribe, () => values.get(workspaceId));
    host.React.useEffect(() => ensure(workspaceId), [workspaceId]);
    return value;
  }

  return { get, set, refresh, ensure, subscribe, useEnabled };
}

// ---------- Small UI building blocks ----------

function makeKit(host) {
  const h = host.jsx;
  const ui = host.ui;

  function Field({ id, label, hint, children }) {
    return h(
      "div",
      { className: "grid gap-1.5" },
      h(ui.Label, { htmlFor: id }, label),
      children,
      hint ? h("p", { className: "text-muted-foreground text-xs" }, hint) : null,
    );
  }

  function Select({ id, value, onChange, options, disabled }) {
    return h(
      "select",
      { id, className: SELECT_CLASS, value: String(value), disabled, onChange: (e) => onChange(e.target.value) },
      options.map((o) => h("option", { key: String(o.value), value: String(o.value), disabled: o.disabled }, o.label)),
    );
  }

  function Toggle({ id, label, checked, onChange, disabled, hint }) {
    return h(
      "div",
      { className: "flex items-start justify-between gap-4" },
      h(
        "div",
        { className: "grid gap-0.5" },
        h(ui.Label, { htmlFor: id }, label),
        hint ? h("p", { className: "text-muted-foreground text-xs" }, hint) : null,
      ),
      h(ui.Switch, { id, checked, disabled, onCheckedChange: onChange }),
    );
  }

  function ErrorBox({ message, onRetry }) {
    return h(
      ui.Alert,
      { variant: "destructive" },
      h(ui.AlertDescription, null, message),
      onRetry ? h(ui.Button, { variant: "outline", size: "sm", onClick: onRetry }, "Retry") : null,
    );
  }

  // StatusBadge shows a Windshift status or priority. With a color it is a
  // tinted span with a colored dot; the text keeps the theme's foreground so
  // it stays readable in light and dark mode. Without one it is the muted
  // badge used before colors existed.
  function StatusBadge({ name, color, className }) {
    if (!name) return null;
    const hex = safeColor(color);
    if (!hex) return h(ui.Badge, { variant: "secondary", className }, name);
    return h(
      "span",
      {
        "data-color": hex,
        className: `inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium ${className || ""}`.trim(),
        style: { borderColor: `${hex}66`, backgroundColor: `${hex}1f` },
      },
      h("span", { "aria-hidden": "true", className: "inline-block size-2 shrink-0 rounded-full", style: { backgroundColor: hex } }),
      name,
    );
  }

  return { h, ui, Field, Select, Toggle, ErrorBox, StatusBadge };
}

// useAction runs an invokeAction call and tracks loading and error state.
function useAction(host) {
  const [busy, setBusy] = host.React.useState(false);
  const [error, setError] = host.React.useState("");
  const run = host.React.useCallback(
    async (key, input) => {
      setBusy(true);
      setError("");
      try {
        return await host.api.invokeAction(key, input);
      } catch (err) {
        setError(errorMessage(err));
        return null;
      } finally {
        setBusy(false);
      }
    },
    [host],
  );
  return { busy, error, setError, run };
}

// ---------- Settings page ----------

export function makeSettingsPage(host, store = makeEnabledStore(host)) {
  const kit = makeKit(host);
  const { h, ui, Field, Select, Toggle, ErrorBox } = kit;

  function useWorkspaceSettings(workspaceId) {
    const action = useAction(host);
    const [loaded, setLoaded] = host.React.useState(null);
    const [draft, setDraft] = host.React.useState(() => defaultDraft(browserTimezone()));
    const [lookups, setLookups] = host.React.useState({ workspaces: [], statuses: [], projects: [] });

    const loadLookups = host.React.useCallback(async () => {
      const [statuses, projects] = await Promise.all([
        host.api.invokeAction("windshift.statuses", { workspaceId }).catch(() => null),
        host.api.invokeAction("windshift.time_projects", { workspaceId }).catch(() => null),
      ]);
      setLookups((prev) => ({
        ...prev,
        statuses: (statuses && statuses.statuses) || [],
        projects: (projects && projects.time_projects) || [],
      }));
    }, [workspaceId]);

    const apply = host.React.useCallback(
      (result) => {
        setLoaded(result);
        store.set(workspaceId, result.enabled === true);
        const base = defaultDraft(browserTimezone());
        setDraft(result.configured ? { ...base, ...result.settings } : base);
        // A disabled workspace makes no Windshift lookups.
        if (result.configured && result.enabled) loadLookups();
      },
      [workspaceId, loadLookups],
    );

    const reload = host.React.useCallback(async () => {
      const result = await action.run("settings.get", { workspaceId });
      if (result) apply(result);
    }, [workspaceId, apply]);

    host.React.useEffect(() => {
      reload();
    }, [reload]);

    return { action, loaded, draft, setDraft, lookups, setLookups, apply, reload };
  }

  // ImmediateSwitch is the fallback for hosts without the drafted
  // IntegrationEnabledControl: it saves on change and reverts on failure.
  function ImmediateSwitch({ enabled, persist }) {
    const [value, setValue] = host.React.useState(enabled);
    const [busy, setBusy] = host.React.useState(false);
    host.React.useEffect(() => setValue(enabled), [enabled]);
    async function change(next) {
      setValue(next);
      setBusy(true);
      try {
        await persist(next);
      } catch (err) {
        setValue(!next);
        host.toast?.error?.(errorMessage(err));
      } finally {
        setBusy(false);
      }
    }
    return h(ui.Switch, { id: "windshift-enabled", "aria-label": ENABLE_LABEL, checked: value, disabled: busy, onCheckedChange: change });
  }

  // EnableCard holds the per-workspace on/off toggle. With the host's
  // drafted control, flipping it only marks the page dirty; persist runs on
  // the native Save, and a rejection (e.g. a non-admin) is reported there.
  function EnableCard({ state }) {
    const { workspaceId, loaded, apply } = state;
    const persist = host.React.useCallback(
      async (enabled) => {
        const result = await host.api.invokeAction("settings.enable", { workspaceId, body: { enabled } });
        apply(result);
      },
      [workspaceId, apply],
    );
    const enabled = loaded.enabled === true;
    const Control = ui.IntegrationEnabledControl;
    const control = Control
      ? h(Control, { id: `windshift-${workspaceId}`, name: "Windshift", enabled, persist })
      : h(ImmediateSwitch, { enabled, persist });
    return h(
      ui.Card,
      null,
      h(ui.CardHeader, null, h(ui.CardTitle, null, "Windshift"), h(ui.CardDescription, null, "Turn Windshift on or off for this Kandev workspace.")),
      h(
        ui.CardContent,
        null,
        h(
          "div",
          { className: "flex items-start justify-between gap-4" },
          h(
            "div",
            { className: "grid gap-0.5" },
            h(ui.Label, null, ENABLE_LABEL),
            h("p", { className: "text-muted-foreground text-xs" }, "Off hides Windshift in this workspace. Saved settings are kept."),
          ),
          control,
        ),
      ),
    );
  }

  function ConnectionSection({ state, token, setToken }) {
    const { draft, setDraft, lookups, setLookups, action, loaded } = state;
    const set = (key) => (value) => setDraft((d) => ({ ...d, [key]: value }));
    async function loadWorkspaces() {
      const result = await action.run("windshift.workspaces", {
        workspaceId: state.workspaceId,
        body: { base_url: draft.base_url, token },
      });
      if (result) setLookups((prev) => ({ ...prev, workspaces: result.workspaces }));
    }
    const workspaceOptions = lookups.workspaces.length
      ? [{ value: 0, label: "Choose a workspace…" }].concat(
          lookups.workspaces.map((w) => ({ value: w.id, label: w.key ? `${w.name} (${w.key})` : w.name })),
        )
      : [{ value: draft.windshift_workspace_id || 0, label: draft.windshift_workspace_name || "Load workspaces first" }];
    return h(
      "div",
      { className: "grid gap-4" },
      h(Field, { id: "windshift-url", label: "Windshift URL" },
        h(ui.Input, { id: "windshift-url", type: "url", value: draft.base_url, placeholder: "https://windshift.example.com", onChange: (e) => set("base_url")(e.target.value) })),
      h(Field, { id: "windshift-token", label: "API token", hint: "Needs items:read, items:write, workspaces:read, time:read and time:write. Stored encrypted for this workspace only." },
        h(ui.Input, { id: "windshift-token", type: "password", autoComplete: "off", value: token, placeholder: loaded && loaded.token_set ? "Stored. Leave empty to keep it." : "crw_…", onChange: (e) => setToken(e.target.value) })),
      h("div", null, h(ui.Button, { variant: "outline", size: "sm", disabled: action.busy, onClick: loadWorkspaces }, "Load workspaces")),
      h(Field, { id: "windshift-workspace", label: "Windshift workspace" },
        h(Select, {
          id: "windshift-workspace",
          value: draft.windshift_workspace_id || 0,
          options: workspaceOptions,
          onChange: (value) => {
            const ws = lookups.workspaces.find((w) => String(w.id) === value);
            setDraft((d) => ({ ...d, windshift_workspace_id: Number(value), windshift_workspace_name: ws ? ws.name : d.windshift_workspace_name }));
          },
        })),
    );
  }

  function AutomationSection({ state }) {
    const { draft, setDraft, lookups } = state;
    const set = (key) => (value) => setDraft((d) => ({ ...d, [key]: value }));
    const statusOptions = [{ value: 0, label: "First Done-type status" }].concat(lookups.statuses.map((s) => ({ value: s.id, label: s.name })));
    return h(
      "div",
      { className: "grid gap-4" },
      h(Toggle, { id: "windshift-auto-close", label: "Close the linked item when the task completes", checked: draft.auto_close, onChange: set("auto_close") }),
      h(Field, { id: "windshift-close-status", label: "Close to status" },
        h(Select, { id: "windshift-close-status", value: draft.close_status_id, options: statusOptions, disabled: !draft.auto_close, onChange: (v) => set("close_status_id")(Number(v)) })),
      h(Toggle, { id: "windshift-comment", label: "Post a comment when closing", checked: draft.comment_on_close, disabled: !draft.auto_close, onChange: set("comment_on_close") }),
      h(Toggle, { id: "windshift-auto-book", label: "Book agent time when the task completes", checked: draft.auto_book_time, onChange: set("auto_book_time") }),
    );
  }

  function TimeSection({ state }) {
    const { draft, setDraft, lookups } = state;
    const set = (key) => (value) => setDraft((d) => ({ ...d, [key]: value }));
    const projectOptions = [{ value: 0, label: "Use the item's time project" }].concat(lookups.projects.map((p) => ({ value: p.id, label: p.name })));
    return h(
      "div",
      { className: "grid gap-4" },
      h(Field, { id: "windshift-time-source", label: "Time source", hint: "Agent turns exclude idle time but need a Kandev update that exposes turn timing to plugins." },
        h(Select, { id: "windshift-time-source", value: draft.time_source, onChange: set("time_source"), options: [
          { value: "sessions", label: "Sessions (start to end)" },
          { value: "turns", label: "Agent turns (not available yet)", disabled: true },
        ] })),
      h(Toggle, { id: "windshift-rounding", label: "Round booked time", hint: "Rounding applies to each task's total. The difference goes on the last day.", checked: draft.rounding_enabled, onChange: set("rounding_enabled") }),
      h("div", { className: "grid grid-cols-2 gap-4" },
        h(Field, { id: "windshift-increment", label: "Increment" },
          h(Select, { id: "windshift-increment", value: draft.rounding_increment, disabled: !draft.rounding_enabled, onChange: (v) => set("rounding_increment")(Number(v)), options: INCREMENTS.map((m) => ({ value: m, label: `${m} minutes` })) })),
        h(Field, { id: "windshift-direction", label: "Direction" },
          h(Select, { id: "windshift-direction", value: draft.rounding_mode, disabled: !draft.rounding_enabled, onChange: set("rounding_mode"), options: [{ value: "up", label: "Up" }, { value: "nearest", label: "Nearest" }] }))),
      h(Field, { id: "windshift-project", label: "Default time project" },
        h(Select, { id: "windshift-project", value: draft.default_time_project_id, onChange: (v) => set("default_time_project_id")(Number(v)), options: projectOptions })),
      h(Field, { id: "windshift-timezone", label: "Timezone", hint: "Worklogs are split at midnight in this timezone." },
        h(ui.Input, { id: "windshift-timezone", value: draft.timezone, onChange: (e) => set("timezone")(e.target.value) })),
    );
  }

  function HealthBanner({ loaded }) {
    if (!loaded || !loaded.health) return null;
    const { ok, message, checked_at: checkedAt } = loaded.health;
    return h(
      ui.Alert,
      { variant: ok ? "default" : "destructive" },
      h(ui.AlertTitle, null, ok ? "Connected" : "Connection problem"),
      h(ui.AlertDescription, null, `${message}${checkedAt ? ` (checked ${new Date(checkedAt).toLocaleString()})` : ""}`),
    );
  }

  function Footer({ state, token, setToken }) {
    const { action, draft, loaded, apply } = state;
    async function save() {
      const result = await action.run("settings.save", { workspaceId: state.workspaceId, body: buildSettingsPayload(draft, token) });
      if (result) {
        setToken("");
        apply(result);
        host.toast?.success?.("Windshift settings saved");
      }
    }
    async function check() {
      const result = await action.run("settings.check", { workspaceId: state.workspaceId });
      if (result) apply({ ...loaded, health: result.health });
    }
    async function disconnect() {
      const result = await action.run("settings.disconnect", { workspaceId: state.workspaceId });
      if (result) state.reload();
    }
    const configured = loaded && loaded.configured;
    return h(
      "div",
      { className: "flex flex-wrap gap-2" },
      h(ui.Button, { onClick: save, disabled: action.busy }, action.busy ? "Saving…" : "Save"),
      configured ? h(ui.Button, { variant: "outline", onClick: check, disabled: action.busy }, "Test connection") : null,
      configured ? h(ui.Button, { variant: "destructive", onClick: disconnect, disabled: action.busy }, "Disconnect") : null,
    );
  }

  return function WindshiftSettings({ workspaceId }) {
    const base = useWorkspaceSettings(workspaceId);
    const state = { ...base, workspaceId };
    const [token, setToken] = host.React.useState("");
    if (!workspaceId) return h("p", null, "Choose a workspace to configure Windshift.");
    if (!base.loaded && base.action.error) return h(ErrorBox, { message: base.action.error, onRetry: base.reload });
    if (!base.loaded) return h("p", { className: "text-muted-foreground text-sm" }, "Loading…");
    const section = (title, description, body) =>
      h(ui.Card, null, h(ui.CardHeader, null, h(ui.CardTitle, null, title), h(ui.CardDescription, null, description)), h(ui.CardContent, null, body));
    // Disabled: only the toggle, with no health or error messages.
    if (!base.loaded.enabled) return h("div", { className: "grid gap-4" }, h(EnableCard, { state }));
    return h(
      "div",
      { className: "grid gap-4" },
      h(EnableCard, { state }),
      h(HealthBanner, { loaded: base.loaded }),
      base.action.error ? h(ErrorBox, { message: base.action.error }) : null,
      section("Connection", "These settings apply to this Kandev workspace only.", h(ConnectionSection, { state, token, setToken })),
      section("Automation", "What happens when a linked Kandev task completes.", h(AutomationSection, { state })),
      section("Time booking", "How agent time is measured and rounded.", h(TimeSection, { state })),
      h(Footer, { state, token, setToken }),
    );
  };
}

// ---------- Item list (shared by the task panel and the browse page) ----------

function makeItemList(host) {
  const { h, ui, ErrorBox, StatusBadge } = makeKit(host);
  return function ItemList({ workspaceId, actionLabel, onAction, busy }) {
    const action = useAction(host);
    const [search, setSearch] = host.React.useState("");
    const [page, setPage] = host.React.useState(1);
    const [result, setResult] = host.React.useState(null);

    const load = host.React.useCallback(async () => {
      const next = await action.run("items.list", { workspaceId, body: { search, page } });
      if (next) setResult(next);
    }, [workspaceId, search, page]);

    host.React.useEffect(() => {
      if (!search) {
        load();
        return undefined;
      }
      const timer = setTimeout(load, 300);
      return () => clearTimeout(timer);
    }, [load]);

    const items = (result && result.items) || [];
    return h(
      "div",
      { className: "grid gap-3" },
      h(ui.Input, { type: "search", placeholder: "Search Windshift items…", "aria-label": "Search Windshift items", value: search, onChange: (e) => { setSearch(e.target.value); setPage(1); } }),
      action.error ? h(ErrorBox, { message: action.error, onRetry: load }) : null,
      !action.error && result && items.length === 0 ? h("p", { className: "text-muted-foreground text-sm" }, "No items found.") : null,
      h(
        "ul",
        { className: "grid gap-2" },
        items.map((item) =>
          h(
            "li",
            { key: item.id, className: "flex items-center justify-between gap-2 rounded-md border p-2" },
            h(
              "div",
              { className: "min-w-0" },
              h("span", { className: "text-muted-foreground mr-2 font-mono text-xs" }, item.key),
              h("a", { href: item.url, target: "_blank", rel: "noopener noreferrer", className: "text-sm font-medium hover:underline" }, item.title),
              h(StatusBadge, { name: item.status_name, color: item.status_color, className: "ml-2" }),
              h(StatusBadge, { name: item.priority_name, color: item.priority_color, className: "ml-1" }),
            ),
            h(ui.Button, { size: "sm", variant: "outline", disabled: busy, onClick: () => onAction(item), "aria-label": `${actionLabel} ${item.key}` }, actionLabel),
          ),
        ),
      ),
      result && result.total_pages > 1
        ? h(
            "div",
            { className: "flex items-center justify-between text-sm" },
            h(ui.Button, { size: "sm", variant: "ghost", disabled: page <= 1, onClick: () => setPage(page - 1) }, "Previous"),
            h("span", null, `Page ${page} of ${result.total_pages}`),
            h(ui.Button, { size: "sm", variant: "ghost", disabled: page >= result.total_pages, onClick: () => setPage(page + 1) }, "Next"),
          )
        : null,
    );
  };
}

// ---------- Task panel ----------

export function makeTaskPanel(host) {
  const { h, ui, Field, Select, ErrorBox, StatusBadge } = makeKit(host);
  const ItemList = makeItemList(host);

  function CloseForm({ taskId, link, onDone, onCancel }) {
    const action = useAction(host);
    const [options, setOptions] = host.React.useState(null);
    const [statusId, setStatusId] = host.React.useState(0);
    const [comment, setComment] = host.React.useState("");

    host.React.useEffect(() => {
      action.run("task.transitions", { taskId }).then((result) => {
        if (!result) return;
        setOptions(result.options);
        const first = result.options.find((o) => o.is_done && !o.requires_fields) || result.options.find((o) => !o.requires_fields);
        if (first) setStatusId(first.status_id);
      });
    }, [taskId]);

    async function confirm() {
      const result = await action.run("task.close", { taskId, body: { status_id: statusId, comment } });
      if (result) onDone(`${link.item_key} closed`);
    }
    if (!options) return action.error ? h(ErrorBox, { message: action.error, onRetry: onCancel }) : h("p", { className: "text-sm" }, "Loading statuses…");
    const selected = options.find((o) => o.status_id === statusId);
    return h(
      "div",
      { className: "grid gap-3 rounded-md border p-3" },
      h(Field, { id: "windshift-close-to", label: "Move to status" },
        h("div", { className: "flex items-center gap-2" },
          h(Select, { id: "windshift-close-to", value: statusId, onChange: (v) => setStatusId(Number(v)), options: options.map((o) => ({ value: o.status_id, label: o.requires_fields ? `${o.name} (needs fields, use Windshift)` : o.name, disabled: o.requires_fields })) }),
          selected ? h(StatusBadge, { name: selected.name, color: selected.color, className: "shrink-0" }) : null)),
      h(Field, { id: "windshift-close-comment", label: "Comment (optional)" },
        h(ui.Textarea, { id: "windshift-close-comment", rows: 3, value: comment, placeholder: "Summary, PR link…", onChange: (e) => setComment(e.target.value) })),
      action.error ? h(ErrorBox, { message: action.error }) : null,
      h("div", { className: "flex gap-2" },
        h(ui.Button, { size: "sm", onClick: confirm, disabled: action.busy || !statusId }, action.busy ? "Closing…" : "Confirm close"),
        h(ui.Button, { size: "sm", variant: "ghost", onClick: onCancel }, "Cancel")),
    );
  }

  function LinkedView({ taskId, link, item, onUnlinked, onClosed }) {
    const action = useAction(host);
    const [closing, setClosing] = host.React.useState(false);
    async function book() {
      const result = await action.run("task.book", { taskId });
      if (!result) return;
      host.toast?.success?.(result.minutes > 0 ? `Booked ${formatMinutes(result.minutes)} on ${link.item_key}` : "No new agent time to book");
    }
    async function unlink() {
      const result = await action.run("task.unlink", { taskId });
      if (result) onUnlinked();
    }
    return h(
      "div",
      { className: "grid gap-3" },
      h("div", null,
        h("span", { className: "text-muted-foreground mr-2 font-mono text-xs" }, link.item_key),
        h("a", { href: link.item_url, target: "_blank", rel: "noopener noreferrer", className: "font-medium hover:underline" }, link.item_title),
        item ? h(StatusBadge, { name: item.status_name, color: item.status_color, className: "ml-2" }) : null,
        item ? h(StatusBadge, { name: item.priority_name, color: item.priority_color, className: "ml-1" }) : null),
      action.error ? h(ErrorBox, { message: action.error }) : null,
      closing
        ? h(CloseForm, { taskId, link, onCancel: () => setClosing(false), onDone: (msg) => { setClosing(false); host.toast?.success?.(msg); onClosed?.(); } })
        : h("div", { className: "flex flex-wrap gap-2" },
            h(ui.Button, { size: "sm", onClick: () => setClosing(true), disabled: action.busy }, "Close in Windshift"),
            h(ui.Button, { size: "sm", variant: "outline", onClick: book, disabled: action.busy }, "Book agent time"),
            h(ui.Button, { size: "sm", variant: "ghost", onClick: unlink, disabled: action.busy }, "Unlink")),
    );
  }

  return function WindshiftTaskPanel({ taskId }) {
    const action = useAction(host);
    const [state, setState] = host.React.useState(null);
    // The task's own workspace (from task.get), which can differ from the
    // active one; the active workspace is only a fallback.
    const workspaceId = (state && state.workspace_id) || host.context.getActiveWorkspaceId();

    const load = host.React.useCallback(async () => {
      const result = await action.run("task.get", { taskId });
      if (result) setState(result);
    }, [taskId]);
    host.React.useEffect(() => {
      load();
    }, [load]);

    // refreshStatus re-reads only the linked item's live status (after a
    // link or close), keeping the rest of the panel state as it is. Only the
    // latest read is applied, and only while the same item is still linked,
    // so a slow reply cannot show a previous item's status.
    const statusSeq = host.React.useRef(0);
    const refreshStatus = host.React.useCallback(async () => {
      const seq = ++statusSeq.current;
      const result = await host.api.invokeAction("task.get", { taskId }).catch(() => null);
      if (seq !== statusSeq.current) return;
      setState((prev) => {
        if (!prev || !prev.link || !result || !result.link || result.link.item_id !== prev.link.item_id) return { ...prev, item: null };
        return { ...prev, item: result.item || null };
      });
    }, [taskId]);

    async function linkItem(item) {
      const result = await action.run("task.link", { taskId, body: { item_id: item.id } });
      if (!result) return;
      // Drop the previous item's status, then read the new item's.
      setState((prev) => ({ ...prev, link: result.link, item: null }));
      refreshStatus();
    }

    if (!state && action.error) return h("div", { className: "p-3" }, h(ErrorBox, { message: action.error, onRetry: load }));
    if (!state) return h("p", { className: "p-3 text-sm" }, "Loading…");
    // Windshift was turned off for the task's workspace: show nothing.
    if (state.enabled === false) return null;
    if (state.link) return h("div", { className: "p-3" }, h(LinkedView, { taskId, link: state.link, item: state.item, onClosed: refreshStatus, onUnlinked: () => { statusSeq.current++; setState((prev) => ({ ...prev, link: null, item: null })); } }));
    return h(
      "div",
      { className: "grid gap-3 p-3" },
      h("p", { className: "text-muted-foreground text-sm" }, "Link this task to a Windshift item."),
      action.error ? h(ErrorBox, { message: action.error }) : null,
      h(ItemList, { workspaceId, actionLabel: "Link", busy: action.busy, onAction: linkItem }),
    );
  };
}

// ---------- Browse page ----------

export function makeBrowsePage(host, store = makeEnabledStore(host)) {
  const { h, ErrorBox } = makeKit(host);
  const ItemList = makeItemList(host);
  return function WindshiftBrowse() {
    const action = useAction(host);
    const [workspaceId, setWorkspaceId] = host.React.useState(() => host.context.getActiveWorkspaceId());
    host.React.useEffect(() => host.context.subscribeActiveWorkspace(() => setWorkspaceId(host.context.getActiveWorkspaceId())), []);
    const enabled = store.useEnabled(workspaceId);
    async function importItem(item) {
      const result = await action.run("items.import", { workspaceId, body: { item_id: item.id } });
      if (result) host.toast?.success?.(`Imported ${item.key} as a Kandev task`);
    }
    if (!workspaceId) return h("p", { className: "p-6" }, "Choose a workspace first.");
    // The nav item cannot be hidden per workspace, so a disabled workspace
    // gets one neutral line instead of an item list that would fail.
    if (enabled === undefined) return h("p", { className: "text-muted-foreground p-6 text-sm" }, "Loading…");
    if (!enabled) return h("p", { className: "text-muted-foreground p-6 text-sm" }, "Windshift isn't enabled for this workspace.");
    return h(
      "div",
      { className: "mx-auto grid w-full max-w-3xl gap-4 p-6" },
      action.error ? h(ErrorBox, { message: action.error }) : null,
      h(ItemList, { key: workspaceId, workspaceId, actionLabel: "Import", busy: action.busy, onAction: importItem }),
    );
  };
}

// ---------- Integration card / header status ----------

// makeEnabledBadge is the integration's card and header action: a read-only
// "Enabled" badge. The UI cannot tell administrators apart, so the switch
// only lives on the settings page, where the backend enforces admin access.
export function makeEnabledBadge(host, store) {
  const h = host.jsx;
  return function WindshiftEnabledBadge({ workspaceId }) {
    const enabled = store.useEnabled(workspaceId);
    if (!workspaceId || enabled !== true) return null;
    return h(host.ui.Badge, { variant: "secondary" }, "Enabled");
  };
}

// ---------- Registration ----------

window.registerKandevPlugin(PLUGIN_ID, {
  initialize(registry, host) {
    const store = makeEnabledStore(host);
    // The host keeps enabled state in memory only: publish every workspace's
    // flag now, and read new workspaces as they appear.
    const publish = (workspaceIds) => (workspaceIds || []).forEach((id) => store.ensure(id));
    publish(host.context.getWorkspaceIds?.());
    host.context.subscribeWorkspaces?.(publish);

    registry.registerIntegrationSettings({
      id: INTEGRATION_ID,
      label: "Windshift",
      description: "Browse, link, close and book time on Windshift items.",
      icon: "list-checks",
      Component: makeSettingsPage(host, store),
      action: makeEnabledBadge(host, store),
    });
    registry.registerTaskPanel({
      id: "windshift",
      title: "Windshift",
      icon: "list-checks",
      mobileEnabled: true,
      Component: makeTaskPanel(host),
      // The panel context has no workspace, so the active one stands in.
      visible: () => {
        const workspaceId = host.context.getActiveWorkspaceId();
        store.ensure(workspaceId);
        return store.get(workspaceId) === true;
      },
    });
    registry.registerNavItem({ id: "windshift", label: "Windshift", path: "/windshift", icon: "list-checks", section: "integrations" });
    registry.registerRoute("/windshift", makeBrowsePage(host, store), { topbar: { title: "Windshift" } });
  },
});
