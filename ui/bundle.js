// Windshift plugin UI: a hand-written, no-build ES module served verbatim
// from the package. It uses only the host's shared React (`host.React`,
// `host.jsx`) and curated components (`host.ui`); never bundle another React.
//
// Contributions:
//   - Integrations > Windshift: per-workspace on/off toggle, connection and
//     automation settings; the card and header show an "Enabled" badge.
//   - Task panel "Windshift": link the task to an item, close it, book time.
//   - Page /windshift: browse Windshift items (search, filters, sort, across
//     workspaces). Items of the configured workspace get a "+ Task" preset
//     menu that opens Kandev's own create-task dialog, prefilled, and links
//     the created task.
//   - Integrations > Windshift > Task presets: each user's own presets.
// Every backend call goes through host.api.invokeAction, which Kandev
// authenticates and scopes to the workspace or task.

const PLUGIN_ID = "kandev-plugin-windshift";
const INTEGRATION_ID = "windshift";
const ENABLE_LABEL = "Enable Windshift for this workspace";
const INCREMENTS = [5, 10, 15, 30, 60];
const BLOCKED_TITLE = "Only items from this workspace's Windshift workspace can start or be linked to a task.";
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
    auth_mode: "shared",
  };
}

// AUTH_MODES are the connection modes an admin can choose.
export const AUTH_MODES = [
  { value: "shared", label: "Shared workspace token", hint: "Everyone uses one Windshift token. Me shows the token owner's items unless a user chooses their Windshift user." },
  { value: "user_token", label: "Each user's own API token", hint: "Each user pastes their own Windshift API token under Your Windshift connection. Windshift shows their changes as theirs." },
  { value: "user_oauth", label: "Each user signs in to Windshift (OAuth)", hint: "Each user connects with Windshift sign-in; no tokens to copy. Windshift acts through a per-user agent, so changes show as that agent and each user chooses who Me is." },
];

export const OAUTH_SETUP_GUIDE = "https://github.com/escendit/kandev-plugin-windshift/blob/main/docs/oauth-setup.md";

// oauthRedirectURI is the address Windshift sends users back to after
// signing in. The administrator registers it with the OAuth client.
export function oauthRedirectURI(host) {
  const location = globalThis.location && globalThis.location.origin;
  const base = String((host.api && host.api.baseUrl) || location || "").replace(/\/+$/, "");
  return `${base}/api/plugins/${PLUGIN_ID}/webhooks/oauth-callback`;
}

export function isPerUserMode(mode) {
  return mode === "user_token" || mode === "user_oauth";
}

export function buildSettingsPayload(draft, token, { removeServiceToken = false, oauthClientSecret = "" } = {}) {
  const toInt = (v) => Number.parseInt(v, 10) || 0;
  return {
    ...(removeServiceToken ? { remove_service_token: true } : {}),
    ...(draft.auth_mode === "user_oauth" ? { oauth_client_secret: String(oauthClientSecret || "").trim() } : {}),
    token: String(token || "").trim(),
    settings: {
      ...draft,
      base_url: String(draft.base_url || "").trim().replace(/\/+$/, ""),
      windshift_workspace_id: toInt(draft.windshift_workspace_id),
      close_status_id: toInt(draft.close_status_id),
      rounding_increment: toInt(draft.rounding_increment),
      default_time_project_id: toInt(draft.default_time_project_id),
      timezone: String(draft.timezone || "").trim(),
      oauth_client_id: String(draft.oauth_client_id || "").trim(),
    },
  };
}

// hostLinkNotice is the task panel's note on linking the task in Kandev's
// source-issue contract: shown when Kandev keeps another link or a grant is
// missing. An older Kandev or a transient failure is not worth a note.
export function hostLinkNotice(hostLink) {
  if (!hostLink || !hostLink.reason) return "";
  switch (hostLink.status) {
    case "conflict":
    case "needs_permission":
    case "linked":
      return hostLink.reason;
    default:
      return "";
  }
}

// safeColor returns a #rrggbb color, or "" for anything else. The backend
// already normalizes Windshift colors; this guards what reaches a style.
export function safeColor(value) {
  return typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value) ? value : "";
}

export const WINDSHIFT_SUBTITLE = "Tickets across your Windshift workspaces";

const ASSIGNEE_MODES = ["me", "unassigned", "anyone"];
const SORTS = [
  { value: "updated", label: "Updated" },
  { value: "created", label: "Created" },
  { value: "priority", label: "Priority" },
  { value: "due", label: "Due date" },
];
const VIEW_VERSION = 1;
const VIEW_SAVE_DELAY_MS = 500;
const SEARCH_DELAY_MS = 300;

// defaultView is the browser's filter and sort before the user changes
// anything: my open items in the configured workspace, newest-updated first.
// Items in a completed status category stay hidden until Show completed is
// on or the user picks statuses (#41).
export function defaultView() {
  return { scope: "configured", assignee: "me", types: [], statuses: [], priorities: [], include_completed: false, sort: "updated", order: "desc", search: "" };
}

// normalizeView reads a stored { v, view } record. Anything unknown falls
// back to the default, and the search is never restored.
export function normalizeView(stored) {
  const base = defaultView();
  const view = stored && stored.v === VIEW_VERSION && stored.view && typeof stored.view === "object" ? stored.view : {};
  const names = (list) => (Array.isArray(list) ? list.filter((n) => typeof n === "string" && n.trim() !== "") : []);
  const scope = typeof view.scope === "string" && (view.scope === "configured" || view.scope === "all" || /^[1-9][0-9]*$/.test(view.scope)) ? view.scope : base.scope;
  const assignee = typeof view.assignee === "string" && (ASSIGNEE_MODES.includes(view.assignee) || /^user:[1-9][0-9]*$/.test(view.assignee)) ? view.assignee : base.assignee;
  return {
    scope,
    assignee,
    types: names(view.types),
    statuses: names(view.statuses),
    priorities: names(view.priorities),
    include_completed: view.include_completed === true,
    sort: SORTS.some((o) => o.value === view.sort) ? view.sort : base.sort,
    order: view.order === "asc" || view.order === "desc" ? view.order : base.order,
    search: "",
  };
}

// isKeyQuery mirrors the backend: "WEB-12" or "WEB-" is matched as a key.
export function isKeyQuery(value) {
  return /^[A-Za-z][A-Za-z0-9_]*-[0-9]*$/.test(String(value || "").trim());
}

function sameView(a, b) {
  return JSON.stringify(a) === JSON.stringify(b);
}

// relativeTime returns the text ("3h ago") and the exact local time.
export function relativeTime(iso, host) {
  const date = new Date(iso);
  if (!iso || Number.isNaN(date.getTime())) return null;
  let text = "";
  try {
    text = host && host.utils && host.utils.formatRelativeTime ? host.utils.formatRelativeTime(iso) : "";
  } catch {
    text = "";
  }
  if (!text) {
    const seconds = Math.round((date.getTime() - Date.now()) / 1000);
    const units = [["year", 31536000], ["month", 2592000], ["week", 604800], ["day", 86400], ["hour", 3600], ["minute", 60]];
    const [unit, size] = units.find(([, n]) => Math.abs(seconds) >= n) || ["second", 1];
    text = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" }).format(Math.round(seconds / size), unit);
  }
  return { text, exact: date.toLocaleString() };
}

export function initials(name) {
  const parts = String(name || "").trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return "?";
  return ((parts[0][0] || "") + (parts.length > 1 ? parts[parts.length - 1][0] : "")).toUpperCase();
}

// ---------- "+ Task" presets (exported for tests) ----------

// PRESET_ICONS are the icon choices a preset can have, the same set as
// Kandev's GitHub and Jira presets.
export const PRESET_ICONS = ["code", "search", "bug", "check", "sparkle", "eye", "message", "tool"];
const PRESETS_VERSION = 1;
const LAUNCH_VERSION = 1;

// DEFAULT_PRESETS open Kandev's create-task dialog with these prompts. The
// Windshift link is always added below the prompt, so templates need not
// repeat {{url}}.
export const DEFAULT_PRESETS = [
  {
    id: "implement",
    label: "Implement",
    hint: "Build it and open a pull request",
    icon: "code",
    prompt_template: "Implement Windshift item {{key}}: {{title}}\n\n{{description}}\n\nWhen it is done and tested, open a pull request that mentions {{key}}.",
  },
  {
    id: "investigate",
    label: "Investigate",
    hint: "Find the root cause and summarize",
    icon: "search",
    prompt_template: "Investigate Windshift item {{key}}: {{title}}\n\n{{description}}\n\nFind the root cause and summarize what you found and how to fix it. Do not change any code yet.",
  },
  {
    id: "fix-bug",
    label: "Fix bug",
    hint: "Reproduce, fix and add a test",
    icon: "bug",
    prompt_template: "Fix the bug in Windshift item {{key}}: {{title}}\n\n{{description}}\n\nFirst reproduce it, then fix it and add a regression test that fails without the fix.",
  },
  {
    id: "plan",
    label: "Plan",
    hint: "Break it down into an implementation plan",
    icon: "check",
    prompt_template: "Plan Windshift item {{key}}: {{title}}\n\n{{description}}\n\nBreak it down into an implementation plan: the steps, the files involved, risks and open questions. Do not write code yet.",
  },
];

const PLACEHOLDER = /\{\{\s*(key|title|url|description|development)\s*\}\}/g;

// interpolateTemplate fills {{key}}, {{title}}, {{url}}, {{description}} and
// {{development}} (the item's linked pull requests, branches and commits).
// Unknown placeholders are left as they are, like Kandev's presets do.
export function interpolateTemplate(template, values) {
  return String(template || "").replace(PLACEHOLDER, (_m, name) => {
    const value = String((values && values[name]) || "").trim();
    return name === "description" && !value ? "(no description)" : value;
  });
}

let presetSeq = 0;
function newPresetId() {
  presetSeq += 1;
  return `preset-${Date.now().toString(36)}-${presetSeq}`;
}

// normalizePresets reads a stored { v, presets } record. Invalid entries are
// dropped; with nothing valid left the defaults are used.
export function normalizePresets(stored) {
  const list = stored && stored.v === PRESETS_VERSION && Array.isArray(stored.presets) ? stored.presets : [];
  const seen = new Set();
  const presets = [];
  for (const raw of list) {
    if (!raw || typeof raw !== "object") continue;
    const label = typeof raw.label === "string" ? raw.label.trim() : "";
    const template = typeof raw.prompt_template === "string" ? raw.prompt_template.trim() : "";
    if (!label || !template) continue;
    let id = typeof raw.id === "string" ? raw.id.trim() : "";
    if (!id || seen.has(id)) id = newPresetId();
    seen.add(id);
    presets.push({
      id,
      label,
      hint: typeof raw.hint === "string" ? raw.hint.trim() : "",
      icon: PRESET_ICONS.includes(raw.icon) ? raw.icon : "sparkle",
      prompt_template: template,
    });
  }
  return presets.length ? presets : DEFAULT_PRESETS;
}

function repositoryRows(list) {
  return (Array.isArray(list) ? list : [])
    .filter((r) => r && typeof r.repository_id === "string" && r.repository_id)
    .map((r) => ({ repository_id: r.repository_id, base_branch: typeof r.base_branch === "string" ? r.base_branch : "" }));
}

