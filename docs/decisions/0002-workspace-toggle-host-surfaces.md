# 0002: The per-workspace toggle uses Kandev's own integration surfaces

- Status: accepted
- Date: 2026-12-04
- Issue: [#26](https://github.com/escendit/kandev-plugin-windshift/issues/26)

## Context

PR #25 added a per-workspace on/off flag for Windshift. It only covered
what the plugin could do on its own:

- the Integrations card showed a read-only **Enabled** badge, and the switch
  lived only on the settings page;
- the **Windshift** navigation entry stayed in disabled workspaces;
- the task panel was offered based on the active workspace, not the task's;
- the README said Kandev's **Hide disabled integrations** option removes the
  navigation entry.

What SDK 0.6.0 (Kandev 0.106) offers:

- `registerIntegrationSettings({ action })` renders the action on the
  Integrations card (`surface: "index"`), in the slot where GitHub, Jira and
  Linear show their switch, and in the settings page header
  (`surface: "detail"`).
- `host.useSettingsSaveContributor` adds plugin state to the native Save bar.
- `host.setIntegrationEnabled` publishes the per-workspace state. On 0.106 it
  only drives the sidebar's **Enabled** badge.

What it does not offer:

- `registerNavItem` has no link to an integration's state. Kandev's own
  analysis (kdlbs/kandev#5684) confirms that the entry stays after
  `setIntegrationEnabled(..., false)`, so **Hide disabled integrations** has
  no effect on it. The README claim was wrong.
- The task panel's `visible(context)` has no workspace.
- No way to tell whether the current user is an administrator.

Kandev `main` (SDK 0.7.0, not released when this was written) adds
`registerNavItem({ integrationId })` and `PluginTaskPanelContext.workspaceId`.

## Decision

1. **Switches.** The card and header action is the workspace's on/off
   switch. The settings page also keeps its **Windshift** card with its own
   switch. Two independent drafted switches on one page would collide or
   drift apart, so all switches for a workspace edit one draft in the
   plugin's enabled store. Exactly one Save-bar contributor per page writes it
   through `settings.enable`: the card registers it on the Integrations page,
   the settings page registers it on its own page. Hosts without the Save bar
   save each change at once and revert on failure.
2. **Administrators.** The UI cannot tell roles apart, as with the built-in
   switches. `settings.enable` stays `access: admin` and the Save bar (or a
   toast) reports a rejection.
3. **Forward compatibility.** The nav item passes `integrationId:
   "windshift"`, and the task panel uses `context.workspaceId` when present.
   Older hosts ignore the field and fall back to the active workspace, so no
   SDK bump is needed now.
4. **Disconnect.** `Store.Disconnect` writes the enabled flag only when none
   is stored yet, so it cannot undo an admin turning Windshift off at the
   same time. The host has no compare-and-set, so a workspace with no flag
   yet can still race once; any toggle stores a flag.

## Consequences

Since [#37](https://github.com/escendit/kandev-plugin-windshift/issues/37) the
plugin uses SDK 0.7.0 and requires Kandev 0.107.0, so the fallbacks for 0.106
are gone:

| Surface | Behaviour |
|---|---|
| Card / header switch | turns Windshift on or off for the workspace |
| Nav entry in a disabled workspace | hidden when **Hide disabled integrations** is on, like GitHub, Jira and Linear |
| Task panel | follows the task's workspace, not the active one |

- As with the built-in integrations, the nav entry is hidden only when the
  user turns on **Hide disabled integrations**, not always.
- On Kandev 0.106 (before #37) the nav entry was always shown and the task
  panel followed the active workspace.

## Retrospective

#25 committed to plugin-only behaviour for a "hide it" request before
checking what the host could do. For requests that touch host surfaces
(navigation, cards, panels), check `@kdlbs/plugin-sdk`'s `src/index.ts` and
Kandev's `docs/specs/plugins` first, and ask for host support before
working around it in the plugin.
