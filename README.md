# kandev-plugin-windshift

Windshift runtime plugin for [Kandev](https://github.com/kdlbs/kandev). It connects
each Kandev workspace to a self-hosted [Windshift](https://windshift.sh/) instance.

## Features

- **Per-workspace enable toggle**: **Enable Windshift for this workspace** under
  **Settings > Integrations > Windshift**, off by default and saved with the
  settings page's **Save**. While it is off:
  - the settings page shows only the toggle, with no connection messages;
  - the Windshift task panel is not offered and the **Windshift** page shows a
    single "not enabled" line;
  - completed tasks are neither closed nor booked, and item and task actions are
    refused.

  Turning it off keeps the saved connection and settings; turning it back on
  restores them right away. Workspaces configured before the toggle existed stay
  enabled. Disconnecting keeps the toggle as it is.
- **Per-workspace connection**: instance URL, API token (stored as an encrypted
  plugin secret per workspace), and Windshift workspace. Each Kandev workspace
  is configured independently under **Settings > Integrations > Windshift**.
- **Browse and start tasks**: the **Windshift** page lists Windshift items. Each
  item has a **+ Task ▾** menu of prompt presets (Implement, Investigate, Fix
  bug, Plan by default).
  - Picking a preset opens Kandev's own create-task dialog, prefilled with the
    title `KEY: title` (shortened to 60 characters), the preset's prompt and
    a `Windshift: [KEY](url)` link. Nothing starts until you confirm it there,
    after choosing one or more repositories, the branch, the agent and the
    executor.
  - The created task is linked to the item, as if linked from the task panel.
  - Repositories and the branch come from the item's Windshift
    **Development** section (its linked branches, pull requests and commits)
    when it has one:
    - every linked repository that is in the Kandev workspace is preselected,
      matched by its remote URL (https, ssh or `git@host:owner/repo`) or its
      provider host, owner and name;
    - the branch is the most recently linked branch of that repository,
      unless its pull requests are all merged or closed. Windshift does not
      record a pull request's own branch;
    - when no linked repository is in the workspace, the most recently active
      one is offered by its URL instead;
    - the linked pull requests, branches and commits are listed in the
      prompt, below it or wherever a preset puts `{{development}}`.

    This needs a Windshift release newer than 0.9.6 (the
    `/rest/api/v2/items/{id}/scm-links` route). With an older Windshift, or
    when reading the links fails, the dialog works as below.
  - Otherwise, the repositories and base branches you chose last time are
    preselected for the next item of the same Windshift workspace, first by
    item type. A linked repository without a usable branch also gets its
    remembered one. This is kept per user. Kandev itself remembers your last
    agent and executor.
  - Everything preselected can be changed in the dialog.
  - Search by item key (`WEB-12`), key prefix (`WEB-1`), title or text.
  - Browse the configured Windshift workspace, another one, or **All
    workspaces**. Only items of the configured workspace can start or be
    linked to a task; the others show a disabled button.
  - Filter by assignee (**Me** by default, Unassigned, Anyone, or a person),
    item type, status and priority, with several values each.
  - Sort by updated (default, newest first), created, priority or due date.
  - Each item shows its key, type, priority, title, status, assignee, when it
    was last updated, and its labels.
  - Filters and sort are kept per user and Kandev workspace; the search is not.
  - The task panel's **Link** list has the same rows with search, assignee and
    sort.
- **Task presets**: under **Settings > Integrations > Windshift > Task presets**
  each user edits their own presets (name, hint, icon and prompt), adds,
  removes and reorders them, or resets them to the defaults. They apply in every
  workspace. Prompts can use `{{key}}`, `{{title}}`, `{{url}}`,
  `{{description}}` and `{{development}}`; unknown placeholders are left as
  they are.
- **Task panel**: link a task to an item, close the item (optional comment,
  allowed statuses only), book agent time, or unlink. Retrying a close that
  failed after its comment was posted does not post the comment again.
- **Auto-close** (checkbox): when a linked task completes, the item moves to the
  configured status or the first Done-type status.
- **Comment on close** (checkbox): posts a short completion comment first.
- **Auto-book time** (checkbox): books the task's agent time.
- **Time source**: how agent time is measured.
  - *Agent turns* (default for new workspaces when available) books each
    agent turn from start to completion. Gaps between turns, such as waiting
    for your next message, are not booked. Waits for approval or a
    clarification inside a turn are, because Kandev reports turn times only.
    It needs the workspace grant `host.v2.read:session_turns` (session turn
    timing) for this plugin. Until it is granted, booking uses sessions and
    the settings page, the task panel and the booking message say why.
    When Kandev's turn timing is only briefly down, a booking fails and is
    retried (Kandev redelivers the completion event 3 times; **Book agent
    time** can be clicked again). Only the fourth failed attempt books
    session time instead.
  - *Sessions (start to end)* books each session's whole span, including idle
    time. Workspaces that saved this choice keep it.
  - Switching sources never books the same time twice: a session that had
    turns booked is skipped by Sessions, and turns of a session booked as a
    whole are skipped by Agent turns. Unbooked turns of a partly booked
    session are then not booked by Sessions.
- **Booking rules** (both sources):
  - Overlapping sessions or turns are added up.
  - Rounding (checkbox, default on) applies to the task total: increment 5, 10,
    15, 30 (default) or 60 minutes, up (default) or to nearest.
  - Worklogs are split per calendar day in the configured timezone; the rounding
    difference goes on the last day.
  - A day with more than 24h of parallel time gets one worklog per session or
    turn, at its start time.
  - Time is booked on the item's time project, or the one it inherits, and
    otherwise on the workspace's default time project.
  - Each session or turn is booked once, even when a task is reopened and
    completed again.
  - **Book agent time** in the task panel books only sessions or turns that
    have ended; running ones are booked once they end. On completion, running
    ones are booked up to the completion time. Retrying after a failure never
    creates the same worklog twice.

Redelivered events are safe: every comment, transition and worklog is recorded
per event in task state and never repeated.

## Windshift token scopes

`items:read`, `items:write`, `workspaces:read`, `time:read`, `time:write`.

Optional: `users:read` lets the assignee filter pick a person and show the
token owner's name next to **Me**. Without it, the filter offers Me, Unassigned
and Anyone.

## Limitations

- **Time source**: *Agent turns* counts waits for approval or clarification
  inside a turn; only the gaps between turns are left out. *Sessions* include
  all idle time.
- Requires Kandev 0.106.0 or later.
- **Health**: the connection is checked when settings are saved and on
  **Test connection**; there is no background poller.
- **Statuses with required fields** cannot be set from Kandev; use Windshift.
- Changing settings or the token requires a Kandev administrator.
- Changing the Windshift URL requires entering the token again; the stored token
  is only ever sent to the URL it was saved with.
- Only items in the configured Windshift workspace can be linked or start a task.
- The repositories cannot be preselected from the item's Windshift
  **Development** section (linked branches and pull requests): Windshift does
  not expose it to API tokens yet; see
  [#29](https://github.com/escendit/kandev-plugin-windshift/issues/29).
- The create-task dialog cannot be given a branch name; Kandev's branch policy
  names the task's branch.
- **+ Task** needs Kandev to have loaded the workspace's workflow; if it has
  not, open the workspace's board once and try again.
- **"Me"** in the assignee filter is the owner of the workspace's Windshift
  token, which every user of the Kandev workspace shares; see
  [#27](https://github.com/escendit/kandev-plugin-windshift/issues/27).
- A key search matches every key it starts, e.g. `WEB-1` finds `WEB-1`,
  `WEB-12` and `WEB-140`; it does not search titles or text for the key.
- With **All workspaces**, filter choices come from the first 25 Windshift
  workspaces; the item list itself covers all of them.
- **Disabled workspaces** still list the Windshift card under Integrations
  (Kandev draws that grid itself) and the **Windshift** navigation item; the card
  only shows an **Enabled** badge where it is on. Turn on Kandev's **Hide disabled
  integrations from left panel navigation** to drop Windshift from the sidebar in
  disabled workspaces.
- The task panel is offered based on the **active** workspace, because Kandev
  does not tell plugins a panel's workspace before it opens.
- Turning Windshift on or off requires a Kandev administrator.

## Development

Requires Go 1.26+ and Node 20.19+/22.12+.

```sh
npm ci --ignore-scripts
make sdk-check check-format vet test build
```

`make test-e2e` runs the client against a live Windshift; it is skipped
unless `WINDSHIFT_E2E_URL` and `WINDSHIFT_E2E_TOKEN` are set. See
[docs/e2e.md](docs/e2e.md) for the full manual end-to-end check.

Packaging uses the backend-owned `plugin-pack` from a Kandev checkout at the
revision in `.kandev-tooling-ref` (see the template's instructions), or any
backend directory via `KANDEV_TOOLING`:

```sh
make verify-package-host KANDEV_TOOLING=/path/to/kandev/apps/backend
make verify-package      KANDEV_TOOLING=/path/to/kandev/apps/backend
```

Install the resulting `kandev-plugin-windshift-<version>.tar.gz` via
**Settings > Plugins**.