// ---------- SCM links (the item's Windshift Development section) ----------

function text(value) {
  return typeof value === "string" ? value.trim() : "";
}

function linkTime(link) {
  return Date.parse(link && link.updated_at) || 0;
}

const SCP_URL = /^[\w.-]+@([^:/\s]+):(?!\/)(\S+)$/;
const REPO_URL_SCHEMES = new Set(["http:", "https:", "ssh:", "git:", "git+ssh:"]);

// normalizeRepoURL reduces a clone or web URL of a repository to
// "host/owner/name" in lower case, so https, ssh and scp-style remotes of
// the same repository compare equal. It returns "" for anything else.
export function normalizeRepoURL(raw) {
  const value = text(raw);
  if (!value) return "";
  let host;
  let path;
  const scp = SCP_URL.exec(value);
  if (scp) {
    [, host, path] = scp;
  } else {
    let url;
    try {
      url = new URL(value);
    } catch {
      return "";
    }
    if (!REPO_URL_SCHEMES.has(url.protocol)) return "";
    host = url.hostname;
    path = url.pathname;
  }
  path = path.replace(/^\/+|\/+$/g, "").replace(/\.git$/i, "").replace(/\/+$/, "");
  if (!host || !path.includes("/")) return "";
  return `${host}/${path}`.toLowerCase();
}

function normalizeHost(raw) {
  const value = text(raw);
  if (!value) return "";
  try {
    return new URL(value.includes("://") ? value : `https://${value}`).hostname.toLowerCase();
  } catch {
    return "";
  }
}

// repositoryKeys lists the identities a Kandev repository is known by: its
// remote URL and its provider host, owner and name.
function repositoryKeys(repo) {
  const keys = new Set();
  const remote = normalizeRepoURL(repo && repo.remote_url);
  if (remote) keys.add(remote);
  const owner = text(repo && repo.provider_owner).replace(/^\/+|\/+$/g, "");
  const name = text(repo && repo.provider_name).replace(/^\/+|\/+$/g, "");
  if (owner && name) {
    const provider = text(repo.provider).toLowerCase();
    const host = normalizeHost(repo.provider_host) || (provider === "" || provider === "github" ? "github.com" : "");
    if (host) keys.add(`${host}/${owner}/${name}`.toLowerCase());
  }
  return keys;
}

// linkRepoKey identifies the repository of a Windshift SCM link.
function linkRepoKey(link) {
  const fromURL = normalizeRepoURL(link.repository_url);
  if (fromURL) return fromURL;
  const host = normalizeHost(link.external_url);
  const name = text(link.repository_name).replace(/^\/+|\/+$/g, "");
  return host && name.includes("/") ? `${host}/${name}`.toLowerCase() : "";
}

// groupBranch applies the open-PR-aware rule: the most recently updated
// linked branch, unless the repository's pull requests are all finished
// (merged or closed, none open). Pull request links carry no head branch.
function groupBranch(links) {
  const pulls = links.filter((l) => l.link_type === "pull_request");
  const open = pulls.some((l) => text(l.state).toLowerCase() === "open");
  const finished = pulls.some((l) => ["merged", "closed"].includes(text(l.state).toLowerCase()));
  if (finished && !open) return "";
  const branch = links.find((l) => l.link_type === "branch" && text(l.external_id));
  return branch ? text(branch.external_id) : "";
}

