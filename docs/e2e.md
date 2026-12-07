# End-to-end check

A manual check of the plugin in a real Kandev against a live Windshift
instance. Run it before a release and after changes to the Windshift client,
closing or booking. Record the result in the table at the end.

## Prerequisites

- A Windshift instance and a `crw_…` API token with the scopes `items:read`,
  `items:write`, `workspaces:read`, `time:read` and `time:write`.
- A Windshift workspace with:
  - **item A**: has its own time project;
  - **item B**: inherits its time project (no `time_project_id` of its own);
  - a workflow where the open status can move to a Done-type status.
  - for step 2's SCM check (Windshift newer than 0.9.6): **item C** with a
    linked branch and an open pull request in a repository that is added to
    the Kandev workspace.
- A Kandev build, with the plugin installed from
  `make verify-package-host` output via **Settings > Plugins**.
- No default time project set in the plugin settings, unless a step says so.

## Live client test (optional, before the manual steps)

Checks the token, the scopes and the API shapes without Kandev:

```sh
export WINDSHIFT_E2E_URL=https://windshift.example.com
export WINDSHIFT_E2E_TOKEN=crw_…
export WINDSHIFT_E2E_WORKSPACE_ID=7         # the workspace above
export WINDSHIFT_E2E_ITEM_ID=42             # item A
export WINDSHIFT_E2E_INHERITED_ITEM_ID=43   # item B
make test-e2e
```

This only reads. With `WINDSHIFT_E2E_WRITE=1` it also posts one comment and
three 5-minute worklogs on item A (the last two overlap) to check that
Windshift accepts overlapping worklogs. Delete them afterwards. No item
changes status.

## Steps

1. **Settings** (**Settings > Integrations > Windshift**)
   - Enter the URL and a wrong token, then save: the save is rejected.
   - Enter the right token, pick the workspace, save, then **Test connection**:
     both succeed. Reload: the token field is empty (never sent back).
   - Change the URL and save without a token: Kandev asks for the token again.
     Restore the URL and token.