// scmGroups groups links by repository, most recently active first.
function scmGroups(links) {
  const sorted = (Array.isArray(links) ? links : []).filter((l) => l && typeof l === "object").sort((a, b) => linkTime(b) - linkTime(a));
  const groups = new Map();
  for (const link of sorted) {
    const key = linkRepoKey(link);
    if (!key) continue;
    if (!groups.has(key)) groups.set(key, { key, url: "", links: [] });
    const group = groups.get(key);
    group.links.push(link);
    if (!group.url && /^https?:\/\//i.test(text(link.repository_url))) group.url = text(link.repository_url);
  }
  return [...groups.values()].map((g) => ({ ...g, branch: groupBranch(g.links) }));
}

// matchRepository finds the workspace repository for a link group. Like
// Kandev's own launchers, a provider-backed repository beats a local clone.
function matchRepository(repositories, key, used) {
  let best = null;
  let bestRank = Infinity;
  for (const repo of repositories) {
    if (!repo || !repo.id || used.has(repo.id) || !repositoryKeys(repo).has(key)) continue;
    const rank = (repo.source_type || "local") === "local" ? 1 : 0;
    if (rank < bestRank) {
      best = repo;
      bestRank = rank;
    }
  }
  return best;
}

// scmPrefill turns an item's SCM links into create-dialog repositories: a
// row per linked workspace repository, or, when none is in the workspace,
// the most recently active repository as a remote URL (the dialog seeds
// only one, and remote mode replaces workspace rows).
export function scmPrefill(links, repositories) {
  const repos = Array.isArray(repositories) ? repositories : [];
  const rows = [];
  const used = new Set();
  const unmatched = [];
  for (const group of scmGroups(links)) {
    const repo = matchRepository(repos, group.key, used);
    if (!repo) {
      unmatched.push(group);
      continue;
    }
    used.add(repo.id);
    rows.push({ repository_id: repo.id, base_branch: group.branch });
  }
  if (rows.length) return { rows, checkoutBranch: rows[0].base_branch || undefined, remoteUrl: undefined };
  const remote = unmatched.find((g) => g.url);
  if (remote) return { rows, checkoutBranch: remote.branch || undefined, remoteUrl: remote.url };
  return { rows, checkoutBranch: undefined, remoteUrl: undefined };
}

const MAX_DEVELOPMENT_LINES = 10;
const PULL_STATE_ORDER = { open: 0, merged: 1, closed: 2 };
const LINK_TYPE_ORDER = { pull_request: 0, branch: 1, commit: 2 };

function developmentLine(link) {
  const repo = text(link.repository_name);
  const id = text(link.external_id);
  const title = text(link.title).split("\n")[0].trim();
  const url = text(link.external_url);
  let line;
  if (link.link_type === "pull_request") {
    const state = text(link.state).toLowerCase();
    line = `Pull request ${repo}#${id}${state ? ` (${state})` : ""}`;
  } else if (link.link_type === "branch") {
    line = `Branch ${id}${repo ? ` (${repo})` : ""}`;
  } else {
    line = `Commit ${id.slice(0, 7)}${repo ? ` (${repo})` : ""}`;
  }
  if (title && link.link_type !== "branch") line += `: ${title}`;
  if (url) line += `: ${url}`;
  return `- ${line}`;
}

// developmentSection lists an item's pull requests (open first), branches
// and commits for the task description.
export function developmentSection(links) {
  const known = (Array.isArray(links) ? links : []).filter((l) => l && Object.hasOwn(LINK_TYPE_ORDER, l.link_type) && text(l.external_id));
  if (!known.length) return "";
  const stateRank = (state) => (Object.hasOwn(PULL_STATE_ORDER, state) ? PULL_STATE_ORDER[state] : 3);
  const rank = (l) => (l.link_type === "pull_request" ? stateRank(text(l.state).toLowerCase()) : 0);
  const ordered = [...known].sort(
    (a, b) => LINK_TYPE_ORDER[a.link_type] - LINK_TYPE_ORDER[b.link_type] || rank(a) - rank(b) || linkTime(b) - linkTime(a),
  );
  const lines = ordered.slice(0, MAX_DEVELOPMENT_LINES).map(developmentLine);
  if (ordered.length > MAX_DEVELOPMENT_LINES) lines.push(`- … and ${ordered.length - MAX_DEVELOPMENT_LINES} more`);
  return `Development:\n${lines.join("\n")}`;
}

// buildDialogValues prefills TaskCreateDialog for an item and a preset.
// Repositories come from the item's SCM links first, then from the choices
// remembered for its type (dropping ones the workspace no longer has), else
// none. All of them stay editable in the dialog.
export function buildDialogValues(draft, preset, remembered, context) {
  const template = (preset && preset.prompt_template) || "";
  const development = developmentSection(draft.scm_links);
  const parts = [];
  // Kandev limits the title; keep the whole item title in the task.
  if (draft.title_shortened && !/\{\{\s*title\s*\}\}/.test(template)) parts.push(draft.title);
  parts.push(interpolateTemplate(template, { ...draft, development }).trim());
  if (!/\{\{\s*development\s*\}\}/.test(template)) parts.push(development);
  parts.push(`Windshift: [${draft.key}](${draft.url})`);
  const workspaceRepositories = (context && context.repositories) || [];
  const known = new Set(workspaceRepositories.map((r) => r.id));
  const rememberedRows = repositoryRows(remembered).filter((r) => known.has(r.repository_id));
  const values = { title: draft.task_title, description: parts.filter(Boolean).join("\n\n") };
  const scm = scmPrefill(draft.scm_links, workspaceRepositories);
  if (!scm.rows.length && scm.remoteUrl) {
    values.remoteUrl = scm.remoteUrl;
    if (scm.checkoutBranch) values.checkoutBranch = scm.checkoutBranch;
    return values;
  }
  let repositories = rememberedRows;
  if (scm.rows.length) {
    // A linked repository without a usable branch keeps its remembered one.
    const rememberedBranch = new Map(rememberedRows.map((r) => [r.repository_id, r.base_branch]));
    repositories = scm.rows.map((r) => ({ ...r, base_branch: r.base_branch || rememberedBranch.get(r.repository_id) || "" }));
    if (scm.checkoutBranch) values.checkoutBranch = scm.checkoutBranch;
  }
  if (repositories.length) {
    values.repositories = repositories;
    // Hosts that predate multi-repository prefill read the first one.
    values.repositoryId = repositories[0].repository_id;
    if (repositories[0].base_branch) values.branch = repositories[0].base_branch;
  }
  return values;
}

function launchRecord(record, windshiftWorkspaceId) {
  return record && record.v === LAUNCH_VERSION && record.windshift_workspace_id === windshiftWorkspaceId ? record : null;
}

// rememberedRepositories returns the repositories last used for an item type
// in a Windshift workspace, or the last ones used for any type.
export function rememberedRepositories(record, windshiftWorkspaceId, typeName) {
  const current = launchRecord(record, windshiftWorkspaceId);
  if (!current) return [];
  const byType = current.by_type && typeof current.by_type === "object" ? current.by_type : {};
  if (typeName && Object.prototype.hasOwnProperty.call(byType, typeName)) return repositoryRows(byType[typeName]);
  return repositoryRows(current.default);
}

// rememberLaunch records the repositories of a task created from an item.
export function rememberLaunch(record, windshiftWorkspaceId, typeName, task) {
  const current = launchRecord(record, windshiftWorkspaceId);
  const rows = repositoryRows(task && task.repositories);
  const byType = { ...((current && current.by_type) || {}) };
  if (typeName) byType[typeName] = rows;
  return { v: LAUNCH_VERSION, windshift_workspace_id: windshiftWorkspaceId, default: rows, by_type: byType };
}

// Lucide icon names Windshift uses for item types and priorities, drawn as
// simple 24x24 strokes. Unknown names render a colored dot instead.
const ICON_PATHS = {
  bug: "M9 7a3 3 0 0 1 6 0v1H9z M6 10h12v4a6 6 0 0 1-12 0z M12 10v10 M3 13h3 M18 13h3 M5 7l2 2 M19 7l-2 2 M5 20l2-2 M19 20l-2-2",
  "book-open": "M2 5h6a4 4 0 0 1 4 4v11a3 3 0 0 0-3-3H2z M22 5h-6a4 4 0 0 0-4 4v11a3 3 0 0 1 3-3h7z",
  bookmark: "M6 3h12v18l-6-4-6 4z",
  "check-square": "M4 4h16v16H4z M8 12l3 3 5-6",
  "square-check": "M4 4h16v16H4z M8 12l3 3 5-6",
  "circle-check": "M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18z M8 12l3 3 5-6",
  zap: "M13 2L4 14h7l-1 8 9-12h-7z",
  layers: "M12 3L2 8l10 5 10-5z M2 13l10 5 10-5 M2 17l10 5 10-5",
  "file-text": "M6 2h8l4 4v16H6z M14 2v4h4 M9 13h6 M9 17h6",
  "git-branch": "M6 3v12 M18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6z M6 21a3 3 0 1 0 0-6 3 3 0 0 0 0 6z M18 9a9 9 0 0 1-9 9",
  flame: "M12 2c1 4 6 6 6 12a6 6 0 0 1-12 0c0-3 2-5 3-7 0 2 1 3 2 3 0-3 0-6 1-8z",
  circle: "M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18z",
  "chevron-up": "M6 15l6-6 6 6",
  "chevrons-up": "M7 11l5-5 5 5 M7 18l5-5 5 5",
  "chevron-down": "M6 9l6 6 6-6",
  "chevrons-down": "M7 6l5 5 5-5 M7 13l5 5 5-5",
  "arrow-up": "M12 19V5 M5 12l7-7 7 7",
  "arrow-down": "M12 5v14 M19 12l-7 7-7-7",
  minus: "M5 12h14",
  equal: "M5 9h14 M5 15h14",
  "alert-triangle": "M12 3L2 21h20z M12 9v5 M12 17v.5",
  "triangle-alert": "M12 3L2 21h20z M12 9v5 M12 17v.5",
};

function iconKey(name) {
  return String(name || "").trim().replace(/([a-z0-9])([A-Z])/g, "$1-$2").replace(/[\s_]+/g, "-").toLowerCase();
}

// makeWindshiftIcon is the plugin's own mark: a ring broken by wind
// strokes, in currentColor so it follows the host theme.
export function makeWindshiftIcon(host) {
  const h = host.jsx;
  return function WindshiftIcon({ className, ...rest }) {
    return h(
      "svg",
      {
        ...rest,
        className,
        viewBox: "0 0 24 24",
        fill: "none",
        stroke: "currentColor",
        strokeWidth: 2,
        strokeLinecap: "round",
        strokeLinejoin: "round",
        "aria-hidden": rest["aria-hidden"] ?? "true",
      },
      h("path", { d: "M20.5 9.5A9 9 0 0 0 5.6 5.7" }),
      h("path", { d: "M3.5 14.5a9 9 0 0 0 14.9 3.8" }),
      h("path", { d: "M3 9.5h9a2.5 2.5 0 1 0-2.5-2.5" }),
      h("path", { d: "M5 13h13.5a2.5 2.5 0 1 1-2.5 2.5" }),
    );
  };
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
//
// It also holds the unsaved on/off choice (the draft) per workspace. Every
// switch for a workspace shows the same draft, so the settings page's card
// and header switches move together and one Save writes the flag once.
export function makeEnabledStore(host) {
  const values = new Map();
  const drafts = new Map();
  const saving = new Map();
  const savedListeners = new Set();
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
    // A draft the saved value has caught up with is no longer a change.
    if (drafts.get(workspaceId) === value) drafts.delete(workspaceId);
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

  function notify() {
    listeners.forEach((fn) => fn());
  }

  // getDraft is the unsaved choice, else the saved value.
  function getDraft(workspaceId) {
    return drafts.has(workspaceId) ? drafts.get(workspaceId) : values.get(workspaceId) === true;
  }

  function setDraft(workspaceId, enabled) {
    if (!workspaceId) return;
    // While a save runs the saved value is about to change, so any flip is
    // kept as a draft and compared once the save lands.
    if (!saving.has(workspaceId) && enabled === (values.get(workspaceId) === true)) drafts.delete(workspaceId);
    else drafts.set(workspaceId, enabled === true);
    notify();
  }

  function clearDraft(workspaceId) {
    if (drafts.delete(workspaceId)) notify();
  }

  function endSave(workspaceId) {
    if (saving.get(workspaceId) > 1) saving.set(workspaceId, saving.get(workspaceId) - 1);
    else saving.delete(workspaceId);
  }

  // save writes the flag through settings.enable, which only administrators
  // may call; a rejection propagates to the caller (the host Save bar or
  // the immediate switch) and leaves the saved value as is.
  async function save(workspaceId, enabled) {
    saving.set(workspaceId, (saving.get(workspaceId) || 0) + 1);
    let result;
    try {
      result = await host.api.invokeAction("settings.enable", { workspaceId, body: { enabled } });
    } catch (err) {
      endSave(workspaceId);
      // Nothing changed, so a flip back to the saved value is no draft.
      if (!saving.has(workspaceId) && drafts.get(workspaceId) === (values.get(workspaceId) === true)) {
        drafts.delete(workspaceId);
        notify();
      }
      throw err;
    }
    endSave(workspaceId);
    const saved = !!result && result.enabled === true;
    set(workspaceId, saved);
    // A flip made while the save ran is a newer choice: keep it as the draft.
    if (drafts.get(workspaceId) === saved) drafts.delete(workspaceId);
    notify();
    savedListeners.forEach((fn) => fn(workspaceId, result));
    return result;
  }

  // onSaved lets the settings page apply what settings.enable returned,
  // whichever switch saved it.
  function onSaved(fn) {
    savedListeners.add(fn);
    return () => savedListeners.delete(fn);
  }

  // useDraft returns { enabled, dirty, known } for a workspace's switches.
  function useDraft(workspaceId) {
    const enabled = host.React.useSyncExternalStore(subscribe, () => getDraft(workspaceId));
    const dirty = host.React.useSyncExternalStore(subscribe, () => drafts.has(workspaceId));
    const known = useEnabled(workspaceId) !== undefined;
    return { enabled, dirty, known };
  }

  // useEnabled returns true/false, or undefined while the first read runs.
  function useEnabled(workspaceId) {
    const value = host.React.useSyncExternalStore(subscribe, () => values.get(workspaceId));
    host.React.useEffect(() => ensure(workspaceId), [workspaceId]);
    return value;
  }

  return { get, set, refresh, ensure, subscribe, useEnabled, getDraft, setDraft, clearDraft, save, onSaved, useDraft };
}

// ---------- Enable switches ----------

// makeEnableSwitchKit builds the per-workspace on/off switch used on the
// Integrations card, in the settings page header and in its Windshift card.
// With the host's Save bar (useSettingsSaveContributor) a switch only edits
// the store's shared draft; one contributor per page saves it on the
// native Save, like the built-in integrations. Older hosts save at once.
// The UI cannot tell administrators apart: settings.enable is admin-only
// and the Save bar (or a toast) reports a rejection.
function makeEnableSwitchKit(host, store) {
  const h = host.jsx;
  const ui = host.ui;
  const hasSaveBar = typeof host.useSettingsSaveContributor === "function";

  // ImmediateSwitch saves on change and reverts on failure.
  function ImmediateSwitch({ id, enabled, disabled, persist }) {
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
    return h(ui.Switch, { id, "aria-label": ENABLE_LABEL, checked: value, disabled: disabled || busy, onCheckedChange: change });
  }

  function EnabledSwitch({ workspaceId, id }) {
    const draft = store.useDraft(workspaceId);
    if (!hasSaveBar) {
      return h(ImmediateSwitch, { id, enabled: draft.enabled, disabled: !draft.known, persist: (next) => store.save(workspaceId, next) });
    }
    return h(ui.Switch, {
      id,
      "aria-label": ENABLE_LABEL,
      checked: draft.enabled,
      disabled: !draft.known,
      "data-settings-dirty": draft.dirty,
      "data-settings-dirty-level": "container",
      onCheckedChange: (next) => store.setDraft(workspaceId, next),
    });
  }

  // useEnabledSaveContributor registers a workspace's draft with the host
  // Save bar. Call it once per page, from one component only. Nothing can
  // save the draft once that component unmounts or changes workspace, so
  // it is dropped then, as the host's own drafted switches lose theirs.
  function useEnabledSaveContributor(workspaceId) {
    const draft = store.useDraft(workspaceId);
    host.React.useEffect(() => () => store.clearDraft(workspaceId), [workspaceId]);
    if (!hasSaveBar) return;
    host.useSettingsSaveContributor({
      id: `windshift-enabled-${workspaceId || "none"}`,
      revision: Number(draft.enabled),
      isDirty: !!workspaceId && draft.dirty,
      save: async () => {
        if (workspaceId) await store.save(workspaceId, store.getDraft(workspaceId));
      },
      discard: () => store.clearDraft(workspaceId),
    });
  }

  return { EnabledSwitch, useEnabledSaveContributor };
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

  function Select({ id, value, onChange, options, disabled, label, title, className }) {
    return h(
      "select",
      { id, "aria-label": label, title, className: className || SELECT_CLASS, value: String(value), disabled, onChange: (e) => onChange(e.target.value) },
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
  function StatusBadge({ name, color, className, icon }) {
    if (!name) return null;
    const hex = safeColor(color);
    if (!hex) return h(ui.Badge, { variant: "secondary", className }, icon || null, name);
    return h(
      "span",
      {
        "data-color": hex,
        className: `inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium ${className || ""}`.trim(),
        style: { borderColor: `${hex}66`, backgroundColor: `${hex}1f` },
      },
      icon || h("span", { "aria-hidden": "true", className: "inline-block size-2 shrink-0 rounded-full", style: { backgroundColor: hex } }),
      name,
    );
  }

  // CatalogIcon draws an item type or priority icon (a Lucide name) in its
  // color; unknown names fall back to a colored dot, or nothing.
  function CatalogIcon({ name, color, label, className }) {
    const d = ICON_PATHS[iconKey(name)];
    const hex = safeColor(color);
    if (!d) {
      if (!hex) return null;
      return h("span", { "aria-hidden": "true", className: "inline-block size-2 shrink-0 rounded-full", style: { backgroundColor: hex } });
    }
    return h(
      "svg",
      {
        viewBox: "0 0 24 24", fill: "none", stroke: hex || "currentColor", strokeWidth: 2, strokeLinecap: "round", strokeLinejoin: "round",
        className: className || "size-3.5 shrink-0",
        ...(label ? { role: "img", "aria-label": label } : { "aria-hidden": "true" }),
      },
      h("path", { d }),
    );
  }

  return { h, ui, Field, Select, Toggle, ErrorBox, StatusBadge, CatalogIcon };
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
  const switches = makeEnableSwitchKit(host, store);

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
        // A new workspace keeps the blank defaults, except the time source
        // the backend suggests (Agent turns once it is available).
        setDraft(result.configured ? { ...base, ...result.settings } : { ...base, time_source: result.settings?.time_source || base.time_source });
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

    // A switch (card or header) saved the flag: apply the returned settings.
    host.React.useEffect(
      () => store.onSaved((savedWorkspaceId, result) => {
        if (savedWorkspaceId === workspaceId && result) apply(result);
      }),
      [workspaceId, apply],
    );

    return { action, loaded, draft, setDraft, lookups, setLookups, apply, reload };
  }

  // EnableCard holds the per-workspace on/off toggle. Its switch shares the
  // header switch's draft; the page registers the one Save-bar contributor.
  function EnableCard({ workspaceId }) {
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
            h(ui.Label, { htmlFor: "windshift-enabled" }, ENABLE_LABEL),
            h("p", { className: "text-muted-foreground text-xs" }, "Off hides Windshift in this workspace. Saved settings are kept."),
          ),
          h(switches.EnabledSwitch, { workspaceId, id: "windshift-enabled" }),
        ),
      ),
    );
  }

  function ConnectionSection({ state, token, setToken, removeServiceToken, setRemoveServiceToken, clientSecret, setClientSecret }) {
    const { draft, setDraft, lookups, setLookups, action, loaded } = state;
    const perUser = isPerUserMode(draft.auth_mode);
    const mode = AUTH_MODES.find((m) => m.value === draft.auth_mode) || AUTH_MODES[0];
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
      h(Field, { id: "windshift-auth-mode", label: "Connection mode", hint: mode.hint },
        h(Select, { id: "windshift-auth-mode", label: "Connection mode", value: draft.auth_mode || "shared", options: AUTH_MODES, onChange: set("auth_mode") })),
      h(Field, { id: "windshift-url", label: "Windshift URL" },
        h(ui.Input, { id: "windshift-url", type: "url", value: draft.base_url, placeholder: "https://windshift.example.com", onChange: (e) => set("base_url")(e.target.value) })),
      h(Field, {
        id: "windshift-token",
        label: perUser ? "Service token (optional)" : "API token",
        hint: perUser
          ? "Used for automatic close and booking when a task's owner has not connected, and to check these settings. Without one, connect your own account under Your Windshift connection first. Same scopes as below."
          : "Needs items:read, items:write, workspaces:read, time:read and time:write; users:read is optional and lets the item browser filter by person. Stored encrypted for this workspace only.",
      },
        h(ui.Input, { id: "windshift-token", type: "password", autoComplete: "off", value: token, disabled: perUser && removeServiceToken, placeholder: loaded && loaded.token_set ? "Stored. Leave empty to keep it." : "crw_…", onChange: (e) => setToken(e.target.value) })),
      draft.auth_mode === "user_oauth" ? h(OAuthClientFields, { state, clientSecret, setClientSecret }) : null,
      perUser && loaded && loaded.token_set
        ? h(Toggle, { id: "windshift-remove-service-token", label: "Remove the stored service token", hint: "Automatic close and booking then only act as the task's owner.", checked: removeServiceToken, onChange: setRemoveServiceToken })
        : null,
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

  // OAuthClientFields is the OAuth client a Windshift administrator
  // registered for Kandev, and the redirect address to register.
  function OAuthClientFields({ state, clientSecret, setClientSecret }) {
    const { draft, setDraft, loaded } = state;
    return h(
      "div",
      { className: "grid gap-4 rounded-md border p-3" },
      h("p", { className: "text-muted-foreground text-xs" },
        "In Windshift, an administrator opens Settings, then OAuth clients, and creates a client for Kandev with the redirect address below and the scopes items:read, items:write, workspaces:read, time:read, time:write and users:read. ",
        h("a", { href: OAUTH_SETUP_GUIDE, target: "_blank", rel: "noopener noreferrer", className: "underline" }, "Setup guide")),
      h(Field, { id: "windshift-oauth-redirect", label: "Redirect address", hint: "Register exactly this address with the Windshift OAuth client." },
        h(ui.Input, { id: "windshift-oauth-redirect", readOnly: true, value: oauthRedirectURI(host), onFocus: (e) => e.target.select?.() })),
      h(Field, { id: "windshift-oauth-client-id", label: "OAuth client id" },
        h(ui.Input, { id: "windshift-oauth-client-id", autoComplete: "off", value: draft.oauth_client_id || "", onChange: (e) => setDraft((d) => ({ ...d, oauth_client_id: e.target.value })) })),
      h(Field, { id: "windshift-oauth-client-secret", label: "OAuth client secret", hint: "Stored encrypted for this workspace only." },
        h(ui.Input, { id: "windshift-oauth-client-secret", type: "password", autoComplete: "off", value: clientSecret, placeholder: loaded && loaded.oauth_secret_set ? "Stored. Leave empty to keep it." : "", onChange: (e) => setClientSecret(e.target.value) })),
    );
  }

  function AutomationSection({ state }) {
    const { draft, setDraft, lookups, loaded } = state;
    const sourceIssues = loaded && loaded.source_issues;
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
      sourceIssues && !sourceIssues.available && sourceIssues.reason
        ? h("p", { className: "text-xs text-amber-600" }, `Other Kandev features cannot use linked Windshift items yet. ${sourceIssues.reason}`)
        : null,
    );
  }

  function TimeSection({ state }) {
    const { draft, setDraft, lookups, loaded } = state;
    const turns = (loaded && loaded.turns) || { available: false };
    const set = (key) => (value) => setDraft((d) => ({ ...d, [key]: value }));
    const projectOptions = [{ value: 0, label: "Use the item's time project" }].concat(lookups.projects.map((p) => ({ value: p.id, label: p.name })));
    return h(
      "div",
      { className: "grid gap-4" },
      h(Field, { id: "windshift-time-source", label: "Time source", hint: "Agent turns book each turn's running time and leave out the gaps between turns. Waits for approval inside a turn are counted." },
        h(Select, { id: "windshift-time-source", value: draft.time_source, onChange: set("time_source"), options: [
          { value: "sessions", label: "Sessions (start to end)" },
          { value: "turns", label: "Agent turns (active time only)" },
        ] })),
      draft.time_source === "turns" && !turns.available
        ? h("p", { className: "text-xs text-amber-600" }, `${turns.reason || "Agent turns are not available."} Sessions are used until then.`)
        : null,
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

  function Footer({ state, token, setToken, removeServiceToken, setRemoveServiceToken, clientSecret, setClientSecret }) {
    const { action, draft, loaded, apply } = state;
    async function save() {
      // The redirect address is the one shown to the administrator.
      const saved = draft.auth_mode === "user_oauth" ? { ...draft, oauth_redirect_uri: oauthRedirectURI(host) } : draft;
      const body = buildSettingsPayload(saved, token, { removeServiceToken: isPerUserMode(draft.auth_mode) && removeServiceToken, oauthClientSecret: clientSecret });
      const result = await action.run("settings.save", { workspaceId: state.workspaceId, body });
      if (result) {
        setToken("");
        setRemoveServiceToken(false);
        setClientSecret("");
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

  // PresetsSection edits the user's "+ Task" presets. They are the user's
  // own (host.storage), so this saves separately from the admin-only
  // connection settings above.
  function PresetsSection() {
    const stored = usePresets(host);
    const [draft, setDraft] = host.React.useState(stored.presets);
    const [error, setError] = host.React.useState("");
    const [saving, setSaving] = host.React.useState(false);
    host.React.useEffect(() => setDraft(stored.presets), [stored.presets]);

    const update = (index, key, value) => setDraft((list) => list.map((p, i) => (i === index ? { ...p, [key]: value } : p)));
    const move = (index, delta) =>
      setDraft((list) => {
        const next = list.slice();
        const [preset] = next.splice(index, 1);
        next.splice(index + delta, 0, preset);
        return next;
      });
    const remove = (index) => setDraft((list) => list.filter((_, i) => i !== index));
    const add = () => setDraft((list) => list.concat({ id: newPresetId(), label: "", hint: "", icon: "sparkle", prompt_template: "" }));

    async function save() {
      if (draft.length === 0 || draft.some((p) => !String(p.label).trim() || !String(p.prompt_template).trim())) {
        setError("Each preset needs a name and a prompt.");
        return;
      }
      setError("");
      setSaving(true);
      try {
        const persisted = await stored.save(draft);
        if (persisted) host.toast?.success?.("Task presets saved");
        else host.toast?.error?.("Kandev did not store your presets; they are kept for this browser session only.");
      } finally {
        setSaving(false);
      }
    }

    // Edits made before the stored presets arrive would be overwritten.
    if (!stored.ready) return h("p", { className: "text-muted-foreground text-sm" }, "Loading…");
    const iconOptions = PRESET_ICONS.map((name) => ({ value: name, label: name[0].toUpperCase() + name.slice(1) }));
    return h(
      "div",
      { className: "grid gap-4" },
      h("p", { className: "text-muted-foreground text-xs" },
        "Placeholders: {{key}}, {{title}}, {{url}}, {{description}} and {{development}} (linked pull requests, branches and commits; added below the prompt when not used). The Windshift link is always added below the prompt."),
      draft.map((preset, index) => {
        const n = index + 1;
        const name = preset.label || `preset ${n}`;
        return h(
          "div",
          { key: preset.id, className: "grid gap-2 rounded-md border p-3" },
          h(
            "div",
            { className: "grid gap-2 md:grid-cols-[1fr_1fr_10rem]" },
            h(ui.Input, { "aria-label": `Preset ${n} name`, placeholder: "Name", value: preset.label, onChange: (e) => update(index, "label", e.target.value) }),
            h(ui.Input, { "aria-label": `Preset ${n} hint`, placeholder: "Hint", value: preset.hint, onChange: (e) => update(index, "hint", e.target.value) }),
            h(Select, { label: `Preset ${n} icon`, value: preset.icon, options: iconOptions, onChange: (v) => update(index, "icon", v) }),
          ),
          h(ui.Textarea, { "aria-label": `Preset ${n} prompt`, rows: 4, value: preset.prompt_template, onChange: (e) => update(index, "prompt_template", e.target.value) }),
          h(
            "div",
            { className: "flex flex-wrap gap-2" },
            h(ui.Button, { size: "sm", variant: "ghost", disabled: index === 0, "aria-label": `Move ${name} up`, onClick: () => move(index, -1) }, "↑"),
            h(ui.Button, { size: "sm", variant: "ghost", disabled: index === draft.length - 1, "aria-label": `Move ${name} down`, onClick: () => move(index, 1) }, "↓"),
            h(ui.Button, { size: "sm", variant: "ghost", "aria-label": `Remove ${name}`, onClick: () => remove(index) }, "Remove"),
          ),
        );
      }),
      error ? h(ErrorBox, { message: error }) : null,
      h(
        "div",
        { className: "flex flex-wrap gap-2" },
        h(ui.Button, { variant: "outline", size: "sm", onClick: add }, "Add preset"),
        h(ui.Button, { size: "sm", onClick: save, disabled: saving }, saving ? "Saving…" : "Save presets"),
        h(ui.Button, { variant: "ghost", size: "sm", onClick: () => setDraft(DEFAULT_PRESETS) }, "Reset to defaults"),
      ),
    );
  }

  // TokenConnection lets a user save or remove their own Windshift API
  // token in a per-user token workspace.
  function TokenConnection({ workspaceId, connection }) {
    const action = useAction(host);
    const [token, setToken] = host.React.useState("");
    const { conn, setConn } = connection;
    async function save() {
      const result = await action.run("me.token.save", { workspaceId, body: { token: token.trim() } });
      if (result) {
        setToken("");
        setConn(result);
        host.toast?.success?.("Your Windshift token is saved");
      }
    }
    async function disconnect() {
      const result = await action.run("me.disconnect", { workspaceId });
      if (result) setConn(result);
    }
    return h(
      "div",
      { className: "grid gap-3" },
      h("p", { className: "text-sm" }, conn.connected ? `Connected as ${conn.name || "your Windshift user"}.` : "Not connected. Browsing Windshift and acting on items here needs your own API token."),
      h(Field, {
        id: "windshift-my-token",
        label: conn.connected ? "Replace your API token" : "Your API token",
        hint: "In Windshift, open your profile, then API tokens. Create a token with items:read, items:write, workspaces:read, time:read and time:write (users:read is optional) and paste it here. Only you can use it.",
      },
        h(ui.Input, { id: "windshift-my-token", "aria-label": "Your Windshift API token", type: "password", autoComplete: "off", placeholder: "crw_…", value: token, onChange: (e) => setToken(e.target.value) })),
      action.error ? h(ErrorBox, { message: action.error }) : null,
      h(
        "div",
        { className: "flex flex-wrap gap-2" },
        h(ui.Button, { size: "sm", onClick: save, disabled: action.busy || !token.trim() }, "Save my token"),
        conn.connected ? h(ui.Button, { size: "sm", variant: "outline", onClick: disconnect, disabled: action.busy }, "Disconnect my account") : null,
      ),
    );
  }

  // OAuthConnection lets a user connect through Windshift sign-in. The
  // sign-in runs in a new tab; Windshift sends it back to Kandev, which
  // keeps the tokens. With an OAuth token Windshift's own user is the agent
  // it issued the token to, so the user also chooses who Me is.
  function OAuthConnection({ workspaceId, connection }) {
    const action = useAction(host);
    const [waiting, setWaiting] = host.React.useState(false);
    const { conn, setConn } = connection;
    const refresh = host.React.useCallback(async () => {
      const result = await action.run("me.connection.get", { workspaceId });
      if (result) {
        setConn(result);
        if (result.connected) setWaiting(false);
      }
    }, [workspaceId]);
    // Coming back from the sign-in tab refreshes the status.
    host.React.useEffect(() => {
      const win = globalThis.window;
      if (!waiting || !win || typeof win.addEventListener !== "function") return undefined;
      win.addEventListener("focus", refresh);
      return () => win.removeEventListener("focus", refresh);
    }, [waiting, refresh]);
    async function connect() {
      const result = await action.run("me.oauth.start", { workspaceId });
      if (!result || !result.authorize_url) return;
      const win = globalThis.window;
      if (win && typeof win.open === "function") win.open(result.authorize_url, "_blank", "noopener,noreferrer");
      setWaiting(true);
    }
    async function disconnect() {
      const result = await action.run("me.disconnect", { workspaceId });
      if (result) setConn(result);
    }
    if (!conn.oauth_ready && !conn.connected) {
      return h("p", { className: "text-muted-foreground text-sm" }, "Windshift sign-in is not set up yet. Ask a Kandev administrator to finish the OAuth setup in the Connection section.");
    }
    return h(
      "div",
      { className: "grid gap-3" },
      h("p", { className: "text-sm" }, conn.connected
        ? `Connected as ${conn.name || "your Windshift agent"}. Windshift shows your changes as this agent.`
        : "Not connected. Browsing Windshift and acting on items here needs your Windshift sign-in."),
      waiting && !conn.connected ? h("p", { className: "text-muted-foreground text-xs" }, "Finish signing in in the new tab, then come back here.") : null,
      action.error ? h(ErrorBox, { message: action.error }) : null,
      h(
        "div",
        { className: "flex flex-wrap gap-2" },
        h(ui.Button, { size: "sm", onClick: connect, disabled: action.busy || !conn.oauth_ready }, conn.connected ? "Reconnect" : "Connect Windshift"),
        waiting && !conn.connected ? h(ui.Button, { size: "sm", variant: "outline", onClick: refresh, disabled: action.busy }, "I have signed in") : null,
        conn.connected ? h(ui.Button, { size: "sm", variant: "outline", onClick: disconnect, disabled: action.busy }, "Disconnect my account") : null,
      ),
      conn.connected ? h(MeSection, { workspaceId, who: "your OAuth agent" }) : null,
    );
  }

  // MyConnectionSection is the user's own part of the settings: who Me is
  // with a shared token, or their own credential in a per-user workspace.
  function MyConnectionSection({ workspaceId }) {
    const connection = useMyConnection(host, workspaceId);
    if (!connection.ready) return h("p", { className: "text-muted-foreground text-sm" }, "Loading…");
    if (connection.conn.auth_mode === "user_token") return h(TokenConnection, { workspaceId, connection });
    if (connection.conn.auth_mode === "user_oauth") return h(OAuthConnection, { workspaceId, connection });
    return h(MeSection, { workspaceId });
  }

  // MeSection lets each user choose the Windshift user "Me" stands for in
  // this workspace. It is optional: without a choice Me is the token's own
  // Windshift user, who is the token owner, or with OAuth the agent.
  function MeSection({ workspaceId, who = "the token owner" }) {
    const facets = useFacets(host, workspaceId, "configured");
    const choice = useMeIdentity(host, workspaceId);
    const ownerName = facets && facets.me && facets.me.name;
    const owner = ownerName ? `${who} (${ownerName})` : who;
    const bare = who.replace(/^the /, "");
    const Who = bare.charAt(0).toUpperCase() + bare.slice(1);
    if (!facets || !choice.ready) return h("p", { className: "text-muted-foreground text-sm" }, `Me shows ${who}'s items until you choose your Windshift user.`);
    if (facets.users_available === false) {
      return h(
        "p",
        { className: "text-muted-foreground text-sm" },
        `Me shows ${who}'s items: ${owner}. Add the users:read scope to choose your own Windshift user.`,
      );
    }
    const identity = normalizeMeIdentity(choice.stored, facets.base_url);
    const users = facets.users || [];
    const options = [{ value: "", label: ownerName ? `${Who} (${ownerName})` : Who }].concat(users.map((u) => ({ value: String(u.id), label: u.name })));
    if (identity && !users.some((u) => u.id === identity.id)) options.push({ value: String(identity.id), label: `${identity.name || "Chosen person"} (no longer listed)` });

    async function choose(value) {
      const user = users.find((u) => String(u.id) === value);
      const record = value && user ? { v: ME_VERSION, base_url: facets.base_url, id: user.id, name: user.name } : null;
      const persisted = await choice.save(record);
      if (!persisted) host.toast?.error?.("Kandev did not store your choice; it is kept for this browser session only.");
    }

    return h(
      Field,
      { id: "windshift-me", label: "Your Windshift user", hint: `Only for you. Me in the item browser and task panel shows this person's items; without a choice it shows ${owner}'s.` },
      h(Select, { id: "windshift-me", label: "Your Windshift user", value: identity ? String(identity.id) : "", options, onChange: choose }),
    );
  }

  return function WindshiftSettings({ workspaceId }) {
    const base = useWorkspaceSettings(workspaceId);
    switches.useEnabledSaveContributor(workspaceId);
    const state = { ...base, workspaceId };
    const [token, setToken] = host.React.useState("");
    const [removeServiceToken, setRemoveServiceToken] = host.React.useState(false);
    const [clientSecret, setClientSecret] = host.React.useState("");
    const tokenState = { token, setToken, removeServiceToken, setRemoveServiceToken, clientSecret, setClientSecret };
    if (!workspaceId) return h("p", null, "Choose a workspace to configure Windshift.");
    if (!base.loaded && base.action.error) return h(ErrorBox, { message: base.action.error, onRetry: base.reload });
    if (!base.loaded) return h("p", { className: "text-muted-foreground text-sm" }, "Loading…");
    const section = (title, description, body) =>
      h(ui.Card, null, h(ui.CardHeader, null, h(ui.CardTitle, null, title), h(ui.CardDescription, null, description)), h(ui.CardContent, null, body));
    // Disabled: only the toggle, with no health or error messages.
    if (!base.loaded.enabled) return h("div", { className: "grid gap-4" }, h(EnableCard, { workspaceId }));
    return h(
      "div",
      { className: "grid gap-4" },
      h(EnableCard, { workspaceId }),
      h(HealthBanner, { loaded: base.loaded }),
      base.action.error ? h(ErrorBox, { message: base.action.error }) : null,
      section("Connection", "These settings apply to this Kandev workspace only.", h(ConnectionSection, { state, ...tokenState })),
      section("Automation", "What happens when a linked Kandev task completes.", h(AutomationSection, { state })),
      section("Time booking", "How agent time is measured and rounded.", h(TimeSection, { state })),
      h(Footer, { state, ...tokenState }),
      section("Your Windshift connection", "Only for you, in this workspace.", h(MyConnectionSection, { workspaceId })),
      section("Task presets", "Your own presets for the + Task menu, used in every workspace.", h(PresetsSection)),
    );
  };
}

// ---------- Per-user storage ----------

const LAUNCH_KEY = "launch.last";
const PRESETS_SCOPE = ["instance", "user", "task.presets"];

function sessionStore() {
  try {
    return globalThis.sessionStorage || null;
  } catch {
    return null;
  }
}

function sessionKey(scope, scopeId, key) {
  return `windshift:${scope}:${scopeId}:${key}`;
}

function readSessionValue(scope, scopeId, key) {
  try {
    const raw = sessionStore() && sessionStore().getItem(sessionKey(scope, scopeId, key));
    return raw ? JSON.parse(raw) : null;
  } catch {
    return null;
  }
}

// readUserValue reads a per-user value from host.storage, falling back to
// sessionStorage when the host has no storage or it fails. It never throws.
async function readUserValue(host, scope, scopeId, key) {
  const storage = host.storage && typeof host.storage.get === "function" ? host.storage : null;
  if (!storage) return readSessionValue(scope, scopeId, key);
  try {
    const entry = await storage.get(scope, scopeId, key);
    return entry ? entry.value : readSessionValue(scope, scopeId, key);
  } catch {
    return readSessionValue(scope, scopeId, key);
  }
}

// writeUserValue keeps a copy in sessionStorage and saves it to
// host.storage. It reports whether host.storage took it, and never throws.
async function writeUserValue(host, scope, scopeId, key, value) {
  try {
    if (sessionStore()) sessionStore().setItem(sessionKey(scope, scopeId, key), JSON.stringify(value));
  } catch {
    // Private mode or quota: host.storage still has it.
  }
  const storage = host.storage && typeof host.storage.set === "function" ? host.storage : null;
  if (!storage) return false;
  try {
    await storage.set(scope, scopeId, key, value);
    return true;
  } catch {
    return false;
  }
}

// usePresets returns the user's "+ Task" presets (the defaults until they
// edit them). save writes them for every workspace.
function usePresets(host) {
  const React = host.React;
  const [state, setState] = React.useState({ presets: DEFAULT_PRESETS, ready: false });
  React.useEffect(() => {
    let alive = true;
    readUserValue(host, ...PRESETS_SCOPE).then((stored) => {
      if (alive) setState({ presets: normalizePresets(stored), ready: true });
    });
    return () => {
      alive = false;
    };
  }, []);
  const save = React.useCallback(async (presets) => {
    const record = { v: PRESETS_VERSION, presets: normalizePresets({ v: PRESETS_VERSION, presets }) };
    setState({ presets: record.presets, ready: true });
    return writeUserValue(host, ...PRESETS_SCOPE, record);
  }, []);
  return { ...state, save };
}

// ---------- Who "Me" is (#27) ----------

// Each user may choose the Windshift user "Me" stands for, per Kandev
// workspace. Without a choice "Me" is the owner of the workspace's token.
const ME_KEY = "me.identity";
const ME_VERSION = 1;

// normalizeMeIdentity reads a stored { v, base_url, id, name } choice. It
// is dropped when it was made for another Windshift URL; baseUrl is
// undefined while the URL is not known yet.
export function normalizeMeIdentity(stored, baseUrl) {
  if (!stored || typeof stored !== "object" || stored.v !== ME_VERSION) return null;
  if (!Number.isInteger(stored.id) || stored.id < 1 || typeof stored.base_url !== "string") return null;
  if (baseUrl !== undefined && stored.base_url !== baseUrl) return null;
  return { id: stored.id, name: typeof stored.name === "string" ? stored.name : "", base_url: stored.base_url };
}

// useMeIdentity reads and saves the user's "Me" choice for a workspace.
// save(null) goes back to the token owner.
function useMeIdentity(host, workspaceId) {
  const React = host.React;
  const [state, setState] = React.useState({ stored: null, ready: false });
  React.useEffect(() => {
    let alive = true;
    setState({ stored: null, ready: false });
    readUserValue(host, "workspace", workspaceId, ME_KEY).then((stored) => {
      if (alive) setState({ stored, ready: true });
    });
    return () => {
      alive = false;
    };
  }, [workspaceId]);
  const save = React.useCallback(
    async (record) => {
      setState({ stored: record, ready: true });
      return writeUserValue(host, "workspace", workspaceId, ME_KEY, record);
    },
    [workspaceId],
  );
  return { ...state, save };
}

// useMyConnection reads the caller's own connection: the workspace's auth
// mode and, in per-user modes, whether they connected. A failed read counts
// as a shared workspace, which behaves as before.
function useMyConnection(host, workspaceId) {
  const React = host.React;
  const [state, setState] = React.useState({ conn: { auth_mode: "shared" }, ready: false });
  React.useEffect(() => {
    let alive = true;
    setState({ conn: { auth_mode: "shared" }, ready: false });
    host.api
      .invokeAction("me.connection.get", { workspaceId })
      .then((conn) => conn || { auth_mode: "shared" }, () => ({ auth_mode: "shared" }))
      .then((conn) => {
        if (alive) setState({ conn, ready: true });
      });
    return () => {
      alive = false;
    };
  }, [workspaceId]);
  const setConn = React.useCallback((conn) => setState({ conn, ready: true }), []);
  return { ...state, setConn };
}

// Simple 24x24 strokes for the preset icons.
const PRESET_ICON_PATHS = {
  code: "M16 18l6-6-6-6 M8 6l-6 6 6 6",
  search: "M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14z M21 21l-5-5",
  bug: ICON_PATHS.bug,
  check: "M4 12l5 5L20 6",
  sparkle: "M12 3l2 6 6 2-6 2-2 6-2-6-6-2 6-2z",
  eye: "M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12z M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z",
  message: "M4 4h16v12H8l-4 4z",
  tool: "M14 6a4 4 0 0 0 5 5l-9 9a2 2 0 0 1-3-3z",
};

function makePresetIcons(host) {
  const h = host.jsx;
  const icons = {};
  for (const name of PRESET_ICONS) {
    icons[name] = function PresetIcon({ className }) {
      return h(
        "svg",
        { className, viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", strokeWidth: 2, strokeLinecap: "round", strokeLinejoin: "round", "aria-hidden": "true" },
        h("path", { d: PRESET_ICON_PATHS[name] }),
      );
    };
  }
  return icons;
}

// ---------- Item browser (shared by the task panel and the browse page) ----------

// useStoredView keeps the browser's filter and sort per user and Kandev
// workspace in host.storage (sessionStorage, then memory, when that is
// missing or failing). The search is never stored. ready turns true once
// the stored view was read, so the list loads only once.
function useStoredView(host, workspaceId, key) {
  const React = host.React;
  const memoryKey = `windshift:${workspaceId}:${key}`;
  const session = () => {
    try {
      return globalThis.sessionStorage || null;
    } catch {
      return null;
    }
  };
  const readSession = () => {
    try {
      const raw = session() && session().getItem(memoryKey);
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  };
  const storage = host.storage && typeof host.storage.get === "function" ? host.storage : null;
  const [state, setState] = React.useState(() => ({ view: normalizeView(storage ? null : readSession()), ready: !storage }));
  const pending = React.useRef(null);

  React.useEffect(() => {
    if (!storage) return undefined;
    let alive = true;
    storage
      .get("workspace", workspaceId, key)
      .then((entry) => (entry ? entry.value : readSession()), () => readSession())
      .then((stored) => {
        if (alive) setState({ view: normalizeView(stored), ready: true });
      });
    return () => {
      alive = false;
    };
  }, [workspaceId, key]);

  const save = React.useCallback(
    (view) => {
      const record = { v: VIEW_VERSION, view: { ...view, search: "" } };
      try {
        if (session()) session().setItem(memoryKey, JSON.stringify(record));
      } catch {
        // Private mode or quota: the view still lives in memory.
      }
      if (storage && typeof storage.set === "function") storage.set("workspace", workspaceId, key, record).catch(() => {});
    },
    [workspaceId, key],
  );

  const flush = React.useCallback(() => {
    if (!pending.current) return;
    clearTimeout(pending.current.timer);
    const { view } = pending.current;
    pending.current = null;
    save(view);
  }, [save]);
  React.useEffect(() => flush, [flush]);

  const setView = React.useCallback(
    (update) => {
      setState((prev) => {
        const view = typeof update === "function" ? update(prev.view) : update;
        const stored = { ...view, search: "" };
        if (!sameView(stored, { ...prev.view, search: "" })) {
          if (pending.current) clearTimeout(pending.current.timer);
          pending.current = { view: stored, timer: setTimeout(flush, VIEW_SAVE_DELAY_MS) };
        }
        return { ...prev, view };
      });
    },
    [flush],
  );
  return { view: state.view, ready: state.ready, setView };
}

// useFacets reads what the filters offer for a scope. A failure only hides
// the choices; the list keeps working.
function useFacets(host, workspaceId, scope) {
  const [facets, setFacets] = host.React.useState(null);
  host.React.useEffect(() => {
    let alive = true;
    host.api
      .invokeAction("items.facets", { workspaceId, body: { scope } })
      .then((result) => (alive ? setFacets(result || null) : null), () => (alive ? setFacets(null) : null));
    return () => {
      alive = false;
    };
  }, [workspaceId, scope]);
  return facets;
}

function makeItemBrowser(host) {
  const { h, ui, ErrorBox, StatusBadge, CatalogIcon, Select } = makeKit(host);
  const TOOL_SELECT = "border-input bg-transparent h-9 rounded-md border px-2 text-sm";

  // MultiSelect is a filter with checkboxes: in the host's popover when it
  // has one, otherwise in a native disclosure.
  function MultiSelect({ label, options, value, onChange }) {
    const selected = new Set(value);
    const names = options.map((o) => o.name);
    const all = options.concat(value.filter((v) => !names.includes(v)).map((name) => ({ name })));
    if (all.length === 0) return null;
    const toggle = (name, checked) => onChange(checked ? value.concat(name).filter((n, i, list) => list.indexOf(n) === i) : value.filter((n) => n !== name));
    const trigger = value.length === 0 ? label : value.length === 1 ? `${label}: ${value[0]}` : `${label}: ${value.length}`;
    const usePopover = ui.Popover && ui.PopoverTrigger && ui.PopoverContent && ui.Checkbox;
    const list = h(
      "div",
      { className: "grid max-h-72 gap-1 overflow-auto" },
      all.map((o) => {
        const checkLabel = `${label}: ${o.name}`;
        const checked = selected.has(o.name);
        const box = usePopover
          ? h(ui.Checkbox, { checked, "aria-label": checkLabel, onCheckedChange: (c) => toggle(o.name, c === true) })
          : h("input", { type: "checkbox", checked, "aria-label": checkLabel, onChange: (e) => toggle(o.name, e.target.checked) });
        return h(
          "label",
          { key: o.name, className: "hover:bg-muted flex cursor-pointer items-center gap-2 rounded px-2 py-1 text-sm" },
          box,
          h(CatalogIcon, { name: o.icon, color: o.color }),
          h("span", { className: o.done ? "text-muted-foreground truncate" : "truncate" }, o.name),
          o.done ? h("span", { "data-done-status": o.name, className: "text-muted-foreground ml-auto text-[10px] uppercase" }, "done") : null,
        );
      }),
      value.length ? h(ui.Button, { size: "sm", variant: "ghost", onClick: () => onChange([]) }, "Clear") : null,
    );
    if (usePopover) {
      return h(
        ui.Popover,
        null,
        h(ui.PopoverTrigger, { asChild: true }, h(ui.Button, { size: "sm", variant: value.length ? "secondary" : "outline" }, trigger)),
        h(ui.PopoverContent, { align: "start", className: "w-60 p-2" }, list),
      );
    }
    return h(
      "details",
      { className: "relative" },
      h("summary", { className: "border-input flex h-9 cursor-pointer items-center rounded-md border px-3 text-sm" }, trigger),
      h("div", { className: "bg-popover absolute z-10 mt-1 w-60 rounded-md border p-2 shadow-md" }, list),
    );
  }

  function Toolbar({ view, change, facets, compact, defaults, identity, oauth }) {
    const set = (key) => (value) => change((v) => ({ ...v, [key]: value }));
    const usersAvailable = facets ? facets.users_available !== false : false;
    const ownerName = facets && facets.me && facets.me.name;
    const who = oauth ? "OAuth agent" : "token owner";
    let me = ownerName ? `Me (${who}: ${ownerName})` : `Me (${who})`;
    if (identity) me = identity.name ? `Me (${identity.name})` : "Me";
    const shows = oauth ? "the agent Windshift signed you in as" : "the Windshift token's owner";
    const meHint = identity ? "" : `Me shows the items of ${shows}. Choose your own Windshift user under Windshift settings → Your Windshift connection.`;
    const assigneeOptions = [
      { value: "me", label: me },
      { value: "unassigned", label: "Unassigned" },
      { value: "anyone", label: "Anyone" },
    ].concat(usersAvailable ? (facets.users || []).map((u) => ({ value: `user:${u.id}`, label: u.name })) : []);
    if (!assigneeOptions.some((o) => o.value === view.assignee)) assigneeOptions.push({ value: view.assignee, label: "Chosen person" });

    const search = h(ui.Input, {
      type: "search",
      placeholder: "Search by key, title or text…",
      "aria-label": "Search Windshift items",
      className: compact ? "w-full" : "min-w-[16rem] flex-1",
      value: view.search,
      onChange: (e) => set("search")(e.target.value),
    });
    const assignee = h(Select, {
      label: "Assignee",
      title: usersAvailable ? meHint || "Assignee" : `Add the users:read scope to the Windshift token to pick other people. ${meHint}`.trim(),
      className: TOOL_SELECT,
      value: view.assignee,
      options: assigneeOptions,
      onChange: set("assignee"),
    });
    const sort = h(
      "div",
      { className: "flex items-center gap-1" },
      h(Select, { label: "Sort by", className: TOOL_SELECT, value: view.sort, options: SORTS, onChange: set("sort") }),
      h(
        ui.Button,
        {
          size: "sm",
          variant: "outline",
          "aria-label": view.order === "desc" ? "Descending" : "Ascending",
          title: view.order === "desc" ? "Descending" : "Ascending",
          onClick: () => set("order")(view.order === "desc" ? "asc" : "desc"),
        },
        view.order === "desc" ? "↓" : "↑",
      ),
    );
    if (compact) return h("div", { className: "grid w-full gap-2" }, search, h("div", { className: "flex flex-wrap items-center gap-2" }, assignee, sort));

    const configuredId = facets ? facets.configured_workspace_id : 0;
    const workspaces = (facets && facets.workspaces) || [];
    const configured = workspaces.find((w) => w.id === configuredId);
    const scopeOptions = [
      { value: "configured", label: configured ? `${configured.name} (this workspace)` : "This workspace" },
      { value: "all", label: "All workspaces" },
    ].concat(workspaces.filter((w) => w.id !== configuredId).map((w) => ({ value: String(w.id), label: w.key ? `${w.name} (${w.key})` : w.name })));
    if (!scopeOptions.some((o) => o.value === view.scope)) scopeOptions.push({ value: view.scope, label: `Workspace ${view.scope}` });
    const pick = (key) => (facets && facets[key]) || [];
    return h(
      "div",
      { className: "flex w-full flex-wrap items-center gap-2" },
      search,
      h(Select, { label: "Windshift workspace", className: TOOL_SELECT, value: view.scope, options: scopeOptions, onChange: set("scope") }),
      assignee,
      h(MultiSelect, { label: "Type", options: pick("types"), value: view.types, onChange: set("types") }),
      h(MultiSelect, { label: "Status", options: pick("statuses"), value: view.statuses, onChange: set("statuses") }),
      h(ShowCompleted, { view, onChange: set("include_completed") }),
      h(MultiSelect, { label: "Priority", options: pick("priorities"), value: view.priorities, onChange: set("priorities") }),
      sort,
      sameView(view, defaults) ? null : h(ui.Button, { size: "sm", variant: "ghost", onClick: () => change(defaults) }, "Reset"),
    );
  }

  // ShowCompleted lists items in a completed status category too. Picked
  // statuses decide on their own, so it is disabled while any are picked.
  function ShowCompleted({ view, onChange }) {
    const decided = view.statuses.length > 0;
    return h(
      "label",
      { className: `flex items-center gap-2 text-sm ${decided ? "text-muted-foreground" : ""}` },
      h(ui.Switch, {
        "aria-label": "Show completed",
        title: decided ? "Your status selection decides which items are listed." : "Also list items in a completed status.",
        checked: view.include_completed,
        disabled: decided,
        onCheckedChange: (checked) => onChange(checked === true),
      }),
      "Show completed",
    );
  }

  function Avatar({ assignee }) {
    const [failed, setFailed] = host.React.useState(false);
    if (assignee.avatar_url && !failed) {
      return h("img", { src: assignee.avatar_url, alt: "", referrerPolicy: "no-referrer", className: "size-4 shrink-0 rounded-full", onError: () => setFailed(true) });
    }
    return h("span", { "aria-hidden": "true", className: "bg-muted text-foreground inline-flex size-4 shrink-0 items-center justify-center rounded-full text-[8px] font-medium" }, initials(assignee.name));
  }

  function LabelChip({ label }) {
    const hex = safeColor(label.color);
    return h(
      "span",
      {
        "data-label": label.name,
        className: "inline-flex items-center rounded-md border px-1.5 py-0.5 text-[11px] leading-none",
        style: hex ? { borderColor: `${hex}66`, backgroundColor: `${hex}1f` } : undefined,
      },
      label.name,
    );
  }

  function ItemRow({ item, compact, showWorkspace, renderAction }) {
    const updated = relativeTime(item.updated_at, host);
    const dot = h("span", { "aria-hidden": "true" }, "·");
    const blocked = item.importable === false;
    const labels = item.labels || [];
    return h(
      "li",
      { className: "flex w-full items-start gap-3 rounded-md border p-3" },
      h(
        "div",
        { className: "grid min-w-0 flex-1 gap-1" },
        h(
          "div",
          { className: "text-muted-foreground flex flex-wrap items-center gap-2 text-xs" },
          h("span", { className: "font-mono" }, item.key),
          item.type_name
            ? h("span", { className: "inline-flex items-center gap-1" }, h(CatalogIcon, { name: item.type_icon, color: item.type_color, label: item.type_name }), item.type_name)
            : null,
          h(StatusBadge, {
            name: item.priority_name,
            color: item.priority_color,
            icon: item.priority_icon ? h(CatalogIcon, { name: item.priority_icon, color: item.priority_color }) : null,
          }),
          showWorkspace && item.workspace_key ? h(ui.Badge, { variant: "outline", title: item.workspace_name }, item.workspace_key) : null,
        ),
        h("a", { href: item.url, target: "_blank", rel: "noopener noreferrer", title: item.title, className: `text-sm font-medium hover:underline ${compact ? "line-clamp-2" : "truncate"}` }, item.title),
        h(
          "div",
          { className: "text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs" },
          h(StatusBadge, { name: item.status_name, color: item.status_color }),
          item.status_name ? dot : null,
          item.assignee
            ? h("span", { className: "inline-flex items-center gap-1" }, h(Avatar, { assignee: item.assignee }), item.assignee.name)
            : h("span", null, "Unassigned"),
          updated ? dot : null,
          updated ? h("time", { dateTime: item.updated_at, title: updated.exact }, `updated ${updated.text}`) : null,
          labels.length ? h("span", { className: "ml-auto flex flex-wrap gap-1" }, labels.map((l) => h(LabelChip, { key: l.id || l.name, label: l }))) : null,
        ),
      ),
      renderAction(item, blocked),
    );
  }

  // EmptyList says so, and points out hidden completed items when the view
  // hides them. The task panel has no Show completed switch to undo it with,
  // so it only says they are hidden.
  function EmptyList({ view, compact, change }) {
    const hidden = !view.include_completed && view.statuses.length === 0;
    return h(
      "div",
      { className: "text-muted-foreground flex flex-wrap items-center gap-2 text-sm" },
      h("p", null, hidden ? "No items found. Completed items are hidden." : "No items found."),
      hidden && !compact ? h(ui.Button, { size: "sm", variant: "outline", onClick: () => change((v) => ({ ...v, include_completed: true })) }, "Show completed items") : null,
    );
  }

  // ItemBrowser lists items for a view. compact (the task panel) offers
  // only search, assignee and sort, always in the configured workspace.
  // renderAction(item, blocked) draws the row's control; blocked items are
  // outside the configured Windshift workspace.
  return function ItemBrowser({ workspaceId, renderAction, compact, storageKey }) {
    const React = host.React;
    const action = useAction(host);
    const stored = useStoredView(host, workspaceId, storageKey);
    const view = compact ? { ...stored.view, scope: "configured" } : stored.view;
    const defaults = defaultView();
    const facets = useFacets(host, workspaceId, view.scope);
    const meChoice = useMeIdentity(host, workspaceId);
    const connection = useMyConnection(host, workspaceId);
    const perUser = isPerUserMode(connection.conn.auth_mode);
    const ownToken = connection.conn.auth_mode === "user_token";
    const oauth = connection.conn.auth_mode === "user_oauth";
    const blocked = perUser && !connection.conn.connected;
    // With their own API token Me is the user, and a choice made for a
    // shared token is not sent. A shared or OAuth token's own user is the
    // token owner or the agent, so the user's choice applies.
    const identity = ownToken ? { id: 0, name: connection.conn.name || "" } : normalizeMeIdentity(meChoice.stored, facets && facets.base_url ? facets.base_url : undefined);
    const [page, setPage] = React.useState(1);
    const [result, setResult] = React.useState(null);
    const seq = React.useRef(0);
    const change = React.useCallback(
      (update) => {
        stored.setView(update);
        setPage(1);
      },
      [stored.setView],
    );

    // The server ignores a choice made for another Windshift URL, so the
    // first load need not wait for the facets.
    const body = identity && !ownToken ? { view, page, me_user_id: identity.id, me_base_url: identity.base_url } : { view, page };
    const requestKey = JSON.stringify(body);
    const load = React.useCallback(async () => {
      const n = ++seq.current;
      const next = await action.run("items.list", { workspaceId, body });
      if (n === seq.current && next) setResult(next);
    }, [workspaceId, requestKey]);

    React.useEffect(() => {
      if (!stored.ready || !meChoice.ready || !connection.ready || blocked) return undefined;
      if (!view.search) {
        load();
        return undefined;
      }
      const timer = setTimeout(load, SEARCH_DELAY_MS);
      return () => clearTimeout(timer);
    }, [load, stored.ready, meChoice.ready, connection.ready, blocked]);

    if (blocked) {
      return h(
        ui.Alert,
        null,
        h(ui.AlertTitle, null, "Connect your Windshift account"),
        h(ui.AlertDescription, null, "This workspace uses each person's own Windshift connection. Add yours under Settings > Integrations > Windshift > Your Windshift connection."),
      );
    }
    const items = (result && result.items) || [];
    return h(
      "div",
      { className: "grid w-full gap-3" },
      h(Toolbar, { view, change, facets, compact, defaults, identity, oauth }),
      action.error ? h(ErrorBox, { message: action.error, onRetry: load }) : null,
      !action.error && result && items.length === 0 ? h(EmptyList, { view, compact, change }) : null,
      h(
        "ul",
        { className: "grid w-full gap-2" },
        items.map((item) => h(ItemRow, { key: item.id, item, compact, showWorkspace: view.scope !== "configured", renderAction })),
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
  const ItemList = makeItemBrowser(host);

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

  function LinkedView({ taskId, link, item, turns, skipped, onUnlinked, onClosed }) {
    const action = useAction(host);
    const [closing, setClosing] = host.React.useState(false);
    // The server clears the note once a close or booking runs.
    const [note, setNote] = host.React.useState(skipped || "");
    host.React.useEffect(() => setNote(skipped || ""), [skipped]);
    async function book() {
      const result = await action.run("task.book", { taskId });
      if (!result) return;
      setNote("");
      host.toast?.success?.(result.minutes > 0 ? `Booked ${formatMinutes(result.minutes)} on ${link.item_key}` : "No new agent time to book");
      // Booking fell back to sessions: say so, so the difference is noticed.
      if (result.warning) host.toast?.error?.(result.warning);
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
      turns && !turns.available
        ? h("p", { className: "text-xs text-amber-600" }, `${turns.reason || "Agent turns are not available."} Booking uses session time.`)
        : null,
      hostLinkNotice(link.host_link)
        ? h("p", { className: "text-xs text-amber-600" }, hostLinkNotice(link.host_link))
        : null,
      note ? h("p", { className: "text-xs text-amber-600" }, note) : null,
      action.error ? h(ErrorBox, { message: action.error }) : null,
      closing
        ? h(CloseForm, { taskId, link, onCancel: () => setClosing(false), onDone: (msg) => { setClosing(false); setNote(""); host.toast?.success?.(msg); onClosed?.(); } })
        : h("div", { className: "flex flex-wrap gap-2" },
            h(ui.Button, { size: "sm", onClick: () => setClosing(true), disabled: action.busy }, "Close in Windshift"),
            h(ui.Button, { size: "sm", variant: "outline", onClick: book, disabled: action.busy }, "Book agent time"),
            h(ui.Button, { size: "sm", variant: "ghost", onClick: unlink, disabled: action.busy }, "Unlink")),
    );
  }

  return function WindshiftTaskPanel({ taskId, workspaceId: taskWorkspaceId }) {
    const action = useAction(host);
    const [state, setState] = host.React.useState(null);
    // The task's own workspace, which can differ from the active one: as
    // verified by the backend (task.get), else as passed by the host.
    const workspaceId = (state && state.workspace_id) || taskWorkspaceId;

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
    if (state.link) return h("div", { className: "p-3" }, h(LinkedView, { taskId, link: state.link, item: state.item, turns: state.turns, skipped: state.skipped, onClosed: refreshStatus, onUnlinked: () => { statusSeq.current++; setState((prev) => ({ ...prev, link: null, item: null })); } }));
    return h(
      "div",
      { className: "grid gap-3 p-3" },
      h("p", { className: "text-muted-foreground text-sm" }, "Link this task to a Windshift item."),
      action.error ? h(ErrorBox, { message: action.error }) : null,
      h(ItemList, {
        key: workspaceId,
        workspaceId,
        compact: true,
        storageKey: "panel.view",
        renderAction: (item, blocked) =>
          h(ui.Button, { size: "sm", variant: "outline", disabled: action.busy || blocked, title: blocked ? BLOCKED_TITLE : undefined, onClick: () => linkItem(item), "aria-label": `Link ${item.key}` }, "Link"),
      }),
    );
  };
}

// ---------- Browse page ----------

export function makeBrowsePage(host, store = makeEnabledStore(host)) {
  const { h, ui } = makeKit(host);
  const ItemList = makeItemBrowser(host);
  const icons = makePresetIcons(host);
  const React = host.React;

  // StartTaskControl is a row's "+ Task" menu: the host's preset dropdown,
  // or a disabled button for an item that cannot start a task here.
  function StartTaskControl({ item, blocked, presets, busy, onStart }) {
    const Menu = ui.IntegrationStartTaskMenu;
    if (blocked || busy || !Menu || !ui.TaskCreateDialog) {
      const title = blocked ? BLOCKED_TITLE : busy ? "Opening…" : "This Kandev version cannot open its create-task dialog for plugins.";
      return h(ui.Button, { size: "sm", variant: "outline", disabled: true, title, "aria-label": `Start a task from ${item.key}` }, "+ Task");
    }
    return h(Menu, {
      presets: presets.map((p) => ({ id: p.id, label: p.label, hint: p.hint, icon: icons[p.icon] || icons.sparkle })),
      onSelect: (chosen) => onStart(item, presets.find((p) => p.id === chosen.id) || presets[0]),
      triggerLabel: "Task",
      triggerAriaLabel: `Start a task from ${item.key}`,
      itemTestId: "windshift-task-preset",
    });
  }

  // useTaskLauncher opens Kandev's create-task dialog for an item and a
  // preset, then links the created task to the item. Nothing is created
  // until the user confirms the dialog.
  function useTaskLauncher(workspaceId) {
    const [launch, setLaunch] = React.useState(null);
    const [busy, setBusy] = React.useState(false);
    // A launch belongs to the workspace it started in: switching workspaces
    // drops an open dialog and any draft still loading.
    const current = React.useRef(workspaceId);
    React.useEffect(() => {
      current.current = workspaceId;
      setLaunch(null);
    }, [workspaceId]);

    const start = React.useCallback(
      async (item, preset) => {
        const context = (host.context.getTaskCreationContext && host.context.getTaskCreationContext(workspaceId)) || null;
        if (!context) {
          host.toast?.error?.("Kandev has not loaded a workflow for this workspace yet. Open the workspace's board once, then try again.");
          return;
        }
        setBusy(true);
        try {
          const draft = await host.api.invokeAction("items.draft", { workspaceId, body: { item_id: item.id } });
          const record = await readUserValue(host, "workspace", workspaceId, LAUNCH_KEY);
          if (current.current !== workspaceId) return;
          const remembered = rememberedRepositories(record, draft.windshift_workspace_id, draft.type_name);
          setLaunch({ workspaceId, draft, context, values: buildDialogValues(draft, preset, remembered, context) });
        } catch (err) {
          host.toast?.error?.(errorMessage(err));
        } finally {
          setBusy(false);
        }
      },
      [workspaceId],
    );

    const onSuccess = React.useCallback(
      async (task, _mode, meta) => {
        if (!launch || !task || !task.id) return;
        const { draft, workspaceId: launchWorkspaceId } = launch;
        setLaunch(null);
        let linked = true;
        try {
          await host.api.invokeAction("task.link", { taskId: task.id, body: { item_id: draft.item_id } });
        } catch (err) {
          linked = false;
          host.toast?.error?.(`Created the task, but linking it to ${draft.key} failed: ${errorMessage(err)}`);
        }
        const record = await readUserValue(host, "workspace", launchWorkspaceId, LAUNCH_KEY);
        await writeUserValue(host, "workspace", launchWorkspaceId, LAUNCH_KEY, rememberLaunch(record, draft.windshift_workspace_id, draft.type_name, task));
        if (linked) host.toast?.success?.(`Created a task for ${draft.key}`);
        if (!meta || meta.autoFocus !== false) host.navigate?.(`/t/${encodeURIComponent(task.id)}`);
      },
      [launch],
    );

    const dialog =
      launch && ui.TaskCreateDialog
        ? h(ui.TaskCreateDialog, {
            open: true,
            mode: "create",
            workspaceId: launch.workspaceId,
            workflowId: launch.context.workflowId,
            defaultStepId: launch.context.defaultStepId,
            steps: launch.context.steps,
            initialValues: launch.values,
            onOpenChange: (open) => (open ? null : setLaunch(null)),
            onSuccess,
          })
        : null;
    return { start, busy, dialog };
  }

  return function WindshiftBrowse() {
    const [workspaceId, setWorkspaceId] = React.useState(() => host.context.getActiveWorkspaceId());
    React.useEffect(() => host.context.subscribeActiveWorkspace(() => setWorkspaceId(host.context.getActiveWorkspaceId())), []);
    const enabled = store.useEnabled(workspaceId);
    const { presets } = usePresets(host);
    const launcher = useTaskLauncher(workspaceId);
    if (!workspaceId) return h("p", { className: "p-6" }, "Choose a workspace first.");
    // The nav item cannot be hidden per workspace, so a disabled workspace
    // gets one neutral line instead of an item list that would fail.
    if (enabled === undefined) return h("p", { className: "text-muted-foreground p-6 text-sm" }, "Loading…");
    if (!enabled) return h("p", { className: "text-muted-foreground p-6 text-sm" }, "Windshift isn't enabled for this workspace.");
    return h(
      "div",
      { className: "grid w-full gap-4 p-4 md:p-6" },
      h(ItemList, {
        key: workspaceId,
        workspaceId,
        storageKey: "browse.view",
        renderAction: (item, blocked) => h(StartTaskControl, { item, blocked, presets, busy: launcher.busy, onStart: launcher.start }),
      }),
      launcher.dialog,
    );
  };
}

// ---------- Integration card / header status ----------

// makeEnabledSwitch is the integration's card and header action: the
// workspace's on/off switch. On the Integrations card it is the page's only
// Windshift switch and registers the Save-bar contributor itself; on the
// settings page the page registers it, shared with the page's own switch.
export function makeEnabledSwitch(host, store) {
  const h = host.jsx;
  const switches = makeEnableSwitchKit(host, store);
  function IndexSwitch({ workspaceId }) {
    switches.useEnabledSaveContributor(workspaceId);
    return h(switches.EnabledSwitch, { workspaceId, id: "windshift-enabled-index" });
  }
  return function WindshiftEnabledSwitch({ workspaceId, surface }) {
    if (!workspaceId) return null;
    if (surface === "index") return h(IndexSwitch, { workspaceId });
    return h(switches.EnabledSwitch, { workspaceId, id: "windshift-enabled-detail" });
  };
}

// ---------- Registration ----------

window.registerKandevPlugin(PLUGIN_ID, {
  initialize(registry, host) {
    const store = makeEnabledStore(host);
    const icon = makeWindshiftIcon(host);
    // The host keeps enabled state in memory only: publish every workspace's
    // flag now, and read new workspaces as they appear.
    const publish = (workspaceIds) => (workspaceIds || []).forEach((id) => store.ensure(id));
    publish(host.context.getWorkspaceIds?.());
    host.context.subscribeWorkspaces?.(publish);

    registry.registerIntegrationSettings({
      id: INTEGRATION_ID,
      label: "Windshift",
      description: "Browse, start tasks from, link, close and book time on Windshift items.",
      icon,
      Component: makeSettingsPage(host, store),
      action: makeEnabledSwitch(host, store),
    });
    registry.registerTaskPanel({
      id: "windshift",
      title: "Windshift",
      icon,
      mobileEnabled: true,
      Component: makeTaskPanel(host),
      // The host passes the task's own workspace, not the active one.
      visible: ({ workspaceId }) => {
        store.ensure(workspaceId);
        return store.get(workspaceId) === true;
      },
    });
    // integrationId lets Kandev hide the entry where Windshift is off when
    // "Hide disabled integrations" is on, like GitHub, Jira and Linear.
    registry.registerNavItem({ id: "windshift", label: "Windshift", path: "/windshift", icon, section: "integrations", integrationId: INTEGRATION_ID });
    registry.registerRoute("/windshift", makeBrowsePage(host, store), { topbar: { title: "Windshift", subtitle: WINDSHIFT_SUBTITLE, icon } });
  },
});