2. **Browse, start a task, link**
   - The **Windshift** page has the Windshift icon and the dimmed subtitle
     "Tickets across your Windshift workspaces". The toolbar and the item
     rows use the full width of the content pane.
   - By default it lists **your** items (assigned to the token's owner) in
     the configured workspace, most recently updated first. Paging works.
   - Search for a full key (`WEB-12`), a key prefix (`WEB-1`), and title text:
     each finds the expected items.
   - **Windshift workspace**: *All workspaces* and another workspace list
     their items with a workspace badge; their **+ Task** buttons are
     disabled with a hint. The configured workspace's items still offer the
     preset menu.
   - Combine **Assignee** (Me, Unassigned, Anyone and, with `users:read`, a
     person), **Type**, **Status** and **Priority** (several values each):
     the list matches Windshift. Without `users:read` the assignee filter
     offers only Me, Unassigned and Anyone.
   - Completed items: with the default view, an item in a status of a
     completed category (also a custom one, not only "Done") is not listed.
     **Show completed** lists it. Picking that status in **Status** lists it
     with the switch off, and the switch is disabled while statuses are
     picked. The status filter marks done statuses.
   - Sort by Updated, Created, Priority and Due date, both directions.
   - Each row shows key, type icon and name, priority, title, status,
     assignee (avatar or initials), "updated …" with the exact time on
     hover, and label chips in their colors.
   - Change filters and sort, reload the page: they are kept (the search is
     not). Another Kandev user in the same workspace keeps their own.
   - The task panel's Link list shows the same rows with search, assignee
     and sort only.
   - **+ Task ▾** on item B lists Implement, Investigate, Fix bug and Plan.
     Pick **Fix bug**: Kandev's own create-task dialog opens with the title
     `KEY: title` (at most 60 characters), the Fix bug prompt with the item's
     description, and the `Windshift: [KEY](url)` link. Nothing is created yet.
     Cancel it: no task exists.
   - Pick a preset again, choose one or more repositories, a base branch, an
     agent and an executor, and create the task: Kandev opens it, a toast says
     "Created a task for KEY", and its Windshift panel shows item B linked.
   - Open **+ Task** on another item of the same type: the repositories and
     base branches chosen last time are preselected. Another Kandev user
     does not get your choice.
   - **SCM prefill** (item C): **+ Task** preselects the linked repository
     with the linked branch, whatever was remembered. The prompt lists the
     open pull request and the branch under **Development:**. Create the
     task: it starts on top of that branch. Merge or close the pull request
     in the provider and wait for Windshift to sync it: the repository is
     still preselected, but not the branch. With Windshift 0.9.6 or older,
     the dialog opens as before, with the remembered repositories.
   - Under **Settings > Integrations > Windshift > Task presets**, rename a
     preset, add one using `{{key}}` and `{{url}}`, reorder, and save. The
     menu shows the new list in every workspace. **Reset to defaults** and
     save restores the four defaults.
   - In another task, link item A from the task panel.
   - **Status colors**, in both the light and the dark theme: each item's
     status and priority badges have a dot and tint in the same color
     Windshift shows, and the text stays readable. A status or priority with
     no color shows the plain grey badge. The linked view in the task panel
     shows item A's current status and priority. **Close in Windshift** shows
     the selected target status in its category color next to the picker,
     and after closing, the linked view shows the new status.
3. **Manual close**
   - On item A's task, **Close in Windshift** with a comment: the comment and
     the new status appear in Windshift.
   - Retry after a failed transition: move item A back to its open status,
     remove the closing transition from the Windshift workflow, close with a
     comment (fails), restore the transition, and close again with the same
     comment. Windshift shows **one** comment from this attempt and the item
     is closed.
   - Close again later with the same text (after reopening the item): the
     comment is posted again.
4. **Manual booking**
   - Run an agent session on item A's task and let it end. **Book agent time**:
     a worklog appears on item A's time project, rounded as configured.
   - **Book agent time** again: "No new agent time to book".
   - With a session still running, book: the running session is not booked;
     book again after it ends: it is.
   - On item B's task, book: the worklog uses item B's inherited time project.
5. **On task completion**
   - Turn on auto-close, comment on close and auto-book. Complete item A's task:
     the item moves to the configured or first Done-type status, gets one
     completion comment, and the task's unbooked sessions are booked.
   - Reopen the task, run another session, complete it again: only the new
     session is booked and no second completion comment is posted for the
     first completion.
6. **Agent turns time source**
   - Before granting `host.v2.read:session_turns`, choose *Agent turns*: the
     settings page and the task panel say the grant is missing. **Book agent
     time** books session time and warns that sessions were used.
   - Grant the plugin session turn timing for the workspace. On a new task, run
     two short agent turns with a long pause (several minutes) between them,
     then **Book agent time**: only the two turns' running time is booked, not
     the pause.
   - Book again: "No new agent time to book". Run another turn and book: only
     the new turn is booked.
   - Switch the workspace to *Sessions* and book: the sessions whose turns were
     booked are not booked again.
   - A brand-new workspace's settings page preselects *Agent turns*.
7. **Long parallel days** (if practical)
   - More than 24h of parallel sessions on one day give one worklog per session
     at its own start time, all within that day, and Windshift accepts them.

8. **Me and connection modes** (needs a second Kandev user and `users:read`)
   - Shared token: the filter reads "Me (token owner: …)". User B chooses
     their Windshift user under **Your Windshift connection**: B's **Me**
     lists B's items; user A's **Me** still lists the token owner's. Changing
     the Windshift URL drops B's choice.
   - **Each user's own API token**: user B, not connected, sees "Connect
     your Windshift account" on the Windshift page and in the task panel's
     list. B saves a personal token: the list shows what B can see, **Me**
     is B, and a comment from **Close in Windshift** shows as B in Windshift.
     **Disconnect my account** brings the prompt back.
   - With no service token, link a task as A and complete it while A is not
     connected: nothing is written to Windshift and the task panel says why.
     Connect A and complete again: it closes and books as A.
9. **Windshift sign-in (OAuth)**: set up as in [oauth-setup.md](oauth-setup.md)
   - **Connect Windshift** opens Windshift's consent page; allowing it shows
     "Your Windshift account is connected" and the settings say "Connected
     as <agent>". Browsing works with the OAuth token.
   - Check what Windshift shows for a comment and a worklog made through
     Kandev (expected: the user's agent). Check that the filter reads
     "Me (OAuth agent: …)" until the user chooses their Windshift user.
   - Reload the callback tab: "expired or was already used". Deny on the
     consent page: "did not grant access".
   - Wait more than an hour (or shorten the access token lifetime) and
     browse again: the token is refreshed without a new sign-in.
10. **Workspace on/off** (needs two Kandev workspaces: A with Windshift on,
    B with it off)
    - Turn on **Hide disabled integrations from left panel navigation**. The
      **Windshift** entry shows in A and is gone in B: on desktop, on a phone
      and in the shortcut picker. With the option off, it shows in both.
    - With B active, open a task from A: the Windshift panel is offered and
      lists A's items. With A active, open a task from B: no Windshift panel.

## Results

| Date | Kandev | Windshift | Plugin | Steps passed | Notes |
|------|--------|-----------|--------|--------------|-------|
|      |        |           |        |              |       |
